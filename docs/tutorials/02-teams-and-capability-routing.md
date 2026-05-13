# 02 — Teams and capability routing

Goal: add a second agent and let the Dispatcher route different task
**types** to different specialists. This is where KARO starts to feel
distinct from a one-off LLM call.

## What you'll build

We extend tutorial 01's setup. Same namespace, same model, same team
resource — we add one new `AgentSpec` and grow the Dispatcher to route
by capability.

```
   namespace: karo-tutorial
   ┌────────────────────────────────────────────────────────────┐
   │                                                            │
   │   AgentSpec: greeter-agent  (capability: impl)             │
   │   AgentSpec: planner-agent  (capability: design)  ← NEW    │
   │                                                            │
   │   AgentTeam: tutorial-team                                 │
   │     members: greeter-agent (executor)                      │
   │              planner-agent (orchestrator)   ← NEW          │
   │                                                            │
   │   Dispatcher: tutorial-router                              │
   │     capabilityRoutes:                                      │
   │       design → planner-agent      ← NEW                    │
   │       impl   → greeter-agent                               │
   │                                                            │
   └────────────────────────────────────────────────────────────┘

   $ karo say karo-tutorial/planner-agent "Design X" --type design
   $ karo say karo-tutorial/greeter-agent "Greet" --type impl
```

## Concepts

### Capability routing

The Dispatcher in `mode: capability` matches a task's **`type`** (an
enum: `design | impl | eval | review | infra | approval`) against the
list of `capabilityRoutes`. The matching route names an
`agentSpecRef` — that's the agent that gets the message.

```yaml
dispatcher.spec.mode: capability
dispatcher.spec.capabilityRoutes:
  - { capability: design, agentSpecRef: { name: planner-agent } }
  - { capability: impl,   agentSpecRef: { name: greeter-agent } }
```

If no route matches, the task falls through to `fallbackAgentSpecRef`.
If that's also unset, the task is marked `Blocked` with reason
`NoMatchingAgent`.

### `AgentTeam.members[].role`

The `role` field on team members is an annotation that downstream tools
(e.g. dashboards, the Slack channel) display, plus a hint for some
controllers. It does **not** influence routing — `Dispatcher` is what
routes. The enum is `orchestrator | executor | evaluator | reviewer`.

### Why we still have a single AgentTeam

The team resource gives every member an `AgentMailbox` and is the unit
the optional `AgentPolicy` and `AgentLoop` target. Two agents on the
same workstream belong on the same team. (A separate team is for a
genuinely separate workstream — different policy, different memory,
different routing surface.)

## Steps

This tutorial assumes you completed tutorial 01. If you cleaned up,
re-apply that YAML first.

### 1. Add the planner agent

Apply this on top of the tutorial-01 setup:

```yaml
---
# ── New AgentSpec: planner ──────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: planner-agent
  namespace: karo-tutorial
  labels:
    team: tutorial          # ← same selector label as the greeter
    role: orchestrator
spec:
  modelConfigRef:
    name: claude-sonnet
  systemPrompt:
    inline: |
      You are an architecture planner. When given a task, produce a
      short design doc with goals, constraints, and three options.
  capabilities:
    - name: design
      skillPrompt:
        inline: |
          Output a concise design with:
            - Problem statement (1–2 lines)
            - Three options, with trade-offs
            - A recommendation and why
  runtime:
    image: ghcr.io/joe2far/karo-harness-claude-code:local
    resources:
      requests: { cpu: "100m", memory: "256Mi" }
      limits:   { cpu: "1",    memory: "1Gi" }
  maxContextTokens: 100000
  onContextExhaustion: checkpoint
  dispatchable: true
  scaling:
    minInstances: 0
    maxInstances: 1
    startPolicy: OnDemand
    cooldownSeconds: 120
```

```bash
kubectl apply -f planner-agent.yaml
```

### 2. Add the planner to the team

Edit the existing `AgentTeam`:

```bash
kubectl -n karo-tutorial edit agentteam tutorial-team
```

Replace the `spec.agents` block with both members:

```yaml
spec:
  agents:
    - agentSpecRef: { name: greeter-agent }
      role: executor
    - agentSpecRef: { name: planner-agent }
      role: orchestrator
```

Save. The AgentTeam controller reconciles and creates a second mailbox:
`tutorial-team-planner-agent-mailbox`. Verify:

```bash
kubectl -n karo-tutorial get agentmailbox
# tutorial-team-greeter-agent-mailbox
# tutorial-team-planner-agent-mailbox
```

### 3. Add a capability route for `design`

Edit the Dispatcher:

```bash
kubectl -n karo-tutorial edit dispatcher tutorial-router
```

Replace `spec.capabilityRoutes` with:

```yaml
spec:
  capabilityRoutes:
    - capability: design
      agentSpecRef: { name: planner-agent }
    - capability: impl
      agentSpecRef: { name: greeter-agent }
```

(Or `kubectl patch` it — but `edit` is the most readable for a tutorial.)

### 4. Dispatch a `design` task

```bash
karo say karo-tutorial/planner-agent \
  "Sketch a design for a URL shortener" \
  --type design
```

Watch:

```bash
kubectl -n karo-tutorial get taskgraph -w
kubectl -n karo-tutorial get pods -w
karo logs karo-tutorial/planner-agent
```

The planner pod starts (greeter stays at 0). The TaskGraph completes
once the planner ACKs the message.

### 5. Dispatch an `impl` task, alongside

```bash
karo say karo-tutorial/greeter-agent "Pick a friendly emoji" --type impl
```

The Dispatcher now has live work for both agents. If you fire both
commands quickly, you'll see both pods running concurrently — they share
the same model, same namespace, same team, but each one only sees its
own mailbox.

## Verify

- Both AgentSpecs are `Phase: Ready`.
- Both mailboxes have transitioned non-zero → zero.
- `karo list` shows both AgentInstances coming and going.
- A `design` task addressed to `greeter-agent` would be **blocked**:
  ```
  karo say karo-tutorial/greeter-agent "Design something" --type design
  ```
  greeter has no `design` capability, so the Dispatcher routes to
  `planner-agent` anyway (because the route says so), and the result
  ends up in the planner's mailbox even though you "addressed" the
  greeter. That's the lesson: **`karo say <agent>` is shorthand for
  pinning, but the Dispatcher's `capabilityRoutes` is authoritative** —
  the agent named on the CLI is used to source labels and the default
  Dispatcher; routing of the task itself happens by `type`.

## Troubleshooting

### Task ends up in the wrong mailbox

That's almost always the lesson above — `karo say <agent>` does not
override `Dispatcher.capabilityRoutes`. If you want a task to go to a
specific agent regardless of type, add a capability matching the task
type to that agent's `AgentSpec`, then change the Dispatcher route.

### Task is `Blocked` with `NoMatchingAgent`

Either:

- No `capabilityRoute` matches the task's `type` **and** no
  `fallbackAgentSpecRef` is set, **or**
- The matched `agentSpecRef` doesn't exist / isn't `dispatchable: true`.

Check:

```bash
kubectl -n karo-tutorial describe taskgraph <name>
kubectl -n karo-tutorial get agentspec
```

### Both agent pods are stuck `Pending`

Same kind cluster, two pods, low resource budget. Either drop
`maxInstances` to 1 on one of the AgentSpecs (so only one runs at a
time) or give Docker / Colima more CPU and memory.

## What's next

You can route work to specialists. In
[tutorial 03](./03-taskgraphs-and-eval-gates.md) we stop using
`karo say` (which is one-task-at-a-time) and apply a real **TaskGraph**:
a multi-step workflow with dependencies, retries, and an eval gate that
holds the work back until quality criteria pass.
