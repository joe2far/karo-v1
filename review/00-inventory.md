# KARO — Phase 0 Inventory

Branch: `claude/karo-end-to-end-review-UmIo2`
Commit at review start: `df924cf` (HEAD after work-in-progress commit `0272604`)
Reviewer environment: Linux, `go1.22`, `helm` not installed, `kubectl` not installed.

This file is the source-of-truth ground truth for the rest of the review. Where evidence is needed downstream it cites paths and line numbers from this document.

---

## 1. Tree shape — README claim vs. disk

The README's "Project Structure" section enumerates:

```
api/v1alpha1/        cmd/{main.go,agent-runtime-mcp/}        internal/{controller,gateway,dag,eval,git,runtime}
harness/{goose,claude-code,claw-code,open-code}             charts/karo/        config/{crd/bases,rbac,samples}
docs/karo-spec-v0.4.0-alpha.md
```

Disk reality:

| Path | Claimed | Present | Notes |
|---|---|---|---|
| `api/v1alpha1/` | yes | yes | 14 `*_types.go` files + `groupversion_info.go` + `zz_generated.deepcopy.go` (85 KB) |
| `cmd/main.go` | yes | yes | 241 lines |
| `cmd/agent-runtime-mcp/main.go` | yes | yes | 39 lines |
| `cmd/karo/` | **no** | **no** | CLAUDE.md spec calls this out as a v1alpha1 deliverable; **only `hack/local/karo` (bash) exists** |
| `internal/controller/` | yes | yes | 14 reconciler files + `constants.go` (3725 LOC) |
| `internal/gateway/` | yes | yes | `translator.go` (542 LOC) + `translator_test.go` (285 LOC, the **only** unit test file) |
| `internal/dag/` | yes | yes | `validator.go` only (48 LOC); no test file |
| `internal/eval/` | yes | yes | `runner.go` + `llm.go` (369 LOC total); no test file |
| `internal/git/` | yes | yes | `injector.go` (62 LOC); no test file |
| `internal/runtime/` | yes | yes | 5 files, 923 LOC; no test file |
| `internal/channel/` | **not in README** | yes | `gateway.go` (403 LOC) — channel gateway Deployment manager |
| `internal/network/` | **not in README** | yes | `policy.go` (450 LOC) — NetworkPolicy + Cilium translator |
| `internal/policy/` | **not in README** | yes | `enforcer.go` (213 LOC) — AgentPolicy → ConfigMap compiler |
| `harness/goose/` | yes | yes | Dockerfile + bootstrap + recipes/ |
| `harness/claude-code/` | yes | yes | Dockerfile + bootstrap + .mcp.json.template |
| `harness/claw-code/` | yes | yes | Builds claw from a Rust source repo |
| `harness/open-code/` | yes | yes | OpenCode CLI npm install |
| `harness/codex/` | **not in README** | yes | OpenAI Codex CLI (added 2026-05-13) |
| `harness/gemini-cli/` | **not in README** | yes | `@google/gemini-cli` (added 2026-05-13) |
| `charts/karo/` | yes | yes | Chart.yaml v0.4.0-alpha; 10 templates + 14 CRDs |
| `charts/sample-team/` | **CLAUDE.md says yes** | **no** | Spec §11 requires a shareable team chart; not present |
| `bindings/kind/` | **CLAUDE.md says yes** | **no** | "karo dev up consumes charts/sample-team + bindings/kind by default" — not present |
| `bindings/eks/`, `bindings/gke/` | **CLAUDE.md says yes** | **no** | Not present |
| `config/crd/bases/` | yes | yes | 14 generated CRD YAMLs |
| `config/rbac/` | yes | **no, only `config/samples/`** | The `config/rbac/` directory is not present; only `config/samples/` is. README claim is wrong. |
| `config/samples/` | yes | yes | 19 sample YAMLs (14 CRDs + 1 agentgateway integration + 3 variants + 2 gemma-4 modelconfigs) |
| `docs/karo-spec-v0.4.0-alpha.md` | yes | yes | 6091 lines |
| `docs/tutorials/` | not in structure block but linked elsewhere | yes | 11 tutorial files (00–09 + README) |
| `examples/` | not in structure | yes | 8 team example directories |
| `test/e2e/`, `test/utils/` | not in structure | yes | one Ginkgo spec; depends on kubectl |
| `terraform/` | not in structure | yes | not inspected (Phase 0 scope) |

**Top-level README structure block omissions:** `internal/channel`, `internal/network`, `internal/policy`, two extra harnesses (`codex`, `gemini-cli`), and the `examples/`, `docs/tutorials/`, `terraform/`, `test/` trees. Two extra harnesses were merged 2026-05-13 (commits `9d077fb`, `26a9eff`) without a README update.

---

## 2. Build/test toolchain reality check

Captured in `review/00-build.log`, `00-vet.log`, `00-lint.log`, `00-test.log` (committed in `0272604`):

| Check | Result | Notes |
|---|---|---|
| `go build ./...` | ✅ exit 0 | builds clean |
| `go vet ./...` | ✅ exit 0 | clean |
| `golangci-lint run` | ❌ exit 3 | `Error: can't load config: unsupported version of the configuration: ""` — installed binary is golangci-lint v2; `.golangci.yml` is v1 format. Repo's own CI may pin v1; **lint cannot run locally as written**. |
| `go test ./...` | ❌ FAIL | only `internal/gateway/translator_test.go` has tests (passes); `test/e2e/` Ginkgo spec fails in `BeforeAll` because `kubectl` is not installed. No unit tests for: `internal/controller`, `internal/runtime`, `internal/dag`, `internal/eval`, `internal/git`, `internal/network`, `internal/policy`, `internal/channel`, `cmd/agent-runtime-mcp`. |

Test coverage of operator code is effectively **one file out of ~5,500 LOC** of behavioral code.

---

## 3. CRD inventory table (the headline)

CRDs the spec defines: **15** (14 base + TeamBinding §15). CRDs the implementation registers: **14**. The PROJECT file (kubebuilder) lists 14 — TeamBinding is not even scaffolded.

| # | CRD | Types (`api/v1alpha1`) | CRD YAML (`config/crd/bases`) | Controller (`internal/controller`) | Sample | Spec § |
|---|---|---|---|---|---|---|
| 1 | SandboxClass | `sandboxclass_types.go` (61 L) | `karo.dev_sandboxclasses.yaml` | `sandboxclass_controller.go` (211 L) | `sandboxclass-sample.yaml` | §7 L1286 |
| 2 | ModelConfig | `modelconfig_types.go` (91 L) | `karo.dev_modelconfigs.yaml` | `modelconfig_controller.go` (268 L) | `modelconfig-sample.yaml` + 2 variants | §1 L253 |
| 3 | MemoryStore | `memorystore_types.go` (68 L) | `karo.dev_memorystores.yaml` | `memorystore_controller.go` (210 L) | `memorystore-sample.yaml` | §5 L1113 |
| 4 | ToolSet | `toolset_types.go` (69 L) | `karo.dev_toolsets.yaml` | `toolset_controller.go` (229 L) | `toolset-sample.yaml` | §6 L1202 |
| 5 | AgentPolicy | `agentpolicy_types.go` (97 L) | `karo.dev_agentpolicies.yaml` | `agentpolicy_controller.go` (170 L) | `agentpolicy-sample.yaml` | §12 L2194 |
| 6 | EvalSuite | `evalsuite_types.go` (77 L) | `karo.dev_evalsuites.yaml` | `evalsuite_controller.go` (188 L) | `evalsuite-sample.yaml` | §13 L2340 |
| 7 | AgentSpec | `agentspec_types.go` (137 L) | `karo.dev_agentspecs.yaml` | `agentspec_controller.go` (182 L) | 3 variants (`-sample`, `-claw-code-sample`, `-open-code-sample`) | §2 L506 |
| 8 | AgentMailbox | `agentmailbox_types.go` (94 L) | `karo.dev_agentmailboxes.yaml` | `agentmailbox_controller.go` (175 L) | `agentmailbox-sample.yaml` | §11 L2051 |
| 9 | AgentInstance | `agentinstance_types.go` (62 L) | `karo.dev_agentinstances.yaml` | `agentinstance_controller.go` (516 L) | `agentinstance-sample.yaml` | §3 L784 |
| 10 | TaskGraph | `taskgraph_types.go` (174 L) | `karo.dev_taskgraphs.yaml` | `taskgraph_controller.go` (410 L) | `taskgraph-sample.yaml` | §9 L1505 |
| 11 | Dispatcher | `dispatcher_types.go` (70 L) | `karo.dev_dispatchers.yaml` | `dispatcher_controller.go` (392 L) | `dispatcher-sample.yaml` | §10 L1926 |
| 12 | AgentTeam | `agentteam_types.go` (56 L) | `karo.dev_agentteams.yaml` | `agentteam_controller.go` (182 L) | `agentteam-sample.yaml` | §4 L875 |
| 13 | AgentLoop | `agentloop_types.go` (73 L) | `karo.dev_agentloops.yaml` | `agentloop_controller.go` (272 L) | `agentloop-sample.yaml` | §8 L1391 |
| 14 | AgentChannel | `agentchannel_types.go` (228 L) | `karo.dev_agentchannels.yaml` | `agentchannel_controller.go` (300 L) | `agentchannel-sample.yaml` | §14 L2474 |
| **15** | **TeamBinding** | **MISSING** | **MISSING** | **MISSING** | **MISSING** | **§15 L2958** |

Manager registration confirmed in `cmd/main.go` L103–225: exactly the 14 reconcilers above. The PROJECT file (kubebuilder scaffold tracker) lists exactly the same 14. TeamBinding is not even scaffolded.

---

## 4. Spec vs. code delta (per-CRD)

This is the contract drift table. The spec doc is the contract (CLAUDE.md says so explicitly). The Go types are what actually runs. Where they disagree, the implementation wins at runtime — but only after a divergence that may break shareability promises elsewhere.

### 4.1 ModelConfig — drift

Spec `provider` enum (§1 L253–502): `anthropic, aws-bedrock, google-vertex, openai, ollama, stub`.
Code (`modelconfig_types.go`): `anthropic, openai, bedrock, vertex` (note: `aws-bedrock` vs `bedrock`, `google-vertex` vs `vertex`).

- **`stub` provider is missing entirely.** No `StubConfig` type. The CLAUDE.md spec calls this out as required for `karo dev up` and offline tests. The `karo.dev/disable-stub-provider: "true"` namespace gate also doesn't exist.
- **`ollama` provider is missing** from the enum, though sample `modelconfig-gemma4-vllm.yaml` uses `provider: openai` with an endpoint override to a vLLM service — workable, but not what the spec says.
- Sample `modelconfig-gemma4-vertex.yaml` uses `provider: vertex` (matching code) not `google-vertex` (matching spec). The samples agree with the code, so on-disk the system is self-consistent — but the spec doc lies.
- `gatewayRef` is present in code (`modelconfig_types.go` L23–29) and rendered by `internal/gateway/translator.go` ✅.

### 4.2 AgentSpec — minor drift

Spec (§2): includes `dispatchable`, `scaling`, `onContextExhaustion`, `workspaceCredentials`, `agentConfigFiles`, `gatewayRef`. Code matches all of these.

- The CLAUDE.md spec mentions `gatewayRef` on AgentSpec as a "namespace default" pattern; code has it but it is currently never read by any reconciler — search for `agentSpec.Spec.GatewayRef` produces no hits in `internal/controller/`. Only ModelConfig and ToolSet use their own `gatewayRef`.
- **`fromTeam: <name>` logical refs are NOT supported.** No code path resolves `fromTeam` because the underlying TeamBinding CRD doesn't exist. The whole "shareable team chart" mechanism is missing.

### 4.3 AgentInstance — match (and a hidden gap)

Fields match spec (§3) exactly.

- **No admission webhook.** `cmd/main.go` L82–84 builds a `webhook.NewServer(...)` and passes it to the manager — but **zero handlers are registered**. The spec calls out a `RequireUnbound: <kind>/<name>` webhook rejection on AgentInstance creation if a non-optional `requires` is unbound (§15). Not implemented; the server is wired but accepts no requests.

### 4.4 AgentTeam — significant drift

Spec (§4) `AgentTeamSpec`:
- `description`, `agents`, `sharedResources`, `dispatcherRef`, `policyRef`, `loopRef`, **`requires`** (the cornerstone of the sharing model — §11 + §15).

Code (`agentteam_types.go` L8–16):
- `description`, `agents`, `sharedResources`, `dispatcherRef`, `policyRef`, `loopRef`. **`requires` missing.**

Spec `AgentTeamStatus`: `phase` enum `Ready|Degraded|Partial|Unbound`, `readyAgents`, `totalAgents`, `activeInstances`, **`bindingRef`**, **`unsatisfiedRequires`**, `conditions`.
Code `AgentTeamStatus`: same minus `bindingRef`, `unsatisfiedRequires`, and the `Unbound` phase value. The controller never emits `Unbound`.

→ **The entire shareable-team-chart story is missing.** Without `requires` on AgentTeam and without TeamBinding, the value prop "publish a team chart with no secrets/credentials" cannot be realised in v0.4.0-alpha.

### 4.5 MemoryStore — drift

Spec (§5) backend types: `mem0, redis, pgvector, custom`.
Code: `inmemory, mem0, redis, pgvector`. Spec has `custom`, code has `inmemory` (not in spec). The controller treats `redis` and `pgvector` as placeholders only (comment in `memorystore_controller.go` L123–126: "these backends don't have dedicated config structs in the types yet").

Also: the *runtime tool* `karo_query_memory` in `internal/runtime/tools.go` does **annotation-based string search on the MemoryStore CR itself**, not vector search via mem0/redis/pgvector. So even if you configure `backend: mem0`, the actual lookup goes through annotations on the CR. (See `findMemoryStore` + `readMemoriesFromStore` in `internal/runtime/tools.go` ~L300–500.)

### 4.6 AgentMailbox — enum drift

Spec (§11) `DeliveryConfig.type` enum: `polling, webhook, env-inject`.
Code (`agentmailbox_types.go` L22–27): `pull, push`. Different names *and* fewer values (`env-inject` has no equivalent).

Spec includes `TaskAssignedPayload` with `contextRefs`, `priorFailureNotes`, etc. Code defines `TaskAssignedPayload` too with the same fields ✅. But Dispatcher's `deliverTask` (`dispatcher_controller.go` ~L292) appears to construct a generic message — verify in Phase 1.

### 4.7 TaskGraph — match (and one critical strength)

The spec/status split — task definitions in `spec.tasks[]`, all runtime state in `status.taskStatuses` (map) — **is implemented correctly** (`taskgraph_types.go` L19–154; controller `taskgraph_controller.go` L34–128). Subresource is enabled. This is the most important architectural commitment in the spec and the code honours it.

`approval` task type is present in both code and spec.

### 4.8 ToolSet — match

Transport enum `stdio, sse, streamable-http` matches spec. `gatewayRef` present and rendered by `internal/gateway/translator.go`. ✅

### 4.9 SandboxClass — match

Fields match spec. Egress enum `restricted, open, none` matches.

### 4.10 AgentChannel — match

Slack/Telegram/Discord/Teams/webhook configs all present. `teamHandoff` rules present.

### 4.11 AgentPolicy — minor drift

Spec describes `taskGraph.externalSources` as the field that gates `karo sling --into` (the `SlingNotPermitted` admission failure mode). Code has `TaskGraphMutationPolicy.AllowMutation`, `MutationScope`, `DenyMutation`, `RequireAuditTrail` — but **no `externalSources` field**. So `SlingNotPermitted` is unimplementable today.

### 4.12 AgentLoop — partial implementation

Triggers `cron`, `event`, `webhook` exist in the type. **Only `cron` is dispatched** by the controller (`agentloop_controller.go` L106–110 explicitly sets `TriggersImplemented=False` with reason `PartialTriggerSupport` if event/webhook triggers are present).

### 4.13 EvalSuite — match

Assertion types `contains, not-contains, matches-pattern, not-matches-pattern, llm-judge` match. `internal/eval/llm.go` implements Anthropic+OpenAI judge HTTP calls (`bedrock`/`vertex` fall back to Anthropic — note this is undocumented in the spec).

### 4.14 Dispatcher — match (with caveat)

Modes `capability, llm-route, round-robin` match. **`llm-route` mode is declared but the reconciler only implements `capability` and `round-robin`** (`dispatcher_controller.go` L198–222 `routeTask`). Setting `mode: llm-route` will hit the default branch and fall through to the fallback agent.

### 4.15 TeamBinding — entirely missing

Spec §15 (L2958–3070) fully specifies:
- `TeamBindingSpec` with `teamRef` + `bindings: {models[], credentials[], channels[], sandboxes[]}`
- `TeamBindingStatus.phase = Ready|Incomplete|Conflicting`
- Resolution semantics: `fromTeam: <name>` ref in AgentSpec/ToolSet/AgentChannel → lookup in TeamBinding
- `RequireUnbound` admission rejection on AgentInstance pod creation
- Controller responsibilities: validate every binding target, set `status.satisfiedRequires`, trigger reconciles of the team + members on binding changes

In the repo:
- ❌ No `teambinding_types.go`
- ❌ No `karo.dev_teambindings.yaml`
- ❌ No `teambinding_controller.go`
- ❌ No sample manifest
- ❌ No registration in `cmd/main.go`
- ❌ No webhook
- ❌ No `bindings/kind/`, `bindings/eks/`, `bindings/gke/` directories
- ❌ No `charts/sample-team/`

This is the single biggest spec↔code gap.

---

## 5. Critical control-plane facts (anchors for Phase 1)

### 5.1 Manager (`cmd/main.go`)

- 14 reconcilers registered (L103–225). All use the same constructor pattern; only `SandboxClassReconciler` gets `PolicyManager`, `ModelConfigReconciler` and `ToolSetReconciler` get `GatewayTranslator`, `AgentPolicyReconciler` gets `PolicyCompiler`, `AgentChannelReconciler` gets `GatewayManager`. No others get any helpers.
- Leader election: **off by default** (flag default `false`, L63).
- Webhook server: constructed (L82–84) but **no handlers registered**. Calling the webhook endpoint will 404. Helm chart defaults `webhook.enabled: true` which mounts a cert volume but there is no `ValidatingWebhookConfiguration` or `MutatingWebhookConfiguration` template either.
- Health probes: `healthz.Ping` for both `/healthz` and `/readyz` (L227, L231) — **no actual readiness check**.
- Metrics: bound on `:8080`. **No custom metrics registered** (see §5.4). Only controller-runtime defaults.

### 5.2 Reconciler patterns (across all 14)

- All have `+kubebuilder:rbac` markers.
- All call `r.Status().Update(ctx, &obj)` (not Patch). No `optimistic concurrency / patch+retry` helper.
- **Periodic requeue**:
  - `Dispatcher`: 15s (L194) — hot polling loop for task dispatch.
  - `TaskGraph`: 30s (L127) — timeout + eval-gate sweeps.
  - `AgentInstance`: 30s (L77, L93) — OnDemand hibernation checks.
  - Others: no requeue, watch-only.
- **Finalizers**: present on AgentChannel, AgentPolicy, EvalSuite, MemoryStore, ModelConfig, SandboxClass, ToolSet.
  - Real cleanup: AgentChannel (cleanup gateway Deployment/Service), ModelConfig (cleanup agentgateway resources), SandboxClass (cleanup NetworkPolicy), ToolSet (cleanup agentgateway resources).
  - **Empty cleanup (finalizer just removes itself)**: AgentPolicy, EvalSuite, MemoryStore. Removing those CRs will not clean up the ConfigMaps the policy compiler wrote.
- No CRD has `+kubebuilder:storageversion` marker.

### 5.3 The 8 MCP tools (`internal/runtime/tools.go`, 628 LOC)

All 8 are implemented:
1. `karo_poll_mailbox` — reads `AgentMailbox.status.pendingMessages` and filters/limits.
2. `karo_ack_message` — removes message from the slice + increments `TotalProcessed`.
3. `karo_complete_task` — patches `TaskGraph.status.taskStatuses[id]`, transitions to `EvalPending` (if gate) or `Closed`.
4. `karo_fail_task` — patches to `Failed` with `failureNotes`.
5. `karo_add_task` — appends to `spec.tasks` if `DispatchPolicy.AllowAgentMutation=true`. Validates ID uniqueness, stamps `addedBy`/`addedAt`. **Does NOT re-run cycle detection on insert** (verify in Phase 1).
6. `karo_query_memory` — **annotation-based string search**, not vector search. Falls back to first Ready MemoryStore if none bound.
7. `karo_store_memory` — appends a `karo.dev/memory-{id}` annotation to the MemoryStore CR. Status update is best-effort, error silently swallowed.
8. `karo_report_status` — patches `AgentInstance.status.contextTokensUsed`/`lastActiveAt`/`phase`.

**Permission enforcement: declared but not enforced.** `internal/runtime/permissions.go` defines `ToolPermissions` map; `tools.go` never reads it. The policy ConfigMap compiled by `internal/policy/enforcer.go` is mounted into the agent pod (`agentinstance_controller.go` L441 mounts it Optional=true) but is never read by the sidecar.

**Sidecar auth:** in-cluster ServiceAccount token via `rest.InClusterConfig()`. No per-tool auth, no scope narrowing. The agent pod's SA needs RBAC to read/write every CRD the tools touch — the helm clusterrole grants `karo.dev/* = *` so this works, but it means a compromised pod can mutate any KARO resource cluster-wide. (See `charts/karo/templates/clusterrole.yaml` rules `apiGroups: ["karo.dev"], resources: ["*"], verbs: ["*"]`.)

### 5.4 The "60+ Prometheus metrics" claim is unsubstantiated

`grep -rn 'prometheus\.|MustRegister\|NewCounterVec\|NewHistogramVec\|NewGaugeVec' --include='*.go' internal/ cmd/` returns **zero matches in operator code**. The only Prometheus reference outside `go.sum` is a comment in `test/utils/utils.go`. The README and CLAUDE.md spec both claim "60+ Prometheus metrics, 10 alerting rules"; the implementation has **zero custom metrics**.

The Helm `VMRule` template references metric names like `karo_taskgraph_total`, `karo_agent_context_tokens_used`, `karo_model_estimated_cost_dollars`, `karo_eval_pass_rate` — **none of these are ever emitted**. The Grafana dashboard ConfigMap references the same metric names. Both are decorative until metrics are wired in the reconcilers.

### 5.5 The `karo` CLI is a bash script, not a Go binary

CLAUDE.md spec §11: `karo dev up|down`, `karo sling`, `karo team list|status|scaffold`, `karo binding generate`, `karo task list|watch|submit`, `karo mailbox tail`, `karo events tail`, `karo logs` — listed as a "v1alpha1 deliverable, not optional".

Actual: `hack/local/karo` is a 248-line bash script. Implemented subcommands: `list, agents, mailbox, sling, logs, describe`. Missing: `dev up/down, team list/status/scaffold, binding generate, task list/watch/submit, mailbox tail, events tail`. The `up.sh` / `down.sh` shell scripts cover *some* of `dev up/down` but are separate entry points, not `karo dev`.

No `cmd/karo/main.go`. No `karo` binary in the Dockerfile.

### 5.6 Helm chart

`charts/karo/Chart.yaml`: name `karo`, version `0.4.0-alpha`.

Templates: `_helpers.tpl, clusterrole, clusterrolebinding, deployment, grafana-dashboard-cm, service (metrics+webhook), serviceaccount, vmrule, vmservicescrape, crds/{14}`.

**Absent templates that the values.yaml and deployment.yaml expect**:
- No `ValidatingWebhookConfiguration` — but `values.yaml` defaults `webhook.enabled: true` and the deployment mounts a webhook cert from `Secret/{{ fullname }}-webhook-cert`.
- No `MutatingWebhookConfiguration`.
- No cert-manager `Issuer` or `Certificate` — but `values.yaml` defaults `webhook.certManagerEnabled: true`. The secret the deployment expects will never be created in a vanilla install.

`helm lint` and `helm template` cannot run in this environment (helm not installed). Phase 1 should confirm whether `helm install` fails on the missing secret.

### 5.7 Agent runtime sidecar (`cmd/agent-runtime-mcp/main.go`, 39 LOC)

Wires up `MCPServer` + `DebugServer`, reads `KARO_NAMESPACE`/`KARO_AGENT_INSTANCE`/`KARO_AGENT_SPEC`/`KARO_MAILBOX` env vars, serves JSON-RPC 2.0 over stdin/stdout and HTTP debug on `:9091`.

`server.go` implements `initialize`, `tools/list`, `tools/call`. Error codes follow JSON-RPC 2.0 (`-32601`, `-32602`, `-32000`). **No batch support, no notification handling**.

`/debug/drain` (`debug.go`) is a stub — prints intent, doesn't drain.

### 5.8 Six harnesses (not four)

`harness/{claude-code, claw-code, codex, gemini-cli, goose, open-code}`. Common pattern: wait for sidecar on `:9091/readyz`, render config from env, poll mailbox via the agent CLI with `--allowedTools "mcp__agent-runtime-mcp__karo_poll_mailbox"`, build task prompt, run with full toolset and `--max-turns 50`, report status / fail. SIGTERM → graceful.

Provider routing varies per harness:
- claude-code: `ANTHROPIC_API_KEY` direct, or `CLAUDE_CODE_USE_VERTEX=1` + `ANTHROPIC_VERTEX_PROJECT_ID`, or `CLAUDE_CODE_USE_BEDROCK=1` — **bypasses `ModelConfig.gatewayRef`** for Vertex/Bedrock; goes directly via the harness env. Phase 3 needs to trace whether this is intentional.
- goose: reads its own `~/.config/goose/config.yaml` rendered from `KARO_MODEL_*` env vars; supports `anthropic, openai, bedrock, vertex, ollama, azure`.
- claw-code: same `ANTHROPIC_*`/`AWS_*`/`CLOUD_ML_REGION` env model as claude-code.
- codex: OpenAI / Azure OpenAI / OpenAI-compatible; pod-level sandbox primary, codex process sandbox disabled (`--dangerously-bypass-approvals-and-sandbox`).
- gemini-cli: Gemini direct or Vertex AI; `--yolo` auto-approves tool calls.
- open-code: auto-detects provider from env vars.

**No "local CLI" harness** — i.e. nothing wraps a developer's locally installed `claude` / `gemini` CLIs the way the user described. All six harnesses install the CLI fresh inside the container.

### 5.9 Sample team manifests

`examples/dev-team/` exists and uses real CRDs (00-namespace through 07-loop-channel). README claims this is the canonical end-to-end demo. The sample uses `ghcr.io/karo-dev/karo-claude-code-harness:latest` and `ghcr.io/karo-dev/karo-goose-harness:latest`. The local `apply-dev-team.sh` script `sed`s these to `$HARNESS_CC_IMG`/`$HARNESS_GS_IMG` before applying, which works for kind but the canned manifests on disk depend on images that **do not exist in any public registry** (`ghcr.io/karo-dev/*` 404s; the operator's own image is `ghcr.io/joe2far/karo-operator`).

7 other example teams (`backlog-review-team, incident-review-team, rca-team, research-team, security-team, sre-team, team-builder-team`) exist with similar structure.

---

## 6. Highlights — what to dig into in Phases 1–4

These are the things I want to verify or assess more deeply, listed so the user can redirect priorities before Phase 1 starts. **These are not findings yet** — Phase 1 will produce evidence-backed verdicts.

1. **TeamBinding gap (Phase 1.2/1.3/1.7).** Confirm impact on the sharing model promise. Is the rest of the team chart story coherent without it, or does this cascade?
2. **No webhooks despite scaffolding (Phase 1.1).** Confirm that the `webhook.NewServer` call in `main.go` is dead code and that the helm chart will fail to start with `webhook.enabled: true`. (My guess: it'll start, but be inert.)
3. **Metrics claim (Phase 1.8).** Verify the README "60+ metrics" claim is false. (Already strong evidence — see §5.4.)
4. **Permission enforcement gap (Phase 1.3/1.7).** Confirm `tools.go` never consults `permissions.go` and that the policy ConfigMap is unread by the sidecar.
5. **Scale-to-zero correctness (Phase 1.5).** Trace the wake path end-to-end: mailbox.status update → OnDemand AgentInstance reconcile (or 30s requeue?) → pod creation. Confirm message durability across operator restarts (it lives in `AgentMailbox.status` so survives etcd; but during operator restart, who acks?).
6. **TaskGraph mutation safety (Phase 1.6).** `karo_add_task` appends to `spec.tasks` without re-running cycle detection. Construct a test or read the code path carefully.
7. **Sidecar SA blast radius (Phase 1.7).** Confirm every agent pod's SA has cluster-wide `karo.dev/* = *` access via the operator's clusterrolebinding. If yes, that's a finding.
8. **Dispatcher 15s tight loop (Phase 1.4).** Verify whether it short-circuits when no work is available, or always patches status.
9. **Dev-team end-to-end demo (Phase 3.3).** Apply the manifests in a kind cluster… but the environment has no kubectl. Acceptance test scoping needs to be clarified with the user.

---

## 7. Environment / scope caveats

- This environment has `go`, `git`, `golangci-lint` (wrong version), but no `kubectl`, `kind`, `docker`, or `helm`. The dev-team acceptance test cannot literally run here — Phase 3.3 will need either an alternative environment, or the user explicitly confirming we should run it in a separate pass. I'll surface this as a Phase 3 blocker rather than papering over it.
- All Phase 1 work below this point is from static reading; nothing has been applied to a live cluster.

---

## 8. Pause point

Per the review prompt: **"When Phase 0 is complete, pause and show me the inventory table before proceeding."**

The headline inventory table is §3. The headline finding is row 15 — TeamBinding missing. The headline secondary finding is §5.4 — the 60+ metrics claim is unsupported.

Awaiting confirmation before starting Phase 1.
