# KARO — Phase 1 Architecture Review

This phase rates each architectural area (`Sound` / `Sound with caveats` / `Concerning` / `Broken`) and lists evidence. Cross-references to `review/00-inventory.md` are abbreviated as `[INV §x]`.

The headline this phase produced: **two CRITICAL correctness bugs and one CATASTROPHIC end-to-end gap**, all of which break the README's stated value props. Detailed below.

---

## 1.1 Control-plane shape — **Sound with caveats**

The operator is a single binary (`cmd/main.go`, 241 LOC) registering 14 reconcilers (L103–225). Leader election off by default (`--leader-elect` defaults `false`, L63). Metrics on `:8080`, health on `:8081`. Webhook server is constructed (L82–84) **but no handlers are registered**; see 1.7.

All 14 reconcilers from `internal/controller/` are wired with `SetupWithManager`. The PROJECT file matches. No orphaned reconcilers.

Healthz/readyz both use `healthz.Ping` (L227, L231) — there is **no actual readiness logic** (e.g., "have we listed CRDs successfully? is leader-elected?"). Operationally this means the operator reports Ready before it has done any work, so kubectl rolling restarts can blackhole reconciliation briefly. Minor.

Caveats:
- Leader election off by default while the Helm chart defaults `leaderElection.enabled: true` and `replicaCount: 2`. So a fresh deploy will run two managers actively reconciling, with no leader. The flag wiring in `deployment.yaml` does pass `--leader-elect`, so an `helm install` works — but a `go run ./cmd` outside Helm will run unsafely.
- HTTP/2 disabled by default (L75–80) — fine.

## 1.2 CRD design — **Sound with caveats**

### Namespace boundary
All cross-CRD refs use `corev1.LocalObjectReference` (not `ObjectReference` with namespace). I grepped the whole `api/v1alpha1/` tree — zero non-local refs. Namespace is the trust boundary, as the spec promises.

The runtime tools enforce the same: `internal/runtime/tools.go` `addTask` (L374) and `completeTask`/`failTask` all read `types.NamespacedName{Namespace: h.namespace, Name: ...}` — the agent cannot reach a TaskGraph in another namespace.

### `gatewayRef` delegation
`internal/gateway/translator.go` (542 LOC) renders `AgentgatewayBackend` (GVK `agentgateway.dev/v1alpha1`) + `gateway.networking.k8s.io/v1 HTTPRoute` from `ModelConfig.spec.gatewayRef` and `ToolSet.spec.gatewayRef`. Tests in `translator_test.go` (the **only** test file in the repo) cover:
- anthropic with apiKey → `spec.policies.auth.secretRef` is wired
- bedrock → no secretRef; IRSA annotation surfaces on a helper
- vertex → no secretRef; Workload Identity helper
- gatewayRef nil → no resources
- orphan tool pruning
- all-stdio ToolSet → no route + error
- cleanup deletes Backend + Route

ToolSet skips `stdio` transport (can't HTTP-proxy stdio) and emits `NoRoutableTools` if all tools are stdio. That's a thoughtful edge case.

Lifecycle on owner deletion: the controllers have finalizers that call `CleanupModelConfigResources` / `CleanupToolSetResources`. Backends and Routes also get controller references — both belt and suspenders. ✅

Gap: `AgentSpec.spec.gatewayRef` is in the type (`agentspec_types.go` L19–24) but **not read by any reconciler**. Search for `agentSpec.Spec.GatewayRef` produces zero hits in `internal/controller/`. The "namespace default" gateway pattern the spec describes is unimplemented.

### Status subresources and printer columns
All 14 CRDs have `+kubebuilder:subresource:status` ✅. All 14 have 1–4 printer columns ✅.

**No CRD has `+kubebuilder:storageversion`.** Today there is only `v1alpha1` so it's implicit; adding `v1beta1` later will be painful without an explicit storage version marker. Minor.

### Conversion strategy
No conversion webhook scaffolding present. Acceptable for `v1alpha1` only, but should be flagged in the v1beta1 roadmap.

## 1.3 Runtime contract (MCP sidecar) — **Broken**

All 8 tools are implemented in `internal/runtime/tools.go` (628 LOC) [INV §5.3]. Schemas, idempotency, and error modes are documented in the Phase 0 inventory. JSON-RPC 2.0 plumbing is correct: error codes `-32601, -32602, -32000` used appropriately, request IDs echoed (`server.go`). No batch / notification support — acceptable for v1alpha1.

The reason this section is **Broken** is end-to-end RBAC, not the protocol:

**🛑 CATASTROPHIC FINDING: Agent pods run with `default` ServiceAccount and no karo.dev RBAC.**

Evidence:
- `internal/controller/agentinstance_controller.go` `buildPod` (L353–491) constructs `corev1.PodSpec` without setting `spec.serviceAccountName`. Confirmed by `grep -n 'ServiceAccountName' internal/controller/agentinstance_controller.go` → zero matches.
- `charts/karo/templates/clusterrolebinding.yaml` binds the operator's ClusterRole *only* to `karo-operator` SA in `karo-system` namespace.
- No `Role` / `RoleBinding` / `ServiceAccount` templates exist for agent pods anywhere — not in the Helm chart, not in any `examples/<team>/` directory, not in `hack/local/apply-dev-team.sh`.
- The MCP sidecar (`internal/runtime/kubernetes.go`) calls `rest.InClusterConfig()` which reads the *pod's* SA token at `/var/run/secrets/kubernetes.io/serviceaccount/token` — i.e., the `default` SA in the team namespace.

The default SA has zero permissions on `karo.dev/*` resources. Therefore:
- `karo_poll_mailbox` → 403 `agentmailboxes.karo.dev is forbidden`
- `karo_ack_message` → 403
- `karo_complete_task` / `karo_fail_task` → 403
- `karo_add_task` → 403
- `karo_report_status` → 403
- `karo_query_memory` / `karo_store_memory` → 403

**Every MCP tool call fails as soon as a pod starts**. The dev-team demo cannot work as written. Anyone who follows tutorial 01 ("Your first agent") will hit this immediately. The fact that no example file fixes it suggests this has never been run end-to-end in a clean namespace.

The fix is small (create a per-namespace SA + Role + RoleBinding, or have AgentInstance owner-create them, or ship a Helm template). The fact that it hasn't been done is the issue.

Beyond RBAC:
- Sidecar image hardcoded to `ghcr.io/karo-dev/agent-runtime-mcp:latest` (`agentinstance_controller.go` L393). The `karo-dev` org doesn't exist on ghcr (the operator's own image is under `joe2far`). Pulling will fail.
- Sidecar resources hardcoded (50m/64Mi req, 200m/128Mi lim) — fine for now but not values-driven.
- `KARO_MCP_TRANSPORT=stdio` (L412) but the harnesses then spawn the sidecar over stdio. The sidecar binary in `cmd/agent-runtime-mcp/main.go` reads from `os.Stdin`/`os.Stdout` — there's no stdio listener server, the binary IS the stdio process. So when the harness invokes `claude -p ... --mcp-servers ...` it has to spawn the binary. The binary then connects to kube via the pod's SA. **The harness must run in the same container as the sidecar, or the sidecar must be reachable as a process the harness can spawn.** Looking at the Dockerfiles: each harness installs only its agent CLI — there's no `agent-runtime-mcp` binary in the harness images. So how does the harness reach the sidecar?

Confirmed gap by reading `harness/claude-code/.mcp.json.template` (Dockerfile copies it to `/etc/karo/mcp-template.json`) — Phase 3 will trace this. For now: the runtime contract has multiple end-to-end correctness bugs.

Permission enforcement: declared (`internal/runtime/permissions.go` defines `ToolPermissions` map) but never read by `tools.go`. The policy ConfigMap that `internal/policy/enforcer.go` compiles is mounted at `/etc/karo/policy/policy.json` in the pod (agentinstance_controller.go L440–453) but the sidecar code does not read it.

**Verdict: Broken.** The runtime contract is the load-bearing interface; the protocol is fine but the API auth and image story do not stand up end-to-end.

## 1.4 Reconciler quality (AgentInstance, TaskGraph, Dispatcher) — **Concerning**

### AgentInstance — Sound with caveats
- Pod creation idempotent (deterministic name `{instance.Name}-pod`, `IsAlreadyExists` guard at L233).
- Status update always runs at L284 even when nothing changed — wasteful but not a bug.
- `OnDemand` agent eagerly hibernates if mailbox is empty *or* missing (L64–94) and requeues @30s. This causes a "cold start" race: the agent created by Dispatcher in response to a task can hibernate **before** the mailbox message lands. Wake then takes up to 30s.
- **No `Watches(&AgentMailbox{})`** in `SetupWithManager` (L511–516). The wake-on-mail story relies on AgentMailbox reconciler patching `AgentInstance.status.phase` from `Hibernated` → `Pending`. That works in the happy path but is brittle (single-source watch, full resync at 10h if the watch ever breaks).
- **No `ServiceAccountName` set on pods** — see 1.3 catastrophic finding.
- **No `RuntimeClassName` set on pods** even when `bindings.SandboxClassRef` is non-empty — see 1.7.
- **No `karo.dev/sandbox-class` label on pods** — see 1.7.
- Sidecar resources and image hardcoded.

### TaskGraph — Sound with caveats
The spec/status split is the most important architectural commitment in the spec, and **it is honoured**. Definitions live in `spec.tasks`, runtime state lives in `status.taskStatuses` map, the `/status` subresource is enabled. ✅

Cycle detection (Kahn's algorithm, `internal/dag/validator.go`, 48 LOC) is correctly implemented but **not exercised**: no unit test, and `karo_add_task` (the mutation path) **bypasses it** (see below).

Bugs found:
- **🛑 CRITICAL: `karo_add_task` does not re-run cycle detection on insert.** `internal/runtime/tools.go` L405–408:
  ```go
  tg.Spec.Tasks = append(tg.Spec.Tasks, newTask)
  if err := h.client.Update(ctx, &tg); err != nil { return nil, err }
  ```
  No `dag.ValidateNoCycles(tg.Spec.Tasks)` call. The TaskGraph controller will detect the cycle on its next reconcile (~30s later, L46) and set `DagValid=False`, but **the mutation has already persisted** and the agent has been told `accepted: true`. A buggy agent can corrupt the TaskGraph.
- **🛑 HIGH: Eval-gate run errors are silently swallowed.** `taskgraph_controller.go` `runEvalGate` (~L341–345): if `runner.Run` returns an error, an event is emitted and the function returns. The task stays in `EvalPending` *forever*; there is no retry budget, no escalation, no transition to `Failed`. A broken eval LLM endpoint = livelocked task graph.
- Unconditional 30s requeue (L127) — fires even when the graph is `Completed` or `Failed`. Wasted etcd traffic.

### Dispatcher — Concerning
- **Event-based coupling to TaskGraph is correct.** `SetupWithManager` (L389) uses `Watches(&TaskGraph{}, EnqueueRequestsFromMapFunc(findDispatcherForTaskGraph))`. ✅
- **🛑 HIGH: Message delivery is not idempotent on retry.** `deliverTask` (L292–343) generates `messageID = msg-{taskID}-{UnixNano()}` (L347), appends to `mailbox.status.pendingMessages`, increments `pendingCount` and `totalReceived`. If the mailbox `Status().Update` succeeds but the subsequent TaskGraph status update fails (L168), reconcile retries: a new `messageID` is generated, and the same task is delivered to the mailbox a second time. There is no dedup key (e.g., taskGraph+taskID).
- **🛑 MEDIUM: Read-modify-write on TaskGraph status without resourceVersion guard.** The dispatch loop lists TaskGraphs once (L58), mutates `tg.Status.TaskStatuses[id]` in memory, then `r.Status().Update(ctx, tg)` (L168) per TaskGraph at the end. If the TaskGraph controller concurrently updates `taskStatuses` (e.g., transitions a task to `EvalPending`), the Dispatcher's stale write overwrites it.
- Unconditional 15s requeue (L194) — fires even with zero TaskGraphs, zero pending tasks. The Dispatcher status is always patched, so two replicas without leader election produce a hot etcd loop.
- `mode: llm-route` is declared in the spec but `routeTask` (L198–222) only implements `capability` and `round-robin`. Setting `llm-route` falls through to the fallback agent.

**Verdict: Concerning.** AgentInstance and TaskGraph are largely Sound with annoying-but-fixable issues; Dispatcher has real correctness problems on retry + concurrency.

## 1.5 Scale-to-zero correctness — **Concerning**

Wake path traced (full details in subagent report; key facts):

1. Dispatcher selects a task → calls `ensureAgentInstance` (`dispatcher_controller.go` ~L226–289) → creates an AgentInstance CR if no idle instance exists and count < `maxInstances`.
2. The new AgentInstance starts in `phase: Pending` with `currentTaskRef` set.
3. `AgentInstanceReconciler.Reconcile` runs. For `OnDemand` start policy, it calls `handleOnDemandStart` (L54–97) which: looks up the mailbox, checks `pendingCount`. **If the mailbox is empty (which is likely — the Dispatcher hasn't called `deliverTask` yet), the agent is set to `Hibernated` and requeued in 30s.**
4. Dispatcher continues in `Reconcile` and calls `deliverTask` (L292–343) which appends the message to `mailbox.status.pendingMessages` and patches the mailbox status.
5. `AgentMailboxReconciler` observes the mailbox status change → if `pendingCount > 0` calls `wakeHibernatedAgents` (`agentmailbox_controller.go` L139–169) which lists all AgentInstances in the namespace, filters for matching `agentSpecRef` and `phase == Hibernated`, and patches each to `Pending`.
6. `AgentInstanceReconciler` observes the AgentInstance status change → re-runs Reconcile → creates the Pod.
7. Pod starts, sidecar runs, polls mailbox.

Issues:
- **Step 2→3→4 is a race.** If `handleOnDemandStart` runs before `deliverTask` (or before `deliverTask`'s status update lands), the agent eagerly hibernates and wakes 0–30s later. The expected scale-from-zero latency in the spec is "seconds"; the implementation's worst-case is 30s+.
- **AgentInstance does not watch AgentMailbox**, so step 5→6 depends entirely on the AgentInstance status patch arriving as a watch event. If the watch is broken (network blip, apiserver restart), full resync at default 10h.
- **`wakeHibernatedAgents` has no resourceVersion guard.** Between the List (L142) and per-instance `Status().Update` (L162), another reconciler may have moved the instance away from `Hibernated`. The check at L153 catches the common case but is racy.
- **Operator restart mid-flight:** messages live in `mailbox.status` (durable in etcd). If the sidecar acks a message and the operator hasn't reconciled yet, the message is removed from etcd. If the agent then crashes before completing the task, the task is lost — there is no "in-flight" replay buffer. The dispatch-side `taskStatuses[taskID].phase` will still say `Dispatched`, so the TaskGraph controller's timeout handler (`taskgraph_controller.go` `handleTimeouts` ~L181–233) will eventually re-open the task. This works in theory but the user experience is "your task disappeared for $TIMEOUT minutes".

**Mailbox semantics**: at-least-once delivery (the sidecar polls + acks). No ordering guarantee across messages. No dedup beyond messageID. No persistence outside the CR — so if you `kubectl delete agentmailbox`, in-flight messages are gone.

**Verdict: Concerning.** The mechanism mostly works, but the 30s eager-hibernate race, the no-watch-on-mailbox dependency, and the lack of dedup mean scale-to-zero is fragile under load and operator churn.

## 1.6 TaskGraph + eval gates — **Sound with caveats**

Cycle detection (`internal/dag/validator.go`, 48 LOC) is correct Kahn's: build adjacency + in-degree, peel nodes with in-degree zero, fail if any unvisited remain. Returns `error` not `bool`. There is **no unit test** — would be a 10-minute add.

Eval gate semantics (`taskgraph_controller.go` `runEvalGate` ~L291–365):
- Tasks transition to `EvalPending` after `karo_complete_task` if the task has `evalGate`.
- The controller polls `EvalPending` tasks each reconcile, fetches the `EvalSuite`, instantiates `internal/eval/runner.go`, runs assertions.
- Assertion types `contains`, `not-contains`, `matches-pattern`, `not-matches-pattern`, `llm-judge` all implemented (`runner.go` + `llm.go`).
- LLM judge: Anthropic + OpenAI direct HTTP. `bedrock`/`vertex` providers fall back to Anthropic if API key is present (undocumented behaviour).
- On pass: task → `Closed`. On fail with `onFail: Reopen`: task → `Open`, retry count incremented. On fail with `onFail: Escalate`: task → `Failed` with eval failure notes.
- **🛑 HIGH: On eval *run* error (judge LLM 5xx, network timeout, malformed response), the task stays in `EvalPending` forever** with no retry budget. See 1.4 TaskGraph bug list.

Retry policy + `EscalateToHuman`: `RetryPolicy.OnExhaustion` enum has `EscalateToHuman, Fail, Reopen`. Surfacing: a `Failed` task with `failureNotes` and a status condition. There is **no AgentChannel notification** sent automatically — the escalation is visible only via `kubectl get taskgraph`. If you want it in Slack you need to wire `AgentChannel.spec.outbound.notifyOn = [taskFailed]`. Acceptable but should be documented.

**Verdict: Sound with caveats** — DAG + eval implementations are solid; the unbounded eval-error livelock is the one real bug.

## 1.7 Policy and governance — **Broken (in three layered ways)**

### Webhook admission control: not implemented
- `cmd/main.go` L82–84 constructs `webhook.NewServer(...)` and passes it to the manager.
- **Zero handlers are registered.** No `Register(...)`, no `ctrl.NewWebhookManagedBy(mgr).For(...).Complete()`, no `*_webhook.go` files anywhere under `api/v1alpha1/` or `internal/`.
- The Helm chart defaults `webhook.enabled: true` and `webhook.certManagerEnabled: true`, mounts a cert volume from `Secret/{fullname}-webhook-cert`, but provides **no `ValidatingWebhookConfiguration` / `MutatingWebhookConfiguration` / cert-manager `Issuer` / `Certificate`** template. A vanilla `helm install` will fail to create the pod because the secret doesn't exist (CI's `helm template` works because it doesn't execute; `helm install` against a real cluster would block on the missing secret).
- Therefore the spec's webhook-enforced gates — `RequireUnbound`, `SlingNotPermitted`, DAG cycle rejection at admission — are all **unenforced at admission time.**

### Sidecar runtime enforcement: not implemented
- `internal/runtime/permissions.go` defines a `ToolPermissions` map mapping each of the 8 MCP tools to a permission name.
- `internal/runtime/tools.go` (`CallTool` and every per-tool function) **never reads it**. There are no permission checks.
- The policy ConfigMap rendered by `internal/policy/enforcer.go` is mounted into the agent pod at `/etc/karo/policy/policy.json` (Optional=true). The sidecar never reads it. Thus `AgentPolicy.spec.toolCalls.maxPerMinute`, `loop.maxIterationsPerRun`, `taskGraph.mutationScope` — **all decorative**.

### Sandbox enforcement: dead code
Two independent findings:

- **🛑 CRITICAL: `RuntimeClassName` is never set on agent pods.** `agentinstance_controller.go` `buildPod` (L476–488) builds the Pod with `Spec: corev1.PodSpec{InitContainers, Containers, Volumes, RestartPolicy: Never}` — no `RuntimeClassName` field. The `bindings.SandboxClassRef` resolved earlier (L295–334) is surfaced only as the `KARO_SANDBOX_CLASS` env var. The fix is one line:
  ```go
  // resolve sandbox class, then on PodSpec:
  RuntimeClassName: &sandboxClass.Spec.RuntimeClassName,
  ```
  Until then, **gVisor/Kata isolation is non-functional**, regardless of what SandboxClass says.

- **🛑 CRITICAL: NetworkPolicy selector cannot match agent pods.** `internal/network/policy.go` builds NetworkPolicies/CiliumNetworkPolicies with `PodSelector.MatchLabels = {karo.dev/sandbox-class: <sandbox-name>}`. `buildPod` labels agent pods with only `karo.dev/agent-instance` and `karo.dev/agent-spec` (L355–358). **The selector never matches, the policy never applies, egress restrictions are silently ineffective.**

### Secret handling
- API keys flow: `ModelConfig.spec.apiKeySecret` → `internal/gateway/translator.go` wires it into `spec.policies.auth.secretRef` on the AgentgatewayBackend ✅ (when `gatewayRef` is set).
- When `gatewayRef` is *not* set, **the API key never reaches the agent pod.** `buildPod` injects only `KARO_*` env vars (L361–379) — no `envFrom: secretRef` for the ModelConfig's API key secret. The harnesses expect `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` etc., which the operator never injects. This is the second end-to-end correctness bug after the SA gap in 1.3.
- No accidental secret logging found in controllers (the security-audit agent surveyed every `log.Info/Error/Eventf` and condition-Message construction and found no leaks). ✅
- Rotation: not supported. Secrets are referenced by name; if the secret changes, agent pods continue using the old value until restarted.

**Verdict: Broken.** Three of the four pillars of "governance" (admission webhooks, runtime enforcement, sandbox isolation) are not actually enforced. AgentPolicy is currently advisory-only — and as the prompt says, advisory-only policy is not policy.

## 1.8 Observability — **Broken (false advertising)**

The README and CLAUDE.md spec both claim "60+ Prometheus metrics, 10 alerting rules, Grafana dashboard out of the box".

Reality:
- `grep -rn 'prometheus\.|MustRegister\|NewCounterVec\|NewHistogramVec\|NewGaugeVec\|NewCounter\|NewHistogram\|NewGauge' --include='*.go' /home/user/karo/internal /home/user/karo/cmd` → **0 hits**. The only `prometheus` reference in non-vendor Go code is a comment in `test/utils/utils.go`.
- The operator exposes only **controller-runtime's default metrics** on `:8080/metrics` (workqueue depth, reconcile total/duration, etc. — these exist automatically). No custom KARO-specific metric is registered.

The Helm chart still ships:
- `charts/karo/templates/vmrule.yaml` — 5 alert groups (taskgraph, agents, model, mailbox, channel) with 9 alerts. Every alert references metric names that don't exist:
  - `karo_taskgraph_total{phase="InProgress"}` (not emitted)
  - `karo_task_failure_total` (not emitted)
  - `karo_eval_pass_rate` (not emitted)
  - `karo_agent_context_tokens_used` (not emitted)
  - `karo_model_estimated_cost_dollars` (not emitted)
  - … etc.
- `charts/karo/templates/grafana-dashboard-cm.yaml` — 11-panel dashboard, every PromQL expression references those same non-existent metrics. The dashboard will load and show "No data" on every panel.
- `charts/karo/templates/vmservicescrape.yaml` — VMServiceScrape + VMPodScrape pointing at the operator metrics endpoint and a `karo.dev/component=agent-runtime-mcp` pod selector. The selector matches no pod (sidecar pods aren't labeled with this — `buildPod` labels them as `agent-instance`/`agent-spec` only).

**Net: zero working metrics, zero working alerts, dashboard renders all "no data". The README claim is false.**

The fix is real work (instrument every reconciler with at least one counter + one histogram, then thread context all the way through to the runtime tools) but the *scaffolding* is mostly there — the VMRule names + dashboard names form a usable spec for what to instrument.

**Verdict: Broken.** This is the largest discrepancy between marketing and reality. Fixing it is a 1–2 week project of disciplined controller-runtime metrics work.

## 1.9 Multi-tenancy and scale — **Sound with caveats**

Tenancy boundary: namespace. All CRD refs are local; all runtime tools restrict to the agent's namespace. No cross-namespace mutation path exists. ✅

Tenancy weakness: any team member who can `kubectl apply ToolSet` in their team namespace can grant the team's agents a tool of arbitrary capability — including a tool that exfiltrates everything that team's agents can reach. This is by-design (ToolSet is a CRD, RBAC gates the apply) but worth saying out loud: **agents are as powerful as the most permissive ToolSet you let into the namespace.** No technical control prevents a malicious commit to a team chart from doing damage; defence-in-depth is organizational (PR review).

Resource footprint claim: README says nothing specific. There is **no benchmark or load test** in `test/`. The 14 reconcilers, three of them on tight requeue loops (15s/30s/30s), will produce nontrivial baseline etcd write traffic even at zero workload — see Dispatcher 1.4. At a team count >>100 this needs measurement before claiming it scales.

**Verdict: Sound with caveats.** The boundary is right; the steady-state etcd cost and the lack of a benchmark are unknowns to flag.

## 1.10 Threat model — **see findings table**

Top 5 attack/abuse scenarios, ranked by KARO's current defence posture (Critical = no defence; Low = solidly defended):

| # | Scenario | Severity | Current defence |
|---|---|---|---|
| 1 | Network isolation bypass — a SandboxClass with `egress: restricted` is applied; the agent pod ignores it because pod labels don't match the NetworkPolicy selector | **Critical** | None — the policy is created but never applies. `network/policy.go` selector `karo.dev/sandbox-class:<name>` ≠ pod labels |
| 2 | Container escape via host runtime — SandboxClass says `runtimeClassName: gvisor` but pod runs on the cluster default runtime | **Critical** | None — `buildPod` does not set `RuntimeClassName`. gVisor/Kata is dead code |
| 3 | Token / CPU exhaustion via runaway agent loop — AgentPolicy caps exist but are unenforced | **High** | Policy ConfigMap mounted but not read by sidecar. No active rate limit |
| 4 | Prompt injection adds a destructive task to a TaskGraph via `karo_add_task` | **Medium** | Bounded to the agent's own namespace (✅). But `karo_add_task` does not re-run cycle detection (🛑) so a cycle-injecting prompt corrupts the graph until the controller catches it on next reconcile. Mutation requires `DispatchPolicy.AllowAgentMutation=true` (gate exists, defaults false) |
| 5 | Malicious ToolSet exfiltrates secrets through a permitted egress endpoint | **Medium** | None at runtime — agents can call any tool listed in their ToolSet. Defence is purely organizational (apply-time PR review) |

Two not in the top 5 but worth listing:
- **Cross-namespace TaskGraph mutation:** Defended ✅. Dispatcher lists within its own namespace (L51–63 uses `client.ListOptions{Namespace: dispatcher.Namespace}`); runtime tools restrict to `h.namespace`.
- **Memory cross-leak in shared namespace:** Two agents in the same namespace can read each other's stored memories via the MemoryStore CR annotations (`internal/runtime/tools.go` annotation-based storage). Severity Low if teams use one namespace per agent role, Medium if multiple agents share a namespace.

---

## Phase 1 — Summary table

| Section | Verdict |
|---|---|
| 1.1 Control plane | Sound with caveats |
| 1.2 CRD design | Sound with caveats |
| 1.3 Runtime contract (MCP sidecar) | **Broken** (RBAC gap + missing API-key path) |
| 1.4 Reconciler quality | Concerning |
| 1.5 Scale-to-zero | Concerning |
| 1.6 TaskGraph + eval gates | Sound with caveats |
| 1.7 Policy + governance | **Broken** (no webhooks, no sidecar enforcement, no sandbox enforcement) |
| 1.8 Observability | **Broken** (no metrics emitted; alerts & dashboard reference missing names) |
| 1.9 Multi-tenancy + scale | Sound with caveats |
| 1.10 Threat model | 2 Critical, 1 High, 2 Medium open |

## Phase 1 — Clear-cut bug list

Listed for the Phase 5 fix plan; severity ordered.

| # | Severity | File:line | Bug |
|---|---|---|---|
| 1 | Critical | `agentinstance_controller.go:476–488` + Helm chart | Agent pods get the namespace `default` SA; no Role/RoleBinding for `karo.dev/*`. Every MCP tool call 403s. |
| 2 | Critical | `agentinstance_controller.go:476–488` | `RuntimeClassName` not set from `SandboxClass.spec.runtimeClassName`. gVisor sandbox dead code. |
| 3 | Critical | `agentinstance_controller.go:355–358` vs `internal/network/policy.go` | Pod label set is `{karo.dev/agent-instance, karo.dev/agent-spec}` but NetworkPolicy selector matches `karo.dev/sandbox-class`. NetworkPolicy never applies. |
| 4 | Critical | `cmd/main.go:82–84` + Helm chart | Webhook server constructed with zero handlers; chart defaults `webhook.enabled: true` and mounts a cert secret that no template creates. Admission gates unenforced; bare `helm install` may block on the missing secret. |
| 5 | Critical | All controllers + sidecar | Zero Prometheus metrics emitted. README claim "60+ metrics" is false. VMRule + Grafana dashboard reference non-existent metric names. |
| 6 | High | `internal/runtime/tools.go:405` | `karo_add_task` appends without `dag.ValidateNoCycles()`. Cycle-injecting tasks persist. |
| 7 | High | `internal/runtime/tools.go` (all 8 tools) + `internal/runtime/permissions.go` | Permission constants defined, never enforced. `CallTool` has no gate. |
| 8 | High | `internal/runtime/tools.go` + sidecar | Compiled AgentPolicy ConfigMap is mounted into the pod but never read by the sidecar. Loop limits, rate limits, mutation scope unenforced. |
| 9 | High | `agentinstance_controller.go:361–379` | No API-key path from `ModelConfig.spec.apiKeySecret` into the pod when `gatewayRef` is unset. Harnesses expect `ANTHROPIC_API_KEY` etc. — not provided. |
| 10 | High | `taskgraph_controller.go:341–345` | Eval-gate run errors silently swallowed; task stays `EvalPending` forever. |
| 11 | High | `dispatcher_controller.go:292–343` | Message delivery not idempotent on retry — duplicate dispatch on partial-failure replay. |
| 12 | Medium | `dispatcher_controller.go:58–171` | TaskGraph status RMW without resourceVersion guard; concurrent eval-gate transitions can be lost. |
| 13 | Medium | `agentinstance_controller.go:511–516` | AgentInstance doesn't watch AgentMailbox; wake path is single-source via AgentMailbox reconciler patching agent status. |
| 14 | Medium | `agentinstance_controller.go:54–94` | OnDemand eager-hibernate race: agent goes to `Hibernated` before Dispatcher's `deliverTask` lands, costs up to 30s wake latency. |
| 15 | Medium | `dispatcher_controller.go:194`, `taskgraph_controller.go:127`, `agentinstance_controller.go:77,93` | Unconditional periodic requeue with no idle short-circuit. Hot etcd loop at zero workload. |
| 16 | Medium | `agentinstance_controller.go:393` | Sidecar image hardcoded to `ghcr.io/karo-dev/agent-runtime-mcp:latest`. The `karo-dev` org doesn't exist on ghcr (operator image is at `joe2far`). Pulls will 404. |
| 17 | Medium | `agentloop_controller.go:106–110` | `event` and `webhook` trigger types are declared and validated but not dispatched. Controller emits `PartialTriggerSupport` condition. |
| 18 | Medium | `dispatcher_controller.go:198–222` | `mode: llm-route` declared but not implemented; falls through to fallback. |
| 19 | Low | `agentpolicy_controller.go`, `evalsuite_controller.go`, `memorystore_controller.go` | Finalizers added with no cleanup logic — just remove themselves on delete. Leaves orphan policy ConfigMaps. |
| 20 | Low | `.github/workflows/ci.yml` matrix | CI doesn't build `harness/codex` or `harness/gemini-cli` (added 2026-05-13). |

---

## Pause / continue

This was a deep pass. The biggest news is items 1–5: each one independently breaks a README headline. Phase 2 (per-CRD completeness audit) will produce the per-row "Production-shape / Demo-shape / Skeleton" assessment using the bugs above as evidence.

I'm continuing into Phase 2 unless you redirect.
