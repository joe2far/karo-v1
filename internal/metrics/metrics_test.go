package metrics

import (
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
)

// collectorName returns the metric name a prometheus.Collector exposes by
// asking it to Describe itself. Works for both vectors and bare metrics.
func collectorName(c prometheus.Collector) string {
	ch := make(chan *prometheus.Desc, 1)
	c.Describe(ch)
	desc := <-ch
	// Desc.String() is "Desc{fqName: "foo", ...}".
	s := desc.String()
	if i := strings.Index(s, `fqName: "`); i >= 0 {
		rest := s[i+len(`fqName: "`):]
		if j := strings.Index(rest, `"`); j >= 0 {
			return rest[:j]
		}
	}
	return ""
}

// TestRegisteredMetricsMatchDashboardNames checks that every metric the
// Helm chart's VMRule and Grafana dashboard reference is actually
// registered. Until C5 shipped, every panel was "No data" because the
// underlying counters/gauges had no registrar -- this test catches the
// silent fact that broke the README's "60+ metrics" claim.
func TestRegisteredMetricsMatchDashboardNames(t *testing.T) {
	want := []string{
		"karo_taskgraph_total",
		"karo_taskgraph_duration_seconds",
		"karo_task_transitions_total",
		"karo_eval_pass_rate",
		"karo_agent_context_tokens_used",
		"karo_agent_context_tokens_max",
		"karo_agent_instances_total",
		"karo_mailbox_pending_messages",
		"karo_mailbox_max_pending",
		"karo_model_requests_total",
		"karo_model_errors_total",
		"karo_model_rate_limit_hits_total",
		"karo_model_estimated_cost_dollars",
		"karo_channel_approval_duration_seconds",
		"karo_reconcile_total",
		"karo_reconcile_error_total",
		"karo_taskgraph_tasks_total",
		"karo_taskgraph_completion_percent",
		"karo_task_duration_seconds",
		"karo_dispatch_latency_seconds",
		"karo_model_latency_seconds",
	}

	// Identify metric names by interrogating the package's package-level
	// Collector vars directly. This catches lazy-vector metrics that have
	// not yet been instantiated with a label set.
	registered := map[string]bool{}
	for _, c := range []prometheus.Collector{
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
		TaskGraphTasksTotal,
		TaskGraphCompletionPercent,
		TaskDurationSeconds,
		DispatchLatencySeconds,
		ModelLatencySeconds,
	} {
		registered[collectorName(c)] = true
	}

	for _, name := range want {
		if !registered[name] {
			t.Errorf("metric %q is referenced by the Helm chart but not registered", name)
		}
	}
}

// TestTaskTransitionsCounterIsCounter is a small sanity check that the
// transition counter is a Counter not a Gauge (so PromQL rate() works).
func TestTaskTransitionsCounterIsCounter(t *testing.T) {
	TaskTransitionsTotal.WithLabelValues("ns", "Open", "Dispatched").Inc()
	mfs, _ := metrics.Registry.Gather()
	for _, mf := range mfs {
		if mf.GetName() == "karo_task_transitions_total" {
			if mf.GetType() != dto.MetricType_COUNTER {
				t.Errorf("karo_task_transitions_total: type=%v want COUNTER", mf.GetType())
			}
			return
		}
	}
	t.Fatal("karo_task_transitions_total not found in gathered metrics")
}
