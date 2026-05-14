// Tests covered:
//   - evaluateCronTriggers: a freshly-created loop with a cron trigger
//     gets NextRunAt set in the future and does NOT fire on first
//     reconcile (anchored to "now" so the next tick is the first one).
//   - evaluateCronTriggers: an existing loop whose LastRunAt is older
//     than the schedule's next-fire-relative-to-LastRunAt fires once
//     and the resulting NextRunAt advances past now.
//   - evaluateCronTriggers: an invalid cron expression emits a Warning
//     event but does not fail the reconcile.
//
// Not covered:
//   - Multi-trigger interleaving (two cron schedules on one AgentLoop).
//     The current logic picks the soonest next-fire across triggers;
//     a future test could pin that behaviour, but the operator-side
//     refactor doesn't change it.

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

func loopScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := karov1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	return s
}

func TestEvaluateCronTriggers_FirstReconcileDoesNotFire(t *testing.T) {
	// A loop with `*/5 * * * *` (every 5 minutes) and no LastRunAt
	// should NOT fire on the first reconcile -- the next tick is in
	// the future. NextRunAt is set so RequeueAfter wakes the
	// reconciler when it's due.
	loop := &karov1alpha1.AgentLoop{
		ObjectMeta: metav1.ObjectMeta{Name: "loop", Namespace: "default"},
		Spec: karov1alpha1.AgentLoopSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: "alice"},
			Triggers: []karov1alpha1.LoopTrigger{
				{Type: loopTriggerCron, Schedule: "*/5 * * * *"},
			},
		},
	}
	scheme := loopScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &AgentLoopReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	// Anchor "now" to a known time in the middle of a minute so the
	// next-fire is reliably 5min away.
	now := time.Date(2026, 5, 14, 12, 7, 30, 0, time.UTC)
	next := r.evaluateCronTriggers(context.Background(), loop, now)
	if loop.Status.LastRunAt != nil {
		t.Errorf("LastRunAt = %v; want nil (no fire on first reconcile)", loop.Status.LastRunAt)
	}
	if !next.After(now) {
		t.Errorf("next = %v; want strictly after now (%v)", next, now)
	}
	// `*/5 * * * *` should fire at the next 5-minute boundary -- here
	// 12:10:00 UTC.
	if next.Minute()%5 != 0 || next.Second() != 0 {
		t.Errorf("next = %v; expected 5-minute boundary", next)
	}
}

func TestEvaluateCronTriggers_OverdueTickFires(t *testing.T) {
	// A loop whose LastRunAt was 12:00 and whose schedule is every
	// minute should fire on a reconcile at 12:02 (one tick overdue),
	// stamping LastRunAt to 12:02 and returning a future NextRunAt.
	lastRun := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)
	loop := &karov1alpha1.AgentLoop{
		ObjectMeta: metav1.ObjectMeta{Name: "loop", Namespace: "default"},
		Spec: karov1alpha1.AgentLoopSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: "alice"},
			Triggers: []karov1alpha1.LoopTrigger{
				{Type: loopTriggerCron, Schedule: "* * * * *"},
			},
		},
		Status: karov1alpha1.AgentLoopStatus{
			LastRunAt: &metav1.Time{Time: lastRun},
		},
	}
	scheme := loopScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &AgentLoopReconciler{Client: c, Scheme: scheme, Recorder: record.NewFakeRecorder(8)}

	now := time.Date(2026, 5, 14, 12, 2, 30, 0, time.UTC)
	next := r.evaluateCronTriggers(context.Background(), loop, now)
	if loop.Status.LastRunAt == nil || !loop.Status.LastRunAt.Time.Equal(now) {
		t.Errorf("LastRunAt = %v; want %v (fire stamps `now`)", loop.Status.LastRunAt, now)
	}
	if loop.Status.LastRunResult != "CronFired" {
		t.Errorf("LastRunResult = %q; want CronFired", loop.Status.LastRunResult)
	}
	if !next.After(now) {
		t.Errorf("next = %v; want strictly after now (%v)", next, now)
	}
}

func TestEvaluateCronTriggers_InvalidScheduleDoesNotFail(t *testing.T) {
	loop := &karov1alpha1.AgentLoop{
		ObjectMeta: metav1.ObjectMeta{Name: "loop", Namespace: "default"},
		Spec: karov1alpha1.AgentLoopSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: "alice"},
			Triggers: []karov1alpha1.LoopTrigger{
				{Type: loopTriggerCron, Schedule: "not a cron"},
			},
		},
	}
	scheme := loopScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	rec := record.NewFakeRecorder(8)
	r := &AgentLoopReconciler{Client: c, Scheme: scheme, Recorder: rec}

	next := r.evaluateCronTriggers(context.Background(), loop, time.Now())
	if !next.IsZero() {
		t.Errorf("next = %v; want zero (no valid trigger means no requeue target)", next)
	}
	select {
	case ev := <-rec.Events:
		if !contains(ev, "InvalidCronSchedule") {
			t.Errorf("event %q does not name InvalidCronSchedule", ev)
		}
	default:
		t.Error("expected a Warning event naming InvalidCronSchedule; got none")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
