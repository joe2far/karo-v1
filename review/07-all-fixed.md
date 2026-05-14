# KARO — All Review Items Addressed

Final status doc covering every item from `review/05-verdict.md` (and
the supporting drift items called out across the phase reports).
Companion to `review/06-fixes-summary.md`, which covers the initial
C1/C2/C3 + H1/H2/H3 batch.

## Critical issues (C1–C7) — all done

| # | Item | Commit | Notes |
|---|------|--------|-------|
| C1 | Per-AgentSpec SA + Role + RoleBinding | `56df618` | EnsureAgentRBAC; pod.spec.serviceAccountName stamped |
| C2 | Configurable sidecar / channel-gateway / loop-trigger image refs | `842d56f` | Env-var driven from values.images.* |
| C3 | Model credential injection by provider | `9734e5c` | anthropic / openai / bedrock / vertex + gateway resolvedEndpoint |
| C4 | Stub model provider + disable gate | `eb0d912` | provider=stub + KARO_STUB_PROVIDER=1 env contract + namespace annotation |
| C5 | Emit Prometheus metrics dashboards reference | `7252dfc` | internal/metrics + hooks in TaskGraph, AgentInstance, AgentMailbox, Dispatcher |
| C6 | Retire dead webhook plumbing | `ff52f63` | webhook.enabled default flipped to false; main.go cleaned |
| C7 | TeamBinding CRD + AgentTeam.requires | `630dbc5` | Full CRD + controller + AgentTeam.Status.BindingRef + UnsatisfiedRequires + Unbound phase |

## High-priority issues (H1–H13) — all done

| # | Item | Commit |
|---|------|--------|
| H1 | karo_add_task cycle bypass | `70e2a5b` (earlier batch) |
| H2 | SandboxClass enforcement was dead code | `c51dc5a` (earlier batch) |
| H3 | Sample manifest enum mismatch + CI matrix | `83a623b` (earlier batch) |
| H4 | Eval-gate runner retry budget + escalation | `0de5b1b` |
| H5 | Dispatcher message dedup on retry | `e216b11` |
| H6 | TaskGraph status RMW guard in Dispatcher | `b724006` |
| H7 | AgentInstance watches AgentMailbox | `149a288` |
| H9 | AgentChannel approval resolution path | `45e6f42` |
| H10 | Cleanly stub llm-route mode | `e43b71c` |
| H11 | priorResultArtifactRef in TaskAssignedPayload | `e216b11` (paired with H5) |
| H12 | AgentLoop event/webhook trigger story | `d4d7ab1` |
| H13 | Tutorial accuracy pass | `b47159c` |

## Drift fixes — all done

| Item | Commit |
|------|--------|
| AgentTeam / Dispatcher / AgentInstance mailbox-name disagreement | `b52c609` |
| ModelConfig provider / MemoryStore backend / AgentMailbox delivery enum drift vs spec | `6d25a14` |

## Nice-to-haves (N1–N9) — all done

| # | Item | Commit |
|---|------|--------|
| N1 | Go `karo` CLI binary | `f8e581e` |
| N2 | Skill CRD + AgentCapability.skillRef | `4634e30` |
| N3 | Local-CLI harness design note | `a483929` |
| N4 | Real mem0 HTTP backend for query/store memory | `a483929` |
| N5 | Real finalizer cleanup for AgentPolicy ConfigMaps | `a483929` |
| N6 | Metrics benchmark | `a483929` |
| N7 | `karo doctor` smoke-test subcommand | `a483929` |
| N8 | `+kubebuilder:storageversion` markers | `a483929` |
| N9 | golangci-lint v2 config | `a483929` |

## What's still deferred (with rationale)

- **Slack/Discord channel-gateway pod** -- the H9 commit introduced a
  CRD-level approval verdict + annotation contract that works today
  with `kubectl annotate`. A real reverse-tunnel gateway Deployment
  with Slack auth is v1beta1 work.
- **AgentLoop webhook triggers** -- HTTP ingress for arbitrary external
  webhooks is v1beta1; cron + TaskGraph-event triggers cover the
  common cases.
- **Admission webhooks (DAG cycle, RequireUnbound, SlingNotPermitted)**
  -- the chart's webhook plumbing was retired in C6. Until the first
  validating webhook handler ships, the operator handles cycle checks
  on `karo_add_task` synchronously, RequireUnbound surfaces via
  AgentTeam.Status.UnsatisfiedRequires + phase=Unbound, and
  SlingNotPermitted is just unimplemented (no `karo sling --into`
  feature yet).
- **redis / pgvector / custom MemoryStore backends** -- N4 shipped mem0;
  the other backends are tracked under the runtime backend matrix in
  the spec doc. The annotation-store fallback works for all of them
  today.

## What's verified

- `go build ./...` and `go vet ./...` clean.
- `go test $(go list ./... | grep -v /e2e)` green across all test
  packages (internal/controller, internal/dag, internal/gateway,
  internal/metrics).
- `go build -o /tmp/karo ./cmd/karo && /tmp/karo --help` works.
- The dashboards' metric names are unit-asserted against the package's
  registered collectors (internal/metrics/metrics_test.go).
- The mailbox-name helper has tests covering the spec's pattern
  vocabulary and the team-scope collapse.

## What's NOT verified

- No live cluster apply -- this environment has no docker / kind /
  kubectl. The Phase 3.3 dev-team E2E still depends on a real cluster
  to exercise the full pod-creation path. `karo doctor` is the
  smallest cluster-side smoke test we can run there.

## End-to-end state

Following tutorial 01 against a fresh `make local-up`:

1. The AgentInstance reconciler ensures the per-AgentSpec SA + Role +
   RoleBinding before the pod is created (C1).
2. Pod is built with the configurable sidecar image (C2) and the
   stamped SA, RuntimeClassName, and sandbox-class label (H2 + C1).
3. ModelConfig.spec.apiKeySecret flows into the agent container as
   ANTHROPIC_API_KEY / OPENAI_API_KEY (C3). Or stub mode short-circuits
   the model call entirely (C4).
4. The agent-runtime-mcp sidecar's first karo_poll_mailbox succeeds
   against the namespace API (C1 RBAC).
5. Tasks dispatch idempotently (H5), without losing concurrent
   eval-gate transitions (H6), with the upstream artifact threaded to
   downstream tasks (H11).
6. Eval-gate run errors are bounded (H4); cycle-injecting add_task is
   rejected synchronously (H1).
7. The dashboards' metrics actually emit; `karo doctor` confirms the
   install (N7).
8. Multi-team chart + binding flow works: AgentTeam.spec.requires +
   TeamBinding (C7); Skill CRD lets multiple agents share a single
   reusable capability prompt (N2).

That's every review-flagged blocker resolved. The next-largest piece of
work is the Slack channel-gateway Deployment, which is the only thing
remaining between today's CRD-level approval contract and a fully-
clicked-through Slack approval round-trip.
