// Package metrics defines and registers every Prometheus metric the KARO
// Helm chart's VMRule and Grafana dashboard reference. Until this package
// shipped, the operator emitted zero karo_* metrics and every dashboard
// panel was "No data".
//
// Metrics are registered against controller-runtime's default metrics
// registry on package init, so importing this package in cmd/main.go is
// enough -- they show up at /metrics on the operator deployment's metrics
// port without any further wiring.
//
// Cardinality discipline: every label has a small bounded value set
// (phases, providers, types). Where a name+namespace would be unbounded,
// those labels are omitted on counters and kept only on gauges (the gauge
// gets reset on each reconcile, so the time-series count is bounded by
// the number of live objects, not the total ever seen).
package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

var (
	// TaskGraphTotal -- a snapshot gauge of TaskGraphs by phase. Reset by
	// the TaskGraph controller on each reconcile of a graph (the gauge
	// vector is set to the current phase distribution).
	TaskGraphTotal = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_taskgraph_total",
			Help: "Current count of TaskGraphs by namespace and phase.",
		},
		[]string{"namespace", "phase"},
	)

	// TaskGraphDurationSeconds -- per-graph age while in non-terminal
	// phases. Used by KAROTaskGraphStuck.
	TaskGraphDurationSeconds = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_taskgraph_duration_seconds",
			Help: "Seconds since the TaskGraph was first observed; reset on terminal phase.",
		},
		[]string{"namespace", "taskgraph"},
	)

	// TaskTransitionsTotal counts every task phase transition. Used by the
	// failure-rate alert (rate{to_phase=Failed} / rate{*}).
	TaskTransitionsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_task_transitions_total",
			Help: "Count of task phase transitions, labeled by from/to phase.",
		},
		[]string{"namespace", "from_phase", "to_phase"},
	)

	// EvalPassRate -- last observed pass rate per (TaskGraph, taskID).
	EvalPassRate = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_eval_pass_rate",
			Help: "Last observed eval-gate pass rate per task (0-1).",
		},
		[]string{"namespace", "taskgraph", "task"},
	)

	// AgentContextTokensUsed + AgentContextTokensMax -- pair the
	// KAROAgentContextNearExhaustion alert uses.
	AgentContextTokensUsed = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_agent_context_tokens_used",
			Help: "AgentInstance current context tokens used.",
		},
		[]string{"namespace", "agent_instance"},
	)
	AgentContextTokensMax = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_agent_context_tokens_max",
			Help: "AgentInstance maximum context tokens (from AgentSpec).",
		},
		[]string{"namespace", "agent_instance"},
	)

	// AgentInstancesTotal -- snapshot count of AgentInstances per phase.
	AgentInstancesTotal = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_agent_instances_total",
			Help: "Current count of AgentInstances by namespace, AgentSpec, and phase.",
		},
		[]string{"namespace", "agent_spec", "phase"},
	)

	// MailboxPendingMessages + MailboxMaxPending -- mailbox-depth pair.
	MailboxPendingMessages = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_mailbox_pending_messages",
			Help: "Current pending message count per AgentMailbox.",
		},
		[]string{"namespace", "mailbox", "agent_spec"},
	)
	MailboxMaxPending = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_mailbox_max_pending",
			Help: "Configured spec.maxPendingMessages per AgentMailbox.",
		},
		[]string{"namespace", "mailbox", "agent_spec"},
	)

	// ModelRequestsTotal counts every dispatch to a model provider. Used
	// by both the request rate and the error-rate alert.
	ModelRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_model_requests_total",
			Help: "Count of model API requests by provider and outcome.",
		},
		[]string{"provider", "outcome"},
	)

	// ModelErrorsTotal -- subset of requests that errored. Phase 1 §1.7
	// flagged ModelConfig provider validation; this hooks the runtime
	// path that follows.
	ModelErrorsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_model_errors_total",
			Help: "Count of model API errors by provider and class.",
		},
		[]string{"provider", "class"},
	)

	// ModelRateLimitHitsTotal -- counts 429-style rate-limit responses.
	ModelRateLimitHitsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_model_rate_limit_hits_total",
			Help: "Count of model API rate-limit responses by provider.",
		},
		[]string{"provider"},
	)

	// ModelEstimatedCostDollars -- gauge of cumulative cost; used by the
	// KARODailyCostThresholdExceeded alert via increase().
	ModelEstimatedCostDollars = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_model_estimated_cost_dollars",
			Help: "Operator-estimated cumulative model spend per provider, in USD.",
		},
		[]string{"provider", "model"},
	)

	// ChannelApprovalDurationSeconds -- per pending approval task. Used
	// by KAROApprovalPendingTooLong.
	ChannelApprovalDurationSeconds = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "karo_channel_approval_duration_seconds",
			Help: "Seconds since an approval task was opened on a channel.",
		},
		[]string{"namespace", "channel", "taskgraph", "task"},
	)

	// ReconcileTotal -- per-CRD reconcile counter so we can answer
	// "is the operator actually reconciling X?".
	ReconcileTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_reconcile_total",
			Help: "Count of reconciliations by CRD kind and outcome.",
		},
		[]string{"kind", "outcome"},
	)

	// ReconcileErrorTotal -- subset of reconciles that errored.
	ReconcileErrorTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "karo_reconcile_error_total",
			Help: "Count of reconcile errors by CRD kind.",
		},
		[]string{"kind"},
	)
)

func init() {
	metrics.Registry.MustRegister(
		TaskGraphTotal,
		TaskGraphDurationSeconds,
		TaskTransitionsTotal,
		EvalPassRate,
		AgentContextTokensUsed,
		AgentContextTokensMax,
		AgentInstancesTotal,
		MailboxPendingMessages,
		MailboxMaxPending,
		ModelRequestsTotal,
		ModelErrorsTotal,
		ModelRateLimitHitsTotal,
		ModelEstimatedCostDollars,
		ChannelApprovalDurationSeconds,
		ReconcileTotal,
		ReconcileErrorTotal,
	)
}
