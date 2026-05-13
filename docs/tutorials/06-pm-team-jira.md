# 06 — A real PM team: Jira-integrated agents on kind

Goal: build a six-agent project management team that reviews change requests,
maintains a backlog, and posts weekly progress — all on your local kind
cluster, no API keys required (stub provider). By the end you can sling a
Jira ticket ID to `cr-reviewer` and watch the full review-and-approve cycle
complete, with a human approval gate in the loop.

This tutorial is longer than 01–05 because it is a *real* setup. Every step
mirrors what you would do in production; only the credentials and model are
different (stub for local, real provider on EKS/GKE).

---

## What you'll build

```
namespace: pm-team
┌─────────────────────────────────────────────────────────────────────┐
│                                                                     │
│  ModelConfig:   stub-model (provider: stub — no API key needed)     │
│                                                                     │
│  AgentSpecs:                                                        │
│    epic-creator       capabilities: [design]                        │
│    story-creator      capabilities: [design]                        │
│    backlog-refiner    capabilities: [review]                        │
│    progress-reporter  capabilities: [review]                        │
│    deploy-approver    capabilities: [infra]                         │
│    cr-reviewer        capabilities: [review]                        │
│                                                                     │
│  AgentTeam:     pm-team                                             │
│    members:     all six agents                                      │
│    dispatcherRef: pm-router                                         │
│                                                                     │
│  Dispatcher:    pm-router                                           │
│    design  → epic-creator / story-creator (fallback)                │
│    review  → cr-reviewer (or backlog-refiner / progress-reporter)   │
│    infra   → deploy-approver                                        │
│    approval → AgentChannel (pm-approvals)                           │
│                                                                     │
│  AgentChannel:  pm-approvals                                        │
│    platform: webhook  (upgrade to Slack when ready)                 │
│    approvals.enabled: true                                          │
│                                                                     │
│  AgentLoop:     weekly-reporter   cron "0 9 * * MON"               │
│  AgentLoop:     weekly-refiner    cron "0 15 * * FRI"              │
│                                                                     │
└─────────────────────────────────────────────────────────────────────┘

CR review flow (triggered by karo sling):

  karo sling pm-team/cr-reviewer "Review PR #456 for JIRA-789"
    └─► TaskGraph: cr-JIRA-789
          ├─ review   (cr-reviewer)     — reads the PR, writes verdict
          ├─ approval (pm-approvals)    — human confirms: approve or deny
          └─ infra    (deploy-approver) — blocked on approval; marks JIRA ready
```

---

## Prerequisites

- Completed [tutorial 00](./00-install-karo-locally.md) — kind cluster +
  operator running.
- The `karo` alias is on your `$PATH`.

You do **not** need a Jira account, a Slack workspace, or an LLM API key for
this tutorial. The stub model provider answers every task with a canned
response so the full orchestration loop can run offline.

---

## Concepts introduced

### Stub model provider

`ModelConfig.spec.provider: stub` makes the agent-runtime-mcp sidecar return
a canned string per task type instead of calling a real LLM. Responses are
templated with the task title so you can tell them apart in logs.

The stub provider is blocked in namespaces annotated
`karo.dev/disable-stub-provider: "true"` — your production namespaces should
carry that annotation. For local development it is the recommended default.

### Per-capability routing across multiple agents of the same type

In tutorial 02 each capability mapped to exactly one agent. In this tutorial
both `epic-creator` and `story-creator` advertise `design` capability — the
Dispatcher routes to `epic-creator` by default, and `story-creator` is
available when you address it explicitly via `karo sling
pm-team/story-creator`.

### TaskGraph with an approval gate

The CR review flow uses a three-task graph: the `review` task runs
automatically; the `approval` task blocks the graph and waits for a human
response on the `AgentChannel`; the `infra` task only runs after approval
closes.

### AgentLoop for recurring work

`AgentLoop` schedules autonomous runs using standard cron expressions. In
v0.4.0-alpha cron triggers create a Kubernetes `CronJob`; event and webhook
triggers are schema-validated but not yet dispatched (see tutorial 05). For
weekly reporting and backlog refinement, cron is what you want.

---

## Steps

### 1. Create the namespace

```bash
kubectl create namespace pm-team
kubectl label namespace pm-team karo.dev/managed=true

# Stub provider is safe because this is a local dev namespace.
# Remove this annotation (or set to "true") on production clusters.
kubectl annotate namespace pm-team karo.dev/disable-stub-provider=false
```

### 2. Apply the core resources

Save the following as `pm-team-core.yaml` and apply it:

```yaml
---
# ── Stub ModelConfig (no real API key needed) ────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: ModelConfig
metadata:
  name: stub-model
  namespace: pm-team
spec:
  provider: stub
  stub:
    latencyMs: 300           # simulate realistic latency
    responses:
      - matchTaskType: design
        body: |
          [STUB] Design output for: {{ .task.title }}
          - Objective: derived from task description
          - Approach: three options with trade-offs
          - Recommendation: option A
      - matchTaskType: review
        body: |
          [STUB] Review completed for: {{ .task.title }}
          Verdict: APPROVED
          Summary: no blocking issues found (stub response)
      - matchTaskType: infra
        body: |
          [STUB] Deployment check for: {{ .task.title }}
          All gates passed. Ready for merge.
      - default: |
          [STUB] Task completed: {{ .task.title }}
---
# ── AgentPolicy (shared guardrails for all pm-team agents) ───────────────
apiVersion: karo.dev/v1alpha1
kind: AgentPolicy
metadata:
  name: pm-policy
  namespace: pm-team
spec:
  targetSelector:
    matchLabels:
      team: pm
  models:
    allowedProviders: [stub, anthropic, vertex, bedrock]
    requireMinContextWindow: 32000
  toolCalls:
    maxPerMinute: 60
    maxPerLoop: 200
    requireSandboxForExecute: false
  loop:
    maxIterationsPerRun: 50
    maxRunDurationMinutes: 30
  taskGraph:
    allowMutation: true          # agents can add follow-up tasks
    mutationScope: [append]      # can only add to end of graph
    requireAuditTrail: true
  audit:
    enabled: true
    logLevel: Full
    logDestination:
      type: stdout
    retentionDays: 90
  escalation:
    onPolicyViolation: Block
---
# ── epic-creator ─────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: epic-creator
  namespace: pm-team
  labels:
    team: pm
    role: orchestrator
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are an epic-creator agent for a software engineering team.
      Given a high-level requirement or business goal, you produce a
      well-structured Jira epic with:
        - A clear epic title and summary
        - Acceptance criteria (bullet list)
        - Scope boundaries (in/out of scope)
        - Rough effort estimate (S/M/L/XL)
      Be concise. Output Markdown that could be pasted directly into Jira.
  capabilities:
    - name: design
      skillPrompt:
        inline: |
          Produce a Jira epic for the requirement described in the task.
          Format: ## Title, ## Summary, ## Acceptance Criteria, ## Scope,
          ## Estimate.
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
    cooldownSeconds: 180
---
# ── story-creator ─────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: story-creator
  namespace: pm-team
  labels:
    team: pm
    role: executor
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are a story-creator agent. Given an epic or a product requirement,
      you break it down into INVEST-compliant user stories:
        - Each story fits in one sprint (≤ 5 story points)
        - Format: "As a <role> I want <goal> so that <value>"
        - Acceptance criteria per story (Given/When/Then)
      Output one story per Markdown section.
  capabilities:
    - name: design
      skillPrompt:
        inline: |
          Break the described epic or requirement into user stories.
          Each story: title, user story sentence, acceptance criteria,
          story points estimate.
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
    cooldownSeconds: 180
---
# ── backlog-refiner ───────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: backlog-refiner
  namespace: pm-team
  labels:
    team: pm
    role: reviewer
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are a backlog-refiner agent. Given a list of backlog items, you:
        - Flag stories that are too large or ambiguous
        - Suggest splitting large stories
        - Re-rank items by value/risk/effort
        - Identify blockers and dependencies between items
      Output a refined backlog as a prioritized list with notes on each item.
  capabilities:
    - name: review
      skillPrompt:
        inline: |
          Review and refine the backlog items described. Output:
          1. Items to split (with suggestions)
          2. Reprioritized list (top 10)
          3. Identified blockers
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
    cooldownSeconds: 180
---
# ── progress-reporter ─────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: progress-reporter
  namespace: pm-team
  labels:
    team: pm
    role: reviewer
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are a progress-reporter agent. You produce weekly status reports
      for the engineering team and its stakeholders. A good report covers:
        - Items completed this week (Done)
        - Items in progress (WIP) and their blockers
        - What's planned for next week
        - Risk flags (anything at risk of missing sprint target)
      Be factual and brief. Prefer bullet points over prose.
  capabilities:
    - name: review
      skillPrompt:
        inline: |
          Generate a weekly progress report using the context provided.
          Sections: Done, In Progress, Planned, Risks.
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
    cooldownSeconds: 180
---
# ── deploy-approver ───────────────────────────────────────────────────────
# This agent runs pre-deployment checks (policy, manifest review, diff
# analysis) and marks the deployment ready. The actual human sign-off
# is handled by the AgentChannel below — this agent only covers the
# automated pre-flight checks before the approval task is created.
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: deploy-approver
  namespace: pm-team
  labels:
    team: pm
    role: reviewer
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are a deploy-approver agent. Before any change is merged to
      production you perform a final pre-flight check:
        - Does the change pass the team's Definition of Done?
        - Are there open blocking issues on the linked Jira ticket?
        - Does the deployment manifest comply with the org's infra policy?
      Output PASS or FAIL with a one-paragraph rationale.
  capabilities:
    - name: infra
      skillPrompt:
        inline: |
          Run a pre-deployment checklist for the described change.
          Confirm: DoD met, no blocking Jira issues, policy compliant.
          Output: PASS or FAIL + rationale.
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
    cooldownSeconds: 180
---
# ── cr-reviewer ───────────────────────────────────────────────────────────
# Primary entry point for change request review flows.
# You sling Jira IDs or PR descriptions to this agent.
apiVersion: karo.dev/v1alpha1
kind: AgentSpec
metadata:
  name: cr-reviewer
  namespace: pm-team
  labels:
    team: pm
    role: reviewer
spec:
  modelConfigRef:
    name: stub-model
  systemPrompt:
    inline: |
      You are a cr-reviewer agent. When given a change request (PR number,
      Jira ID, or description), you produce a structured code/design review:
        - Summary of what changed and why
        - Potential issues (bugs, security, performance, maintainability)
        - Scope of impact (modules, APIs, data models affected)
        - Verdict: APPROVED / CHANGES REQUESTED / NEEDS DISCUSSION
      Be specific. Reference line numbers or field names when relevant.
  capabilities:
    - name: review
      skillPrompt:
        inline: |
          Produce a complete change request review for the described item.
          Structure: Summary, Issues Found, Impact Scope, Verdict.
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
    cooldownSeconds: 180
---
# ── AgentChannel (human approvals over webhook) ───────────────────────────
# In production swap platform.type to slack/teams and supply real
# credentials via TeamBinding. The webhook platform is used here so
# the tutorial needs no chat workspace.
apiVersion: karo.dev/v1alpha1
kind: AgentChannel
metadata:
  name: pm-approvals
  namespace: pm-team
spec:
  platform:
    type: webhook
    webhook:
      outboundUrl: "https://webhook.site/your-token-here"   # replace or leave as is
      inboundUrl: "http://localhost/dev-null"
      authSecret:
        name: pm-webhook-secret
        key: SECRET
  inbound:
    defaultTeamRef:
      name: pm-team
    mode: human-override
  outbound:
    notifyOn:
      - approvalRequired
      - taskGraphCompleted
      - taskFailed
    format: detailed
  approvals:
    enabled: true
    style: reply
    timeoutMinutes: 480        # 8 hours — enough for a working day
    onTimeout: Escalate
---
# ── Dispatcher ────────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: Dispatcher
metadata:
  name: pm-router
  namespace: pm-team
spec:
  mode: capability
  taskGraphSelector:
    matchLabels:
      team: pm
  capabilityRoutes:
    # design tasks: epic-creator is primary, story-creator is fallback
    - capability: design
      agentSpecRef:
        name: epic-creator
    # review tasks: cr-reviewer handles CR flows; backlog-refiner and
    # progress-reporter are reached by pinning via karo sling <team>/<agent>
    - capability: review
      agentSpecRef:
        name: cr-reviewer
    # infra tasks: pre-deployment checks
    - capability: infra
      agentSpecRef:
        name: deploy-approver
  fallbackAgentSpecRef:
    name: cr-reviewer
  messaging:
    type: mailbox
    mailboxPattern: "{team}-{agentSpec}-mailbox"
---
# ── AgentTeam ─────────────────────────────────────────────────────────────
apiVersion: karo.dev/v1alpha1
kind: AgentTeam
metadata:
  name: pm-team
  namespace: pm-team
spec:
  description: |
    Project management team: epic and story creation, CR review,
    backlog refinement, progress reporting, and deployment approval.
  agents:
    - agentSpecRef: { name: epic-creator }
      role: orchestrator
    - agentSpecRef: { name: story-creator }
      role: executor
    - agentSpecRef: { name: backlog-refiner }
      role: reviewer
    - agentSpecRef: { name: progress-reporter }
      role: reviewer
    - agentSpecRef: { name: cr-reviewer }
      role: reviewer
    - agentSpecRef: { name: deploy-approver }
      role: reviewer
  sharedResources:
    modelConfigRef:
      name: stub-model
  dispatcherRef:
    name: pm-router
  policyRef:
    name: pm-policy
```

Create the webhook secret and apply:

```bash
kubectl -n pm-team create secret generic pm-webhook-secret \
  --from-literal=SECRET="dev-dummy-secret"

kubectl apply -f pm-team-core.yaml
```

### 3. Verify the wiring

```bash
# All six AgentSpecs + six mailboxes + Dispatcher + AgentTeam + Channel
karo list

# Mailboxes (one per agent, created by AgentTeam controller)
kubectl -n pm-team get agentmailbox

# All resources Ready (no AgentInstances yet — scaled to 0)
kubectl -n pm-team get modelconfig,agentspec,dispatcher,agentteam,agentchannel
```

Expected: six mailboxes named `pm-team-<agent>-mailbox`, all AgentSpecs in
`Phase: Ready`, no pods running. That is the correct idle state.

### 4. Send your first task to the cr-reviewer

The most common operation for this team: give the `cr-reviewer` a Jira ticket
ID and let it produce a review verdict.

```bash
karo sling pm-team/cr-reviewer \
  "Review PR #456 implementing JIRA-789: Add JWT refresh token rotation. \
   The PR modifies auth/token.go and adds three new endpoints." \
  --type review
```

Watch:

```bash
kubectl -n pm-team get taskgraph -w
karo logs pm-team/cr-reviewer
```

You'll see the stub model return its canned review verdict. The TaskGraph
completes in seconds.

### 5. The full CR-review-and-approve workflow

For changes that require a human sign-off before they can be merged, use a
three-task `TaskGraph` instead of a one-shot sling. Save as `cr-JIRA-789.yaml`:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TaskGraph
metadata:
  name: cr-jira-789
  namespace: pm-team
  labels:
    team: pm
    jira: JIRA-789
spec:
  description: "CR review + approval gate for JIRA-789 / PR #456"
  ownerAgentRef:
    name: cr-reviewer
  dispatcherRef:
    name: pm-router
  tasks:
    - id: review
      title: "Review PR #456 (JIRA-789): JWT refresh token rotation"
      type: review
      description: |
        Perform a full code review of PR #456 which adds JWT refresh token
        rotation to auth/token.go. Check for:
          - Security: token entropy, expiry handling, revocation
          - Correctness: rotation logic, edge cases on concurrent refresh
          - API contract: new endpoint signatures match OpenAPI spec
        Output a structured review with verdict (APPROVED / CHANGES REQUESTED).
      deps: []
      priority: High
      addedBy: on-call
      addedAt: "2026-05-13T09:00:00Z"
      timeoutMinutes: 30
    - id: approve
      title: "Human sign-off: approve JIRA-789 for merge?"
      type: approval
      description: |
        The cr-reviewer has completed its review (see task 'review' output).
        Please review the verdict and reply:
          - "approve" → marks JIRA-789 as approved and unblocks deployment
          - "deny <reason>" → blocks merge, returns change to author
      deps: [review]
      priority: High
      addedBy: on-call
      addedAt: "2026-05-13T09:00:00Z"
      timeoutMinutes: 480
    - id: pre-deploy
      title: "Pre-deployment check: JIRA-789"
      type: infra
      description: |
        Run the deploy-approver pre-flight checklist for JIRA-789.
        Confirm the Definition of Done is met and no Jira blockers remain.
      deps: [approve]
      priority: Medium
      addedBy: on-call
      addedAt: "2026-05-13T09:00:00Z"
      timeoutMinutes: 15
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
kubectl apply -f cr-JIRA-789.yaml
```

Watch the flow:

```bash
# Overall graph status
kubectl -n pm-team get taskgraph cr-jira-789 -w

# Per-task status in real time
watch -n 3 'kubectl -n pm-team get taskgraph cr-jira-789 \
  -o jsonpath="{.status.taskStatuses}" | jq'
```

Sequence:
1. `review` → Dispatched → InProgress → Closed (stub verdict: APPROVED)
2. `approve` → Open → AwaitingApproval (channel posts to webhook URL)
3. `pre-deploy` → Blocked (waiting for `approve`)

Simulate the human approving (for the webhook channel — no inbound parser):

```bash
kubectl -n pm-team patch taskgraph cr-jira-789 \
  --subresource=status --type=merge \
  -p '{"status":{"taskStatuses":{"approve":{"phase":"Closed"}}}}'
```

Now `pre-deploy` unblocks, `deploy-approver` pod starts, runs the pre-flight
check, and the graph completes.

```bash
kubectl -n pm-team get taskgraph cr-jira-789
# STATUS: Completed
```

### 6. Add the weekly loops

Two `AgentLoop` resources drive the recurring work:

```yaml
---
# Weekly progress report every Monday at 09:00 UTC
apiVersion: karo.dev/v1alpha1
kind: AgentLoop
metadata:
  name: weekly-reporter
  namespace: pm-team
spec:
  agentSpecRef:   { name: progress-reporter }
  dispatcherRef:  { name: pm-router }
  triggers:
    - type: cron
      schedule: "0 9 * * MON"
  loopPrompt:
    inline: |
      Generate the weekly engineering progress report for the pm-team.
      Pull completed tasks from memory, summarise WIP, flag any risks.
      Target audience: engineering manager and product stakeholders.
  contextCarryover: true
  concurrencyPolicy: Forbid
  maxConcurrent: 1
---
# Weekly backlog refinement every Friday at 15:00 UTC
apiVersion: karo.dev/v1alpha1
kind: AgentLoop
metadata:
  name: weekly-refiner
  namespace: pm-team
spec:
  agentSpecRef:   { name: backlog-refiner }
  dispatcherRef:  { name: pm-router }
  triggers:
    - type: cron
      schedule: "0 15 * * FRI"
  loopPrompt:
    inline: |
      Review the current sprint backlog. Identify any stories that are
      too large (> 5 SP), ambiguous, or blocked. Suggest splits and
      priority adjustments for next sprint planning.
  contextCarryover: false
  concurrencyPolicy: Forbid
  maxConcurrent: 1
```

```bash
kubectl apply -f pm-loops.yaml

# Confirm CronJobs landed
kubectl -n pm-team get cronjob
# NAME              SCHEDULE       SUSPEND   ACTIVE
# weekly-reporter   0 9 * * MON   False      0
# weekly-refiner    0 15 * * FRI  False      0
```

> **v0.4.0-alpha note:** The CronJob runs `ghcr.io/karo-dev/loop-trigger:latest`
> which is not yet published from this repo. The CronJob will exist and fire on
> schedule, but the trigger pod will go `ImagePullBackOff` because the image
> doesn't exist. The loop reconciles cleanly and the CronJob is the right
> scaffolding; track progress on the loop-trigger image in the
> [GitHub issues](https://github.com/joe2far/karo/issues). Until then, use
> `karo sling pm-team/progress-reporter "Weekly report" --type review` to fire
> the reporter manually.

### 7. Try the other agents

```bash
# Create an epic from a business requirement
karo sling pm-team/epic-creator \
  "We need to add SSO via SAML 2.0 to the customer portal" \
  --type design

# Break an epic into stories
karo sling pm-team/story-creator \
  "Epic: SAML 2.0 SSO for customer portal. \
   Break into implementable user stories for a two-week sprint." \
  --type design

# Manual backlog refinement (outside the weekly cron)
karo sling pm-team/backlog-refiner \
  "Refine: JIRA-800 (5SP add SSO), JIRA-801 (8SP migrate users), \
   JIRA-802 (3SP update docs)" \
  --type review
```

---

## Verify

```bash
# All mailboxes at zero (all work drained)
karo mailbox pm-team

# All TaskGraphs Completed
kubectl -n pm-team get taskgraph

# Agent pods scaled back to zero (OnDemand, cooldownSeconds elapsed)
kubectl -n pm-team get pods

# CronJobs registered
kubectl -n pm-team get cronjob

# Channel is healthy
kubectl -n pm-team describe agentchannel pm-approvals
```

---

## Troubleshooting

### A task routes to the wrong agent

The Dispatcher routes by `type`, not by the agent you named in `karo sling`.
`karo sling pm-team/story-creator "…" --type design` will route to
`epic-creator` because the Dispatcher's `capabilityRoutes` maps `design →
epic-creator`.

To pin to `story-creator`, either:

1. Add a second `capabilityRoutes` entry with a distinct capability name (e.g.
   `story`) and give `story-creator` that capability:

   ```yaml
   capabilityRoutes:
     - { capability: design, agentSpecRef: { name: epic-creator } }
     - { capability: story,  agentSpecRef: { name: story-creator } }
   ```

2. Or target the agent directly — `karo sling pm-team/story-creator` looks up
   the story-creator's mailbox name and posts there, bypassing capability
   routing.

### `approve` task stays `AwaitingApproval` forever

For the webhook channel there is no inbound parser — you must patch the
task status manually (shown in step 5). For real approval flows, swap to a
Slack channel with `socketMode: true` and the channel's inbound handler will
close the task automatically. See tutorial 05 path B.

### Agent pod starts but returns "stub: unsupported" error

Make sure the `ModelConfig.spec.provider` is `stub` and that the namespace
does **not** have the annotation `karo.dev/disable-stub-provider: "true"`. If
the annotation is set to `"true"`, the sidecar refuses to serve stub responses.

### CronJob pods crash with `ImagePullBackOff`

Expected in v0.4.0-alpha — the loop-trigger image is not yet published.
See the note in step 6. Use `karo sling` to fire agents manually in the
meantime.

### "no Dispatcher in namespace" from `karo sling`

Make sure you applied `pm-team-core.yaml` fully. `kubectl get dispatcher -n
pm-team` should return `pm-router`.

---

## Adapting this to a different domain

The PM team above is a blueprint. The same structure works for any team of
specialised agents. For an **SRE team**, the agent names and prompts change
but the wiring is identical:

| PM role       | SRE equivalent     | capabilities |
|---------------|--------------------|--------------|
| epic-creator  | rca-creator        | design       |
| story-creator | incident-helper    | design       |
| backlog-refiner | alert-triager    | review       |
| progress-reporter | sre-reporter   | review       |
| cr-reviewer   | change-reviewer    | review       |
| deploy-approver | oncall-approver  | infra        |

The TaskGraph for an SRE incident flow:

```
alert-fired  →  rca-creator (design)
             →  incident-helper (design): mitigation plan
             →  oncall-approver (approval): confirm rollback
             →  change-reviewer (review): post-incident review
```

See [tutorial 08](./08-sharing-and-teambinding.md) for how to package this
as a shareable Helm chart so your SRE team can reuse the wiring with their
own model credentials.

---

## What's next

- [Tutorial 07](./07-multi-model-routing.md) — use a **different model or
  harness per agent**: Gemini/Goose for review tasks, Claude Code for
  implementation, to optimise cost and quality.
- [Tutorial 08](./08-sharing-and-teambinding.md) — share the PM team chart
  across environments and colleagues without leaking credentials.
- [Tutorial 09](./09-alerting-and-ops.md) — set up alerts for stuck tasks
  and a runbook for recovering a hung agent.
