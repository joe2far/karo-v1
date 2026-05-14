# Phase 2 — Regressions and new-code review

Treating everything introduced between pass-1 base (`fb77b6f`) and pass-2 HEAD
(`4eb0ea4`) as a fresh PR. ~4,300 lines added across `internal/`, `api/`,
`cmd/`. Highest-risk files read end-to-end:

- `internal/controller/agentinstance_controller.go` (+257 LOC)
- `internal/controller/dispatcher_controller.go` (+262 LOC)
- `internal/controller/agent_credentials.go` (+207 LOC, new)
- `internal/controller/agent_rbac.go` (+214 LOC, new)
- `internal/controller/teambinding_controller.go` (+178 LOC, new)
- `internal/runtime/tools.go` (+40 LOC)
- `internal/runtime/mem0.go` (+169 LOC, new)
- `internal/metrics/metrics.go` (+195 LOC, new)

Findings are numbered with a `P2-Rxx` prefix and a severity. Each cites a
file:line.

---

## P2-R01. Sidecar tools have no retry-on-conflict — High (lost-update race)

The new sidecar-side tool implementations in `internal/runtime/tools.go`
all follow a `Get → mutate in memory → Update` pattern with **no
RetryOnConflict** wrapper. Affected functions:

- `ackMessage()` — `tools.go:226-252` (mailbox status write)
- `completeTask()` — `tools.go:268-311` (TaskGraph status write)
- `failTask()` — `tools.go:330-351` (TaskGraph status write)
- `addTask()` — `tools.go:374-412` (TaskGraph **spec** write)
- `storeMemory()` — `tools.go:514-532` (MemoryStore spec + status write)

The dispatcher reconciler did this correctly in
`dispatcher_controller.go:431-453` (`retry.RetryOnConflict` with a fresh
Get inside the closure). The sidecar didn't get the memo.

Practical consequences:

- **`completeTask` racing with Dispatcher**: agent completes task-1 (sets
  `Status.TaskStatuses[task-1].Phase = Closed`), Dispatcher concurrently
  bumps `LastDispatchedAt`. One of the two writes is lost — silently.
  Likelihood is low (Dispatcher only runs every 15s and on events) but
  the bug is real and intermittent.
- **`addTask` racing with itself**: two agents in the same team that both
  call `karo_add_task` on the same TaskGraph at the same time can each
  read the same `tg.Spec.Tasks` slice, both append, both write — the
  second write loses. Since `addTask` runs `dag.ValidateNoCycles` on the
  *local* slice before write, both tasks pass cycle validation
  individually, but the combined graph may have a cycle that neither
  saw. Possible to bypass the H1 fix under contention.
- **`storeMemory`** uses a Spec write followed by a Status write
  (`tools.go:521-529`). The author acknowledges the status write is
  "best-effort" (`tools.go:530`), but the spec write itself can race
  with the MemoryStore controller's spec-level updates (annotation
  bookkeeping), and there's no retry.

**Repro pattern to add (Phase 3 test)**: simulate a 409 Conflict on the
first Update via a fake client; current code returns the error; correct
code re-fetches and retries.

**Fix sketch**: wrap each of the five functions' Get-mutate-Update
block in `retry.RetryOnConflict(retry.DefaultRetry, func() error { ... })`.
~30 LOC per call site, mechanical.

---

## P2-R02. 5 dashboard-referenced metrics not emitted — High (silent observability gap)

`charts/karo/templates/{vmrule,grafana-dashboard-cm}.yaml` reference 19
metric names. `internal/metrics/metrics.go` registers 16. The 3 names
missing are histogram buckets:

```
karo_dispatch_latency_seconds_bucket
karo_model_latency_seconds_bucket
karo_task_duration_seconds_bucket
```

plus 2 named metrics not in code at all:

```
karo_taskgraph_completion_percent
karo_taskgraph_tasks_total
```

`internal/metrics/metrics_test.go:34-84` is a hand-typed allowlist that
doesn't include these, so the test passes despite the gap.

Beyond names: `karo_model_requests_total`, `karo_model_errors_total`,
`karo_model_rate_limit_hits_total` are registered but never incremented
anywhere (`grep -nE 'ModelRequestsTotal\\.|ModelErrorsTotal\\.|ModelRateLimitHitsTotal\\.' internal/` returns
nothing). The dashboards that drive the request-rate, error-rate, and
rate-limit panels will show 0 forever — there's no instrumentation in
the sidecar's model-call path because the sidecar doesn't make model
calls (the agent container does, and the agent container is harness
code with no `karo_*` instrumentation).

**Fix sketch**:
- Either remove the five orphaned dashboard panels + the three model-counter declarations, OR
- Add histograms for each of the bucketed names and emit from
  `taskgraph_controller.go` (task duration), `dispatcher_controller.go`
  (dispatch latency), and somewhere in the sidecar/translator (model
  latency).

I add a derived-from-chart test in Phase 3 that fails on the current
state.

---

## P2-R03. AgentInstance doesn't read AgentTeam Unbound — High (sharing model regression)

The C7 fix introduces `AgentTeam.Status.UnsatisfiedRequires` and the
`Unbound` phase. But `agentinstance_controller.go` never reads it —
`resolveEffectiveBindings()` (line 380-460) goes directly to AgentSpec
and falls back to the AgentTeam's `SharedResources` ref by name.
There's no read of `AgentTeam.Status.Phase == "Unbound"` and no read of
`UnsatisfiedRequires`.

Consequence: a user who applies a sample team chart without first
applying the matching TeamBinding will see `AgentTeam.Status.Phase=
Unbound` (correct) but the AgentInstance pod still launches with no
API key. The "fail fast at admission" promise of spec §15 is observation-only.

This is consistent with C6 (no webhook). Closing this gap on the
controller side is small (5-10 LOC: emit a `BindingUnsatisfied` Warning
event, set `AgentInstance.Status.Phase = Blocked`, requeue after 30s).
**Filed as a recommendation, not a regression** — the C7 fix worked as
designed; the design under-delivers vs spec.

---

## P2-R04. Stub provider env vars never honoured by harnesses — High (offline promise broken)

The C4 fix injects `KARO_STUB_PROVIDER=1` and `KARO_STUB_RESPONSE_*` into the
pod env (`agent_credentials.go:117-142`). **No harness reads them.**
`grep -rn 'KARO_STUB' harness/` returns nothing. `bootstrap-claude-code.sh`,
`bootstrap-goose.sh`, etc., all call upstream APIs unconditionally.

So the operator-side gate (ModelConfig validates, lets pod start) works,
but the agent container in the pod will still try to call
`https://api.anthropic.com/...` and fail without an API key. **The
`karo dev up` offline experience promised by the C4 fix is not
delivered.**

**Fix sketch (smallest)**: have each bootstrap script check
`if [ "$KARO_STUB_PROVIDER" = "1" ]; then return the per-task-type
canned response from $KARO_STUB_RESPONSE_<task_type> and skip the model
call; fi`. ~20 lines of bash per harness; six harnesses. Or, simpler:
have the sidecar intercept model calls and return canned responses
itself.

Either way, the CRD-side scaffold is in but no agent-side runtime
honours the contract. Worth flagging in tutorial 00.

---

## P2-R05. Channel-gateway + loop-trigger images have no Dockerfile — Medium (C2 partial)

`Dockerfile` (operator) and `Dockerfile.runtime-mcp` (sidecar) exist and
CI builds them. `Dockerfile.channel-gateway` and `Dockerfile.loop-trigger`
do not exist in the repo. CI doesn't build them
(`.github/workflows/ci.yml:90-111`). The default image refs
(`internal/controller/images.go:15-16`) point at
`ghcr.io/joe2far/karo-{channel-gateway,loop-trigger}:0.4.0-alpha` which
isn't published anywhere.

So:
- AgentChannel approval flow that requires `karo-channel-gateway` →
  `ImagePullBackOff`.
- AgentLoop cron triggers that require `karo-loop-trigger` → same.

This is documented as "v1beta1 work" in `07-all-fixed.md`. It still belongs
in the "what's not ready" list for the verdict.

---

## P2-R06. CRD copies in chart and config drift — Medium

`config/crd/bases/karo.dev_*.yaml` and
`charts/karo/templates/crds/karo.dev_*.yaml` differ for **all 16 CRDs**.
Sample diff (`karo.dev_agentchannels.yaml`):

- chart copy was generated by `controller-gen v0.16.5`
- config copy was generated by `controller-gen v0.15.0`

The chart copy is *missing* enum validations (e.g.
`approvalPolicy.onTimeout` enum, `routing.mode` enum) and missing
`x-kubernetes-validations` rules that the config copy has. Users
who install via Helm get **weaker** CRD validation than users who
`kubectl apply -k config/`.

This is a generated-artifact-sync issue, not a behavioural regression in
the operator binary. But it means CRDs accept invalid `kubectl apply`s on
helm clusters that the same YAML would reject on plain k8s. Easy fix
(`make manifests` + a CI step that diffs `config/crd/bases/` against
`charts/karo/templates/crds/` and fails on drift).

---

## P2-R07. Generated artifacts stale at HEAD — Low (drift, not a behaviour bug)

`make manifests generate` produces a 1,332-line diff (mostly
deepcopy reordering, plus real updates to 8 CRD YAMLs and
`config/rbac/role.yaml`). The chart's RBAC template
(`charts/karo/templates/clusterrole.yaml`) is hand-maintained and grants
the right verbs, so the operator works in practice — but `config/rbac/`
shouldn't be in this state on HEAD. Same `make manifests` + CI
diff-check would catch this.

---

## P2-R08. AgentInstance reconciler complexity — Low (code-smell, not a bug)

`agentinstance_controller.go` grew from ~516 LOC to 701 LOC. `Reconcile()`
delegates to `handleHibernation` (line 88-103) and
`handleContextExhaustion` (line 111-122) and `handleOnDemandStart` (line
265-267), which is good. But the binding-resolution path
(`resolveEffectiveBindings`, line 380-460) is now ~80 LOC of branching
between AgentSpec direct refs and AgentTeam SharedResources fallback,
without unit-test coverage. Phase 3 backlog.

`agentinstance_controller.go:241-244` calls `validateProviderForCredentials`
and only emits a warning event — it doesn't bail. Combined with R03 above
(no Unbound check), if both the model config is invalid AND the team is
unbound, the user gets two warning events and a pod that fails on first
model call. Reasonable design for v0.4.0-alpha; flag.

---

## P2-R09. `_ = err` in storeMemory — Low (deliberate, document it)

`internal/runtime/tools.go:530-532` swallows the Status().Update error
with a comment "Non-fatal: the memory was stored, status update is
best-effort". This is defensible (the user-visible behaviour — memory
stored — succeeded), but it hides a class of bugs from operators
debugging "why does my MemoryStore status memoryCount stay at 0?". A
better pattern: log via the sidecar's stderr, or set a status condition
on next reconcile that includes a `StatusUpdateLagging` reason.

---

## P2-R10. Apply samples — not directly exercised (no kubectl available) — N/A

The review prompt asks to apply each new sample to a kind cluster and
note errors. `kubectl` and `kind` are not installed in this environment.
Static check: `config/samples/teambinding-sample.yaml` and
`config/samples/skill-sample.yaml` (new in this delta) parse as valid
YAML and reference the new CRDs. Field-by-field consistency with the new
CRD bases looks correct on read.

---

## P2-R11. Dev-team flow — not exercised end-to-end (no cluster)

The review prompt asks to re-walk the dev-team flow end-to-end. The four
legs (spec / implement / review / close) each have YAML in
`examples/dev-team/` but no canonical orchestration script and no test in
`test/e2e/`. With no kind cluster available, I can't execute the loop.
Static check:

- `examples/dev-team/07-loop-channel.yaml` includes an `AgentLoop` with
  `event` triggers and an `AgentChannel` with type `slack`.
- The AgentLoop's event triggers now work (H12), but the AgentChannel
  needs the `karo-channel-gateway` image (P2-R05) that doesn't exist.
- So legs 1 + 2 should work; legs 3 (review approval) and 4 (close on
  approval) depend on the channel gateway pod.

The dev-team end-to-end is **not yet a working demo**. This is the
practical blocker for the "ready to share broadly" call in Phase 4.

---

## P2-R12. Helm template lint — not directly exercised (no helm) — N/A

`helm lint` and `helm template charts/karo/` not run because helm isn't
installed. Spot-read the templates:

- `clusterrole.yaml`: hand-rolls `karo.dev/*` `*` plus all the auxiliary
  permissions. Correct.
- `deployment.yaml`: env vars wire image refs through (line 42-48). OK.
  Cert mount conditional on `webhook.enabled` (line 77-89). OK.
- `vmrule.yaml` + `grafana-dashboard-cm.yaml`: reference the 5
  unemitted metric names — see R02.

No template-syntax errors apparent on read.

---

## Summary

| ID | Title | Severity | Real impact |
|----|-------|----------|-------------|
| P2-R01 | Sidecar tools lack retry-on-conflict | High | Silent lost-update under concurrent writes |
| P2-R02 | 5 metrics referenced by dashboards not emitted | High | "No data" panels; observability claim partly fictional |
| P2-R03 | AgentInstance doesn't check team Unbound | High | C7 promise weakened; sharing demo doesn't fail fast |
| P2-R04 | Stub provider env vars not honoured by harnesses | High | `karo dev up` offline promise undelivered |
| P2-R05 | channel-gateway / loop-trigger Dockerfiles missing | Medium | C2 partial; features 9 + 8 still hit ImagePullBackOff |
| P2-R06 | CRD copies in chart vs config differ | Medium | Helm users get weaker validation than kustomize users |
| P2-R07 | Generated artifacts stale at HEAD | Low | `make manifests` dirties tree on first run |
| P2-R08 | AgentInstance reconciler complexity | Low | Code-smell, no test |
| P2-R09 | `_ = err` swallows status update error | Low | Debuggability |
| P2-R10 | Samples not applied to a cluster | N/A | Out-of-env constraint |
| P2-R11 | Dev-team E2E not exercised | N/A | Out-of-env constraint |
| P2-R12 | Helm template not lint'd | N/A | Out-of-env constraint |

R01–R04 are the four that move the verdict. R05 is shared with C2's
partial-credit verdict. R06 + R07 are CI hygiene.
