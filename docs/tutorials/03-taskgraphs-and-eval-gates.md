# 03 — TaskGraphs, dependencies, and eval gates

Goal: apply a real DAG instead of dispatching tasks one at a time.
You'll define a workflow where `impl` waits for `design` to finish, and
an `EvalSuite` decides whether the design is good enough to proceed.

## What you'll build

```
   namespace: karo-tutorial
   ┌────────────────────────────────────────────────────────────┐
   │                                                            │
   │  AgentSpec: planner-agent  (design)                        │
   │  AgentSpec: greeter-agent  (impl)                          │
   │                                                            │
   │  EvalSuite: design-quality   ← NEW                         │
   │    case 1: contains "Problem statement"                    │
   │    case 2: contains "Trade-offs"                           │
   │                                                            │
   │  TaskGraph: url-shortener-spike   ← NEW                    │
   │    spec.tasks:                                             │
   │      - id: design   type: design                           │
   │          evalGate: design-quality (minPassRate: 1.0)       │
   │      - id: impl     type: impl                             │
   │          deps: [design]                                    │
   │                                                            │
   └────────────────────────────────────────────────────────────┘

           design  ──evalGate pass──►  impl  ──complete──►  Done
                  └─ fail ──► Reopen / Escalate
```

## Concepts

### `TaskGraph` is the unit of work

`karo sling` is convenient but creates only single-task graphs. Real work
is multi-task: design → implement → review → eval. A `TaskGraph`
declares **all** tasks up front, with `deps` between them, and the
Dispatcher walks the DAG dispatching tasks as their deps clear.

Key fields:

- `spec.tasks[].id` — stable identifier inside the graph. Used in
  `deps`.
- `spec.tasks[].type` — what the Dispatcher routes on.
  (`design | impl | eval | review | infra | approval`.)
- `spec.tasks[].deps` — task IDs that must complete before this task is
  dispatched.
- `spec.tasks[].evalGate` — optional. Holds the task in
  `EvalPending` after the agent reports complete; runs an `EvalSuite`
  against the output; passes the task only if `minPassRate` is met.
- `spec.dispatchPolicy` — `maxConcurrent`, `retryPolicy`, and whether
  agents can mutate the graph at runtime.

Runtime state lives entirely in `status.taskStatuses` — the controller
never edits `spec.tasks[]`. This is the **spec/status split** and it's
what lets you safely re-apply the TaskGraph manifest mid-run.

### `EvalSuite` and eval gates

An `EvalSuite` is a list of `evalCases`, each with a prompt and a list
of `assertions`. Assertion types:

- `contains` / `not-contains` — substring match against the output.
- `matches-pattern` / `not-matches-pattern` — regex.
- `llm-judge` — calls a `judgeModelConfigRef` model with a `criteria`
  prompt; the model returns pass/fail with a rationale.

A task's `evalGate` references an `EvalSuite` and a `minPassRate` in
`[0.0, 1.0]`. If the suite passes ≥ that rate, the task moves to
`Closed`. If not:

- `onFail: Reopen` → the task goes back to `Open` and the agent gets
  another shot (up to `retryPolicy.maxRetries`).
- `onFail: Escalate` → the task is marked `Blocked` and a human gets
  paged (via an `AgentChannel`, when one is wired — tutorial 05).

## Steps

This tutorial assumes the tutorial 01 + 02 resources are in place. If
not, re-apply those first.

### 1. Define an EvalSuite

The cheapest thing the eval runner can do is substring assertions
against the task output. Two of them here say "the design must call out
a problem statement and trade-offs" — exactly the structure our
planner's system prompt was told to produce.

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: EvalSuite
metadata:
  name: design-quality
  namespace: karo-tutorial
spec:
  agentSpecRef:
    name: planner-agent
  evalCases:
    - id: mentions-problem
      description: "Design must include a problem statement."
      assertions:
        - type: contains
          value: "Problem"
    - id: mentions-tradeoffs
      description: "Design must call out trade-offs between options."
      assertions:
        - type: contains
          value: "Trade-off"
```

```bash
kubectl apply -f eval-suite.yaml
```

### 2. Apply the TaskGraph

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TaskGraph
metadata:
  name: url-shortener-spike
  namespace: karo-tutorial
  labels:
    team: tutorial          # ← matches Dispatcher.taskGraphSelector
spec:
  description: "Spike a URL shortener — design, then implement a stub."
  ownerAgentRef:
    name: planner-agent
  dispatcherRef:
    name: tutorial-router
  tasks:
    - id: design
      title: "Design a URL shortener"
      type: design
      description: |
        Short design covering API shape, storage, and key-collision
        strategy. Three options with trade-offs and a recommendation.
      deps: []
      priority: High
      addedBy: tutorial-03
      addedAt: "2026-05-13T12:00:00Z"
      timeoutMinutes: 15
      evalGate:
        evalSuiteRef:
          name: design-quality
        minPassRate: 1.0
        onFail: Reopen
    - id: impl
      title: "Stub the URL shortener service"
      type: impl
      description: |
        Sketch out a Go file (no real implementation needed) with the
        signatures from the chosen design. One paragraph of comments
        per function explaining the contract.
      deps: [design]
      priority: Medium
      addedBy: tutorial-03
      addedAt: "2026-05-13T12:00:00Z"
      timeoutMinutes: 20
  dispatchPolicy:
    maxConcurrent: 2
    defaultTimeoutMinutes: 30
    retryPolicy:
      maxRetries: 1
      backoffSeconds: 15
      onExhaustion: EscalateToHuman
    allowAgentMutation: false
```

```bash
kubectl apply -f taskgraph.yaml
```

### 3. Watch the DAG progress

```bash
# High-level phase
kubectl -n karo-tutorial get taskgraph url-shortener-spike -w

# Per-task state (live)
watch -n 2 'kubectl -n karo-tutorial get taskgraph url-shortener-spike \
  -o jsonpath="{.status.taskStatuses}" | jq'
```

You should see something like:

```
design  Open    → Dispatched → InProgress → EvalPending → Closed
impl    Blocked → Open → Dispatched → InProgress → Closed
```

Per-task phases are: `Open | Blocked | Dispatched | InProgress |
EvalPending | AwaitingApproval | Closed | Failed`. Tasks with unresolved
deps start at `Blocked` and flip to `Open` when the deps close.

If the planner's output doesn't contain both "Problem" and
"Trade-off" (case-sensitive substring), the gate fails and `design`
goes back to `Open` with one retry remaining. After exhaustion the
task is `Failed` and `impl` stays `Blocked`.

### 4. Tail the agents

Two pods will come up in sequence (or in parallel if you raise
`maxConcurrent` — but the dep keeps `impl` waiting):

```bash
karo logs karo-tutorial/planner-agent      # while design is running
karo logs karo-tutorial/greeter-agent      # once impl is dispatched
```

## Verify

- `kubectl -n karo-tutorial get taskgraph url-shortener-spike -o yaml`
  shows `status.phase: Completed`, `status.completionPercent: 100`, and
  every entry in `status.taskStatuses` at `Closed`.
- The eval gate ran: `status.taskStatuses.design.evalResult.passed` is
  `true` with a `passRate` of `1.0`.
- Re-running `kubectl apply -f taskgraph.yaml` is a no-op — the spec is
  unchanged, status is preserved.

## Troubleshooting

### `design` is stuck `EvalPending` and never closes

The eval runner is comparing case-sensitive substrings against the
agent's output. If the planner wrote "problem statement" lowercase,
the `contains: "Problem"` assertion fails. Either:

- Loosen the assertion (use `matches-pattern` with `(?i)`), or
- Stiffen the system prompt to enforce the exact wording.

```bash
kubectl -n karo-tutorial get taskgraph url-shortener-spike \
  -o jsonpath='{.status.taskStatuses.design.evalResult}' | jq
```

### `impl` is stuck `Blocked`

`design` either failed or hasn't completed. The DAG won't dispatch a
task until **all** of its `deps` are `Closed`.

### "task cannot depend on itself"

A validation webhook rejects self-deps at apply time. Check your
`deps:` list — every entry must be a different task's `id`.

### "ownerAgentRef not found"

`ownerAgentRef.name` must reference an existing AgentSpec in the same
namespace. We point it at `planner-agent` but any dispatchable agent
works.

## What's next

You have a DAG. In
[tutorial 04](./04-memory-tools-and-policy.md) we give agents long-term
memory, register MCP tools they can call, and wrap the whole namespace
with an `AgentPolicy` — model allowlists, loop limits, an audit trail.
