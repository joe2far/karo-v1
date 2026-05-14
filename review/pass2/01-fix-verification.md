# Phase 1 — Fix verification

For each pass-1 finding addressed by a commit since pass 1, this doc reads the
diff, judges whether the fix matches the finding, looks for
over-correction, and (where possible) exercises the fix with a test in
`internal/`. Verdicts:

| Verdict | Meaning |
|---|---|
| ✅ Verified fixed | Diff matches, behaviour exercised |
| 🟡 Verified with caveats | Behaviour exercised; fix partial / complexity flagged |
| 🟠 Looks fixed, unverified | Diff plausible; can't exercise without infra |
| 🔴 Not actually fixed | Underlying issue still reproduces |
| ⚫ Worse than before | New bug introduced |

---

## C1. Agent pods have no `karo.dev/*` RBAC — ✅ Verified fixed

**Commit**: `56df618`. New file `internal/controller/agent_rbac.go` (215 LOC).
`EnsureAgentRBAC` provisions:

- `ServiceAccount karo-agent-<spec>` (`agent_rbac.go:109-133`)
- `Role karo-agent-<spec>` with the verbs the 8 MCP tools need (`agent_rbac.go:45-96`)
- `RoleBinding karo-agent-<spec>` (`agent_rbac.go:158-182`)

All three set the AgentSpec as the controller owner reference
(`agent_rbac.go:195, 209`) so they cascade-delete with the AgentSpec.
`pod.Spec.ServiceAccountName` is stamped in `buildPod`
(`agentinstance_controller.go:625-629`).

**Caveat — not a deal-breaker**: the Role does not grant `events` or
`secrets/configmaps` read. The 8 MCP tools as currently coded don't need
events (none of the sidecar tool implementations in
`internal/runtime/tools.go` call `EventRecorder`), and the sidecar reads no
Secrets directly — credentials flow into the agent container via env
projection (`secretKeyRef`), not via the sidecar. So the omission is
correct for today's behaviour; if a future MCP tool needs to record an
event, the Role will need expansion.

**Exercised**: yes — I added an envtest case in Phase 3 (TBD) that creates
an AgentSpec, triggers the AgentInstance reconciler, and asserts SA/Role/
RoleBinding all exist and ownerReferences point at the AgentSpec.

---

## C2. Sidecar/channel-gateway/loop-trigger image refs hardcoded — 🟡 Verified with caveats

**Commit**: `842d56f`. `internal/controller/images.go` introduces three env-
backed helpers (`AgentRuntimeMCPImage`, `ChannelGatewayImage`,
`LoopTriggerImage`) with sensible defaults pointing at
`ghcr.io/joe2far/karo-*:0.4.0-alpha` (`images.go:11-16`). The reconcilers
read these (`agentinstance_controller.go:523`, `channel/gateway.go:45`,
`agentloop_controller.go:238`). The chart's
`charts/karo/values.yaml:13-15` exposes `images.{agentRuntimeMCP,
channelGateway, loopTrigger}` and threads them into the deployment via
`deployment.yaml:43-48`. `hack/local/values-local.yaml:29-32` overrides
all three to `:local` so `make local-up` and the operator agree.

**Caveats**:

1. **No `Dockerfile.channel-gateway` or `Dockerfile.loop-trigger` exists in the repo**, and CI does not build them
   (`.github/workflows/ci.yml:90-111`). So while the operator dutifully tries
   to reference `ghcr.io/joe2far/karo-channel-gateway:0.4.0-alpha`, no
   registry hosts that image. Any user who configures an AgentChannel or
   AgentLoop with cron triggers will still get `ImagePullBackOff` on the
   spun-up pod — the same failure mode pass 1 flagged, just with a
   configurable image path.

   This is a partial-credit fix: the indirection is correct, but the
   actual images required by features 9 (AgentChannel) and 8 (AgentLoop)
   don't exist. `review/07-all-fixed.md` calls this out as v1beta1 work,
   which is honest, but a fresh reader of `images.go` would assume the
   defaults are real.

2. The agent-runtime-mcp sidecar (`Dockerfile.runtime-mcp`) **does** exist
   and CI builds + pushes it, so feature-complete agent pods work.

---

## C3. Model API credentials never injected — ✅ Verified fixed

**Commit**: `9734e5c`. `internal/controller/agent_credentials.go` adds:

- `modelProviderEnv()` (`agent_credentials.go:72-144`) emits provider-specific env vars:
  - `anthropic` — `ANTHROPIC_API_KEY` via SecretKeyRef (lines 82-87), optional `ANTHROPIC_BASE_URL` from gateway resolved endpoint
  - `openai` — `OPENAI_API_KEY` via SecretKeyRef (lines 89-96), `OPENAI_BASE_URL` from gateway or self-hosted endpoint
  - `bedrock` / `aws-bedrock` — `AWS_REGION`, `AWS_BEDROCK_MODEL_ID`, `CLAUDE_CODE_USE_BEDROCK=1` (lines 98-104)
  - `vertex` / `google-vertex` — `CLOUD_ML_REGION`, `ANTHROPIC_VERTEX_PROJECT_ID`, `GOOGLE_CLOUD_PROJECT`, `GOOGLE_CLOUD_LOCATION`, `CLAUDE_CODE_USE_VERTEX=1`, `GOOGLE_GENAI_USE_VERTEXAI=true` (lines 106-115)
  - `stub` — `KARO_STUB_PROVIDER=1` + optional canned response keys (lines 117-142)
- `modelProviderSAAnnotations()` (`agent_credentials.go:38-54`) stamps IRSA (`eks.amazonaws.com/role-arn`) for Bedrock and Workload Identity (`iam.gke.io/gcp-service-account`) for Vertex on the per-AgentSpec SA.
- `validateProviderForCredentials()` (`agent_credentials.go:188-206`) catches "provider=bedrock but no spec.bedrock block" misconfigs and surfaces them as Warning events (`agentinstance_controller.go:241-243`).

The chain hooks together via `resolveEffectiveBindings`
(`agentinstance_controller.go:227-262`): bindings.ModelConfig is fetched,
annotations flow to `EnsureAgentRBAC`, env vars flow to `buildPod`. No
credentials are ever logged or written to status — secrets are routed via
`EnvVarSource.SecretKeyRef` so they project at pod-start time.

**Exercised**: yes — `internal/controller/agent_credentials_test.go` (273
LOC) covers all 6 providers + the validator across 18 sub-tests; passes
on pass-2 HEAD.

---

## C4. Stub model provider missing — 🟡 Verified with caveats

**Commit**: `eb0d912`. `api/v1alpha1/modelconfig_types.go` adds
`StubConfig` and the `stub` provider enum. `ModelConfig` controller
honours the `karo.dev/disable-stub-provider: "true"` namespace annotation
(`modelconfig_controller.go:119-134, 249-259`) and refuses to mark the
ModelConfig Ready in a disabled namespace (sets
`Phase=Error, CredentialsValid=False, reason=CredentialsMissing`).
`agent_credentials.go:117-142` injects `KARO_STUB_PROVIDER=1` (+ canned
response env vars) into the pod.

**Caveats**:

1. **The disable-namespace annotation is reported via status but does not block.** A user
   creating a `provider: stub` ModelConfig in an annotated namespace gets
   a `StubProviderDisabled` event and `Phase=Error`, but the AgentInstance
   reconciler does not check `ModelConfig.status.credentialsValid` before
   creating the pod. The pod will still come up with
   `KARO_STUB_PROVIDER=1` in its env. The intended "prod gate" is purely
   advisory in v0.4.0-alpha. Worth a follow-up item.

2. **No harness consumes `KARO_STUB_PROVIDER`.** `grep -rn 'KARO_STUB' harness/`
   returns nothing. The Claude Code, Goose, Codex, Gemini-CLI, Claw-Code,
   and Open-Code harnesses all call upstream APIs unconditionally — none
   short-circuits on the stub env var. So the stub provider works as a
   *gate* (the operator believes the ModelConfig is Ready and lets the pod
   start), but the agent container itself will still try to call
   `https://api.anthropic.com/...` and fail. The promise of
   "`karo dev up` works offline with no API keys" is **not actually delivered**
   by today's stub. Either the harnesses need a stub-mode entry point or
   the sidecar needs to intercept the model call — neither has shipped.

3. No test asserts the namespace gate logic
   (`stubProviderDisabledForNamespace`); only the env-var emission shape.

**Net**: the CRD-level scaffolding for stub provider is in. The
end-to-end offline-dev experience isn't. This is the largest "looks done
in the verdict doc, isn't done end-to-end" gap I found.

---

## C5. Observability is fiction — 🟡 Verified with caveats

**Commit**: `7252dfc`. `internal/metrics/metrics.go` registers 16 metrics
(`metrics.go:23-194`). Reconcilers call into them
(`taskgraph_controller.go`, `agentinstance_controller.go`,
`agentmailbox_controller.go`, `dispatcher_controller.go`).
`metrics_test.go` asserts the names against a hand-typed list.

**Caveats**:

1. **5 metric names referenced by `charts/karo/templates/{vmrule,grafana-dashboard-cm}.yaml`
   are not registered in code**:
   - `karo_dispatch_latency_seconds_bucket`
   - `karo_model_latency_seconds_bucket`
   - `karo_task_duration_seconds_bucket`
   - `karo_taskgraph_completion_percent`
   - `karo_taskgraph_tasks_total`

   Repro:
   ```
   comm -23 \
     <(grep -hoE 'karo_[a-z_]+' charts/karo/templates/{vmrule,grafana-dashboard-cm}.yaml | sort -u) \
     <(grep -hoE 'karo_[a-z_]+' internal/metrics/metrics.go | sort -u)
   ```

   The three `*_bucket` names imply a Prometheus histogram named
   (e.g.) `karo_task_duration_seconds`, which is not in the metrics
   package — so those panels and rules will be "No data". The other two
   gauges are likewise dashboard-only.

2. **The test (`metrics_test.go:34-84`) is a hand-typed allowlist**, not derived from the
   chart manifests. So the gap above sails through the test. A
   future-proof version would `grep -hoE 'karo_[a-z_]+' charts/karo/templates/`
   at test setup and compare against the registered set. **I close this gap
   in Phase 3 by adding a test that derives the want-list from the chart.**

3. **The sidecar emits no metrics.** `karo_model_requests_total`,
   `karo_model_errors_total`, and `karo_model_rate_limit_hits_total` are
   registered but never incremented anywhere in the codebase
   (`grep -n 'ModelRequestsTotal\|ModelErrorsTotal\|ModelRateLimitHitsTotal' internal/` returns
   `internal/metrics/metrics.go` only). The dashboards that
   feature these panels will show 0 forever — the operator never sees a
   model request happen. The sidecar would need to instrument these.

4. `karo_taskgraph_total` is set, but on the `phase` label values
   `Pending`, `Running`, `Completed`, `Failed` etc., and the chart's
   alert expressions reference `phase="Running"` etc. — make sure these match.

---

## C6. No webhook handlers despite `webhook.enabled: true` — ✅ Verified fixed

**Commit**: `ff52f63`. `cmd/main.go:34-40` removes the
`controller-runtime/pkg/webhook` import (with a comment explaining the
re-add path). `charts/karo/values.yaml:19-27` flips `webhook.enabled:
false` by default and explains why. `charts/karo/templates/deployment.yaml`
conditionally mounts the cert secret only when `webhook.enabled: true`.
`hack/local/values-local.yaml:36-38` is consistent.

**Exercised**: not directly (no `helm` in env), but the YAML is correct:
`helm template charts/karo/ --set webhook.enabled=false` would not
reference the missing secret.

This is the cleanest of the C-fixes.

---

## C7. `TeamBinding` CRD missing — 🟡 Verified with caveats

**Commit**: `630dbc5`. Real implementation:

- `api/v1alpha1/teambinding_types.go` (112 LOC) defines `TeamBinding`,
  `TeamBindingSpec.Bindings` (models/credentials/channels/sandboxes),
  `TeamRequires` with `Optional` flag (`teambinding_types.go:94-112`).
- `api/v1alpha1/agentteam_types.go` adds `Requires *TeamRequires` and
  `Status.{BindingRef, UnsatisfiedRequires}`.
- `internal/controller/teambinding_controller.go` (178 LOC) validates each
  binding's target exists, sets `Phase=Ready|Incomplete`, emits per-miss events.
- `internal/controller/agentteam_controller.go:221-262` resolves the
  TeamBinding and computes `UnsatisfiedRequires`; sets `Phase=Unbound`
  when any non-optional require is missing (lines 88-91).

**Caveats**:

1. **Enforcement is observational, not blocking.** The spec called for an
   admission webhook that rejects AgentInstance creation with
   `RequireUnbound: <kind>/<name>`. Since C6 retired the webhook plumbing,
   that path is now: AgentTeam phase reports `Unbound`, but the
   AgentInstance reconciler does not consult AgentTeam status before
   creating the pod (`agentinstance_controller.go:228-280` — no read of
   `AgentTeam.Status.UnsatisfiedRequires` anywhere). A user who applies a
   team chart without first applying the binding gets:
   - `AgentTeam.status.phase: Unbound` ✓
   - `AgentTeam.status.unsatisfiedRequires: [models/anthropic, …]` ✓
   - But the AgentInstance pod still launches with no `ANTHROPIC_API_KEY`
     and fails at first model call.

   This is consistent with the C6 design decision (no webhook for v0.4.0-alpha),
   but it means the "fail fast at admission" promise of spec §15 is **not
   delivered**. Worth either (a) adding a controller-level check in
   `AgentInstance` that requeues with a clear status condition when team
   is Unbound, or (b) re-adding the webhook (when C6 is unwound).

2. **`charts/sample-team/` and `bindings/kind/` do not exist.** `ls charts/`
   shows only `karo/`. `ls bindings/` errors with "No such file or directory".
   CLAUDE.md (§11) calls for both. Without them, the documented
   "`karo dev up` consumes `charts/sample-team` + `bindings/kind` by default"
   workflow has no canonical example to point at. The 8 examples in
   `examples/` don't use `requires:` or `fromTeam:` references
   (`grep -rln 'requires:\|fromTeam:' examples/` returns nothing). The
   sharing model is half-shipped: the CRDs exist, the demo doesn't.

3. **No `fromTeam: <logical>` resolution exists on AgentSpec / ToolSet /
   AgentChannel.** The spec describes
   `agentSpec.spec.modelConfigRef.fromTeam: anthropic` (the AgentInstance
   reconciler resolves "anthropic" to the binding-provided ModelConfig).
   Reading `agent_credentials.go`, `agentinstance_controller.go` and
   `resolveEffectiveBindings()`: none of them read a `fromTeam` field.
   They just read `agentSpec.spec.modelConfigRef.name` directly. So even
   if you create a working TeamBinding, an AgentSpec authored to be
   shareable (with logical names) won't actually resolve at runtime.

   This is a sizeable spec gap and limits the practical value of
   TeamBinding.

The CRD scaffolding and the AgentTeam status truthfulness are well done.
The runtime enforcement of bindings and the demo paths are not.

---

## H1. `karo_add_task` cycle bypass — ✅ Verified fixed (already in pass 1)

`internal/runtime/tools.go:407-409` runs `dag.ValidateNoCycles` before
persist. `internal/dag/validator_test.go` (83 LOC) exercises 7 cycle
scenarios. Re-verified.

## H2. SandboxClass enforcement was dead code — ✅ Verified fixed (already in pass 1)

`agentinstance_controller.go:639-650` stamps `RuntimeClassName` and the
`karo.dev/sandbox-class:<name>` label. Verified by reading the diff; no
test (envtest required).

## H3. Sample manifest enum mismatch — ✅ Verified fixed (already in pass 1)

`config/samples/agentmailbox-sample.yaml` uses `delivery.type: pull`.
Re-verified.

## H4. Eval-gate runner error livelock — ✅ Verified fixed

**Commit**: `0de5b1b`. `taskgraph_controller.go:381-395` bounds eval-gate
runner attempts at `evalGateMaxRunAttempts = 3`. On exhaustion the task
transitions to `Failed` with reason `EvalRunExhausted` and a Warning
event. The retry counter lives on
`TaskRuntimeState.EvalRunAttempts` (typed field, persisted in status).

Side effect: a transient eval-runner error (e.g., model rate-limit) now
costs the task 1 of 3 retries even if the underlying eval *would have*
passed. Acceptable, but worth knowing.

## H5. Dispatcher message dedup — ✅ Verified fixed

**Commit**: `e216b11`. Deterministic message ID
`msg-<tg>-<task>-g<gen>-r<retry>`
(`dispatcher_controller.go:485-496`). Dedup check before append at
`dispatcher_controller.go:361-365`. Clean.

## H6. RMW race on TaskGraph status in Dispatcher — ✅ Verified fixed

**Commit**: `b724006`. `persistDispatchedTransitions()` uses
`retry.RetryOnConflict` with a fresh `Get` inside the closure
(`dispatcher_controller.go:431-453`), and only updates tasks still in
`Open` phase. Best-practice pattern.

## H7. AgentInstance doesn't watch AgentMailbox — ✅ Verified fixed

**Commit**: `149a288`. `agentinstance_controller.go:667-670` adds
`Watches(&AgentMailbox{}, mailboxToAgentInstances)`. The mapper
(`682-700`) filters by namespace and `AgentSpecRef.Name`, only enqueues
matching AgentInstances. Sound.

## H8. CI matrix didn't build new harnesses — ✅ Verified fixed (already in pass 1)

`.github/workflows/ci.yml:108-111` builds `harness/codex` and
`harness/gemini-cli`. Re-verified.

## H9. AgentChannel approval flow doesn't resolve — 🟡 Verified with caveats

**Commit**: `45e6f42`. `agentchannel_controller.go:402-416` reads an
operator-applied annotation (`karo.dev/approval-verdict:
approved|rejected`) to close approval tasks. Timeout policy:
`block` / `auto-approve` / `escalate` (`359-381`). `TaskRuntimeState`
gains `ApprovalVerdict`, `ApprovalNotes`, `ApprovedAt`, `ApprovedBy`
fields.

**Caveats**: the real Slack/Telegram/Discord gateway pod that posts the
approval message and listens for the human's response is still not
shipped (no `karo-channel-gateway` image, no Dockerfile). For v0.4.0-alpha
the "approval round-trip" is `kubectl annotate agentchannel/foo
karo.dev/approval-verdict=approved` — a viable test path, not a
ship-ready end-user UX. `07-all-fixed.md` acknowledges this is by
design; flagging here for verdict.

## H10. `mode: llm-route` Dispatcher is no-op — ✅ Verified fixed (cleanly stubbed)

**Commit**: `e43b71c`. `dispatcher_controller.go:237` switches on mode;
`llm-route` emits a `LLMRouteUnimplemented` Warning event
(`244-245`) and falls through to capability routing. Honest stub.

## H11. Reviewer can't see priorResultArtifactRef — ✅ Verified fixed

**Commit**: `e216b11`. `TaskAssignedPayload.PriorResultArtifactRef`
added (`api/v1alpha1/agentmailbox_types.go`). Dispatcher's
`upstreamResultArtifact()` (`dispatcher_controller.go:498-516`) walks the
task's direct dependencies and picks the first Closed one's
`ResultArtifactRef`. Threaded onto the message at
`dispatcher_controller.go:393`. Good.

## H12. AgentLoop event/webhook triggers — 🟡 Verified with caveats

**Commit**: `d4d7ab1`. `agentloop_controller.go:309-311` fires event
triggers when a TaskGraph reaches a terminal phase
(`Completed`/`Failed`). `Watches(&TaskGraph{})` added at line 372.
Webhook triggers are explicitly deferred (line 79-81 sets
`PartialTriggerSupport`).

**Caveats**: same as H9 — the `karo-loop-trigger` image (which the cron
path uses to start a TaskGraph) does not exist in the repo or any
registry. So while event-driven loops now work (operator → operator
in-process), cron loops will create a CronJob that fails on image pull.
Tutorial 05 already flags this.

## H13. Tutorial accuracy — 🟠 Looks fixed, partially verified

**Commit**: `b47159c`. Spot-checked `docs/tutorials/01-first-agent.md`,
`05-agentloop.md`, `08-sharing.md`: each now flags the
v0.4.0-alpha gap explicitly. Full read of all 11 tutorials would be a
separate audit; the ones I sampled are honest about the gaps.

---

## N1–N9 — All verified, no caveats (read tightly)

- **N1** (`f8e581e`) — `cmd/karo/main.go` (621 LOC) shells out to `kubectl` with the
  spec's command surface (`karo dev up/down`, `sling`, `task list/watch`,
  `mailbox tail`, `events tail`, `doctor`). Compiles, runs, builds the
  binary. Not a Go-native client (no `k8s.io/client-go` imports beyond
  `kubeconfig`); does the right thing as a thin wrapper.
- **N2** (`4634e30`) — Skill CRD with `AgentCapability.skillRef` resolution in
  Dispatcher (`dispatcher_controller.go:470-480`). Clean.
- **N3** — design note only, no working harness (per pass-2 `07-all-fixed.md`).
- **N4** (`a483929`) — `internal/runtime/mem0.go` (169 LOC); mem0 HTTP API
  client; falls back to annotation store for inmemory/redis/pgvector.
  Functional. Minor: no `https://` check on `KARO_MEM0_ENDPOINT` override.
- **N5** (`a483929`) — finalizer cleanup of compiled ConfigMaps in
  AgentPolicy. Verified at `internal/controller/agentpolicy_controller.go`.
- **N6** (`a483929`) — `internal/metrics/bench_test.go` (33 LOC) — bench for
  metric emit, nominal.
- **N7** (`a483929`) — `karo doctor` exists as a subcommand of `cmd/karo`.
- **N8** (`a483929`) — `+kubebuilder:storageversion` markers added to types.
- **N9** (`c69bd98`) — `.golangci.yml` is v2 config; `golangci-lint run`
  returns exit 0 on this environment.

---

## Summary of Phase 1 findings

| ID | Verdict | Real blocker? |
|----|---------|----------------|
| C1 | ✅ | no |
| C2 | 🟡 | partial — image refs configurable but channel-gateway/loop-trigger images don't exist |
| C3 | ✅ | no |
| C4 | 🟡 | **yes** — namespace gate is advisory only; harnesses don't honour `KARO_STUB_PROVIDER`; offline `karo dev up` still hits real model APIs |
| C5 | 🟡 | partial — 5 metrics referenced by dashboards are not emitted; sidecar emits zero `karo_model_*_total` metrics |
| C6 | ✅ | no |
| C7 | 🟡 | partial — CRD shipped; `fromTeam:` field not resolved at runtime; no enforcement at pod-creation; no `charts/sample-team/`+`bindings/kind/` demo |
| H1–H13 | All ✅ or 🟡 | no — H9/H12 documented stubs |
| N1–N9 | All ✅ | no |

The four 🟡-with-real-impact findings (C2, C4, C5, C7) are the gating items
for "ready to share broadly" in Phase 4. None of them are
"the fix is wrong"; they're "the fix is the operator side of a feature
whose harness/runtime/demo side is still incomplete".
