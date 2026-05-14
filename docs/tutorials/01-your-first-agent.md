# 01 — Your first agent

Goal: stand up a single agent that picks up tasks you send with
`karo sling`. By the end you'll have seen every CRD that's on the critical
path of "run one task on one agent".

> **What's wired as of v0.4.0-alpha** (see `review/05-verdict.md` and
> `review/06-fixes-summary.md` for the full status):
>
> * The agent pod's ServiceAccount + Role + RoleBinding are auto-created
>   by the AgentInstance reconciler (C1) -- you don't need to add any
>   RBAC manifests for the agent to call MCP tools.
> * Sidecar / channel-gateway / loop-trigger image refs are now
>   overridable via Helm `values.images.*` (C2); the local-dev values
>   pin them to the `:local` tag `hack/local/up.sh` builds.
> * `ModelConfig.spec.apiKeySecret` is now actually injected into the
>   agent pod as `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` env (C3). The
>   tutorial step that says "create the Secret and the agent uses it"
>   now actually works.
> * For offline experiments without real credentials, use `provider:
>   stub` (C4) -- see `config/samples/modelconfig-stub.yaml`.

## What you'll build

```
   namespace: karo-tutorial
   ┌────────────────────────────────────────────────────────────┐
   │                                                            │
   │  Secret:         anthropic-api-key                         │
   │  ModelConfig:    claude-sonnet  ──── reads → Secret        │
   │                                                            │
   │  AgentSpec:      greeter-agent ───── modelConfigRef        │
   │     capabilities: [impl]                                   │
   │                                                            │
   │  AgentTeam:      tutorial-team ───── creates mailbox       │
   │     members:  [greeter-agent]    →   tutorial-team-greeter-agent-mailbox
   │     dispatcherRef: tutorial-router                         │
   │                                                            │
   │  Dispatcher:     tutorial-router                           │
   │     taskGraphSelector: {team: tutorial}                    │
   │     capabilityRoutes:  impl → greeter-agent                │
   │                                                            │
   └────────────────────────────────────────────────────────────┘

   $ karo sling karo-tutorial/greeter-agent "Say hi"
     └─► TaskGraph (label: team=tutorial)
         └─► Dispatcher matches selector, routes 'impl'
             └─► Mailbox: TaskAssigned message
                 └─► AgentInstance pod (scaled 0→1 on demand)
                     └─► harness polls mailbox, runs task, ACKs
```

## Concepts

Five CRDs do all the work:

- **ModelConfig** — which LLM the agent talks to, and where its API key
  lives. We use Anthropic Claude Sonnet here; swap to Bedrock or Vertex
  by changing the provider block.
- **AgentSpec** — the agent's identity: model, system prompt, list of
  capabilities (think: skills, addressable by task `type`), runtime image
  (which agent framework — Claude Code, Goose, etc.), and scaling
  policy.
- **AgentTeam** — the grouping resource. The AgentTeam controller is
  what creates each member's **AgentMailbox** (named
  `<team>-<agentSpec>-mailbox`). A "team" of one is fine — it exists so
  every agent has a mailbox by the same rules.
- **Dispatcher** — the router. Selects TaskGraphs by label, then maps
  each task to an agent via `capabilityRoutes` (matching the task's
  `type` to a capability name), and posts to that agent's mailbox using
  `messaging.mailboxPattern`.
- **AgentMailbox** — created for you by the AgentTeam controller. The
  message queue between the operator and the agent pod. The agent's
  harness polls it; the Dispatcher writes to it.

There's a sixth involved indirectly: **TaskGraph**. `karo sling` is
shorthand for "create a one-task TaskGraph and let the Dispatcher route
it". Tutorial 03 covers multi-task graphs.

Two scaling notes:

- `scaling.startPolicy: OnDemand` (default) means **no pod runs until a
  message lands in the mailbox**. This is what you want during
  development — kind doesn't waste resources on an idle agent.
- `dispatchable: true` is required for an AgentSpec to be selectable by
  a Dispatcher.

## Steps

### 1. Make sure the cluster is up

Quick check:

```bash
kubectl get pods -n karo-system
karo list                              # should be empty
```

If not, go back to [tutorial 00](./00-install-karo-locally.md).

### 2. Create the namespace + API key

```bash
kubectl create namespace karo-tutorial
kubectl label namespace karo-tutorial karo.dev/managed=true

# Real key recommended; placeholder works for "watch the wiring" but the
# agent's first model call will return an auth error.
kubectl -n karo-tutorial create secret generic anthropic-api-key \
  --from-literal=ANTHROPIC_API_KEY="${ANTHROPIC_API_KEY:-placeholder}"
```

The `karo.dev/managed=true` label is what `karo list` filters on.

### 3. Apply the agent

Save the following as `tutorial-01.yaml` or pipe it into
`kubectl apply -f -`. Inline YAML below:

```yaml
---
# ── ModelConfig ─────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-sonnet
  namespace: karo-tutorial
spec:
  provider: anthropic
  name: claude-sonnet-4-5
  apiKeySecret:
    name: anthropic-api-key
    key: ANTHROPIC_API_KEY
  parameters:
    maxTokens: 4096
    temperature: 0.3
---
# ── AgentSpec ───────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: greeter-agent
  namespace: karo-tutorial
  labels:
    team: tutorial          # ← matches Dispatcher.taskGraphSelector
    role: orchestrator
spec:
  modelConfigRef:
    name: claude-sonnet
  systemPrompt:
    inline: |
      You are a friendly greeter agent running inside KARO.
      When given a task, respond concisely and finish the task.
  capabilities:
    - name: impl
      skillPrompt:
        inline: |
          Acknowledge the task in one sentence, then perform it.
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
---
# ── Dispatcher ──────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: Dispatcher
metadata:
  name: tutorial-router
  namespace: karo-tutorial
spec:
  mode: capability
  taskGraphSelector:
    matchLabels:
      team: tutorial
  capabilityRoutes:
    - capability: impl
      agentSpecRef:
        name: greeter-agent
  fallbackAgentSpecRef:
    name: greeter-agent
  messaging:
    type: mailbox
    mailboxPattern: "{team}-{agentSpec}-mailbox"
---
# ── AgentTeam ───────────────────────────────────────────────────────────
# Creates the AgentMailbox for the greeter agent. Mailbox name will be
# "tutorial-team-greeter-agent-mailbox" — matches the Dispatcher's pattern.
apiVersion: karo.dev/v1alpha1
kind: AgentTeam
metadata:
  name: tutorial-team
  namespace: karo-tutorial
spec:
  description: "Single-member team to host the greeter agent."
  agents:
    - agentSpecRef:
        name: greeter-agent
      role: orchestrator
  sharedResources:
    modelConfigRef:
      name: claude-sonnet
  dispatcherRef:
    name: tutorial-router
```

Apply it:

```bash
kubectl apply -f tutorial-01.yaml
```

### 4. Verify the wiring (before any task)

```bash
karo list
# karo-tutorial
#   NAME                                       …
#   agentspec.karo.dev/greeter-agent           …
#   agentmailbox.karo.dev/tutorial-team-greeter-agent-mailbox   …
#   (no AgentInstance yet — scaled to 0)
```

```bash
kubectl -n karo-tutorial get modelconfig,agentspec,dispatcher,agentteam,agentmailbox
```

What to look for:

- `AgentMailbox` exists (the AgentTeam controller created it for you).
- `AgentSpec` is `Phase: Ready`.
- No `AgentInstance` yet, no agent pod yet. That's correct — `OnDemand`
  scaling means we wait for work.

### 5. Send your first task

```bash
karo sling karo-tutorial/greeter-agent "Introduce yourself in one paragraph"
```

Under the covers, this:

1. Looks up the `greeter-agent` AgentSpec and copies its labels onto a
   new TaskGraph (so `team: tutorial` ends up on the graph).
2. Picks the only Dispatcher in the namespace.
3. Submits a TaskGraph called `karo-sling-greeter-agent-<timestamp>` with
   one task of `type: impl`.

The Dispatcher matches the label, routes the `impl` task to
`greeter-agent`'s mailbox, and the AgentInstance controller scales the
agent up.

### 6. Watch it run

```bash
# TaskGraph status transitions: Pending → InProgress → Completed
kubectl -n karo-tutorial get taskgraph -w
```

In another terminal:

```bash
# Pod comes up on demand
kubectl -n karo-tutorial get pods -w

# Tail the agent's logs once it's running
karo logs karo-tutorial/greeter-agent
```

You should see the harness pick up the message, call the model, post the
result, then ACK the message. The AgentInstance scales back to 0 after
`cooldownSeconds`.

## Verify

Pass criteria:

- `kubectl -n karo-tutorial get taskgraph` shows the most recent
  `karo-sling-…` graph with `STATUS=Completed`.
- The mailbox went non-zero then back to zero:
  ```
  karo mailbox karo-tutorial greeter-agent
  ```
- Agent pod went `0 → 1 → 0` (you saw it in the watch).

## Troubleshooting

### Task stays `Pending`

Look at the Dispatcher first:

```bash
kubectl -n karo-tutorial describe dispatcher tutorial-router
kubectl logs -n karo-system -l app.kubernetes.io/name=karo-operator | grep -i dispatcher | tail -50
```

Common causes:

- **Label mismatch.** Your AgentSpec needs `team: tutorial` for the
  Dispatcher's `taskGraphSelector: matchLabels: {team: tutorial}` to
  match. `karo sling` copies the AgentSpec's labels onto the TaskGraph; if
  they don't match the selector, the Dispatcher never picks it up.
- **Capability mismatch.** The task we send is `type: impl`. The
  AgentSpec must have a capability with `name: impl`. (Change task type
  with `karo sling … --type review`, but then you need a `review`
  capability too.)
- **Mailbox missing.** If the AgentTeam controller couldn't create the
  mailbox, `karo list` won't show one. `kubectl describe agentteam
  tutorial-team -n karo-tutorial` will explain why.

### Agent pod is `ImagePullBackOff` / `ErrImagePull`

You're running on a kind cluster but the harness image wasn't loaded.
Re-run `make local-up` (it's idempotent) or just the build+load step:

```bash
make local-images
```

### Agent pod runs but fails with `401 Unauthorized`

Your `ANTHROPIC_API_KEY` is the placeholder. Replace the secret:

```bash
kubectl -n karo-tutorial create secret generic anthropic-api-key \
  --from-literal=ANTHROPIC_API_KEY="sk-ant-…" \
  --dry-run=client -o yaml | kubectl apply -f -
```

The next `karo sling` will pick up the new key.

### `karo sling` complains "no Dispatcher in namespace"

You only have a Dispatcher once tutorial step 3 has applied
successfully. Re-check `kubectl get dispatcher -n karo-tutorial`.

## What's next

You have a working agent. In [tutorial 02](./02-teams-and-capability-routing.md)
we add a second agent and let the Dispatcher route different task
types — `design` vs `impl` — to different specialists.
