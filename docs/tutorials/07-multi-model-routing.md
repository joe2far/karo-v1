# 07 — Multi-model and multi-harness routing

Goal: run different AI models and agent frameworks for different tasks in the
same team. By the end you'll have `review` tasks going to a Gemini-backed
Goose agent, `impl` tasks going to a Claude Code agent, and both operating in
the same namespace under the same `AgentTeam` and `Dispatcher` — with token
costs split along task-type lines.

---

## Why this matters

Running a single model for all tasks is simple but wasteful. In practice:

| Task type | Characteristics | Good fit |
|-----------|----------------|----------|
| `design`, `impl` | Long context, complex reasoning, code generation | Claude 3.7 Sonnet / Opus |
| `review`, `eval` | Structured output, cheaper to run at scale | Gemini 2.0 Flash / GPT-4o-mini |
| `approval` | No LLM needed — routed to AgentChannel | — |
| `infra` | Shell commands, script generation | Gemini or Claude depending on scope |

KARO's model binding is per-`AgentSpec` (via `modelConfigRef`). The
Dispatcher routes tasks by capability, so the right model runs automatically:

```
karo sling coding-team "implement the auth middleware" --type impl
  └─► Dispatcher: impl → coder-agent (Claude Sonnet ModelConfig)

karo sling coding-team "review the auth PR" --type review
  └─► Dispatcher: review → reviewer-agent (Gemini Flash ModelConfig)
```

No code changes. No task flags. Just model selection through `AgentSpec`.

---

## What you'll build

```
namespace: coding-team
┌────────────────────────────────────────────────────────────────────┐
│                                                                    │
│  ModelConfig: claude-sonnet   provider: anthropic  (impl tasks)    │
│  ModelConfig: gemini-flash    provider: vertex     (review tasks)  │
│                                                                    │
│  AgentSpec: coder-agent                                            │
│    modelConfigRef: claude-sonnet                                   │
│    runtime.image:  karo-harness-claude-code:local                  │
│    capabilities: [impl]                                            │
│                                                                    │
│  AgentSpec: reviewer-agent                                         │
│    modelConfigRef: gemini-flash                                    │
│    runtime.image:  karo-harness-goose:local    ← different harness │
│    capabilities: [review, eval]                                    │
│                                                                    │
│  Dispatcher:   coding-router                                       │
│    impl   → coder-agent                                            │
│    review → reviewer-agent                                         │
│    eval   → reviewer-agent                                         │
│                                                                    │
└────────────────────────────────────────────────────────────────────┘
```

---

## Concepts

### One `ModelConfig` per provider account / per model tier

`ModelConfig` is the binding between an agent and an LLM endpoint. You can
have as many as you like in a namespace. The only rule: each one carries its
own credential secret (API key, IRSA role, Workload Identity annotation, etc.).

```yaml
# Anthropic direct API
spec:
  provider: anthropic
  name: claude-sonnet-4-5
  apiKeySecret: { name: anthropic-key, key: ANTHROPIC_API_KEY }

# Google Vertex AI (no static key — Workload Identity or Application Default Credentials)
spec:
  provider: vertex
  name: gemini-2.0-flash-exp
  vertex:
    project: my-gcp-project
    location: us-central1

# AWS Bedrock (IRSA — no static key)
spec:
  provider: bedrock
  name: anthropic.claude-3-5-sonnet-20241022-v2:0
  bedrock:
    region: us-east-1
    roleArn: "arn:aws:iam::123456789:role/karo-bedrock-agent"

# OpenAI
spec:
  provider: openai
  name: gpt-4o-mini
  apiKeySecret: { name: openai-key, key: OPENAI_API_KEY }

# Local / self-hosted (Ollama, vLLM, LM Studio)
spec:
  provider: ollama
  name: qwen2.5-coder:7b
  ollama:
    endpoint: "http://ollama.karo-system.svc:11434"

# Stub (no API key — for local dev and offline tests)
spec:
  provider: stub
  stub:
    responses:
      - matchTaskType: impl
        body: "// stub implementation"
```

### One `AgentSpec` per model-role combination

If you have two agents that need different models, give each its own
`AgentSpec` with its own `modelConfigRef`. There is no per-task model
selection inside a single `AgentSpec` — that granularity lives in the
Dispatcher routing.

### Mixing harnesses

The harness (`runtime.image`) is also per-`AgentSpec`. Goose is better for
multi-provider / multi-model flexibility; Claude Code has native CLAUDE.md
support and built-in tools; Claw Code is MIT-licensed and Rust-native for
minimal footprint. See the spec section "Choosing Between Goose, Claude Code,
and Claw Code" for a full comparison.

Mixing harnesses in the same team is fine — the agent-runtime-mcp sidecar
provides a uniform interface to KARO regardless of which harness is in the
container.

### Cost control through routing

Once you've split agents by model, the Dispatcher becomes your cost router:

- Heavy models only handle tasks they're needed for.
- Lightweight models handle high-volume review/eval tasks.
- You can monitor per-agent model cost with the `karo_model_tokens_total`
  Prometheus metric, broken down by `agentspec` label.

---

## Steps

### 1. Create the namespace

```bash
kubectl create namespace coding-team
kubectl label namespace coding-team karo.dev/managed=true
```

### 2. Create model credentials

For a local tutorial without real API keys, use the stub provider for both
agents (see sub-section B below). For a real two-provider setup, follow sub-
section A.

#### Option A: real API keys

```bash
# Anthropic (for Claude Code)
kubectl -n coding-team create secret generic anthropic-key \
  --from-literal=ANTHROPIC_API_KEY="${ANTHROPIC_API_KEY}"

# Google (for Goose with Gemini)
# Either set GOOGLE_API_KEY for the AI Studio endpoint:
kubectl -n coding-team create secret generic google-key \
  --from-literal=GOOGLE_API_KEY="${GOOGLE_API_KEY}"
# Or leave this out and let Goose use Application Default Credentials
# if the kind node has gcloud auth configured.
```

#### Option B: stub provider (no keys needed)

```bash
# No secrets needed — stub responds to all task types.
# Skip to step 3 and use the stub ModelConfig variant shown there.
echo "Using stub provider — no secrets needed."
```

### 3. Apply the model configs

**Option A — real models:**

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-sonnet
  namespace: coding-team
spec:
  provider: anthropic
  name: claude-sonnet-4-5
  apiKeySecret:
    name: anthropic-key
    key: ANTHROPIC_API_KEY
  parameters:
    maxTokens: 8192
    temperature: 0.2
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: gemini-flash
  namespace: coding-team
spec:
  provider: vertex
  name: gemini-2.0-flash-exp
  vertex:
    project: YOUR_GCP_PROJECT      # ← replace
    location: us-central1
  parameters:
    maxTokens: 4096
    temperature: 0.3
```

**Option B — stubs (follow along without API keys):**

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: claude-sonnet
  namespace: coding-team
spec:
  provider: stub
  stub:
    latencyMs: 200
    responses:
      - matchTaskType: impl
        body: |
          [STUB/claude] Implementation for: {{ .task.title }}
          func main() { /* generated code here */ }
      - default: "[STUB/claude] {{ .task.title }} — done"
---
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: gemini-flash
  namespace: coding-team
spec:
  provider: stub
  stub:
    latencyMs: 100
    responses:
      - matchTaskType: review
        body: |
          [STUB/gemini] Review for: {{ .task.title }}
          Issues: none found. LGTM.
      - matchTaskType: eval
        body: |
          [STUB/gemini] Eval for: {{ .task.title }}
          Result: PASS (all assertions met)
      - default: "[STUB/gemini] {{ .task.title }} — done"
```

Apply:

```bash
kubectl apply -f coding-modelconfigs.yaml
```

### 4. Apply the agents, team, and dispatcher

```yaml
---
# ── coder-agent (Claude Code harness, claude-sonnet) ─────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: coder-agent
  namespace: coding-team
  labels:
    team: coding
    harness: claude-code
spec:
  modelConfigRef:
    name: claude-sonnet           # ← heavy model for coding
  systemPrompt:
    inline: |
      You are a senior software engineer. When given an implementation
      task, write clean, production-grade code with inline comments
      explaining non-obvious decisions. Output the full code block
      followed by a brief implementation summary.
  capabilities:
    - name: impl
      skillPrompt:
        inline: |
          Implement the described feature or fix. Output:
            1. Full code (in a Markdown code block with language tag)
            2. Implementation notes (what decisions were made and why)
  runtime:
    image: ghcr.io/joe2far/karo-harness-claude-code:local
    resources:
      requests: { cpu: "200m", memory: "512Mi" }
      limits:   { cpu: "2",    memory: "2Gi" }
  maxContextTokens: 200000
  onContextExhaustion: checkpoint
  dispatchable: true
  scaling:
    minInstances: 0
    maxInstances: 3               # allow parallel impl tasks
    startPolicy: OnDemand
    cooldownSeconds: 120
---
# ── reviewer-agent (Goose harness, gemini-flash) ──────────────────────────
# Goose is used here because it supports multiple model providers natively.
# You can point it at Gemini, OpenAI, or Anthropic via its model config
# without changing the harness image.
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: reviewer-agent
  namespace: coding-team
  labels:
    team: coding
    harness: goose
spec:
  modelConfigRef:
    name: gemini-flash             # ← cheaper model for review/eval
  systemPrompt:
    inline: |
      You are a thorough code reviewer. For every review task:
        - Identify bugs, security issues, and performance problems
        - Note style and maintainability concerns
        - Give a final verdict: APPROVED / CHANGES REQUESTED
      Be specific: reference file names and line numbers when possible.
  capabilities:
    - name: review
      skillPrompt:
        inline: |
          Review the described code or PR. Output:
            Issues found (if any), grouped by severity
            Verdict: APPROVED or CHANGES REQUESTED
    - name: eval
      skillPrompt:
        inline: |
          Evaluate whether the described output meets the stated criteria.
          Output: PASS or FAIL with a per-criterion breakdown.
  runtime:
    image: ghcr.io/joe2far/karo-harness-goose:local
    resources:
      requests: { cpu: "100m", memory: "256Mi" }
      limits:   { cpu: "1",    memory: "1Gi" }
  maxContextTokens: 128000
  onContextExhaustion: checkpoint
  dispatchable: true
  scaling:
    minInstances: 0
    maxInstances: 5               # review is high volume, allow more replicas
    startPolicy: OnDemand
    cooldownSeconds: 90
---
# ── Dispatcher ────────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: Dispatcher
metadata:
  name: coding-router
  namespace: coding-team
spec:
  mode: capability
  taskGraphSelector:
    matchLabels:
      team: coding
  capabilityRoutes:
    - capability: impl
      agentSpecRef: { name: coder-agent }
    - capability: review
      agentSpecRef: { name: reviewer-agent }
    - capability: eval
      agentSpecRef: { name: reviewer-agent }
  fallbackAgentSpecRef:
    name: reviewer-agent
  messaging:
    type: mailbox
    mailboxPattern: "{team}-{agentSpec}-mailbox"
---
# ── AgentTeam ─────────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentTeam
metadata:
  name: coding-team
  namespace: coding-team
spec:
  description: "Two-agent coding team: Claude Code for impl, Goose/Gemini for review."
  agents:
    - agentSpecRef: { name: coder-agent }
      role: executor
    - agentSpecRef: { name: reviewer-agent }
      role: reviewer
  dispatcherRef:
    name: coding-router
```

```bash
kubectl apply -f coding-team.yaml
```

### 5. Send tasks and confirm model routing

```bash
# Impl task → coder-agent (Claude Sonnet)
karo sling coding-team/coder-agent \
  "Implement a rate-limiter middleware in Go using token bucket" \
  --type impl

# Watch which pod came up
kubectl -n coding-team get pods -w
# NAME                                  READY   STATUS    …
# coding-team-coder-agent-…             2/2     Running   ← claude-code harness

karo logs coding-team/coder-agent
# [STUB/claude] Implementation for: Implement a rate-limiter …

# Review task → reviewer-agent (Gemini Flash)
karo sling coding-team/reviewer-agent \
  "Review the rate-limiter implementation in PR #789" \
  --type review

kubectl -n coding-team get pods -w
# NAME                                    READY   STATUS    …
# coding-team-reviewer-agent-…            2/2     Running   ← goose harness

karo logs coding-team/reviewer-agent
# [STUB/gemini] Review for: Review the rate-limiter …
```

### 6. End-to-end: implement → auto-review TaskGraph

A real development workflow chains the two agents:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TaskGraph
metadata:
  name: rate-limiter-feature
  namespace: coding-team
  labels:
    team: coding
spec:
  description: "Implement and review a rate-limiter middleware"
  ownerAgentRef:
    name: coder-agent
  dispatcherRef:
    name: coding-router
  tasks:
    - id: impl
      title: "Implement token-bucket rate limiter in Go"
      type: impl
      description: |
        Write a production-ready token-bucket rate limiter middleware for
        a net/http server. Include:
          - RateLimiter struct with configurable rate and burst
          - Per-IP limiting using sync.Map
          - HTTP handler that returns 429 when rate exceeded
          - Unit tests covering normal, burst, and exhausted cases
      deps: []
      priority: High
      addedBy: engineer
      addedAt: "2026-05-13T10:00:00Z"
      timeoutMinutes: 30
    - id: review
      title: "Review rate-limiter implementation"
      type: review
      description: |
        Review the implementation from task 'impl'. Check for:
          - Correctness of the token-bucket algorithm
          - Race conditions in sync.Map usage
          - Test coverage completeness
          - HTTP response codes and headers (Retry-After header)
      deps: [impl]
      priority: High
      addedBy: engineer
      addedAt: "2026-05-13T10:00:00Z"
      timeoutMinutes: 20
  dispatchPolicy:
    maxConcurrent: 1
    defaultTimeoutMinutes: 60
    retryPolicy:
      maxRetries: 1
      backoffSeconds: 30
      onExhaustion: EscalateToHuman
    allowAgentMutation: false
```

```bash
kubectl apply -f rate-limiter.yaml

# Watch both agents activate in sequence
kubectl -n coding-team get taskgraph rate-limiter-feature -w
kubectl -n coding-team get pods -w
```

Expected pod sequence:
1. `coder-agent` pod starts (Claude Code) → `impl` task runs.
2. `coder-agent` pod scales down after cooldown.
3. `reviewer-agent` pod starts (Goose) → `review` task runs.
4. Graph completes with both tasks `Closed`.

---

## Practical model selection guide

### Choosing a model per task type

| Task type | Recommended tier | Why |
|-----------|-----------------|-----|
| `impl` (complex code gen) | Claude Sonnet 4 / Opus 4 | Best at multi-file reasoning and precise code |
| `design` (architecture) | Claude Sonnet 4 / Gemini 2.0 Pro | Strong at structured output + trade-off analysis |
| `review` (code review) | Gemini 2.0 Flash / GPT-4o-mini | High throughput, good structured output, cheaper |
| `eval` (assertion checking) | Gemini 2.0 Flash / GPT-4o-mini | Cheap; runs many times per task |
| `infra` (shell/scripts) | Claude Sonnet 4 / Gemini 2.0 Flash | Depends on script complexity |
| `approval` | No model | Routes to AgentChannel |

### Choosing a harness per model provider

| Provider | Recommended harness | Notes |
|----------|-------------------|-------|
| Anthropic (direct, Bedrock, Vertex) | Claude Code (`karo-harness-claude-code`) | Native CLAUDE.md, built-in tools, Auto Mode |
| Anthropic (MIT/audit-sensitive) | Claw Code (`karo-harness-claw-code`) | Rust binary, smallest image, auditable |
| Google (Gemini), OpenAI, Ollama | Goose (`karo-harness-goose`) | Multi-provider, block/goose native support |
| Custom LangGraph / CrewAI | Custom image | Mount `.mcp.json` via ConfigMap; sidecar handles KARO tools |

### Three-tier cost example

A team with design + impl + review work can split costs like this:

```yaml
# Tier 1: heavy model (Claude Opus) for complex design only
modelConfig: claude-opus
agentSpec:   architect-agent   capabilities: [design]

# Tier 2: mid model (Claude Sonnet) for implementation
modelConfig: claude-sonnet
agentSpec:   coder-agent       capabilities: [impl, infra]

# Tier 3: cheap model (Gemini Flash) for high-volume review and eval
modelConfig: gemini-flash
agentSpec:   reviewer-agent    capabilities: [review, eval]
```

The Dispatcher routes automatically. Your monthly model bill is dominated by
`design` tasks (fewest, most expensive) and minimised on `review`/`eval`
tasks (most frequent, cheapest).

---

## Monitoring model usage

Once you have observability installed (see
[tutorial 09](./09-alerting-and-ops.md)), the `karo_model_tokens_total`
metric lets you see per-agent token spend:

```promql
# Total prompt tokens by agent (last 24h)
sum by (agentspec) (
  increase(karo_model_tokens_total{token_type="prompt"}[24h])
)

# Cost breakdown assuming $3/M prompt tokens for Sonnet, $0.15/M for Flash
sum by (agentspec) (
  increase(karo_model_tokens_total{token_type="prompt", agentspec="coder-agent"}[24h])
) * 3 / 1e6
+
sum by (agentspec) (
  increase(karo_model_tokens_total{token_type="prompt", agentspec="reviewer-agent"}[24h])
) * 0.15 / 1e6
```

---

## Troubleshooting

### Task goes to wrong agent

Check the Dispatcher's `capabilityRoutes`. The task's `--type` must match the
`capability` field exactly. Common mistakes:

- Sending `--type implement` instead of `--type impl` (the capability name in
  the AgentSpec must be `impl`).
- Forgetting to update the Dispatcher after adding a new capability.

```bash
kubectl -n coding-team describe dispatcher coding-router
```

### Goose agent pod starts but fails with "model not found"

The `gemini-flash` ModelConfig's `vertex.project` must be a real GCP project
for non-stub use. The `reviewerAgent` pod mounts the ModelConfig as an
environment variable and Goose uses it to configure its provider. With the
stub provider this never happens.

### "cannot pull ghcr.io/joe2far/karo-harness-goose:local"

The Goose harness image must be built and loaded into the kind nodes:

```bash
make local-images
# or specifically:
SKIP_CLAUDE=true make local-images   # if you only need the Goose harness
```

### Both agents try to claim the same task

Both agents having the same `capability` name and both being in
`capabilityRoutes` would cause this. The Dispatcher uses the **first matching
route** — there is no load-balancing between two routes with the same
capability. For load-balancing, increase `maxInstances` on a single AgentSpec.

---

## What's next

- [Tutorial 08](./08-sharing-and-teambinding.md) — package this coding team
  as a shareable Helm chart that names no API keys, then apply environment-
  specific bindings to run it on kind (stub), staging (GPT-4o-mini), and
  production (Claude Sonnet).
- [Tutorial 09](./09-alerting-and-ops.md) — alert on stuck tasks and tune
  timeouts per agent tier.
