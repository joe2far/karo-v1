# 04 — Memory, tools, and policy

Goal: turn the agent setup into something an operator could actually run
in production — with persistent memory across runs, MCP tools the agent
is allowed to call, and a policy resource that enforces the guardrails.

## What you'll build

We add three resources to the existing tutorial namespace:

```
   namespace: karo-tutorial
   ┌────────────────────────────────────────────────────────────┐
   │                                                            │
   │   Redis Deployment + Service     ← NEW (memory backend)    │
   │                                                            │
   │   MemoryStore: tutorial-memory   ← NEW                     │
   │     backend.type: redis                                    │
   │     scope: team                                            │
   │                                                            │
   │   ToolSet: tutorial-tools        ← NEW                     │
   │     tools: notes (mcp/streamable-http, advisory)           │
   │                                                            │
   │   AgentPolicy: tutorial-policy   ← NEW                     │
   │     targetSelector: matchLabels {team: tutorial}           │
   │     models.allowedProviders: [anthropic]                   │
   │     toolCalls.maxPerMinute: 30                             │
   │     loop.maxIterationsPerRun: 25                           │
   │     audit.enabled: true                                    │
   │                                                            │
   │   AgentSpecs greeter/planner gain:                         │
   │     memoryRef:  tutorial-memory                            │
   │     toolSetRef: tutorial-tools                             │
   │                                                            │
   │   AgentTeam.policyRef: tutorial-policy                     │
   │                                                            │
   └────────────────────────────────────────────────────────────┘
```

## Concepts

### `MemoryStore` — persistent recall

KARO doesn't ship a memory engine itself. `MemoryStore` is a binding to
one of four backends (enum on `spec.backend.type`):

- `inmemory` — process-local, **no external dependency**. The simplest
  option for tutorials; contents are lost on agent pod restart.
- `redis` — a Redis instance you provide. Survives pod restarts; we use
  this in the tutorial below to demonstrate a real backend deployment.
- `pgvector` — a Postgres + pgvector deployment, for similarity recall.
- `mem0` — [mem0.ai](https://mem0.ai), a managed memory service.

```yaml
spec:
  backend:
    type: redis              # or inmemory | pgvector | mem0
  scope: team                # agent-local | team | org
  retentionDays: 30
  maxMemories: 1000
  categories:                # optional, just labels for stored memories
    - architecture-decisions
    - review-feedback
```

`scope: team` means every member of the same `AgentTeam` shares this
memory — that's how the planner can recall context the greeter wrote
last run. `agent-local` scopes memory to a single AgentSpec; `org`
scopes it across teams in the same namespace.

> If you'd rather skip the Redis deployment for this run, replace
> `backend.type: redis` with `backend.type: inmemory` and delete the
> Redis Deployment + Service from the YAML in step 1. The wiring is
> identical; you just won't get persistence across agent pod restarts.

Agents call into the memory backend through the
`agent-runtime-mcp` sidecar's `karo_query_memory` and
`karo_store_memory` tools — see the spec for the full schema.

### `ToolSet` — registered MCP tools

A `ToolSet` is a declarative list of tools an agent is allowed to call.
Each tool entry has:

- `name` — the logical name used in the agent's `.mcp.json`.
- `type` — `mcp` (other types are reserved).
- `transport` — `stdio | sse | http`.
- `endpoint` (for `sse` / `http`) or `command` (for `stdio`).
- `permissions` — `read`, `write`, `execute`.
- `credentialSecret` — secret to inject when starting the tool.

The harness reads the AgentSpec's `toolSetRef` and renders a
`.mcp.json` into the agent pod so the AI framework (Claude Code, Goose,
…) sees the tools.

> v0.4.0-alpha note: the operator does not yet auto-launch in-cluster
> MCP servers. If you reference a tool with `endpoint:
> http://my-tool/sse`, that server has to already be reachable. For
> tutorials we use a `webhook` tool with a public endpoint, but it's
> fine to leave the ToolSet present even if you never call into it.

### `AgentPolicy` — guardrails

`AgentPolicy` is enforced by the policy controller before tool calls,
model calls, and graph mutations. The fields you'll most often care
about:

- `models.allowedProviders` — only `anthropic` and `openai` from the
  ToolSet are allowed. A new ModelConfig pointing at, say, a local
  ollama provider would be **rejected** for any agent under this
  policy.
- `toolCalls.maxPerMinute` / `maxPerLoop` — rate caps. The harness is
  responsible for backing off if denied.
- `loop.maxIterationsPerRun` — hard cap on how many times the agent
  loops within a single task. Stops runaway agents.
- `taskGraph.allowMutation` / `mutationScope` — whether agents can call
  `karo_add_task` to grow the graph at runtime.
- `audit.enabled` — every model and tool call is appended to the audit
  log destination.

`targetSelector` is a label selector. The policy applies to any
AgentSpec whose labels match. Our greeter/planner both have
`team: tutorial`, so `matchLabels: {team: tutorial}` covers them.

## Steps

### 1. Apply the new resources

```yaml
---
# ── Redis (the storage backend for MemoryStore) ─────────────────────────
# A single-replica Redis. Tutorial-scale only — no persistence, no auth.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: redis
  namespace: karo-tutorial
spec:
  replicas: 1
  selector: { matchLabels: { app: redis } }
  template:
    metadata: { labels: { app: redis } }
    spec:
      containers:
        - name: redis
          image: redis:7-alpine
          ports: [ { containerPort: 6379 } ]
          resources:
            requests: { cpu: "50m",  memory: "64Mi" }
            limits:   { cpu: "200m", memory: "256Mi" }
---
apiVersion: v1
kind: Service
metadata:
  name: redis
  namespace: karo-tutorial
spec:
  selector: { app: redis }
  ports: [ { port: 6379, targetPort: 6379 } ]
---
# ── MemoryStore ─────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: MemoryStore
metadata:
  name: tutorial-memory
  namespace: karo-tutorial
spec:
  backend:
    type: redis
  scope: team
  retentionDays: 30
  maxMemories: 1000
  categories:
    - design-notes
    - review-feedback
---
# ── ToolSet ─────────────────────────────────────────────────────────────
# Declarative only in v0.4.0-alpha — the operator does NOT launch MCP
# servers itself, so the endpoint here is a placeholder. Real tools are
# wired up by deploying their MCP server (see examples/dev-team for the
# GitHub MCP server pattern) or by mounting an extra-mcp.json ConfigMap.
apiVersion: karo.dev/v1alpha1
kind: ToolSet
metadata:
  name: tutorial-tools
  namespace: karo-tutorial
spec:
  tools:
    - name: notes
      type: mcp
      transport: streamable-http
      endpoint: "http://placeholder-mcp.karo-tutorial.svc:8080"
      permissions: [read, write]
  policyRef:
    name: tutorial-policy
---
# ── AgentPolicy ─────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentPolicy
metadata:
  name: tutorial-policy
  namespace: karo-tutorial
spec:
  targetSelector:
    matchLabels:
      team: tutorial
  models:
    allowedProviders:
      - anthropic
    deniedModels: []
    requireMinContextWindow: 50000
  toolCalls:
    maxPerMinute: 30
    maxPerLoop: 100
    requireSandboxForExecute: false
  loop:
    maxIterationsPerRun: 25
    maxRunDurationMinutes: 15
    requireHumanApprovalAfterIterations: 0
  taskGraph:
    allowMutation: false
    mutationScope: []
    requireAuditTrail: true
  audit:
    enabled: true
    logLevel: Full
    logDestination:
      type: stdout
    retentionDays: 30
  dataClassification:
    allowedLevels:
      - internal
    denyPatterns:
      - "(?i)password\\s*[:=]"
      - "(?i)api[_-]?key\\s*[:=]"
  escalation:
    onPolicyViolation: Block
```

```bash
kubectl apply -f memory-tools-policy.yaml
```

### 2. Wire memory + tools into the existing agents

Use `kubectl patch` so we don't have to wrestle with `kubectl edit`:

```bash
for agent in greeter-agent planner-agent; do
  kubectl -n karo-tutorial patch agentspec $agent --type=merge -p \
    '{"spec":{"memoryRef":{"name":"tutorial-memory"},"toolSetRef":{"name":"tutorial-tools"}}}'
done
```

### 3. Attach the policy to the team

```bash
kubectl -n karo-tutorial patch agentteam tutorial-team --type=merge -p \
  '{"spec":{"policyRef":{"name":"tutorial-policy"},"sharedResources":{"modelConfigRef":{"name":"claude-sonnet"},"memoryRef":{"name":"tutorial-memory"},"toolSetRef":{"name":"tutorial-tools"}}}}'
```

### 4. Run a task that exercises the new wiring

```bash
karo sling karo-tutorial/planner-agent \
  "Pull the previous URL-shortener design from memory and refine it." \
  --type design
```

Whether the agent actually calls `karo_store_memory` /
`karo_query_memory` on the first run depends on the harness in the
runtime image — the operator just wires the binding. The point of this
step is to confirm the bindings *resolve*: the agent pod starts, no
`Backend not ready` errors appear on the MemoryStore status, and the
ToolSet shows up in the pod's mounted `.mcp.json`.

Watch the policy in action:

```bash
# Operator log shows policy decisions
kubectl logs -n karo-system -l app.kubernetes.io/name=karo-operator | grep policy | tail -20
```

### 5. Demonstrate a policy rejection

Try to apply a `ModelConfig` for a provider that isn't on the allowlist:

```yaml
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: vertex-rejected
  namespace: karo-tutorial
spec:
  provider: vertex
  name: gemini-1.5-pro
  vertex:
    project: my-project
    location: us-central1
```

```bash
kubectl apply -f vertex-modelconfig.yaml
# Resource created — the schema allows the provider, the policy doesn't.

# Now point an agent at it:
kubectl -n karo-tutorial patch agentspec greeter-agent \
  --type=merge \
  -p '{"spec":{"modelConfigRef":{"name":"vertex-rejected"}}}'
```

The patch succeeds, but on the next reconcile the policy enforcer
flags the AgentSpec because `vertex` isn't on `allowedProviders`. You
should see the AgentSpec's status condition flip to a non-Ready phase
and the operator log a policy decision:

```bash
kubectl -n karo-tutorial get agentspec greeter-agent \
  -o jsonpath='{.status.phase}{"\n"}'
kubectl logs -n karo-system -l app.kubernetes.io/name=karo-operator \
  | grep -i policy | tail -5
```

Revert with:

```bash
kubectl -n karo-tutorial patch agentspec greeter-agent \
  --type=merge \
  -p '{"spec":{"modelConfigRef":{"name":"claude-sonnet"}}}'
```

## Verify

- ```
  kubectl -n karo-tutorial get agentspec greeter-agent -o yaml | grep -E 'memoryRef|toolSetRef'
  ```
  prints both refs.
- ```
  kubectl -n karo-tutorial get memorystore tutorial-memory \
    -o jsonpath='{.status.phase}{"\n"}'
  ```
  prints `Ready`.
- The operator log shows the policy enforcer evaluating the
  greeter/planner under `tutorial-policy`, and a non-compliant decision
  once the greeter was pointed at the vertex ModelConfig.

## Troubleshooting

### Memory writes aren't surviving across runs

The Redis Deployment in step 1 has no PersistentVolume — restarting
Redis loses all stored memories. For tutorial purposes that's fine; the
agent's mailbox and TaskGraph status persist regardless. For real use,
either:

- Pin Redis to a PVC, or
- Switch to `backend.type: mem0` with real credentials (see
  `examples/dev-team/02-infrastructure.yaml`), or
- Switch to `backend.type: pgvector` with a managed Postgres.

### Policy says "compliant" but I expected "violation"

The policy `targetSelector` may not match. Confirm:

```bash
kubectl -n karo-tutorial get agentspec planner-agent -o json \
  | jq '.metadata.labels'
```

The labels must satisfy `tutorial-policy.spec.targetSelector`. We use
`matchLabels: {team: tutorial}` — the AgentSpec has `team: tutorial`.

### Tool calls are denied with `RateLimitExceeded`

The policy sets `maxPerMinute: 30`. Raise it if you're hitting it on
purpose, or lengthen the agent's work into fewer, larger tool calls.

## What's next

You have memory, tools, and policy. The last piece is
**autonomy** — letting the agent run on a schedule or in response to
events — and **human-in-the-loop** for approval gates.
[Tutorial 05](./05-loops-and-channels.md) adds an `AgentLoop` and an
`AgentChannel`.
