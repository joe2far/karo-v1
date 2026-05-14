# Phase 0 — Delta against pass 1

Reviewer environment: `linux`, `go 1.22`, `golangci-lint v2.5.0`. `kubectl`,
`kind`, `docker`, and `helm` are **not** installed in this environment — so
anything that demands a live cluster is out of scope of the static review and
will be called out.

Pass-1 base commit (before any review work landed):
`fb77b6f` (`Fix MemoryStore inmemory backend; surface AgentLoop trigger gaps`).
Pass-2 HEAD: `4eb0ea4` (the merged pass-1 PR `claude/karo-end-to-end-review-UmIo2`).
~54 commits, ~4,300 lines added, ~200 deleted across `internal/`, `api/`, `cmd/`.

---

## 1. Findings table (extracted from `review/05-verdict.md` and `review/01-architecture.md`)

| ID | Finding (one line) | Severity | Source in pass 1 |
|----|--------------------|----------|------------------|
| C1 | Agent pods have no `karo.dev/*` RBAC; sidecar gets 403 on first `karo_poll_mailbox` | Critical | 05-verdict.md §C1 |
| C2 | Sidecar/channel-gateway/loop-trigger image refs hardcoded to a `ghcr.io/karo-dev/` org that does not host them | Critical | 05-verdict.md §C2 |
| C3 | Model API credentials never injected into agent pod env (0 of 7 model paths worked) | Critical | 05-verdict.md §C3 |
| C4 | Stub model provider missing (`karo dev up` cannot work offline; namespace gate annotation missing) | Critical | 05-verdict.md §C4 |
| C5 | Observability is fiction — 0 custom Prometheus metrics; VMRule + dashboard reference non-existent names | Critical | 05-verdict.md §C5 |
| C6 | Webhook server constructed with zero handlers; chart defaults `webhook.enabled: true` with no cert template | Critical | 05-verdict.md §C6 |
| C7 | `TeamBinding` CRD missing entirely; `AgentTeam.spec.requires` missing; sharing model unbuildable | Critical | 05-verdict.md §C7 |
| H1 | `karo_add_task` does not validate DAG cycles | High → fixed pre-pass-2 | 05-verdict.md §H1 (`70e2a5b`) |
| H2 | SandboxClass enforcement was dead code (RuntimeClassName, label) | High → fixed pre-pass-2 | 05-verdict.md §H2 (`c51dc5a`) |
| H3 | `agentmailbox-sample.yaml` used an enum value not in CRD | High → fixed pre-pass-2 | 05-verdict.md §H3 (`83a623b`) |
| H4 | Eval-gate runner errors livelock the task (no retry budget, no escalation) | High | 05-verdict.md §H4 |
| H5 | Dispatcher message delivery not idempotent on retry (UnixNano() in message ID) | High | 05-verdict.md §H5 |
| H6 | Dispatcher read-modify-write race on TaskGraph status | High | 05-verdict.md §H6 |
| H7 | AgentInstance doesn't watch AgentMailbox; wake path single-source | High | 05-verdict.md §H7 |
| H8 | CI matrix didn't build new harnesses | High → fixed pre-pass-2 | 05-verdict.md §H8 |
| H9 | AgentChannel approval flow never resolves (no callback path) | High | 05-verdict.md §H9 |
| H10 | `mode: llm-route` Dispatcher is a no-op | High | 05-verdict.md §H10 |
| H11 | Reviewer can't see implementer's `resultArtifactRef` in TaskAssignedPayload | High | 05-verdict.md §H11 |
| H12 | AgentLoop `event` and `webhook` triggers are no-ops | High | 05-verdict.md §H12 |
| H13 | Tutorials describe behaviours the code can't yet do | High | 05-verdict.md §H13 |
| N1 | No Go `karo` CLI binary (only bash) | Nice-to-have | 05-verdict.md §N1 |
| N2 | No `Skill` CRD | Nice-to-have | 05-verdict.md §N2 |
| N3 | No `harness/local-cli/` proxy | Nice-to-have | 05-verdict.md §N3 |
| N4 | `karo_query_memory` is annotation-based; mem0/Redis/pgvector unwired | Nice-to-have | 05-verdict.md §N4 |
| N5 | AgentPolicy/EvalSuite/MemoryStore finalizers don't clean compiled ConfigMaps | Nice-to-have | 05-verdict.md §N5 |
| N6 | No scale/multi-tenancy benchmark | Nice-to-have | 05-verdict.md §N6 |
| N7 | No `karo doctor` smoke-test command | Nice-to-have | 05-verdict.md §N7 |
| N8 | Missing `+kubebuilder:storageversion` markers | Nice-to-have | 05-verdict.md §N8 |
| N9 | `golangci-lint` v2 incompatibility | Nice-to-have | 05-verdict.md §N9 |

Pass-1-derived load-bearing observations from `01-architecture.md`,
`02-completeness.md`, and `03-skills-and-coding-agents.md` that don't have a
dedicated ID but are checked in Phase 1 / 2:

- A1. Spec-vs-CRD enum drift (ModelConfig provider, MemoryStore backend, AgentMailbox delivery)
- A2. Mailbox naming inconsistent between AgentTeam / Dispatcher / AgentInstance
- A3. Sidecar image hardcoded to a registry path nobody publishes
- A4. Dev-team example doesn't run end-to-end
- A5. Helm install with defaults blocks on missing webhook cert

---

## 2. Commits since pass 1, grouped by area

(54 commits visible via `git log --since="2026-05-13"`; 10 are merge/review-doc.)

### Critical fixes (the 7 C-items)
- `842d56f` — **C2** configurable image refs (sidecar, channel-gateway, loop-trigger)
- `56df618` — **C1** per-AgentSpec ServiceAccount + Role + RoleBinding
- `9734e5c` — **C3** model credential injection by provider
- `eb0d912` — **C4** stub model provider
- `7252dfc` — **C5** `karo_*` Prometheus metrics
- `ff52f63` — **C6** retire dead webhook plumbing
- `630dbc5` — **C7** TeamBinding CRD + AgentTeam.requires

### High-priority fixes (H1–H13)
- `70e2a5b` — H1 `karo_add_task` cycle bypass (pre-pass-2 batch)
- `c51dc5a` — H2 SandboxClass enforcement (pre-pass-2 batch)
- `83a623b` — H3 + H8 sample enum + CI harnesses (pre-pass-2 batch)
- `0de5b1b` — H4 eval-gate runner retry budget + escalation
- `e216b11` — H5 message dedup + H11 priorResultArtifactRef
- `b724006` — H6 TaskGraph status RMW guard in Dispatcher
- `149a288` — H7 AgentInstance watches AgentMailbox
- `45e6f42` — H9 AgentChannel approval resolution path
- `e43b71c` — H10 llm-route routed through capability fallback (stubbed cleanly)
- `d4d7ab1` — H12 AgentLoop TaskGraph-event triggers
- `b47159c` — H13 tutorial accuracy pass

### Nice-to-haves (N1–N9)
- `f8e581e` — N1 Go karo CLI binary
- `4634e30` — N2 Skill CRD
- `a483929` — N3 (design note) + N4 (mem0) + N5 (real finalizers) + N6 (bench) + N7 (`karo doctor`) + N8 (storageversion) + N9 (golangci-lint v2)
- `c69bd98` — N9 CI migration + 22 lint fixes

### Drift fixes
- `b52c609` — mailbox naming alignment (A2)
- `6d25a14` — enum reconciliation (A1)

### Tutorial / doc-only
- `ccf5090`, `e35c599`, `b47159c`, `f8d250e`

---

## 3. Cross-reference: each pass-1 finding → commit

| Finding | Status from pass-1 review | Matching commit(s) |
|---------|--------------------------|--------------------|
| C1 | Open | `56df618` Addressed |
| C2 | Open | `842d56f` Addressed |
| C3 | Open | `9734e5c` Addressed |
| C4 | Open | `eb0d912` Addressed |
| C5 | Open | `7252dfc` Addressed |
| C6 | Open | `ff52f63` Addressed |
| C7 | Open | `630dbc5` Addressed |
| H1 | Fixed pre-pass-2 | `70e2a5b` (already verified pass 1) |
| H2 | Fixed pre-pass-2 | `c51dc5a` (already verified pass 1) |
| H3 | Fixed pre-pass-2 | `83a623b` (already verified pass 1) |
| H4 | Open | `0de5b1b` Addressed |
| H5 | Open | `e216b11` Addressed |
| H6 | Open | `b724006` Addressed |
| H7 | Open | `149a288` Addressed |
| H8 | Fixed pre-pass-2 | `83a623b` (already verified pass 1) |
| H9 | Open | `45e6f42` Partially addressed (CRD-level callback, no real Slack gateway yet — by design) |
| H10 | Open | `e43b71c` Addressed (chose remove-from-enum-now path) |
| H11 | Open | `e216b11` Addressed |
| H12 | Open | `d4d7ab1` Partially addressed (cron + TaskGraph event triggers; HTTP webhook deferred) |
| H13 | Open | `b47159c` Addressed |
| N1 | Nice-to-have | `f8e581e` Addressed |
| N2 | Nice-to-have | `4634e30` Addressed |
| N3 | Nice-to-have | `a483929` Partially addressed (design note only — no working harness) |
| N4 | Nice-to-have | `a483929` Partially addressed (mem0 only; Redis/pgvector deferred) |
| N5 | Nice-to-have | `a483929` Addressed |
| N6 | Nice-to-have | `a483929` Addressed |
| N7 | Nice-to-have | `a483929` Addressed |
| N8 | Nice-to-have | `a483929` Addressed |
| N9 | Nice-to-have | `c69bd98` (lint v2 migration) + `a483929` Addressed |

**0 of 30 findings has no matching commit.** Every pass-1 finding is addressed
in code or explicitly deferred with a rationale (e.g. real Slack channel
gateway, HTTP webhook trigger). That clears the >20% no-match threshold the
review prompt called out — the rest of the review proceeds from a clean
baseline.

---

## 4. Toolchain re-check (pass-2 environment)

Captured in `review/pass2/00-build.log`, `00-vet.log`, `00-lint.log`, `00-test.log`.

| Check | Pass 1 | Pass 2 | Delta |
|-------|--------|--------|-------|
| `go build ./...` | ✅ exit 0 | ✅ exit 0 | unchanged |
| `go vet ./...` | ✅ exit 0 | ✅ exit 0 | unchanged |
| `golangci-lint run` | ❌ exit 3 — v2 config error | ✅ exit 0 — clean | **fixed (`c69bd98`)** |
| `go test ./... -count=1` | only `internal/gateway` had tests (1 pkg) | 4 packages with passing tests (`internal/controller`, `internal/dag`, `internal/gateway`, `internal/metrics`), e2e still fails because `kubectl` missing | new unit tests added; e2e gap pre-existing |

`go test ./...` non-e2e packages: **all pass** (`./internal/controller`,
`./internal/dag`, `./internal/gateway`, `./internal/metrics`). e2e still
requires kubectl, same as pass 1.

---

## 5. CRD / generated artifact drift

Ran `make manifests generate` against HEAD. **`git status` afterwards: dirty.**

```
 M api/v1alpha1/zz_generated.deepcopy.go
 M config/crd/bases/karo.dev_agentmailboxes.yaml
 M config/crd/bases/karo.dev_agentspecs.yaml
 M config/crd/bases/karo.dev_agentteams.yaml
 M config/crd/bases/karo.dev_memorystores.yaml
 M config/crd/bases/karo.dev_modelconfigs.yaml
 M config/crd/bases/karo.dev_skills.yaml
 M config/crd/bases/karo.dev_taskgraphs.yaml
 M config/crd/bases/karo.dev_teambindings.yaml
 M config/rbac/role.yaml
```

Net: **10 files dirty, 1,332 insertions, 732 deletions** (mostly reordering
in `zz_generated.deepcopy.go` plus genuine kubebuilder-marker drift in 8
CRD YAMLs and missing rules in `config/rbac/role.yaml`).

This is a **finding** (P2-Drift-1). The deployed Helm chart's
`charts/karo/templates/clusterrole.yaml` grants `karo.dev/*` `*` + serviceaccounts
+ namespaces by hand — so the *chart* works, but `config/rbac/role.yaml` and
the CRD bases are stale relative to current `+kubebuilder` markers. Anyone
running `kubectl apply -k config/` (the kustomize path the README hints at)
will get a slightly off RBAC and an out-of-date CRD bundle.

The deepcopy regen is mostly cosmetic (reordering); the CRD-base diffs
include real semantic changes (Skill, TeamBinding, ModelConfig provider
enum, AgentMailbox delivery enum) that should be checked in.

> **Repro**: `make manifests generate && git status --short`. Revert before
> proceeding with the rest of the review (`git checkout -- api/ config/`).

---

## 6. Headline conclusion of Phase 0

Every C/H finding from pass 1 has at least one matching commit. Toolchain
went from "lint broken, tests basically don't exist" to "lint clean, four
test packages green". Generated artifacts are mildly out of date. The
remaining ~2,000 LOC of new code under `internal/controller/` is where pass
2 spends most of its attention — those changes are reviewed in Phases 1
(verification) and 2 (regression).
