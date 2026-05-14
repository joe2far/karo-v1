# Phase 4 — Updated verdict

## 1. Movement since pass 1

Concrete:

- **All 7 Critical findings (C1–C7) and 13 High findings (H1–H13) from
  pass 1 have a matching commit** since `fb77b6f`. Zero pass-1 items
  have no matching commit. Coverage is full but quality varies — see §2.
- **Toolchain went from broken to clean.** `golangci-lint` now runs (v2
  config migration in `c69bd98`); `go test ./internal/...` no longer
  drops most packages to "no test files".
- **Unit-test coverage: 6.6% → 15.9%** (+9.3 pp) after Phase 3,
  with the biggest gains in `internal/runtime` (0 → 17.9%) and
  `internal/controller` (9.8 → 15.6%). 38 new sub-tests across 5 files;
  detail in `03-test-plan.md`.
- **Two correctness fixes in core reconcilers landed in the H-series**:
  Dispatcher now retries-on-conflict instead of read-modify-write
  (H6, `b724006`); message dedup is deterministic with retry-aware IDs
  (H5, `e216b11`).
- **The CRD set grew from 14 to 16** with the addition of `TeamBinding`
  (C7, `630dbc5`) and `Skill` (N2, `4634e30`).
- **`karo` is now a real Go binary**, not just a bash script (N1,
  `f8e581e`), with a `karo doctor` smoke-test subcommand (N7).

What I'd cite as the cleanest pieces of new work: `agent_rbac.go` (C1)
and the Dispatcher's `persistDispatchedTransitions` (H6). Both follow
idiomatic controller-runtime patterns and are easy to reason about.

## 2. What's still open

### Still-real gaps (mostly because the spec is broader than v0.4.0-alpha can be)

| ID | Title | Verdict |
|----|-------|---------|
| C4 caveat | Stub provider env vars not honoured by harnesses | 🟡 Operator side done; agent side absent. `karo dev up` offline still hits real model APIs. |
| C5 caveat | 5 dashboard-referenced metrics never emitted | 🟡 Test locked in (`dashboard_drift_test.go`); will fail until either the metrics ship or the chart references are pruned. |
| C7 caveat | TeamBinding enforcement is observation-only | 🟡 AgentTeam reports `Unbound` correctly; AgentInstance creation does not check it and does not surface a `BindingUnsatisfied` condition. The spec's webhook-driven `RequireUnbound` rejection is deferred with C6. |
| C7 caveat | `charts/sample-team/` + `bindings/kind/` don't exist | 🟡 The CLAUDE.md demo path has no canonical example to point at. Examples in `examples/` don't use `requires:` or `fromTeam:`. |
| C7 caveat | `fromTeam: <logical>` resolution is not implemented anywhere | 🟡 Even with a working TeamBinding, an AgentSpec authored with logical names against a team's `spec.requires` won't resolve at AgentInstance creation. |
| P2-R01 | Sidecar tool implementations have no retry-on-conflict | 🟠 New code; under concurrent writes, `completeTask`, `failTask`, `addTask`, `ackMessage`, `storeMemory` can silently lose updates. Dispatcher does it right (H6) — sidecar needs the same pattern. |
| P2-R05 | `Dockerfile.channel-gateway` / `Dockerfile.loop-trigger` missing | 🟡 Image refs configurable (C2) but no Dockerfile in repo and CI doesn't build the images. AgentChannel approval flow + AgentLoop cron triggers still `ImagePullBackOff`. |
| P2-R06 | CRD YAMLs in `config/crd/bases/` and `charts/karo/templates/crds/` are out of sync | 🟠 Chart's copy is missing some enum validations and `x-kubernetes-validations` rules. Helm users get weaker admission validation than kustomize users. |
| P2-R07 | Generated artifacts stale at HEAD | 🟢 `make manifests generate` dirties 10 files. Cosmetic-leaning but adds CI hygiene work. |
| H9 deferred | Real Slack/Telegram channel-gateway pod | 🟡 Approval flow works via `kubectl annotate`. No clicking-through-Slack experience yet — documented. |
| H12 deferred | AgentLoop HTTP webhook triggers | 🟡 Cron + TaskGraph-event triggers work. Generic webhook ingress is v1beta1 — documented. |

### Smaller hygiene items (Low-severity, not blocking)

- P2-R09 `_ = err` in storeMemory status write
- P2-R08 AgentInstance reconciler grew to 700 LOC without an envtest

## 3. Remaining test gaps

The Tier-1 backlog from the pass-2 prompt was 7 items. After Phase 3:

- ✅ DAG cycle detection (table + new edge cases)
- 🟠 TaskGraph reconciler envtest — **not added** (no kubectl/kind)
- 🟠 AgentInstance lifecycle envtest — **not added**
- 🟡 AgentMailbox semantics — **partial** (in-memory paths covered;
  at-least-once / restart guarantees need envtest)
- 🟡 MCP sidecar contract — **6 of 8 tools covered** (memory tools need
  a fake mem0 endpoint)
- ✅ Gateway translator (pre-existing)
- 🟠 Webhook tests — **not applicable** (C6 retired the plumbing)

The "gateway translator cleanup on ToolSet deletion" path is at 0%
coverage and would be a quick win.

## 4. Honest readiness call

**Ready to share with a "v0.4.0-alpha, here be dragons" framing — not
ready to share broadly.**

What's solid enough to demo if a peer asks:

- The CRD model and reconciliation flow for the operator-side primitives:
  ModelConfig, ToolSet, SandboxClass, AgentSpec, AgentMailbox,
  AgentInstance, TaskGraph, Dispatcher, AgentTeam, AgentPolicy,
  EvalSuite, Skill, TeamBinding. All 16 CRDs deploy, status reflects
  reality, and the spec/status split is honoured.
- The agentgateway.dev translator subsystem.
- The H-series correctness fixes around dispatch (dedup, RMW guard,
  mailbox watch).
- The C1+C3 model-credential injection chain (a real differentiator).

What's not yet honest to ship without caveats:

1. **`karo dev up` doesn't work offline.** The stub provider is wired on
   the operator side, but no harness honours `KARO_STUB_PROVIDER`. The
   demo will fail at the first model call without API keys.
2. **Anyone observing via the chart's Grafana dashboard sees 5 panels
   permanently in "No data".** The metrics drift test in
   `internal/metrics/dashboard_drift_test.go` fails today and names
   exactly which ones.
3. **The sharing model is half-built.** The TeamBinding CRD ships and
   reports Unbound, but AgentInstance creation doesn't fail fast on
   Unbound teams and no `fromTeam:` resolution exists, so the headline
   "publish a team chart with no secrets" workflow won't actually round-
   trip end-to-end.
4. **The dev-team demo isn't reproducible end-to-end** — AgentChannel
   approval flow needs the `karo-channel-gateway` image, which has no
   Dockerfile.
5. **Five new sidecar tools (`completeTask`, `failTask`, `addTask`,
   `ackMessage`, `storeMemory`) are vulnerable to silent lost-update
   races** under concurrent writes.

### The smallest set of changes that flips this to "ready to share broadly"

These are the items I would ask for before recommending the project to
someone who isn't already invested:

1. **Wrap the 5 sidecar tools in `retry.RetryOnConflict`** (P2-R01;
   pattern lifted from `dispatcher_controller.go:431-453`). ~30 LOC per
   call site. Mechanical.
2. **Either ship the 5 missing metrics or prune the 5 orphan chart
   references** (P2-R02 / C5 caveat). The drift test guides this.
3. **Make the stub provider end-to-end work**: either intercept model
   calls in the sidecar when `KARO_STUB_PROVIDER=1`, or add a stub-mode
   branch in each of the 6 harnesses (P2-R04 / C4 caveat). The sidecar-
   side intercept is the cheaper option (~150 LOC, one place).
4. **Add a controller-level `BindingUnsatisfied` block in AgentInstance**
   that requeues with `Status.Phase=Blocked` when
   `AgentTeam.Status.Phase=Unbound` (P2-R03 / C7 caveat). ~30 LOC.
5. **Ship `charts/sample-team/` + `bindings/kind/`** so `karo dev up`
   has the documented canonical example (C7 caveat). YAML only.
6. **Add a CI step that runs `make manifests generate` and fails on
   drift, and that diffs `config/crd/bases/` vs
   `charts/karo/templates/crds/`** (P2-R06 + P2-R07).

That's roughly a week of focused work — concretely scoped, no architectural
surprises. After that I'd be willing to say "go run KARO" to a peer.

## 5. Three things I'd most want a second reviewer to look at

1. **`internal/runtime/tools.go` lines 226-419 vs.
   `internal/controller/dispatcher_controller.go:431-453`.** The
   dispatcher has the right pattern; the sidecar doesn't. A
   second pair of eyes might find a reason the sidecar is exempt from
   conflict semantics that I missed; if not, this is a real bug class.

2. **`internal/controller/agentinstance_controller.go:220-280`.** The
   binding-resolution and RBAC-provisioning path now branches between
   AgentSpec direct refs and AgentTeam SharedResources. It also doesn't
   read `AgentTeam.Status.Phase` to bail out on Unbound. A reviewer
   would either confirm the design choice or find a cleaner way to
   surface admission-style failures without a webhook.

3. **The spec/code/chart drift in
   `charts/karo/templates/crds/karo.dev_*.yaml` vs `config/crd/bases/`
   vs the kubebuilder markers in `api/v1alpha1/*_types.go`.** Three
   sources of truth for the same CRDs, and they're already 16 files out
   of sync. A reviewer who's lived with controller-runtime can probably
   collapse this to one canonical source plus a CI lint.
