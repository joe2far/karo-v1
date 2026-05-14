package metrics

import (
	"strconv"
	"testing"
)

// BenchmarkTaskTransitionsCounter exercises the hottest hot-path: the
// dispatcher and taskgraph reconcilers call WithLabelValues().Inc() on
// every task phase transition. This benchmark mostly exists so we have
// at least one perf signal and can spot a regression if a future metric
// label gets unbounded cardinality (N6).
func BenchmarkTaskTransitionsCounter(b *testing.B) {
	for i := 0; i < b.N; i++ {
		// Two transitions per iteration to mimic an Open->Dispatched
		// followed by Dispatched->InProgress.
		TaskTransitionsTotal.WithLabelValues("ns", "Open", "Dispatched").Inc()
		TaskTransitionsTotal.WithLabelValues("ns", "Dispatched", "InProgress").Inc()
	}
}

// BenchmarkAgentInstancesGaugeChurn exercises the
// DeleteLabelValues-and-Set pattern AgentInstance reconcile uses every
// time an instance changes phase. Keeps an eye on whether the gauge's
// per-phase label cardinality grows unbounded (it should not -- live
// instances * 5 phases is the upper bound).
func BenchmarkAgentInstancesGaugeChurn(b *testing.B) {
	for i := 0; i < b.N; i++ {
		instance := "inst-" + strconv.Itoa(i%128) // 128 simulated live instances
		AgentInstancesTotal.WithLabelValues("ns", instance, "Running").Set(1)
		AgentInstancesTotal.DeleteLabelValues("ns", instance, "Pending")
	}
}
