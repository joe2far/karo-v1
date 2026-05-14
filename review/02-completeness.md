# KARO — Phase 2 Completeness Audit per CRD

For each CRD: the implementation depth, spec accuracy, and a shape verdict (`Production-shape` / `Demo-shape` / `Skeleton`). Evidence is the union of Phase 0 (`review/00-inventory.md`) and Phase 1 (`review/01-architecture.md`); citations here are abbreviated to save space.

**Repeated context for all 14 CRDs:** Zero of the 14 controllers have unit tests. Zero of the 14 have envtest integration tests. The only test file in the repo is `internal/gateway/translator_test.go` (285 LOC, covers gateway translator only).

**Repeated context for all 14 CRDs:** No webhook handlers are registered (`cmd/main.go` L82–84 builds a webhook.Server with zero handlers; no `ValidatingWebhookConfiguration` template exists). So the **Webhook** row is `N/A` for all CRDs *not because each CRD chose not to have one* but because the entire webhook layer is unimplemented. Where the spec calls for admission validation (DAG cycle rejection, `RequireUnbound`, `SlingNotPermitted`), it falls to the reconciler instead — and runs after the persist, which is too late.

---

### 1. SandboxClass

- **Types**: ✅ — fields match spec (`api/v1alpha1/sandboxclass_types.go`, 61 L).
- **Generated CRD YAML**: ✅ in sync (`config/crd/bases/karo.dev_sandboxclasses.yaml`, 256 lines).
- **Reconciler**: ⚠️ — `internal/controller/sandboxclass_controller.go` (211 L) validates fields, detects CNI, calls `network.PolicyManager.EnsureNetworkPolicy`. **But the NetworkPolicy's pod selector cannot match agent pods** (Phase 1 bug #3): the policy selects `karo.dev/sandbox-class: <name>` and `buildPod` labels pods with only `agent-instance`/`agent-spec`. So the controller's "policy applied" condition is a lie. Separately, the pod's `RuntimeClassName` is never set, so `runtimeClassName: gvisor` is dead (Phase 1 bug #2).
- **Webhook**: N/A (none in repo).
- **Sample manifest**: ✅ `sandboxclass-sample.yaml` valid YAML, full feature exercise.
- **Unit tests**: 0. The most security-critical CRD has no tests of its policy-translation logic.
- **Envtest**: 0.
- **Spec doc accuracy**: matches; egress enum `restricted/open/none` correct.
- **Verdict: Skeleton.** The CRD looks right, the reconciler runs, but **neither sandbox enforcement nor network isolation actually applies to pods.** Operators relying on this for security are in trouble.

### 2. ModelConfig

- **Types**: ⚠️ — provider enum diverges from spec: code has `anthropic, openai, bedrock, vertex`; spec has `anthropic, aws-bedrock, google-vertex, openai, ollama, stub`. Missing `ollama` (sample works around with `provider: openai + endpoint`); missing `stub` entirely (critical for `karo dev up`, which depends on offline testing).
- **CRD YAML**: ✅ in sync with code.
- **Reconciler**: ✅ — `modelconfig_controller.go` (268 L) validates credentials by provider, calls `gateway.Translator.EnsureModelConfigResources` if `gatewayRef` set. Finalizer cleans up gateway resources. ⚠️ When `gatewayRef` is *not* set, **the API key is never injected into the agent pod** (Phase 1 bug #9). Harnesses expecting `ANTHROPIC_API_KEY`/etc. won't get it.
- **Webhook**: N/A.
- **Sample manifests**: ✅ 3 variants (`modelconfig-sample.yaml`, `modelconfig-gemma4-vertex.yaml`, `modelconfig-gemma4-vllm.yaml`).
- **Unit tests**: 0 for the controller. Gateway translation has 7 test cases in `internal/gateway/translator_test.go` (covering anthropic/bedrock/vertex/no-gateway/orphan-prune/all-stdio/cleanup).
- **Envtest**: 0.
- **Spec doc accuracy**: provider enum, `stub` config block, namespace stub gate (`karo.dev/disable-stub-provider`) — none present in code. Big gap.
- **Verdict: Demo-shape.** Gateway path is solid; direct path (no gateway) has a missing API-key injection step. Stub provider is a complete miss vs spec.

### 3. MemoryStore

- **Types**: ⚠️ — backend enum diverges. Code: `inmemory, mem0, redis, pgvector`. Spec: `mem0, redis, pgvector, custom`. Code adds `inmemory` (not in spec), spec adds `custom` (not in code).
- **CRD YAML**: ✅ in sync with code.
- **Reconciler**: ⚠️ — `memorystore_controller.go` (210 L) validates fields per backend type. `redis` and `pgvector` are placeholders only — comment at L123–126: "These backends don't have dedicated config structs in the types yet." The controller marks them "configured" without doing anything.
- **Webhook**: N/A.
- **Sample**: ✅ `memorystore-sample.yaml` exercises mem0.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: enum mismatch; `custom` backend missing; `inmemory` not in spec.
- **Runtime gap (out-of-scope but worth noting)**: `karo_query_memory` does annotation-based string search on the MemoryStore CR itself — *no real backend integration*. So `backend: mem0` in the manifest does nothing at retrieval time. The mem0 API client never gets called.
- **Verdict: Demo-shape (mem0/inmemory) / Skeleton (redis/pgvector/custom).** Memory queries don't go where the spec says they go.

### 4. ToolSet

- **Types**: ✅ — fields match spec.
- **CRD YAML**: ✅.
- **Reconciler**: ✅ — `toolset_controller.go` (229 L) validates transport+credentials, optionally translates to agentgateway. Finalizer cleans gateway resources. Solid.
- **Webhook**: N/A.
- **Sample**: ✅.
- **Unit tests**: 0 for the controller; gateway path is covered indirectly by translator tests.
- **Envtest**: 0.
- **Spec doc accuracy**: matches.
- **Verdict: Demo-shape.** Validation + gateway translation are working; lack of tests is the only ding. Closer to Production-shape than most.

### 5. AgentPolicy

- **Types**: ✅ — matches spec for the constraint surface (models, toolCalls, loop, taskGraph, audit, dataClassification, escalation).
- **CRD YAML**: ✅.
- **Reconciler**: ⚠️ — `agentpolicy_controller.go` (170 L) validates fields and calls `policy.PolicyCompiler.CompileAndPublish` to write a ConfigMap. **The ConfigMap is never read by anything** (Phase 1 bug #8). The sidecar mounts it Optional=true and ignores it. Policy is decorative.
- **Webhook**: N/A. The spec calls for AgentPolicy to gate via admission (e.g., `SlingNotPermitted` when `karo sling --into` is used against a TaskGraph whose AgentPolicy doesn't permit external sources) — not implemented.
- **Sample**: ✅ comprehensive `agentpolicy-sample.yaml`.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: `taskGraph.externalSources` field missing — the field the spec uses to gate `SlingNotPermitted`. So even if a webhook existed it would have nothing to check.
- **Verdict: Skeleton.** A control plane that has no enforcement is not policy.

### 6. EvalSuite

- **Types**: ✅ — assertion types `contains, not-contains, matches-pattern, not-matches-pattern, llm-judge` match.
- **CRD YAML**: ✅.
- **Reconciler**: ✅ — `evalsuite_controller.go` (188 L) validates the suite structure (judge ModelConfigRef exists, etc.). No execution path here — the actual run is triggered by TaskGraph reconciler via `internal/eval/runner.go`.
- **Webhook**: N/A.
- **Sample**: ✅.
- **Unit tests**: 0 for controller; 0 for `internal/eval/runner.go` or `llm.go`. Anthropic + OpenAI judge calls are not unit-tested. The undocumented `bedrock`/`vertex` fall-through to Anthropic (`internal/eval/llm.go` ~L120–140) is also untested.
- **Envtest**: 0.
- **Spec doc accuracy**: matches.
- **Eval gate bug (Phase 1 #10)**: when an eval run errors, the task is left in `EvalPending` forever with no retry budget. So even when evals "work", a broken judge endpoint livelocks the system.
- **Verdict: Demo-shape.** Assertions work; the LLM judge story is untested and the error path is unbounded.

### 7. AgentSpec

- **Types**: ✅ — matches spec including `scaling`, `dispatchable`, `onContextExhaustion`, `agentConfigFiles`, `workspaceCredentials`, `gatewayRef`.
- **CRD YAML**: ✅.
- **Reconciler**: ✅ — `agentspec_controller.go` (182 L) validates references and rolls up `Status.Phase`. Watches reference targets. Sets `ModelConfigReady` condition. No pod-creating logic (that's AgentInstance) — appropriate.
- **Webhook**: N/A.
- **Sample**: ✅ 3 variants.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: matches with one gap — `fromTeam:` logical refs (mentioned in spec §11 sharing model) are not parseable by the type. Without TeamBinding (§15) this is moot.
- **`gatewayRef` is dead**: declared on the type, never read by any controller. Phase 1 §1.2.
- **Verdict: Demo-shape.** Solid for v1alpha1, modulo the sharing-model gap.

### 8. AgentMailbox

- **Types**: ⚠️ — `delivery.type` enum: code has `pull, push`; spec has `polling, webhook, env-inject`. Different values *and* fewer options. Sample manifest uses `delivery.type: polling` which **will be rejected by the CRD enum validator**, since the generated CRD YAML reflects the code, not the spec.
- **CRD YAML**: ✅ matches code (and so disagrees with the spec).
- **Reconciler**: ⚠️ — `agentmailbox_controller.go` (175 L). The interesting behaviour is `wakeHibernatedAgents` (L139–169): when `pendingCount > 0`, lists AgentInstances in the namespace, finds hibernated ones for this AgentSpec, patches each to `Pending`. **No resourceVersion guard between List and Update** (race window). Mailbox is also not watched by AgentInstance (Phase 1 bug #13).
- **Webhook**: N/A.
- **Sample**: ⚠️ `agentmailbox-sample.yaml` uses `delivery: { type: polling }` which the CRD now rejects. `kubectl apply` of the canonical sample fails. (Cross-check the actual CRD enum in Phase 4; if `polling` survived in the CRD by mistake the situation is different.)
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: 1 enum mismatch (`pull/push` vs `polling/webhook/env-inject`). `TaskAssignedPayload` rich fields exist in code but Dispatcher's `deliverTask` doesn't appear to fill `contextRefs` / `priorFailureNotes` — verify in Phase 3.
- **Verdict: Demo-shape with broken sample.** The race + delivery-enum issues are fixable but the sample-fails-to-apply is embarrassing.

### 9. AgentInstance

- **Types**: ✅ — matches spec (`agentSpecRef, currentTaskRef, hibernation` spec; `phase, podRef, startedAt, lastActiveAt, contextTokensUsed, conditions` status).
- **CRD YAML**: ✅.
- **Reconciler**: ❌ — `agentinstance_controller.go` (516 L). The most important controller in the system. Three CRITICAL bugs and several Medium:
  1. Pods are built without a `ServiceAccountName` → every sidecar gets the namespace `default` SA → every MCP call 403s (Phase 1 bug #1).
  2. `RuntimeClassName` never set from SandboxClass → gVisor dead (#2).
  3. Pod labels don't include `karo.dev/sandbox-class` → NetworkPolicy never applies (#3).
  4. No watch on AgentMailbox → wake path single-source (#13).
  5. OnDemand eager-hibernate race (#14).
  6. Sidecar image hardcoded to a `ghcr.io/karo-dev/...` ref that doesn't exist (#16).
- **Webhook**: N/A. Spec calls for an `AgentInstance` admission webhook to reject pod creation with `RequireUnbound` when team requires are unsatisfied. Without TeamBinding this is moot, but even the cycle/correctness gate is missing.
- **Sample**: ✅.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: types match.
- **Verdict: Skeleton.** The CRD is here and the reconciler runs, but the pod that comes out does not connect to the API, does not get a sandbox, does not get an API key. The visible parts work; the end-to-end functionality does not.

### 10. TaskGraph

- **Types**: ✅ — matches spec including `approval` task type, the spec/status split with `taskStatuses` map.
- **CRD YAML**: ✅.
- **Reconciler**: ⚠️ — `taskgraph_controller.go` (410 L). The cleanest reconciler in the repo. Bugs:
  - Eval-gate run errors livelock the task (Phase 1 bug #10).
  - Always-on 30s requeue, even when graph is Completed/Failed (#15).
  - `karo_add_task` (in runtime, not this controller) bypasses cycle detection (#6).
- **Webhook**: N/A. Spec wanted DAG-cycle rejection at admission; controller does run `dag.ValidateNoCycles` on initial seed and on spec change (L46, L83), but post-persist. Bad-graph applies succeed first, get rejected via Status condition later.
- **Sample**: ✅ comprehensive `taskgraph-sample.yaml`.
- **Unit tests**: 0. **The DAG validator itself has no test, despite Kahn's being one of the easier algorithms to unit-test.** No eval-gate run test.
- **Envtest**: 0.
- **Spec doc accuracy**: matches.
- **Verdict: Demo-shape.** Solid design, real engineering — but the unbounded eval livelock is a real bug and the lack of tests is unconscionable for the load-bearing CRD.

### 11. Dispatcher

- **Types**: ✅ — modes `capability, llm-route, round-robin` match.
- **CRD YAML**: ✅.
- **Reconciler**: ⚠️ — `dispatcher_controller.go` (392 L). Bugs:
  - `mode: llm-route` declared, not implemented (#18).
  - Message delivery not idempotent on retry → duplicate dispatch (#11).
  - RMW on TaskGraph status without resourceVersion guard (#12).
  - Unconditional 15s requeue at idle (#15).
  - Mailbox naming `{team}-{agent}-mailbox` (`agentteam_controller.go` ~L125) vs Dispatcher's `{agentSpec.Name}-mailbox` (`dispatcher_controller.go` ~L137). If a team auto-created the mailbox, the Dispatcher will look for a different name. Verify in Phase 3.
- **Webhook**: N/A.
- **Sample**: ✅.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: matches except `llm-route` is a no-op.
- **Verdict: Demo-shape.** Capability routing works; everything else is degraded or buggy.

### 12. AgentTeam

- **Types**: ⚠️ — **`requires` field missing entirely.** Spec §4 + §11 + §15 define `AgentTeamSpec.requires` as the cornerstone of the sharing model. Code has only `description, agents, sharedResources, dispatcherRef, policyRef, loopRef`. Status missing `bindingRef, unsatisfiedRequires` and `Unbound` phase value.
- **CRD YAML**: ✅ matches code (and so doesn't match spec).
- **Reconciler**: ⚠️ — `agentteam_controller.go` (182 L) creates one AgentMailbox per team member with name `{team}-{member}-mailbox`. **This conflicts with Dispatcher's expected mailbox name `{agentSpec}-mailbox`** — Phase 3 will trace whether this is a literal bug or whether the controller patches around it.
- **Webhook**: N/A.
- **Sample**: ✅.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: significant — `requires` block missing means TeamBinding can't be implemented coherently.
- **Verdict: Demo-shape vs spec / Skeleton vs the sharing model.** Multi-agent teams *can* run today, but the cornerstone shareability feature is unbuildable.

### 13. AgentLoop

- **Types**: ✅ matches spec including all three trigger types.
- **CRD YAML**: ✅.
- **Reconciler**: ❌ — `agentloop_controller.go` (272 L). **`event` and `webhook` triggers are no-ops.** L106–110 explicitly emits a `PartialTriggerSupport` condition: *"trigger types not yet dispatched in v0.4.0-alpha (cron is implemented; event and webhook are no-ops)"*. Cron creates a CronJob with hardcoded image `ghcr.io/karo-dev/loop-trigger:latest` (L223) — **and that image has no Dockerfile in this repo**. There's no `cmd/loop-trigger/` and no `harness/loop-trigger/`. The CronJob will `ImagePullBackOff`.
- **Webhook**: N/A.
- **Sample**: ✅ — but trying to apply with an `event` trigger will set `TriggersImplemented=False` and the agent never fires.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: types match; implementation depth is `1/3`.
- **Verdict: Skeleton-to-Demo.** Cron loops "work" syntactically but the image they invoke doesn't exist. Event/webhook are no-ops with an honest condition.

### 14. AgentChannel

- **Types**: ✅ — Slack/Telegram/Discord/Teams/webhook configs all present + `teamHandoff`.
- **CRD YAML**: ✅.
- **Reconciler**: ⚠️ — `agentchannel_controller.go` (300 L). Validates platform secrets, ensures the channel gateway Deployment/Service via `internal/channel/gateway.go`. **Approval-task handling is half-wired**: `handleApprovalTasks` (L248–292) scans TaskGraphs for tasks of `type: approval`, transitions them from `Open` → `AwaitingApproval`. **It never resolves them**: there's no callback path from the channel gateway Deployment back into the operator to set `approval=true/false` and move the task to `Closed`/`Failed`. The approval task stays in `AwaitingApproval` forever — same kind of livelock as the eval-gate.
- The channel gateway Deployment is launched with image `ghcr.io/karo-dev/karo-channel-gateway:latest` (`internal/channel/gateway.go`). **No Dockerfile in this repo for that image either.** ImagePullBackOff on real cluster.
- **Webhook**: N/A.
- **Sample**: ✅ comprehensive.
- **Unit tests**: 0.
- **Envtest**: 0.
- **Spec doc accuracy**: types match; runtime path is incomplete.
- **Verdict: Skeleton.** The CRD is gorgeous; the implementation has no Dockerfile for the gateway pod and no resolution path for approvals. AgentChannel is closer to "design draft" than "working subsystem."

### 15. TeamBinding — *MISSING*

- **Types**: ❌
- **CRD YAML**: ❌
- **Reconciler**: ❌
- **Webhook**: ❌
- **Sample**: ❌
- **Unit tests**: ❌
- **Spec accuracy**: spec §15 (lines 2958–3070) defines a full CRD that does not exist in code at all.
- **Verdict: Missing.** Not even a skeleton. The sharing-model promise depends on this CRD; without it, the whole "team chart published to OCI, binding kept private" story is unbuildable.

---

## Non-CRD subsystems

### `internal/gateway/` — agentgateway translator

- **Public API**: `EnsureModelConfigResources`, `EnsureToolSetResources`, `CleanupModelConfigResources`, `CleanupToolSetResources`, plus helper name functions and `RequiredServiceAccountAnnotations`.
- **Coverage**: 7 test cases in `translator_test.go` — happy paths, IRSA/Workload Identity helpers, orphan pruning, cleanup, all-stdio failure.
- **Spec accuracy**: matches the spec §16 description of `AgentgatewayBackend + HTTPRoute` rendering. Provider config flows: Anthropic/OpenAI get `auth.secretRef`; Bedrock/Vertex don't (rely on workload identity on the gateway's SA).
- **Gaps**: gateway pods *and the agentgateway controller itself* are user-owned, not deployed by KARO. There's no validation that the referenced Gateway exists at apply time. Stdio tools emit a clear "not routable" error — good.
- **Verdict: Production-shape.** This is the best-quality subsystem in the repo. Tests, clean ownership, thoughtful error paths.

### `cmd/agent-runtime-mcp/` — sidecar binary

- **Public API**: stdio JSON-RPC 2.0 with 3 RPC methods (`initialize, tools/list, tools/call`); HTTP debug on `:9091`.
- **Coverage**: 0 tests.
- **Spec accuracy**: protocol matches; 8 tools match.
- **Gaps**: see Phase 1 §1.3 — RBAC blocks every tool call from running pods; permission enforcement declared but not enforced; `karo_query_memory` is annotation-based, not vector search; `karo_add_task` bypasses cycle check.
- **Verdict: Demo-shape protocol on Skeleton authorization.** The protocol layer is fine; everything that depends on the SA having KARO permissions or on policy being enforced is broken.

---

## Five things a new user will hit in the first hour

These are the concrete UX gaps a tutorial-following user runs into. Specific, not generic.

### 1. `helm install karo charts/karo/` fails on missing webhook cert secret.

The default `values.yaml` sets `webhook.enabled: true` and `webhook.certManagerEnabled: true`. The deployment template (L67–73) mounts a `Secret` named `{fullname}-webhook-cert` into `/tmp/k8s-webhook-server/serving-certs`. **No template in `charts/karo/templates/` creates this Secret.** No cert-manager `Issuer`/`Certificate` is templated either. On a real cluster the pod will `ContainerCreating` indefinitely because the secret doesn't exist.

Workaround: pass `--set webhook.enabled=false`. Tutorial 00 ("Install KARO locally") doesn't mention this. The first-hour user has to read the deployment YAML to figure it out.

(`hack/local/values-local.yaml` may override this for the kind path — Phase 4 will confirm.)

### 2. `kubectl apply -f config/samples/agentmailbox-sample.yaml` likely fails enum validation.

The sample uses `delivery.type: polling` but the generated CRD's enum is `pull, push` (`agentmailbox_types.go` L22–27, `karo.dev_agentmailboxes.yaml` reflects the code). The user runs the apply, gets `The AgentMailbox "..." is invalid: spec.delivery.type: Unsupported value: "polling": supported values: "pull", "push"`. To "fix" the sample they have to read the generated CRD schema. There is no docs-vs-CRD reconciliation note.

(Confirm in Phase 4 by running the sample against a real CRD apply. If the YAML happens to use `pull` then this finding is moot — but Phase 0 inventory captured `polling` in the spec; verify which the on-disk sample uses.)

### 3. The dev-team demo will start an agent pod that immediately gets stuck.

Following tutorial 01 → apply the dev-team manifests → an AgentInstance comes up → its pod gets `default` SA in the team namespace → the sidecar's first `karo_poll_mailbox` call returns 403 `agentmailboxes.karo.dev is forbidden: User "system:serviceaccount:dev-team:default" cannot list resource ...`.

The pod looks "Running" but the agent loop is dead. Nothing in the tutorial tells the user this; nothing in `apply-dev-team.sh` creates the RBAC. To debug they'd need to `kubectl logs <pod> -c agent-runtime-mcp` and read 403 errors.

### 4. Sidecar image pull fails with `ImagePullBackOff`.

`buildPod` hardcodes the sidecar image to `ghcr.io/karo-dev/agent-runtime-mcp:latest`. The `karo-dev` GitHub org doesn't exist publicly (or doesn't host this image); the operator's own image is published at `ghcr.io/joe2far/karo-operator`. `hack/local/up.sh` builds the sidecar image locally and `kind load`s it, so the kind path may patch around this — but anyone trying KARO outside kind (the deployment guides for EKS/GKE) will pull-fail.

### 5. The Grafana dashboard shows "No data" on every panel.

`charts/karo/templates/grafana-dashboard-cm.yaml` ships an 11-panel dashboard. Every panel references a `karo_*` metric. The operator emits zero `karo_*` metrics. The user opens the dashboard, sees an entirely empty board, and quietly concludes that observability is broken. They may waste an hour debugging Prometheus scrape targets before realising that the metrics never existed.

Same for VMRule alerts — they will never fire, and they'll never alert "data missing" either.

---

## Summary table

| CRD/Subsystem | Verdict | Headline blockers |
|---|---|---|
| SandboxClass | Skeleton | NetworkPolicy selector miss, RuntimeClassName not set |
| ModelConfig | Demo-shape | No `stub` provider; API key not injected into pod when gateway unused |
| MemoryStore | Demo-shape (mem0/inmemory) / Skeleton (rest) | mem0 not actually called at query time |
| ToolSet | Demo-shape | No controller tests |
| AgentPolicy | Skeleton | Compiled to ConfigMap never read; advisory only |
| EvalSuite | Demo-shape | Unbounded eval-error livelock; no judge tests |
| AgentSpec | Demo-shape | `gatewayRef` dead; `fromTeam:` unsupported (cascades from TeamBinding) |
| AgentMailbox | Demo-shape | Sample fails to apply (`polling` vs `pull/push`); wake races |
| AgentInstance | Skeleton | SA + RBAC + RuntimeClass + sandbox-label gaps; sidecar image 404 |
| TaskGraph | Demo-shape | Eval livelock; no DAG test; cycle-check bypass on add |
| Dispatcher | Demo-shape | Duplicate dispatch on retry; `llm-route` no-op; mailbox name disagrees with AgentTeam |
| AgentTeam | Demo-shape vs spec / Skeleton vs sharing model | `requires` missing; mailbox name conflict with Dispatcher |
| AgentLoop | Skeleton-to-Demo | Event/webhook triggers are no-ops; cron image has no Dockerfile |
| AgentChannel | Skeleton | Approval resolution path missing; gateway image has no Dockerfile |
| **TeamBinding** | **Missing** | Entire CRD not implemented |
| `internal/gateway/` | **Production-shape** | Only one tested subsystem; clean |
| `cmd/agent-runtime-mcp/` | Demo-shape protocol / Skeleton authorization | 8 tools work; SA blocks every call |

**Net:** Of 14 implemented CRDs, 0 are Production-shape, 8 are Demo-shape (caveated), 6 are Skeleton-or-below; the 15th CRD (TeamBinding) is entirely missing. The one Production-shape thing in the repo is the agentgateway translator — and the agentgateway is delegated, not core to KARO.
