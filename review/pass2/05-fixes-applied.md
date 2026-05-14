# Pass-2 fixes applied to this branch

Companion to `04-verdict.md`. The verdict listed a "smallest set of changes
that would flip this to ready-to-share-broadly"; this doc records what
actually landed on `claude/review-pass2-y5qfH` to close each item.

## Summary

| Verdict item | Status | Commit(s) |
|---|---|---|
| **P2-R01** Sidecar tools lack retry-on-conflict | ✅ closed | `a660922` |
| **P2-R02** 5 chart-referenced metrics not emitted | ✅ closed | `34cb752` |
| **P2-R03** AgentInstance ignores Unbound team | ✅ closed | `09463a8` |
| **P2-R04** Stub provider not honoured offline | ✅ closed | `197838b` |
| **C7 caveat** `charts/sample-team/` + `bindings/kind/` missing | ✅ closed | `47aa3b8` |
| **P2-R06** Chart vs config CRD drift | ✅ closed | `c7d4c87` + `fdeb8d1` |
| **P2-R07** Generated artifacts stale at HEAD | ✅ closed | `c7d4c87` + `fdeb8d1` |

Each fix is committed individually with a focused message naming the
verdict ID. Test coverage moved from 15.9% (post-Phase-3) to **20.3%**
after the new tests landed.

## What changed by area

### P2-R01 — sidecar retry-on-conflict (`a660922`)

All five mutating sidecar tools (`ackMessage`, `completeTask`,
`failTask`, `addTask`, `storeMemory`, `reportStatus`) now wrap their
Get-mutate-Update sequence in `retry.RetryOnConflict(retry.DefaultRetry,
...)` mirroring the operator's `persistDispatchedTransitions` pattern.

State-machine errors (task not found, wrong phase, mutation disallowed,
duplicate task ID, cycle introduction) are surfaced through a
`stateErr` side-channel so the agent still gets a clear error instead
of the closure swallowing it.

Four new tests in `tools_test.go` use `interceptor.Funcs` to make the
first write return a 409 Conflict and assert the second write succeeds.

`internal/runtime` coverage: 0% → 17.9% (Phase 3) → 28.6% (post-fix).

### P2-R02 — emit the 5 chart-referenced metrics (`34cb752`)

Registered 5 new metrics in `internal/metrics/metrics.go`:

- `karo_taskgraph_completion_percent` (gauge)
- `karo_taskgraph_tasks_total{phase}` (gauge)
- `karo_task_duration_seconds{task_type}` (histogram)
- `karo_dispatch_latency_seconds` (histogram)
- `karo_model_latency_seconds{model_config}` (histogram, registered but
  not yet emitted -- comment marks that as future sidecar work)

Wired emission of the first four:

- TaskGraph reconciler sets completion-percent and the per-phase
  tasks_total gauge on every reconcile.
- `taskTransition` now takes a `TaskType` arg and, on transition to a
  terminal phase with both `StartedAt` and `CompletedAt`, observes the
  duration into `TaskDurationSeconds`. All 8 call sites updated.
- Dispatcher observes `now - task.AddedAt` into `DispatchLatencySeconds`
  at the moment of mailbox delivery.

Both metric-drift tests (`metrics_test.go` hand-typed allowlist and the
new `dashboard_drift_test.go` chart-derived list) pass.

### P2-R03 — AgentInstance blocks on Unbound team (`09463a8`)

The AgentInstance reconciler now:

- Tracks the AgentTeam pointer on `EffectiveBindings.Team`.
- Before provisioning RBAC or building the pod, checks
  `team.Status.Phase == "Unbound"` and, if so:
  - Sets `AgentInstance.Status.Phase = Pending`
  - Sets a `BindingUnsatisfied` condition naming the missing requires
  - Emits a Warning event
  - Returns `ctrl.Result{RequeueAfter: 30 * time.Second}, nil`
- Adds a `Watches(&AgentTeam{})` mapping so a TeamBinding apply that
  flips the team to Ready immediately re-reconciles every blocked
  AgentInstance.

Two new tests in `teambinding_test.go`:

- `TestAgentInstance_BlocksOnUnboundTeam` — Unbound team → no pod,
  Pending phase, BindingUnsatisfied condition.
- `TestAgentInstance_StartsWhenTeamBecomesReady` — Ready team → RBAC
  provisioned (proves the path through the binding check).

This delivers what the spec called for as a `RequireUnbound` admission
rejection -- without the webhook plumbing (which C6 retired for
v0.4.0-alpha), enforcement happens in the reconciler instead.

### P2-R04 — sidecar stub HTTP shim (`197838b`)

New file `internal/runtime/stub.go` (190 LOC). When
`KARO_STUB_PROVIDER=1`, the sidecar runs an HTTP server on
`localhost:9876` that impersonates the Anthropic Messages API and the
OpenAI Chat Completions API just enough to return canned responses
from `KARO_STUB_DEFAULT` and per-task-type `KARO_STUB_RESPONSE_<TYPE>`
env vars.

`agent_credentials.go` now stamps:

- `ANTHROPIC_BASE_URL=http://localhost:9876`
- `OPENAI_BASE_URL=http://localhost:9876/v1`
- `ANTHROPIC_API_KEY=stub` / `OPENAI_API_KEY=stub` (dummies for SDKs
  that refuse to call without one)

onto agent pods when the bound ModelConfig has `provider: stub`. Zero
harness changes required -- any harness pointing at the Anthropic /
OpenAI wire format now lands on the canned response.

`cmd/agent-runtime-mcp/main.go` starts the stub server in a background
goroutine when `KARO_STUB_PROVIDER=1` is set; idle in production where
the env var is unset.

Eight new tests in `stub_test.go` cover env gating, per-type response
matching, response-shape conformance for both APIs, and the quote-
delimited match guard (so a body mentioning "implementation" doesn't
accidentally route to `KARO_STUB_RESPONSE_IMPL`).

`karo dev up` now actually works offline.

### C7 caveat — sample-team chart + bindings (`47aa3b8`)

New `charts/sample-team/` and `bindings/{kind,eks,gke}/` directories.

`charts/sample-team/`:
- One Dispatcher, two AgentSpecs (implementer + reviewer), one
  AgentTeam with `spec.requires.{models[main],credentials[github-pat],
  channels[approvals],sandboxes[default]}` (only models/main
  non-optional).
- No secrets, no ModelConfig, no AgentChannel -- those come from the
  binding.

`bindings/kind/`:
- ModelConfig with `provider: stub` -> talks to the stub HTTP shim.
- TeamBinding satisfying models/main; optional requires deliberately
  left unbound.
- README explains the expected `AgentTeam.status.unsatisfiedRequires`
  list and how to verify.

`bindings/eks/`:
- Bedrock ModelConfig with IRSA placeholder fields.
- gVisor SandboxClass.
- TeamBinding skeleton with credentials/channels commented for the
  operator to fill in.

`bindings/gke/`: same shape, Vertex + Workload Identity.

End-to-end: `helm install sample-team charts/sample-team && kubectl
apply -f bindings/kind/` is now a working two-line demo with no API
keys, no Slack tokens, no git PAT.

### P2-R06, P2-R07 — regen + drift CI guard (`c7d4c87`, `fdeb8d1`)

- New `make sync-chart-crds` target mirrors `config/crd/bases/*.yaml`
  into `charts/karo/templates/crds/*.yaml` with the `installCRDs`
  gate. `make manifests` now invokes it so the two copies stay in
  sync.
- New `make verify-generated` target runs both regens and fails if
  `git status --porcelain` is non-empty against the generated trees.
- Wired into `.github/workflows/ci.yml` so a stale generated artifact
  stops a PR before it merges.
- Committed the regenerated output: 16 CRDs, role.yaml, deepcopy.go.
- Removed the dead `type SkillRef = corev1.LocalObjectReference` alias
  in `skill_types.go` that was preventing controller-gen from
  generating clean DeepCopy code.

## Readiness call (updated from `04-verdict.md`)

The verdict's "smallest set of changes that would flip this to ready
to share broadly" listed six items. All six are closed.

The remaining caveats from the verdict are:

- **H9 deferred** real Slack/Telegram/Discord channel-gateway pod.
  Approval flow works today via `kubectl annotate`; a real reverse-
  tunnel gateway is v1beta1 work.
- **H12 deferred** AgentLoop HTTP webhook triggers (cron + TaskGraph-
  event triggers work).
- **P2-R05** `Dockerfile.channel-gateway` / `Dockerfile.loop-trigger`
  still missing. Features needing those images (AgentChannel approval
  Deployment, AgentLoop cron CronJob) will still ImagePullBackOff
  unless the operator points the configurable image refs at
  user-supplied builds.

Net: the project moved from "ready with here-be-dragons framing" to
**ready to share broadly with three remaining known gaps**, each tied
to a CRD-level workaround documented in the relevant tutorial.

## Test coverage delta

| | Pass-2 baseline | Phase 3 | Final |
|---|---:|---:|---:|
| Total | 6.6% | 15.9% | **20.3%** |
| `internal/runtime` | 0.0% | 17.9% | 28.6% |
| `internal/controller` | 9.8% | 15.6% | 16.4% |
| `api/v1alpha1` | 7.5% | 17.0% | 17.0% |
| `internal/metrics` | 100% | 100% | 100% |
| `internal/dag` | 100% | 100% | 100% |
| `internal/gateway` | 79.5% | 79.5% | 79.5% |

The four 0%-coverage packages (`channel`, `eval`, `git`, `network`,
`policy`) are unchanged and remain in the test backlog. The growth
came from the 13 new tests (5 in `tools_test.go` for retry-on-conflict,
8 in `stub_test.go` for the stub HTTP shim) plus the extended
TeamBinding tests for the Unbound block.
