# 09 — Alerting and recovering stuck agents

Goal: know immediately when a task or agent is stuck, understand why, and
have a clear runbook for getting it moving again. By the end of this tutorial
you'll have:

- Prometheus alerting rules that fire on stuck tasks, failed agents, and
  runaway loops.
- A Grafana dashboard for real-time agent and task visibility.
- A step-by-step investigation and recovery runbook.

---

## Why agents get stuck

A "stuck" agent is one that has received a task but isn't making progress.
The most common causes are:

| Symptom | Root cause |
|---------|-----------|
| Pod is `Pending` for > 5 min | Cluster resource exhaustion; taints/tolerations mismatch |
| Pod is `Running` but task stays `InProgress` | Harness loop is blocked (waiting on tool, context exhausted, LLM timeout) |
| Task is `AwaitingApproval` for > N hours | Human reviewer hasn't seen or acted on the notification |
| Task is `EvalPending` for > 30 min | Eval runner is deadlocked or assertion logic has an infinite loop |
| Task is `Dispatched` but never becomes `InProgress` | Mailbox is full (`maxPendingMessages: 100` default) or harness didn't ACK |
| AgentInstance never scales up | Mailbox message wasn't delivered (label mismatch, Dispatcher misconfigured) |

KARO exposes Prometheus metrics for every one of these. The alerting rules
below fire before the situation becomes a user-visible outage.

---

## What you'll build

```
karo-system/
  PrometheusRule (or VMRule if using VictoriaMetrics):
    KAROTaskStuck          → task InProgress > 45 min
    KAROApprovalPending    → approval task waiting > 6 hours
    KAROAgentCrashLooping  → agent pod restarted > 3 times
    KAROMailboxFull        → mailbox pending messages near limit
    KAROLoopRunaway        → loop iterations > policy cap
    KAROGraphFailed        → TaskGraph phase = Failed

  Grafana dashboard (via ConfigMap):
    Panel: active tasks by phase
    Panel: agent pod status
    Panel: mailbox depth per agent
    Panel: model token rate per agentspec
    Panel: task completion rate (last 24h)
```

---

## Prerequisites

- KARO operator installed (any tutorial 00 setup works).
- Prometheus installed in the cluster. For kind:

  ```bash
  helm repo add prometheus-community \
    https://prometheus-community.github.io/helm-charts
  helm repo update
  helm install kube-prometheus prometheus-community/kube-prometheus-stack \
    --namespace monitoring --create-namespace \
    --set grafana.enabled=true \
    --set alertmanager.enabled=true
  ```

  Or use VictoriaMetrics (the spec uses `VMRule`/`VMServiceScrape` CRDs — swap
  below if that's what you have).

---

## Steps

### 1. Verify KARO metrics are being scraped

KARO's operator pod exposes metrics on port `8080/metrics`. The Helm chart
ships a `ServiceMonitor` (or `VMServiceScrape`) that wires it into Prometheus
automatically.

```bash
# Port-forward the operator metrics
kubectl -n karo-system port-forward \
  svc/karo-operator-metrics 8080:8080 &

curl -s http://localhost:8080/metrics | grep karo_ | head -20
```

You should see counters like:

```
karo_task_total{namespace="pm-team",type="review",phase="Closed"} 4
karo_task_total{namespace="pm-team",type="approval",phase="AwaitingApproval"} 1
karo_taskgraph_total{namespace="pm-team",phase="InProgress"} 2
karo_model_tokens_total{namespace="pm-team",agentspec="cr-reviewer",token_type="prompt"} 12800
karo_mailbox_pending_messages{namespace="pm-team",agentspec="cr-reviewer"} 0
karo_agent_instance_restarts_total{namespace="pm-team",agentspec="cr-reviewer"} 0
```

If you see no `karo_` metrics, the ServiceMonitor selector may not match your
Prometheus configuration. Check:

```bash
kubectl -n karo-system get servicemonitor karo-operator-metrics -o yaml
# Verify spec.selector.matchLabels matches the operator Service labels
```

### 2. Apply the alerting rules

Save as `karo-alerts.yaml` and apply to the monitoring namespace:

**Prometheus / kube-prometheus-stack (PrometheusRule):**

```yaml
---
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: karo-alerts
  namespace: monitoring
  labels:
    release: kube-prometheus      # must match Prometheus operator's ruleSelector
spec:
  groups:
    - name: karo.tasks
      interval: 60s
      rules:

        # Task stuck InProgress beyond its declared timeoutMinutes.
        # KARO's controller handles task-level timeouts (marks Failed), but
        # if the controller itself is degraded, this alert fires first.
        - alert: KAROTaskStuck
          expr: |
            (
              karo_task_inprogress_duration_seconds
              > 2700     # 45 minutes — adjust to your p99 task duration
            )
          for: 5m
          labels:
            severity: warning
            team: "{{ $labels.namespace }}"
          annotations:
            summary: "KARO task stuck InProgress in {{ $labels.namespace }}"
            description: |
              Task {{ $labels.task_id }} in TaskGraph {{ $labels.taskgraph }}
              (namespace {{ $labels.namespace }}) has been InProgress for
              {{ $value | humanizeDuration }}. Expected completion was
              {{ $labels.timeout_minutes }} minutes.
            runbook: "https://github.com/joe2far/karo/blob/main/docs/tutorials/09-alerting-and-ops.md#runbook-stuck-task"

        # Approval task waiting longer than 6 hours — human may not have seen it.
        - alert: KAROApprovalPending
          expr: |
            karo_task_awaiting_approval_duration_seconds > 21600  # 6 hours
          for: 0m
          labels:
            severity: warning
          annotations:
            summary: "Approval task waiting > 6h in {{ $labels.namespace }}"
            description: |
              Approval task {{ $labels.task_id }} in {{ $labels.taskgraph }}
              has been AwaitingApproval for {{ $value | humanizeDuration }}.
              Check the AgentChannel and notify the reviewer.
            runbook: "https://github.com/joe2far/karo/blob/main/docs/tutorials/09-alerting-and-ops.md#runbook-stuck-approval"

        # TaskGraph failed — downstream work is blocked.
        - alert: KAROTaskGraphFailed
          expr: |
            increase(karo_taskgraph_phase_transitions_total{to_phase="Failed"}[5m]) > 0
          for: 0m
          labels:
            severity: critical
          annotations:
            summary: "TaskGraph failed in {{ $labels.namespace }}"
            description: |
              TaskGraph {{ $labels.taskgraph }} in {{ $labels.namespace }}
              has entered Failed phase. Check the failed task(s) for
              failureNotes and agent logs.
            runbook: "https://github.com/joe2far/karo/blob/main/docs/tutorials/09-alerting-and-ops.md#runbook-failed-taskgraph"

    - name: karo.agents
      interval: 60s
      rules:

        # Agent pod is restarting — harness crash or OOM.
        - alert: KAROAgentCrashLooping
          expr: |
            increase(karo_agent_instance_restarts_total[15m]) > 3
          for: 0m
          labels:
            severity: critical
          annotations:
            summary: "Agent {{ $labels.agentspec }} crash-looping in {{ $labels.namespace }}"
            description: |
              AgentInstance for {{ $labels.agentspec }} in {{ $labels.namespace }}
              has restarted {{ $value }} times in the last 15 minutes.
              This is likely an OOM, harness panic, or misconfiguration.
            runbook: "https://github.com/joe2far/karo/blob/main/docs/tutorials/09-alerting-and-ops.md#runbook-crash-loop"

        # Mailbox filling up — Dispatcher is delivering faster than the agent
        # is consuming. Default max is 100.
        - alert: KAROMailboxNearFull
          expr: |
            karo_mailbox_pending_messages > 80
          for: 5m
          labels:
            severity: warning
          annotations:
            summary: "Mailbox near full for {{ $labels.agentspec }}"
            description: |
              {{ $labels.agentspec }} in {{ $labels.namespace }} has
              {{ $value }} pending messages (limit: 100). Either the agent
              is stuck or too much work was dispatched. New tasks will be
              rejected when the mailbox is full.

        # Agent pod stuck Pending (no node with resources, taint mismatch).
        - alert: KAROAgentPodPending
          expr: |
            kube_pod_status_phase{phase="Pending"}
              * on(pod) group_left(label_karo_dev_agentspec)
                kube_pod_labels{label_karo_dev_managed="true"}
            > 0
          for: 10m
          labels:
            severity: warning
          annotations:
            summary: "Agent pod stuck Pending in {{ $labels.namespace }}"
            description: |
              Pod {{ $labels.pod }} (agent {{ $labels.label_karo_dev_agentspec }})
              has been Pending for > 10 minutes. Check node resources,
              taints, and tolerations.

    - name: karo.loops
      interval: 120s
      rules:

        # Loop ran more iterations than the policy cap in this run window.
        - alert: KAROLoopRunaway
          expr: |
            karo_loop_iterations_current > on(agentspec, namespace)
              karo_policy_loop_max_iterations_per_run
          for: 0m
          labels:
            severity: critical
          annotations:
            summary: "AgentLoop runaway detected for {{ $labels.agentspec }}"
            description: |
              AgentLoop for {{ $labels.agentspec }} in {{ $labels.namespace }}
              is at {{ $value }} iterations, exceeding the policy cap.
              The policy enforcer should have stopped it — check whether the
              policy is attached and the operator is healthy.
```

**VictoriaMetrics variant (VMRule):**

Replace `apiVersion: monitoring.coreos.com/v1 / kind: PrometheusRule` with
`apiVersion: operator.victoriametrics.com/v1beta1 / kind: VMRule` — the
`spec.groups` content is identical.

```bash
kubectl apply -f karo-alerts.yaml

# Verify the rules loaded
kubectl -n monitoring get prometheusrule karo-alerts
# or for VMRule:
kubectl -n monitoring get vmrule karo-alerts
```

### 3. Configure Alertmanager to notify your team

A minimal Alertmanager config that routes KARO warnings to Slack:

```yaml
# In your alertmanager.yaml (or kube-prometheus values):
route:
  group_by: ['namespace', 'alertname']
  group_wait: 30s
  group_interval: 5m
  repeat_interval: 4h
  receiver: 'slack-karo'
  routes:
    - match:
        alertname: KAROTaskGraphFailed
      receiver: 'slack-karo-critical'
      group_wait: 0s
    - match:
        alertname: KAROAgentCrashLooping
      receiver: 'slack-karo-critical'
      group_wait: 0s
    - match_re:
        alertname: "^KARO.*"
      receiver: 'slack-karo'

receivers:
  - name: 'slack-karo'
    slack_configs:
      - api_url: '${SLACK_WEBHOOK_URL}'
        channel: '#karo-alerts'
        title: 'KARO Alert: {{ .CommonLabels.alertname }}'
        text: |
          {{ range .Alerts }}
          *Alert:* {{ .Annotations.summary }}
          *Details:* {{ .Annotations.description }}
          *Runbook:* {{ .Annotations.runbook }}
          {{ end }}

  - name: 'slack-karo-critical'
    slack_configs:
      - api_url: '${SLACK_WEBHOOK_URL}'
        channel: '#karo-oncall'        # pager channel
        title: '🚨 KARO Critical: {{ .CommonLabels.alertname }}'
        text: |
          {{ range .Alerts }}
          *Alert:* {{ .Annotations.summary }}
          *Namespace:* {{ .Labels.namespace }}
          *Details:* {{ .Annotations.description }}
          *Runbook:* {{ .Annotations.runbook }}
          {{ end }}
```

### 4. Import the Grafana dashboard

Apply this ConfigMap to create the dashboard in Grafana's provisioned folder:

```yaml
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: karo-dashboard
  namespace: monitoring
  labels:
    grafana_dashboard: "1"        # provisioning sidecar picks this up
data:
  karo-overview.json: |
    {
      "title": "KARO Agent Operations",
      "uid": "karo-ops",
      "panels": [
        {
          "title": "Active Tasks by Phase",
          "type": "stat",
          "targets": [{
            "expr": "sum by (phase) (karo_task_total)",
            "legendFormat": "{{ phase }}"
          }]
        },
        {
          "title": "Task Completion Rate (24h)",
          "type": "timeseries",
          "targets": [{
            "expr": "sum(increase(karo_taskgraph_phase_transitions_total{to_phase='Completed'}[1h]))",
            "legendFormat": "Completed/hr"
          }]
        },
        {
          "title": "Mailbox Depth per Agent",
          "type": "bargauge",
          "targets": [{
            "expr": "karo_mailbox_pending_messages",
            "legendFormat": "{{ agentspec }}"
          }]
        },
        {
          "title": "Model Tokens/min per Agent",
          "type": "timeseries",
          "targets": [{
            "expr": "sum by (agentspec) (rate(karo_model_tokens_total[5m])) * 60",
            "legendFormat": "{{ agentspec }}"
          }]
        },
        {
          "title": "Agent Pod Restarts (1h)",
          "type": "stat",
          "targets": [{
            "expr": "sum by (agentspec) (increase(karo_agent_instance_restarts_total[1h]))",
            "legendFormat": "{{ agentspec }}"
          }]
        },
        {
          "title": "InProgress Task Age (oldest)",
          "type": "stat",
          "targets": [{
            "expr": "max by (namespace,taskgraph,task_id) (karo_task_inprogress_duration_seconds)",
            "legendFormat": "{{ taskgraph }}/{{ task_id }}"
          }]
        }
      ]
    }
```

```bash
kubectl apply -f karo-dashboard.yaml

# Grafana picks it up within 30 seconds (provisioning sidecar interval)
# Port-forward to view:
kubectl -n monitoring port-forward svc/kube-prometheus-grafana 3000:80
# Open http://localhost:3000 → Dashboards → KARO Agent Operations
```

---

## Runbooks

### Runbook: stuck task

**Trigger:** `KAROTaskStuck` — a task has been `InProgress` for more than 45
minutes (or the task's declared `timeoutMinutes`).

**Investigation:**

```bash
# 1. Find the stuck task
kubectl -n <namespace> get taskgraph -o wide
kubectl -n <namespace> get taskgraph <name> \
  -o jsonpath='{.status.taskStatuses}' | jq 'to_entries | map(select(.value.phase=="InProgress"))'

# 2. Find the agent handling it
# The task's assignedTo field says which agent mailbox was targeted.
# Check the agent's mailbox.
karo mailbox <namespace> <agentspec>

# 3. Find the agent pod
kubectl -n <namespace> get pods -l karo.dev/agentspec=<agentspec>

# 4. Tail the harness logs
karo logs <namespace>/<agentspec>
# Look for:
#   - "waiting for tool response" (tool server is down)
#   - "context exhausted" (hit maxContextTokens, waiting for checkpoint)
#   - "rate limit" (model API rate limiting)
#   - OOM: kubectl describe pod <pod> | grep -A5 "OOM"

# 5. Check the agent-runtime-mcp sidecar logs
kubectl -n <namespace> logs <pod> -c agent-runtime-mcp | tail -50
```

**Common fixes:**

| Cause | Fix |
|-------|-----|
| Tool server is down | `kubectl -n <namespace> get svc` — check MCP server pod is up |
| Model rate limit | Wait it out, or temporarily switch agent to a different ModelConfig |
| Context exhausted (checkpoint pending) | Normal; wait for the harness to checkpoint and restart. If stuck, delete the pod — harness will resume from the last ACK'd message |
| OOM | Increase `resources.limits.memory` on the AgentSpec |
| Harness bug / infinite loop | Delete the pod; the task will be re-delivered from the mailbox. Reduce `loop.maxIterationsPerRun` in AgentPolicy |
| Task timeout reached (controller marks it Failed) | Check `taskGraph.status.taskStatuses.<id>.failureNotes`; retry with `karo sling … --into <graph>` |

**Manual intervention — cancel the task:**

```bash
# Mark the task Failed so the DAG can move on (or escalate)
kubectl -n <namespace> patch taskgraph <name> \
  --subresource=status --type=merge \
  -p "{\"status\":{\"taskStatuses\":{\"<task-id>\":{\"phase\":\"Failed\",\"failureNotes\":\"manually cancelled — stuck at $(date -u +%Y-%m-%dT%H:%M:%SZ)\"}}}"
```

**Manual intervention — retry the task:**

```bash
# Push the task back to Open so the Dispatcher re-delivers it
kubectl -n <namespace> patch taskgraph <name> \
  --subresource=status --type=merge \
  -p '{"status":{"taskStatuses":{"<task-id>":{"phase":"Open"}}}}'
```

---

### Runbook: stuck approval

**Trigger:** `KAROApprovalPending` — an approval task has been
`AwaitingApproval` for more than 6 hours.

**Investigation:**

```bash
# 1. Find the waiting task
kubectl -n <namespace> get taskgraph <name> \
  -o jsonpath='{.status.taskStatuses.<task-id>}' | jq

# 2. Check the AgentChannel that should have notified the reviewer
kubectl -n <namespace> get agentchannel
kubectl -n <namespace> describe agentchannel <name>
# Look for: status.lastNotification, any error conditions

# 3. Check the operator logs for channel delivery errors
kubectl logs -n karo-system -l app.kubernetes.io/name=karo-operator \
  | grep -i "channel\|approval" | tail -30
```

**Options:**

1. **Re-notify**: delete the task's `assignedTo` field to trigger a re-
   notification:
   ```bash
   kubectl -n <namespace> patch taskgraph <name> \
     --subresource=status --type=json \
     -p '[{"op":"remove","path":"/status/taskStatuses/<task-id>/assignedTo"}]'
   ```

2. **Manual approve** (when notification is confirmed lost):
   ```bash
   kubectl -n <namespace> patch taskgraph <name> \
     --subresource=status --type=merge \
     -p '{"status":{"taskStatuses":{"<task-id>":{"phase":"Closed"}}}}'
   ```

3. **Manual deny**:
   ```bash
   kubectl -n <namespace> patch taskgraph <name> \
     --subresource=status --type=merge \
     -p '{"status":{"taskStatuses":{"<task-id>":{"phase":"Failed","failureNotes":"denied by on-call — notification not received"}}}}'
   ```

---

### Runbook: failed TaskGraph

**Trigger:** `KAROTaskGraphFailed` — a TaskGraph entered `Failed` phase.

**Investigation:**

```bash
# 1. See which tasks failed
kubectl -n <namespace> get taskgraph <name> \
  -o jsonpath='{.status.taskStatuses}' | jq 'to_entries | map(select(.value.phase=="Failed"))'

# 2. Read the failure notes
kubectl -n <namespace> get taskgraph <name> \
  -o jsonpath='{.status.taskStatuses.<task-id>.failureNotes}{"\n"}'

# 3. Read the agent logs around the time of failure
karo logs <namespace>/<agentspec>
# Filter by approximate timestamp from failedAt:
kubectl -n <namespace> get taskgraph <name> \
  -o jsonpath='{.status.taskStatuses.<task-id>.failedAt}{"\n"}'
```

**Options:**

- **Retry the whole graph**: `kubectl delete taskgraph <name>` then
  `kubectl apply -f <original-yaml>`. The graph restarts from scratch.
- **Retry just the failed task**: patch it back to `Open` (see stuck-task
  runbook). Downstream tasks will unblock once it closes.
- **Sling a follow-up**: if the graph is dead but you still need the work:
  ```bash
  karo sling <namespace>/<agentspec> "<task description>" --type <type>
  ```

---

### Runbook: crash-looping agent

**Trigger:** `KAROAgentCrashLooping` — the agent pod has restarted > 3 times
in 15 minutes.

**Investigation:**

```bash
# 1. Get the pod
kubectl -n <namespace> get pods -l karo.dev/agentspec=<agentspec>

# 2. Read the termination reason
kubectl -n <namespace> describe pod <pod> | grep -A 10 "Last State"
# OOMKilled → increase memory limit
# Error      → harness crashed; check logs

# 3. Read the crash logs (previous container)
kubectl -n <namespace> logs <pod> --previous -c <harness-container>

# 4. Check the sidecar separately
kubectl -n <namespace> logs <pod> --previous -c agent-runtime-mcp
```

**Common fixes:**

| Crash reason | Fix |
|-------------|-----|
| OOMKilled | Increase `resources.limits.memory` on the AgentSpec |
| Harness panic / segfault | Check for a known bug in the harness image; roll back to previous image version |
| API key error on start | Check the Secret referenced by ModelConfig |
| `agent-runtime-mcp` crash | Check the sidecar version matches the operator version |

**Stop the crash loop while you investigate:**

```bash
# Scale the agent to 0 — stops new pods from starting
kubectl -n <namespace> patch agentspec <agentspec> --type=merge \
  -p '{"spec":{"scaling":{"minInstances":0,"maxInstances":0}}}'

# Investigate. When ready to resume:
kubectl -n <namespace> patch agentspec <agentspec> --type=merge \
  -p '{"spec":{"scaling":{"maxInstances":1}}}'
```

---

## Prometheus queries for day-to-day operations

```promql
# Tasks completed in the last hour
sum(increase(karo_taskgraph_phase_transitions_total{to_phase="Completed"}[1h]))

# Average task duration by type (last 24h)
histogram_quantile(0.95,
  sum by (le, task_type) (
    rate(karo_task_duration_seconds_bucket[24h])
  )
)

# Token spend by agent (last 24h)
sum by (agentspec) (
  increase(karo_model_tokens_total{token_type="prompt"}[24h])
)

# Agents with pending mailbox messages right now
karo_mailbox_pending_messages > 0

# TaskGraphs stuck InProgress longer than 1 hour
karo_taskgraph_inprogress_duration_seconds > 3600

# Policy violations in the last 30 min
increase(karo_policy_violations_total[30m]) > 0
```

---

## Tuning timeouts by task type

The default `timeoutMinutes` on a task is set in `TaskGraph.spec.dispatchPolicy.
defaultTimeoutMinutes` (default: 60). For fine-grained control set it per task:

```yaml
tasks:
  - id: quick-review
    type: review
    timeoutMinutes: 15      # reviewers should be fast
  - id: complex-impl
    type: impl
    timeoutMinutes: 90      # coding tasks can be long
  - id: deploy-gate
    type: approval
    timeoutMinutes: 480     # 8 hours — human sign-off
```

When a task exceeds its timeout, the TaskGraph controller transitions it to
`Failed` and populates `failureNotes: "timeout after <N>m"`. If
`retryPolicy.maxRetries > 0`, the task is automatically retried.

**Per-agent-tier timeout recommendations:**

| Agent role | Recommended timeout | Reason |
|-----------|---------------------|--------|
| `eval` (assertion-only) | 10 min | Fast deterministic checks |
| `review` (Gemini Flash) | 15 min | Cheap model, fast |
| `review` (Claude Sonnet) | 30 min | Higher quality, more tokens |
| `design`, `impl` | 60–120 min | Complex reasoning, many tool calls |
| `approval` | 480–1440 min | Human in the loop |
| `infra` (shell + scan) | 30 min | Tool-heavy, network-dependent |

---

## Troubleshooting the observability stack

### No `karo_` metrics in Prometheus

1. Verify the operator pod exposes metrics: `curl http://<operator-pod-ip>:8080/metrics | grep karo_`
2. Check the ServiceMonitor / VMServiceScrape selector matches the operator Service labels.
3. Check Prometheus targets: Prometheus UI → Status → Targets → look for `karo-operator`.

### Alerts not firing in Alertmanager

```bash
kubectl -n monitoring get prometheusrule karo-alerts -o yaml | grep -A3 ruleSelector
# The PrometheusRule's labels must match Prometheus.spec.ruleSelector
```

### Grafana shows "No data" on panels

The dashboard queries assume metric names from KARO v0.4.0-alpha. If you're
on a different version, run `curl http://localhost:8080/metrics | grep karo_ |
cut -d'{' -f1 | sort -u` to see the actual metric names and adjust the
PromQL.

---

## What's next

You've now touched every runtime aspect of KARO:

1. ✅ Install operator (tutorial 00)
2. ✅ First agent (tutorial 01)
3. ✅ Team routing (tutorial 02)
4. ✅ TaskGraphs + eval gates (tutorial 03)
5. ✅ Memory, tools, policy (tutorial 04)
6. ✅ Loops + approval channels (tutorial 05)
7. ✅ Real PM team example (tutorial 06)
8. ✅ Multi-model per agent type (tutorial 07)
9. ✅ Sharing + TeamBinding + cloud migration (tutorial 08)
10. ✅ Alerting + ops runbooks (tutorial 09)

For production hardening:

- **EKS deployment**: IRSA, gVisor, ECR images, sealed-secrets →
  [EKS deployment guide](../eks-deployment-guide.md)
- **GKE deployment**: Workload Identity, Artifact Registry, Config Connector →
  [GKE deployment guide](../gke-deployment-guide.md)
- **Full spec**: all 15 CRDs, every field →
  [KARO specification v0.4.0-alpha](../karo-spec-v0.4.0-alpha.md)
