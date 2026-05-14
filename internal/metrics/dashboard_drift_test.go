// Tests covered:
//   - TestRegisteredMetricsCoverDashboardReferences: extracts every karo_*
//     metric name referenced by charts/karo/templates/vmrule.yaml and
//     charts/karo/templates/grafana-dashboard-cm.yaml and fails if the Go
//     metrics package doesn't register a metric exposing that name. Treats
//     the histogram-bucket convention (foo_seconds_bucket -> foo_seconds)
//     correctly so a HistogramVec named foo_seconds satisfies a chart
//     reference to foo_seconds_bucket.
//
// Not covered (deliberately):
//   - The opposite drift (a metric is registered but no dashboard panel /
//     alert rule references it). That's harmless and there are legitimate
//     reasons to over-emit (e.g., karo_reconcile_total is consumed by
//     ad-hoc PromQL, not by the chart).
//   - Whether each metric is actually being incremented from a reconciler.
//     That's a behaviour test, not a drift test.
//
// This test exists to catch the silent C5 gap: the chart references
// histogram buckets that are not in the metrics package, so the
// corresponding Grafana panels show "No data" forever. The pass-2 review
// found 5 such names; this test names them concretely.

package metrics

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	// karoMetricRe is the lexical pattern of a karo_* metric reference
	// in any chart template (PromQL expression, panel target, or label
	// selector). Anchored to start-of-token so we don't pick up sub-
	// matches inside longer identifiers (e.g. some_karo_thing would not
	// match -- which is fine, we don't have any).
	karoMetricRe = regexp.MustCompile(`\bkaro_[a-z][a-z0-9_]*`)
)

func collectChartMetricRefs(t *testing.T) []string {
	t.Helper()
	chartDirs := []string{
		"../../charts/karo/templates",
	}
	seen := map[string]bool{}
	for _, dir := range chartDirs {
		abs, err := filepath.Abs(dir)
		if err != nil {
			t.Fatalf("abs(%q): %v", dir, err)
		}
		err = filepath.Walk(abs, func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if info.IsDir() || !strings.HasSuffix(path, ".yaml") {
				return nil
			}
			// Skip CRD templates -- they don't reference metrics.
			if strings.Contains(path, "/crds/") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, m := range karoMetricRe.FindAll(data, -1) {
				seen[string(m)] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk(%q): %v", abs, err)
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func collectRegisteredMetricNames(t *testing.T) map[string]bool {
	t.Helper()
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
		name := collectorName(c)
		if name == "" {
			t.Fatalf("could not resolve collector name for %T", c)
		}
		registered[name] = true
	}
	return registered
}

// chartRefSatisfiedBy answers: does the registered set contain a metric
// that exposes this chart-referenced name? Handles the Prometheus
// histogram convention: a HistogramVec named foo_seconds satisfies
// any chart reference to foo_seconds, foo_seconds_bucket, foo_seconds_sum,
// or foo_seconds_count. We don't have any HistogramVec yet, so the
// translation is currently a no-op, but the suffix-stripping keeps the
// test honest if a histogram is added later.
func chartRefSatisfiedBy(ref string, registered map[string]bool) bool {
	if registered[ref] {
		return true
	}
	for _, suffix := range []string{"_bucket", "_sum", "_count"} {
		if strings.HasSuffix(ref, suffix) {
			base := strings.TrimSuffix(ref, suffix)
			if registered[base] {
				return true
			}
		}
	}
	return false
}

func TestRegisteredMetricsCoverDashboardReferences(t *testing.T) {
	chartRefs := collectChartMetricRefs(t)
	if len(chartRefs) == 0 {
		t.Fatal("walked chart templates and found zero karo_* metric references; either the chart moved or the regex broke")
	}

	registered := collectRegisteredMetricNames(t)

	var missing []string
	for _, ref := range chartRefs {
		if !chartRefSatisfiedBy(ref, registered) {
			missing = append(missing, ref)
		}
	}

	if len(missing) > 0 {
		t.Errorf(
			"%d chart-referenced metric(s) are not registered in code; "+
				"dashboards/alerts will show 'No data' for them:\n  %s\n"+
				"Either register the missing metric (and emit it from the "+
				"relevant reconciler / sidecar), or remove the orphaned "+
				"chart reference.",
			len(missing),
			strings.Join(missing, "\n  "),
		)
	}
}
