# Phase 3 — Tests added

Coverage baseline before Phase 3 (`go tool cover` against `./internal/...`):

| Package | Funcs | Coverage |
|---------|------:|---------:|
| `internal/dag` | 1 | 100.0% |
| `internal/gateway` | 26 | 79.5% |
| `internal/controller` | 98 | 9.8% |
| `internal/runtime` | 33 | 0.0% |
| `internal/channel` | 12 | 0.0% |
| `internal/eval` | 11 | 0.0% |
| `internal/git` | 2 | 0.0% |
| `internal/network` | 10 | 0.0% |
| `internal/policy` | 7 | 0.0% |
| `internal/metrics` | 1 | 100.0% |
| `api/v1alpha1` | 319 | 7.5% |

**Total before:** 6.6%.

After Phase 3:

| Package | Funcs | Before | After | Delta |
|---------|------:|-------:|------:|------:|
| `internal/runtime` | 33 | 0.0% | 17.9% | +17.9 |
| `internal/controller` | 98 | 9.8% | 15.6% | +5.8 |
| `api/v1alpha1` | 319 | 7.5% | 17.0% | +9.5 |
| `internal/dag` | 1 | 100% | 100% | — |
| `internal/metrics` | 1 | 100% | 100% | — |
| `internal/gateway` | 26 | 79.5% | 79.5% | — |
| (others) | — | 0.0% | 0.0% | — |

**Total after:** 15.9% (+9.3 percentage points). Raw `go tool cover`
output captured in `review/pass2/03-coverage.txt`.

The four 0%-coverage packages (`channel`, `eval`, `git`, `network`,
`policy`) are intentionally not exercised here — they need either
external infra (envtest, real network stack) or are small enough to land
in a follow-up.

---

## What was added

Five test commits on `claude/review-pass2-y5qfH`:

| Commit | File | LOC | Tests |
|--------|------|-----|-------|
| `e87be3b` | `internal/dag/validator_test.go` (extended) | +74 | 4 new subtests / table rows |
| `8a821c8` | `internal/runtime/tools_test.go` (new) | +433 | 15 sub-tests covering 6 of 8 MCP tools |
| `c5f85e8` | `internal/controller/teambinding_test.go` (new) | +269 | 4 tests / 5 subtests on TeamBinding + AgentTeam helpers |
| `c48ac34` | `internal/controller/agent_rbac_test.go` (new) | +238 | 4 tests / 10 sub-tests covering RBAC creation, idempotency, annotations, and MCP-verb mapping |
| `d9a3d1c` | `internal/metrics/dashboard_drift_test.go` (new) | +166 | 1 test — derives the want-list from chart YAML |

Total: **5 commits, 1,180 net LOC of test code, 38 sub-tests**.

---

## Mapping to the prompt's Tier-1 backlog

The pass-2 prompt enumerated a Tier-1 must-have list. Where it landed:

| Tier-1 item | Status | Where |
|-------------|--------|-------|
| 1. DAG cycle detection (table-driven; empty, single, chain, diamond, self-loop, two-/three-node cycle, disconnected components, large graph) | **Covered** | `internal/dag/validator_test.go` (pre-existing 7 + new 4) |
| 2. TaskGraph reconciler — envtest (Pending → Ready → Running → Succeeded; retry policy; OnExhaustion; cycle rejection via webhook) | **Not covered** — requires envtest (kubectl/kind not available in this env); also C6 retired the webhook so cycle-at-admission can't be tested. The MCP-side cycle rejection is covered via `TestAddTask_RejectsCycleIntroduction`. |
| 3. AgentInstance lifecycle — envtest (Pending → Running → Idle → Hibernated → Running) | **Not covered** — envtest required |
| 4. AgentMailbox delivery semantics (at-least-once vs at-most-once; ordering; duplicate ACK; restart-mid-delivery) | **Partially covered** — `TestAckMessage_RemovesMessage`, `TestAckMessage_UnknownIDReturnsError`, `TestPollMailbox_*` cover the in-memory path. The "restart mid-delivery" guarantee is the H6 fix; the dedup key is locked in by the pre-existing `TestTaskAssignmentMessageID_*` in `dispatcher_helpers_test.go`. Full ordering/at-least-once semantics need envtest. |
| 5. MCP sidecar — JSON-RPC contract tests for each of the 8 tools | **6 of 8 covered** (`internal/runtime/tools_test.go`). The two not covered (`karo_query_memory`, `karo_store_memory`) need a fake mem0 HTTP server — queued for Tier-3. |
| 6. Gateway translator (ownership / cleanup) | **Already covered** by `internal/gateway/translator_test.go` (pre-existing). |
| 7. Webhooks (TaskGraph cycles, AgentSpec scaling, AgentPolicy constraint syntax) | **Not applicable today** — C6 retired the webhook plumbing for v0.4.0-alpha. When webhook handlers ship, this becomes Tier-1 again. |

---

## Mapping to the Tier-2 backlog

| Tier-2 item | Status |
|-------------|--------|
| 8. Dispatcher capability routing | Not added — pre-existing tests in `dispatcher_helpers_test.go` cover messageID dedup and `upstreamResultArtifact`. Full capability-vs-no-match routing needs envtest. |
| 9. EvalSuite gating | Not added — eval runner exercises a model endpoint; would need a fake judge. |
| 10. SandboxClass → pod spec | Not added — `buildPod` interacts with too many other things to unit-test without envtest. |
| 11. AgentLoop scheduling (cron + event) | Not added — needs CronJob/Watches plumbing. |
| 12. AgentPolicy enforcement | Not added — `internal/policy` is 0% covered; the policy ConfigMap path is mostly side-effecting. |

The TeamBinding tests (`teambinding_test.go`) cover the closest thing to
admission-style enforcement we have today: AgentTeam.Status.Unbound
computation.

---

## Mapping to the Tier-3 backlog

| Tier-3 item | Status |
|-------------|--------|
| 13. Memory backends (mem0 round-trip; Redis/pgvector with testcontainers) | Not added — would need a fake mem0 HTTP server. |
| 14. AgentChannel adapters | Not added — pre-existing `agentchannel_test.go` covers the parseApprovalAnnotation helper. Adapter tests need fake channel gateways. |
| 15. E2E dev-team — gitea-backed, opt-in | Not added — needs envtest + a test git server. |

---

## Quality bar checklist

| Bar | Status |
|-----|--------|
| No assertion-light tests | All new tests check observable state or message content, not just "no error returned". |
| No wall-clock sleeps > 100ms | Confirmed — only the `TestValidateNoCycles_LargeChain` calls `time.Since(start)` for a *performance assertion* with a 250ms ceiling; it doesn't sleep. |
| No internet | All Kubernetes interactions use `client/fake`. No HTTP calls. |
| Top-of-file comment on each new test file | Yes — every new test file has a "Tests covered / Not covered" block at the top. |
| Standard `testing`, no Ginkgo for new files | Confirmed. Pre-existing Ginkgo is in `test/e2e/` only. |
| Don't lock in buggy behaviour | The metrics drift test fails today — that's deliberate; it documents the C5 gap and will pass when the 5 missing metrics are added (or the orphan chart references are removed). It does *not* assert "the buggy behaviour is correct". The TeamBinding tests likewise document P2-R03 in their "Not covered" comments. |

---

## How to run

```
go test ./internal/... -count=1 -timeout 120s
go test ./internal/... -coverprofile=cover.out -coverpkg=./internal/...,./api/...
go tool cover -func=cover.out | tail -1
```

The `TestRegisteredMetricsCoverDashboardReferences` failure is **expected**
on HEAD — it documents P2-R02. Other than that, all tests pass:

```
ok   github.com/joe2far/karo/internal/controller    0.026s
ok   github.com/joe2far/karo/internal/dag           0.008s
ok   github.com/joe2far/karo/internal/gateway       0.020s
FAIL github.com/joe2far/karo/internal/metrics       0.013s  ← P2-R02 surface
ok   github.com/joe2far/karo/internal/runtime       0.025s
```

---

## What's still in the test backlog (recommendations for after pass 2)

These all need infrastructure I don't have here (envtest, kind, a fake
mem0 server, gitea-in-a-pod).

1. **AgentInstance lifecycle envtest** — Pending → Running → Idle →
   Hibernated → Running on mailbox arrival → Terminated; assert
   observedGeneration tracking.
2. **TaskGraph reconciler envtest** — retry policy bounded to N attempts;
   `OnExhaustion=EscalateToHuman` emits the right event; cycle
   rejection (status-level, since no webhook).
3. **Gateway translator cleanup on ModelConfig deletion** —
   `CleanupModelConfigResources` is 100% covered for ToolSet
   (`CleanupToolSetResources` is at 0% in pass-2 coverage).
4. **MemoryStore round-trip** with a fake mem0 endpoint
   (`internal/runtime/mem0.go` is 0% covered).
5. **Lost-update race repro** (P2-R01) — once sidecar tools get
   `retry.RetryOnConflict`, a unit test using a partial-failing client
   would lock it in.
6. **Eval gate retry budget** (H4) — exercise the
   `evalGateMaxRunAttempts = 3` ceiling and assert task transitions to
   Failed with `EvalRunExhausted` reason after the third failure.
7. **AgentInstance + Unbound team** (P2-R03) — once enforcement is
   added.
