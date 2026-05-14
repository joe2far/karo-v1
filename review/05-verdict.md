# KARO — Phase 5 Verdict and Prioritized Fix Plan

## One-paragraph verdict

KARO is a thoughtful, well-architected v0.4.0-alpha CRD design with a working translator subsystem, a clean spec/status split on TaskGraph, and a coherent bash CLI — but its current implementation cannot run the demo it advertises. The end-to-end agent loop is broken in five independent ways that each individually prevent the dev-team scenario from completing: agent pods get the namespace `default` SA with zero `karo.dev/*` RBAC, the sidecar's hardcoded image refers to a `ghcr.io/karo-dev/*` org that doesn't host it, model API keys never reach the pod, SandboxClass enforcement and NetworkPolicy isolation are silently dead code (now fixed on this branch), and the README's "60+ Prometheus metrics" are not emitted at all. The spec's headline `TeamBinding` CRD doesn't exist in code, several controllers' Dockerfiles are missing entirely (`karo-channel-gateway`, `loop-trigger`), and the policy + webhook governance layer is decorative. I would not yet tell a peer "go run KARO" with the expectation that it works — but the *shape* of the system is correct enough that 2–3 weeks of focused engineering on the right things would change my answer.

## Strengths (versus other agent runtimes)

These are real differentiators worth keeping.

1. **The spec/status split on TaskGraph is right.** Task definitions live in `spec.tasks[]`; all runtime state lives in `status.taskStatuses` map; the `/status` subresource is enabled. This is the single most important architectural commitment in the spec and the code honours it (`api/v1alpha1/taskgraph_types.go:19–154`, `internal/controller/taskgraph_controller.go:34–128`). It's the foundation that makes the rest of the design tractable; many competitor projects collapse this distinction and pay for it forever.

2. **`gatewayRef` delegation to agentgateway.dev is implemented and tested.** `internal/gateway/translator.go` (542 LOC) + `translator_test.go` (285 LOC, the only test in the repo) cover Anthropic API-key wiring, Bedrock IRSA + Vertex Workload Identity helpers, all-stdio failure case, orphan pruning, cleanup. KARO is the only operator I've seen that gets the AI-gateway delegation pattern right rather than trying to be the gateway.

3. **Namespace boundary is consistent.** Every cross-CRD ref uses `corev1.LocalObjectReference`; every runtime tool restricts to `h.namespace`; the Dispatcher's `taskGraphSelector` lists only within its own namespace. Cross-namespace mutation is structurally impossible. Many "platform" CRDs claim namespace-scoped tenancy but smuggle in cross-namespace refs; KARO didn't.

4. **Six harnesses with a shared protocol.** `claude-code`, `claw-code`, `codex`, `gemini-cli`, `goose`, `open-code` all implement the same MCP-poll-and-loop pattern. The framework-agnostic bet is real, not aspirational. Adding a seventh harness (or a local-CLI harness) is a few hundred lines of bash, not a fork.

5. **The CRD set is well-decomposed.** SandboxClass / ModelConfig / MemoryStore / ToolSet / AgentPolicy / EvalSuite are reusable primitives; AgentSpec / AgentMailbox / AgentInstance / TaskGraph / Dispatcher / AgentTeam / AgentLoop / AgentChannel compose them. The dependency order is sensible, the boundaries are clean. The shape is right; the fill-in just isn't done yet.

## Critical issues (must-fix before broader sharing)

These each independently break the end-to-end story. Pull-request-sized work, days each, not weeks (except where noted).

### C1. Agent pods have no `karo.dev/*` RBAC

**Issue.** `internal/controller/agentinstance_controller.go` `buildPod` (L476–488) never sets `ServiceAccountName`. The pod runs with the namespace's `default` SA. No `Role`/`RoleBinding` template exists in the Helm chart or any team example. The MCP sidecar's `rest.InClusterConfig()` therefore returns 403 on every CRD operation.

**User impact.** The very first MCP tool call (`karo_poll_mailbox`) in `bootstrap-claude-code.sh:64` returns 403 `agentmailboxes.karo.dev is forbidden`. The bash loop logs and sleeps. The agent never sees a task. This is what every tutorial-following user will hit first.

**Fix sketch.** Have the AgentInstance reconciler ensure a per-AgentSpec (or per-namespace) `ServiceAccount`, `Role`, and `RoleBinding` granting exactly the permissions the 8 MCP tools require: get/list/watch/update on `agentmailboxes/status, taskgraphs/status, agentinstances/status, memorystores`. Stamp `pod.Spec.ServiceAccountName` accordingly. Add a Helm-templatable knob `agent.rbac.create` so platform teams can override. **~150 LOC + RBAC manifests.**

### C2. Sidecar image refers to a registry path that doesn't host it

**Issue.** `internal/controller/agentinstance_controller.go:393` hardcodes `Image: "ghcr.io/karo-dev/agent-runtime-mcp:latest"`. The `karo-dev` GitHub org doesn't host this image; the operator's own image is at `ghcr.io/joe2far/karo-operator`. `hack/local/up.sh` builds and `kind load`s the sidecar at `ghcr.io/joe2far/karo-agent-runtime-mcp:local` — under a different name and a different tag than the operator is looking for. Every AgentInstance pod will `ImagePullBackOff` on the sidecar container.

**User impact.** Even after fixing C1, the pod won't reach the point of caring about RBAC.

**Fix sketch.** Make the sidecar image configurable. Plumb a `--sidecar-image` flag (default `ghcr.io/joe2far/karo-agent-runtime-mcp:0.4.0-alpha`) → operator env var → `buildPod`. Update `hack/local/up.sh` to load with the matching tag. Similarly parameterise `internal/channel/gateway.go:35` (`karo-channel-gateway`) and `internal/controller/agentloop_controller.go:223` (`loop-trigger`). **~30 LOC + values.yaml + chart deployment env.**

### C3. Model API credentials never reach the agent pod

**Issue.** `buildPod` (L361–379) sets only `KARO_*` env vars. **Nothing reads `ModelConfig.spec.apiKeySecret` and injects it.** No IRSA annotation for Bedrock, no Workload Identity for Vertex, no `OPENAI_BASE_URL` for self-hosted, no `ANTHROPIC_API_KEY` for direct. Phase 3.4 documented this as the single highest-leverage fix in the codebase: **0 of 7 model-routing paths work today**.

**User impact.** Every "set up an API key Secret and reference it from your ModelConfig" instruction in every tutorial is fiction. The harness errors out with "no API key configured" the moment it tries to talk to the model.

**Fix sketch.** In `buildPod`, fetch the resolved `ModelConfig` (the reconciler already has `bindings.ModelConfigRef`). Branch on `provider`:
- `anthropic`/`openai`: append `EnvFrom: SecretEnvSource{SecretRef: {Name: apiKeySecret.Name}}` (or a single targeted `Env: SecretKeySelector`).
- `bedrock`: stamp the AgentSpec SA with annotation `eks.amazonaws.com/role-arn`; inject `AWS_REGION, CLAUDE_CODE_USE_BEDROCK=1, AWS_BEDROCK_MODEL_ID`.
- `vertex`: stamp the SA with `iam.gke.io/gcp-service-account`; inject `ANTHROPIC_VERTEX_PROJECT_ID, CLOUD_ML_REGION, CLAUDE_CODE_USE_VERTEX=1`.
- gateway-routed: pull `status.resolvedEndpoint` and inject as `OPENAI_BASE_URL` (or provider equivalent).

This pairs with C1 (now there's a per-AgentSpec SA to annotate). **~250 LOC + tests.**

### C4. Stub model provider missing — `karo dev up` cannot work offline

**Issue.** The spec calls out `provider: stub` (CLAUDE.md and spec §11) as a v1alpha1 deliverable required for `karo dev up` and offline tests, gated off in prod via `karo.dev/disable-stub-provider: "true"` namespace annotation. None of this exists in code (`grep -rn 'disable-stub-provider' internal/` returns 0 hits; no `StubConfig` type).

**User impact.** Anyone trying KARO without a real Anthropic / OpenAI / Bedrock / Vertex setup hits a wall — they need cloud credentials before they can do anything. The "offline-first local dev" promise of the spec is gone.

**Fix sketch.** Add `StubConfig` to `modelconfig_types.go` (responses map + latencyMs). Add `stub` to the provider enum. In the sidecar (`internal/runtime/`), check whether the agent's `ModelConfig.spec.provider == stub` and short-circuit the model call to a canned response. Add a webhook (or controller-level admission validation) that rejects `stub` in namespaces with the disable annotation. **~200 LOC + tests.**

### C5. Observability is fiction

**Issue.** Operator emits zero custom Prometheus metrics (`grep -rn 'MustRegister\|NewCounterVec\|...'` returns 0 hits in non-vendor code). The Helm chart ships a VMRule and Grafana dashboard that reference metric names that don't exist (`karo_taskgraph_total, karo_agent_context_tokens_used, karo_model_estimated_cost_dollars`, etc.). The README claims "60+ Prometheus metrics, 10 alerting rules".

**User impact.** Beyond the false-advertising problem: tutorial 09 ("Alerting and ops") walks the user through the Grafana dashboard and they see "No data" on every panel. They can't tell whether their Prometheus is broken or whether the metrics never existed.

**Fix sketch.** This is a real 1–2 week project. Instrument each reconciler with at least one counter (`karo_<crd>_reconcile_total{phase}`) and one histogram (`karo_<crd>_reconcile_duration_seconds`). Add domain-level metrics: TaskGraph phase counts, agent context token use (already in status — just gauge it), mailbox depth, eval pass rate, model API request latency. Use the dashboard panel names and VMRule expressions as the *spec* for what to instrument — the dashboards are mostly right; the metrics just don't exist yet. **~400–600 LOC + tests + values doc.**

### C6. No webhook handlers despite the chart claiming `webhook.enabled: true`

**Issue.** `cmd/main.go:82–84` constructs `webhook.NewServer(...)` and passes it to the manager. **Zero handlers are registered.** The Helm chart defaults `webhook.enabled: true` and mounts a `Secret/{fullname}-webhook-cert` that **no template creates**. A bare `helm install karo charts/karo/ --namespace karo-system` will create a pod stuck in `ContainerCreating`.

**User impact.** First `helm install` blocks; user must read the deployment YAML to discover they need `--set webhook.enabled=false`. Tutorial 00 doesn't mention this.

**Fix sketch.** Two valid approaches: (a) implement the validating webhooks the spec calls for (DAG cycle rejection at admission, `RequireUnbound` for AgentInstance, `SlingNotPermitted`), generate the `ValidatingWebhookConfiguration` template, ship a cert-manager `Certificate` template; (b) remove the dead `webhook.NewServer` call, retire the chart's webhook plumbing, ship without admission gates for v1alpha1. **(a) is ~1 week, (b) is ~1 day.** Either is fine; the current half-state is not.

### C7. The spec's `TeamBinding` CRD doesn't exist; sharing model is unbuildable

**Issue.** Spec §15 (lines 2958–3070) fully defines `TeamBinding` with Go types, resolution semantics, controller responsibilities, and the `RequireUnbound` admission rejection. None of it exists: no `teambinding_types.go`, no controller, no CRD YAML, no registration, no `bindings/` directories, no `charts/sample-team/`. `AgentTeam.spec.requires` is also missing from the Go type.

**User impact.** The "publish a team chart with no secrets, keep bindings private" promise — the *signature* feature of the platform — cannot be realised. Tutorial 08 ("Sharing and TeamBinding") will fail at the apiVersion lookup.

**Fix sketch.** Add `TeamBinding` CRD + controller (~300 LOC), add `requires` field + `bindingRef` / `unsatisfiedRequires` / `Unbound` phase value to `AgentTeam` (~50 LOC), add `fromTeam:` resolution to AgentInstance reconciler (~80 LOC), add admission webhook that rejects AgentInstance creation with `RequireUnbound` when bindings are missing (~150 LOC, depends on C6), ship `charts/sample-team/` + `bindings/kind/` (~200 LOC of YAML). **~750 LOC over ~1 week of focused work.**

## High-priority improvements (should-fix soon)

These don't independently block the demo but compound usability problems.

### H1. `karo_add_task` cycle bypass — **FIXED ON THIS BRANCH** (`70e2a5b`)

`internal/runtime/tools.go:405` now runs `dag.ValidateNoCycles` before persist. Test added at `internal/dag/validator_test.go` covers 7 cases.

### H2. SandboxClass enforcement was dead — **FIXED ON THIS BRANCH** (`c51dc5a`)

`buildPod` now sets `RuntimeClassName` from the resolved SandboxClass and stamps the `karo.dev/sandbox-class:<name>` label so NetworkPolicy matches. Verify with an envtest in a follow-up.

### H3. Sample manifest enum mismatch — **PARTIALLY FIXED ON THIS BRANCH** (`83a623b`)

`config/samples/agentmailbox-sample.yaml` updated to use `delivery.type: pull` so `kubectl apply` succeeds today. The deeper fix — reconciling the type enum with the spec's `polling/webhook/env-inject` — remains open.

### H4. Eval-gate run errors livelock the task

`taskgraph_controller.go:341–345` silently swallows `runner.Run` errors. Task stays in `EvalPending` forever; no retry budget; no escalation. Add a per-task `evalRetryCount` and `evalLastError` to `TaskRuntimeState`; bound retries (e.g. 3); transition to `Failed` with `EvalRunExhausted` reason on exhaustion. **~80 LOC.**

### H5. Dispatcher message delivery isn't idempotent on retry

`dispatcher_controller.go:292–343` generates `messageID = msg-{taskID}-{UnixNano()}` per call. On partial-failure replay, the same task lands in the mailbox twice with two different IDs. Add a dedup key (`{taskGraphName}-{taskID}-{generation}`), skip append if a message with the same key is already in `status.pendingMessages`. **~40 LOC.**

### H6. Read-modify-write race on TaskGraph status in Dispatcher

Dispatcher reads TaskGraph (L58), mutates in-memory (L157), writes back (L168). Between read and write the TaskGraph controller may have transitioned a task to `EvalPending`; the Dispatcher write overwrites that transition. Switch to status patching with optimistic concurrency, or recompute task status from a fresh Get before writing. **~30 LOC.**

### H7. AgentInstance doesn't watch AgentMailbox; wake path is single-source

`agentinstance_controller.go:511–516` only watches AgentInstance and Pods. Wake path depends on AgentMailbox reconciler patching AgentInstance.status.phase. If that watch event is missed, default resync is 10h. Add `Watches(&AgentMailbox{}, EnqueueRequestsFromMapFunc(...))` so a mailbox status change directly enqueues the relevant AgentInstances. **~30 LOC.**

### H8. CI doesn't build the new harnesses — **FIXED ON THIS BRANCH** (`83a623b`)

Matrix updated to include `harness/codex` and `harness/gemini-cli`.

### H9. AgentChannel approval flow doesn't resolve

`agentchannel_controller.go:248–292` transitions tasks Open → AwaitingApproval. There's no callback from the channel gateway pod back into the operator to set approved/rejected. The channel gateway pod's image doesn't have a Dockerfile in the repo. Approval tasks livelock. **Larger fix: ~1 week** (Dockerfile + reverse-tunnel + operator HTTP endpoint).

### H10. `mode: llm-route` Dispatcher is a no-op

`routeTask` (L198–222) only implements `capability` and `round-robin`. `mode: llm-route` falls through to fallback. Either implement it (read `LLMRouteConfig`, call the routing ModelConfig with the routing prompt, parse the response into a target agent name) or remove it from the enum until it exists. **~150 LOC if implementing, ~10 LOC if removing.**

### H11. Reviewer can't see implementer's `resultArtifactRef`

`TaskAssignedPayload` (`api/v1alpha1/agentmailbox_types.go:58–70`) has `priorFailureNotes` but no `priorResultArtifactRef`. Reviewer downstream of implementer has no PR URL to read. Add the field; have Dispatcher populate it for tasks whose dependencies are `Closed`. **~25 LOC.**

### H12. AgentLoop `event` and `webhook` triggers are no-ops

`agentloop_controller.go:106–110` explicitly emits `PartialTriggerSupport`. Either implement them or remove them from the type enum. Cron is fine but limits the platform to time-driven loops. **~200–400 LOC if implementing.**

### H13. Tutorial-vs-code accuracy

Walk tutorials 01, 06, 07, 08, 09 and either fix them to match current capabilities or mark them as "depends on CX fix" with a clear status. The current state — beautifully written tutorials that don't run — is worse than fewer-but-accurate docs.

## Nice-to-haves

- **N1.** Ship the Go `karo` CLI as a real binary; preserve the bash version as the reference behaviour. Implement at least `karo dev up/down`, `karo task watch`, `karo mailbox tail`, `karo events tail`.
- **N2.** Add a `Skill` CRD (Phase 3.1 recommendation, ~200 LOC, zero harness changes).
- **N3.** Add a `harness/local-cli/` that proxies to the user's host-installed `claude` / `gemini` CLIs. Real design effort, not a one-Dockerfile job — but valuable for local-dev.
- **N4.** Memory `karo_query_memory` is annotation-based string search. Wire it to mem0 / pgvector / redis as the spec describes.
- **N5.** Finalizer cleanup for AgentPolicy / EvalSuite / MemoryStore actually does cleanup work (today they just remove themselves; ConfigMaps written by the policy compiler leak).
- **N6.** Multi-tenancy / scale benchmarks. Today no test in `test/` measures the steady-state etcd write rate. Three reconcilers run tight 15s/30s loops even at zero workload.
- **N7.** `karo doctor` / smoke-test command that catches the four most likely first-hour failures (RBAC 403, sidecar image pull, missing API key env, missing image registry) and gives an actionable diagnosis.
- **N8.** Migration markers (`+kubebuilder:storageversion`, conversion webhook scaffold) for the v1beta1 roadmap.
- **N9.** Bring `golangci-lint` v2 config support (the v1 config the repo ships only works with the pinned CI binary).

## What the README/spec claims but the code doesn't deliver

Citations are abbreviated to keep this section readable.

- "60+ Prometheus metrics, 10 alerting rules, Grafana dashboard" — zero custom metrics emitted; alerts and dashboards reference non-existent names. (README; Phase 1 §1.8.)
- "Scale-to-zero — agents hibernate when idle, wake on mailbox messages" — works in the happy path, but the wake path is single-source-watch and there's a 30s eager-hibernate race for OnDemand agents. (README; Phase 1 §1.5.)
- "Reference harnesses for Goose, Claude Code, Claw Code, and OpenCode" — but `codex` and `gemini-cli` also exist (added 2026-05-13); CI didn't build them until this branch. (README structure; Phase 0 §1.)
- "Policy & Governance — AgentPolicy controls model access, tool usage, loop limits, and data classification" — the AgentPolicy ConfigMap is compiled but the sidecar never reads it. Advisory only. (README; Phase 1 §1.7, Phase 2 §AgentPolicy.)
- "Eval gates ensure quality before tasks close" — eval-gate run errors livelock the task forever. (README; Phase 1 bug #10.)
- Spec §15 `TeamBinding` CRD — entirely missing. (Spec doc lines 2958–3070; Phase 0 §3.)
- Spec §11 `karo` CLI command surface — about 20% implemented as a bash script, not the Go binary the spec describes. (CLAUDE.md; Phase 4 §4.1.)
- Spec §11 stub model provider with `karo.dev/disable-stub-provider` namespace gate — entirely missing. (CLAUDE.md; Phase 1.7, Phase 5 §C4.)
- README "validating webhooks for DAG cycle, RequireUnbound, SlingNotPermitted" — zero handlers registered. (Phase 1 §1.7.)
- README architecture diagram shows `AgentChannel → human approval → TaskGraph` loop — the approval task has a one-way transition and the channel gateway image has no Dockerfile. (Phase 2 §AgentChannel; Phase 3 finding F.)
- README's harness model-routing for Vertex/Bedrock implies it Just Works — but zero of the 7 model-routing paths work end-to-end. (README; Phase 3.4.)

## Recommendation on broader sharing

**Don't share yet — needs the seven Critical fixes above (C1–C7), plus follow-through on tutorial accuracy.**

In three sentences: the value proposition of KARO (declarative agent orchestration on Kubernetes with proper namespace tenancy and gateway delegation) is real, and the *bones* of the implementation are right. But a first-time user following the canonical tutorial will hit `ImagePullBackOff` on the sidecar, then 403 on every MCP call, then a missing model API key, then find that the metrics they're told to monitor don't exist, then find that the team-sharing CRD they're told about doesn't exist — *before* they've completed step 1. That is a much worse failure mode than "this isn't ready yet" because it looks ready until you try to use it.

The good news: the seven Critical fixes are about 2–3 weeks of focused work for one motivated engineer, and after that I'd be willing to recommend KARO to a peer with caveats. The fixes I applied during this review (sandbox enforcement, cycle-check on add_task, sample enum mismatch, CI matrix) address 2 of the 5 README-headline-breaking findings; **the remaining three — RBAC/SA injection, image-ref configurability, model-credential injection — are the right place to start.**

---

## Summary table for the fix plan

Ordered by where I'd start.

| Priority | Item | Status | Effort | Why first |
|---|---|---|---|---|
| 1 | C3 — Model credential injection in `buildPod` | Open | ~2 days | Largest single fix; unblocks every model path; nothing else matters if the agent can't talk to the model |
| 2 | C1 — Agent pod SA + RBAC | Open | ~2 days | Pairs with C3 (the SA is the annotation target for IRSA/WI); unblocks every MCP call |
| 3 | C2 — Sidecar/channel-gateway/loop-trigger image refs | Open | ~1 day | Trivial blocker for tutorial 01 to finish |
| 4 | C5 — Emit the metrics the dashboard already names | Open | ~1 week | Removes the largest README/code discrepancy |
| 5 | C6 — Either ship webhooks OR remove the chart's webhook plumbing | Open | 1 day or 1 week | Removes a deploy footgun |
| 6 | H4 — Eval-gate retry budget | Open | ~half day | Stops a class of silent livelocks |
| 7 | C4 — Stub model provider | Open | ~3 days | Unblocks offline `karo dev up` |
| 8 | H7/H5/H6 — Reconciler correctness fixes (mailbox watch, dedup, RMW race) | Open | ~3 days total | Fixes the worst dispatch races |
| 9 | C7 — TeamBinding CRD + `AgentTeam.requires` | Open | ~1 week | Restores the sharing-model promise |
| 10 | H13 — Tutorial accuracy pass | Open | ~3 days | The thing that turns "frustrating" into "working" |
| 11 | Everything in "Nice-to-haves" | Open | Months | After the above ship |

I'm awaiting your decision on which (if any) of the open items to start implementing on this branch.
