# 05 — Loops and human-in-the-loop

Goal: let the agent run **autonomously** (on a schedule or in response
to events) and **escalate to a human** through a chat channel when it
needs approval.

## What you'll build

```
   namespace: karo-tutorial
   ┌────────────────────────────────────────────────────────────┐
   │                                                            │
   │   AgentLoop: planner-loop   ← NEW                          │
   │     triggers:                                              │
   │       - cron: "*/5 * * * *"     (every 5 min)              │
   │       - event: TaskFailed on TaskGraph "*"                 │
   │     dispatcherRef: tutorial-router                         │
   │                                                            │
   │   AgentChannel: tutorial-slack   ← NEW (optional)          │
   │     platform.type: slack                                   │
   │     approvals: routes 'approval' tasks to channel          │
   │                                                            │
   │   TaskGraph: approve-design  ← uses an approval task       │
   │     - design  (planner)                                    │
   │     - approval (channel reads response from human)         │
   │     - impl    (greeter, blocked on approval)               │
   │                                                            │
   └────────────────────────────────────────────────────────────┘

   Cron fires ──► AgentLoop submits a graph ──► design runs ──►
     approval task posted to Slack ──► human types "approve" ──►
       impl unblocks ──► done.
```

The Slack piece is optional. The tutorial shows a `platform: webhook`
fallback so you can complete it without a Slack workspace.

## Concepts

### `AgentLoop`

Schedules autonomous runs of an agent. The trigger types:

- `cron` — standard 5-field cron expression (`"*/5 * * * *"`).
  **Implemented in v0.4.0-alpha** — the AgentLoop controller creates a
  Kubernetes `CronJob` per cron trigger.
- `event` — fires when a Kubernetes event matches `source.kind`,
  `source.name`, and `source.event`. The schema validates these
  triggers but the operator **does not yet dispatch them** in
  v0.4.0-alpha — AgentLoops with event triggers reconcile cleanly and
  surface a `TriggersImplemented: False` status condition explaining
  why.
- `webhook` — POST endpoint that fires the loop when called.
  **Schema-validated but not yet dispatched** in v0.4.0-alpha, same as
  event triggers.

When a cron trigger fires, the CronJob runs an image
(`ghcr.io/karo-dev/loop-trigger:latest`) that is expected to create a
fresh TaskGraph and submit it via the named `dispatcherRef`. As of
v0.4.0-alpha that image is not published from this repo — wire up your
own image, or treat the AgentLoop here as a declarative scaffolding
exercise.

`concurrencyPolicy` controls what happens if a previous run is still in
flight: `Allow` (run them in parallel up to `maxConcurrent`), `Forbid`
(skip), `Replace` (cancel the prior run and start over).

### `AgentChannel`

Two-way communication with humans, scoped to one platform:

- `platform.type: slack | telegram | discord | teams | webhook`. Each
  type has its own nested config (`platform.slack`,
  `platform.webhook`, …).
- `inbound` — how messages from the platform reach KARO.
  `defaultTeamRef` says which team gets the incoming work; `mode` is
  one of `task-creation | human-override | auto`.
- `outbound` — what KARO posts to the platform. `notifyOn` is a list of
  events (`taskGraphCreated`, `taskFailed`, …); `format` is `summary |
  detailed | minimal`.
- `approvals` — how `approval` tasks are handled. The Dispatcher routes
  any task with `type: approval` to the channel. The channel posts a
  prompt to the configured platform and **blocks the task** until the
  human responds. On "approve" / "yes" the task moves to `Closed`; on
  "deny" / "no" it moves to `Failed`. The fields are `enabled`,
  `style` (`interactive | reply`), `timeoutMinutes`, and `onTimeout`
  (`Fail | Escalate | Approve`).

### `type: approval` tasks

This is the one task type that doesn't go through an agent. The
Dispatcher recognises it and forwards it to the `AgentChannel` that
matches the team. The channel manages the human conversation. When the
task closes, the DAG's downstream tasks unblock the same way they
would after any other task closes.

## Steps

### Path A: Webhook channel (no Slack required)

This is the **default tutorial path**. It uses
[webhook.site](https://webhook.site) or your own endpoint so you can
inspect the approval prompt without a Slack workspace. To approve, you
manually `kubectl patch` the task — exactly what the channel would do
once it parsed a Slack reply.

#### 1. Create a `webhook` channel

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: AgentChannel
metadata:
  name: tutorial-webhook
  namespace: karo-tutorial
spec:
  platform:
    type: webhook
    webhook:
      # KARO POSTs outbound notifications here. webhook.site is a good
      # endpoint for tutorials — replace with your own token.
      outboundUrl: "https://webhook.site/<your-token>"
      # Inbound URL: where KARO listens for replies. For this tutorial
      # we don't run a real inbound handler — approvals are completed
      # by `kubectl patch` below. Point it anywhere reachable.
      inboundUrl: "http://localhost/dev-null"
      authSecret:
        name: webhook-auth
        key: SECRET
  inbound:
    defaultTeamRef:
      name: tutorial-team
    mode: human-override
  outbound:
    notifyOn:
      - taskGraphCreated
      - taskGraphCompleted
      - taskFailed
      - approvalRequired
    format: detailed
  approvals:
    enabled: true
    style: reply
    timeoutMinutes: 60
    onTimeout: Fail
```

```bash
kubectl -n karo-tutorial create secret generic webhook-auth \
  --from-literal=SECRET="dummy-secret-for-tutorial"
kubectl apply -f channel-webhook.yaml
```

#### 2. Apply a TaskGraph with an approval task

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: TaskGraph
metadata:
  name: approve-design
  namespace: karo-tutorial
  labels:
    team: tutorial
spec:
  description: "Design, get approval, then implement."
  ownerAgentRef:   { name: planner-agent }
  dispatcherRef:   { name: tutorial-router }
  tasks:
    - id: design
      title: "Draft a small design"
      type: design
      deps: []
      priority: High
      addedBy: tutorial-05
      addedAt: "2026-05-13T12:00:00Z"
      timeoutMinutes: 10
    - id: approve
      title: "Approve the design before we implement"
      type: approval
      deps: [design]
      priority: High
      addedBy: tutorial-05
      addedAt: "2026-05-13T12:00:00Z"
      timeoutMinutes: 60
      description: |
        Review the draft design produced by `design`. Reply `approve` to
        proceed to implementation, or `deny` to abort.
    - id: impl
      title: "Implement the approved design"
      type: impl
      deps: [approve]
      priority: Medium
      addedBy: tutorial-05
      addedAt: "2026-05-13T12:00:00Z"
      timeoutMinutes: 20
  dispatchPolicy:
    maxConcurrent: 2
    defaultTimeoutMinutes: 30
    retryPolicy:
      maxRetries: 0
      backoffSeconds: 0
      onExhaustion: Fail
    allowAgentMutation: false
```

```bash
kubectl apply -f taskgraph-approval.yaml
```

#### 3. Watch the flow

```bash
kubectl -n karo-tutorial get taskgraph approve-design -w
```

- `design` runs on the planner, closes.
- `approve` enters `Open`, then the channel controller flips it to
  `AwaitingApproval`, sets `assignedTo: channel:tutorial-webhook`, and
  POSTs the approval prompt to your webhook URL (visit webhook.site to
  see the payload).
- `impl` is `Blocked` on `approve`.

You can confirm the intermediate state with:

```bash
kubectl -n karo-tutorial get taskgraph approve-design \
  -o jsonpath='{.status.taskStatuses.approve.phase}{"\n"}'
# → AwaitingApproval
```

#### 4. Approve manually (simulating the human reply)

For the webhook channel there's no inbound parser, so we close the
approval by patching the task's phase to `Closed`:

```bash
kubectl -n karo-tutorial patch taskgraph approve-design \
  --subresource=status --type=merge \
  -p '{"status":{"taskStatuses":{"approve":{"phase":"Closed"}}}}'
```

(In a Slack / Telegram / Discord setup, the channel does this
automatically when the human types `approve`. The webhook platform
delivers outbound notifications but doesn't ship an inbound parser —
that's the tradeoff for the simplest setup.)

`impl` should now move from `Blocked` → `Open` → `Closed`.

### Path B: Slack channel (optional)

If you have a Slack workspace and bot credentials, replace the channel
with this and skip the manual patch:

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: AgentChannel
metadata:
  name: tutorial-slack
  namespace: karo-tutorial
spec:
  platform:
    type: slack
    slack:
      appCredentialSecret:
        name: slack-app-credentials
        key: BOT_TOKEN
      signingSecret:
        name: slack-signing-secret
        key: SIGNING_SECRET
      channelId: "C0123456789"           # ← your channel
      socketMode: true                   # easiest for local dev
      requireMention: true
      allowDirectMessages: true
      threadReplies: true
  inbound:
    defaultTeamRef:
      name: tutorial-team
    mode: human-override
  outbound:
    notifyOn:
      - taskGraphCreated
      - taskGraphCompleted
      - taskFailed
      - approvalRequired
    format: summary
  approvals:
    enabled: true
    style: interactive
    timeoutMinutes: 30
    onTimeout: Escalate
```

With Slack wired, the `approve` task posts a message that says "reply
`approve` or `deny` in thread". The channel watches inbound, parses the
reply, and closes/fails the task.

### Adding an AgentLoop

Apply this AgentLoop alongside the team. The cron trigger creates a
Kubernetes CronJob; the event trigger reconciles but emits a
`TriggersImplemented: False` condition until the operator wires up
event dispatch.

```yaml
---
apiVersion: karo.dev/v1alpha1
kind: AgentLoop
metadata:
  name: planner-loop
  namespace: karo-tutorial
spec:
  agentSpecRef:   { name: planner-agent }
  dispatcherRef:  { name: tutorial-router }
  triggers:
    - type: cron
      schedule: "*/5 * * * *"
    - type: event
      source:
        kind: TaskGraph
        name: "*"
        event: TaskFailed
  contextCarryover: true
  loopPrompt:
    inline: |
      Review the most recent design in memory. Identify one improvement
      and write a follow-up note to memory.
  concurrencyPolicy: Forbid
  maxConcurrent: 1
```

```bash
kubectl apply -f agent-loop.yaml
kubectl -n karo-tutorial get agentloop -w

# Confirm the controller's honest report of what it actually fires:
kubectl -n karo-tutorial describe agentloop planner-loop \
  | grep -A 3 'TriggersImplemented'
# → Status: False, Reason: PartialTriggerSupport
# → Message: ... event(TaskGraph/*/TaskFailed) is a no-op ...

# Confirm the CronJob landed (cron is the only path that's actually
# dispatched in v0.4.0-alpha):
kubectl -n karo-tutorial get cronjob -l karo.dev/agentloop=planner-loop
```

Disable when you've seen the loop reconcile and the CronJob land —
leaving a cron loop on in a tutorial namespace will keep firing the
loop-trigger image (which 404s in v0.4.0-alpha) on every tick:

```bash
kubectl -n karo-tutorial delete agentloop planner-loop
```

## Verify

- `kubectl -n karo-tutorial get taskgraph approve-design` ends at
  `STATUS=Completed` once the approval is in.
- `kubectl -n karo-tutorial describe agentloop planner-loop` shows a
  `ScheduleValid: True` condition and a `TriggersImplemented` condition
  that's True only if every declared trigger is cron.
- The CronJob created for the cron trigger appears under
  `kubectl get cronjob -n karo-tutorial`.
- If you pointed at webhook.site (path A), you can see the JSON payload
  KARO posted when the approval task fired.

## Troubleshooting

### Approval task is stuck `Open` forever

`AgentChannel.approvals.enabled` must be `true`, the channel must be
healthy (`kubectl describe agentchannel tutorial-webhook`), and the
`team` label has to match (or the channel needs to be referenced via
the team's `policyRef` chain — see the spec on team channel scoping).

For path A you have to patch the status yourself; there's no inbound
parser for a webhook channel.

### AgentLoop fires (cron tick happens) but no TaskGraph appears

In v0.4.0-alpha the cron CronJob runs an image
`ghcr.io/karo-dev/loop-trigger:latest` that is not built by this repo.
You'll see the CronJob's pod going into `ImagePullBackOff`:

```bash
kubectl get pods -n karo-tutorial -l karo.dev/agentloop=planner-loop
```

Until a real loop-trigger image is wired, the AgentLoop demo here is
declarative scaffolding only — it surfaces the right resources but
doesn't synthesize TaskGraphs. Track the loop's
`TriggersImplemented` condition (see step "Adding an AgentLoop").

### `requireSandboxForExecute` blocks a tool call

That's an `AgentPolicy.toolCalls.requireSandboxForExecute: true`
denying a tool call from an agent that has no `sandboxClassRef`. Either
add a `SandboxClass` and reference it on the AgentSpec, or relax the
policy in your namespace.

## What's next

You've now touched every CRD with a runtime role. To go further:

- **`SandboxClass`** — wrap tool execution in gVisor + a NetworkPolicy.
  Required before you grant the agent `execute` permissions in
  production. See `examples/dev-team/02-infrastructure.yaml` for a
  reference.
- **Production hardening** — TLS, OIDC, signed images, observability.
  Start from the [local-deployment guide](../local-deployment-guide.md)
  and the [GKE deployment guide](../gke-deployment-guide.md).
- **Custom harnesses** — KARO is framework-agnostic. The
  [agent-runtime-mcp spec section](../karo-spec-v0.4.0-alpha.md) shows
  the 8 MCP tools any harness must speak.

When you find rough edges or steps that didn't work as the tutorial
described — that's the feedback the tutorials are here to surface. File
the issue with the tutorial number, the step, and the output you got.
