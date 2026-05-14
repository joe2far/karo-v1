package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

// +kubebuilder:rbac:groups=karo.dev,resources=agentloops,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=agentloops/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=agentloops/finalizers,verbs=update
// +kubebuilder:rbac:groups=karo.dev,resources=evalsuites,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=taskgraphs,verbs=get;list;watch
// +kubebuilder:rbac:groups=batch,resources=cronjobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Trigger type + source kind strings used by the AgentLoop reconciler.
// Centralized so the validator, event handler, and watch mapper all agree.
const (
	loopTriggerCron      = "cron"
	loopTriggerEvent     = "event"
	loopTriggerWebhook   = "webhook"
	eventSourceTaskGraph = "TaskGraph"
)

// AgentLoopReconciler reconciles an AgentLoop object.
type AgentLoopReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

func (r *AgentLoopReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var loop karov1alpha1.AgentLoop
	if err := r.Get(ctx, req.NamespacedName, &loop); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Validate triggers.
	scheduleValid := true
	var validationMsg string
	var unimplementedTriggers []string
	for i, trigger := range loop.Spec.Triggers {
		switch trigger.Type {
		case loopTriggerCron:
			if trigger.Schedule == "" {
				scheduleValid = false
				validationMsg = fmt.Sprintf("trigger[%d]: cron trigger requires a non-empty schedule", i)
			}
		case loopTriggerEvent:
			if trigger.Source == nil {
				scheduleValid = false
				validationMsg = fmt.Sprintf("trigger[%d]: event trigger requires a source", i)
			} else if trigger.Source.Kind != eventSourceTaskGraph {
				// We currently only watch TaskGraph events. Other source
				// kinds validate cleanly but stay no-ops; surface them so
				// users do not silently lose triggers.
				unimplementedTriggers = append(unimplementedTriggers,
					fmt.Sprintf("trigger[%d]=event(%s/%s/%s) (only TaskGraph events fire today)", i,
						trigger.Source.Kind, trigger.Source.Name, trigger.Source.Event))
			}
		case loopTriggerWebhook:
			unimplementedTriggers = append(unimplementedTriggers,
				fmt.Sprintf("trigger[%d]=webhook (v1beta1 -- HTTP ingress not wired in v0.4.0-alpha)", i))
		default:
			scheduleValid = false
			validationMsg = fmt.Sprintf("trigger[%d]: unknown trigger type %q", i, trigger.Type)
		}
	}

	if len(loop.Spec.Triggers) == 0 {
		scheduleValid = false
		validationMsg = "at least one trigger is required"
	}

	// Set ScheduleValid condition.
	if scheduleValid {
		setCondition(&loop.Status.Conditions, metav1.Condition{
			Type:               "ScheduleValid",
			Status:             metav1.ConditionTrue,
			ObservedGeneration: loop.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "Valid",
			Message:            "All triggers are valid",
		})
	} else {
		setCondition(&loop.Status.Conditions, metav1.Condition{
			Type:               "ScheduleValid",
			Status:             metav1.ConditionFalse,
			ObservedGeneration: loop.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "Invalid",
			Message:            validationMsg,
		})
		loop.Status.Phase = "Suspended"
		if err := r.Status().Update(ctx, &loop); err != nil {
			logger.Error(err, "unable to update AgentLoop status")
			return ctrl.Result{}, err
		}
		r.Recorder.Event(&loop, "Warning", "InvalidTrigger", validationMsg)
		return ctrl.Result{}, nil
	}

	// Report which trigger types this controller actually fires. v0.4.0-alpha
	// only wires cron triggers (via CronJob). event and webhook triggers
	// validate cleanly but are not yet dispatched by the operator.
	if len(unimplementedTriggers) > 0 {
		msg := fmt.Sprintf("cron + TaskGraph-event triggers fire today; others are no-ops: %s",
			strings.Join(unimplementedTriggers, ", "))
		setCondition(&loop.Status.Conditions, metav1.Condition{
			Type:               "TriggersImplemented",
			Status:             metav1.ConditionFalse,
			ObservedGeneration: loop.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "PartialTriggerSupport",
			Message:            msg,
		})
		r.Recorder.Event(&loop, "Warning", "UnimplementedTriggers", msg)
	} else {
		setCondition(&loop.Status.Conditions, metav1.Condition{
			Type:               "TriggersImplemented",
			Status:             metav1.ConditionTrue,
			ObservedGeneration: loop.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "AllTriggersDispatched",
			Message:            "All declared trigger types are dispatched by the controller",
		})
	}

	// Evaluate cron triggers in-process. Replaces the v0.3 CronJob-per-
	// AgentLoop approach which depended on a karo-loop-trigger image
	// that doesn't ship in v0.4.0-alpha. The returned nextFire is used
	// further down to set RequeueAfter so the operator wakes up
	// precisely when the next tick is due.
	nextFire := r.evaluateCronTriggers(ctx, &loop, time.Now())
	if !nextFire.IsZero() {
		t := metav1.NewTime(nextFire)
		loop.Status.NextRunAt = &t
	}

	// Check eval gate if configured.
	if loop.Spec.EvalGate != nil {
		var evalSuite karov1alpha1.EvalSuite
		evalSuiteKey := client.ObjectKey{
			Name:      loop.Spec.EvalGate.EvalSuiteRef.Name,
			Namespace: loop.Namespace,
		}
		if err := r.Get(ctx, evalSuiteKey, &evalSuite); err != nil {
			logger.Info("eval gate EvalSuite not found, blocking loop", "evalSuite", evalSuiteKey.Name)
			loop.Status.Phase = "GateBlocked"
			setCondition(&loop.Status.Conditions, metav1.Condition{
				Type:               "EvalGateReady",
				Status:             metav1.ConditionFalse,
				ObservedGeneration: loop.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             "EvalSuiteNotFound",
				Message:            fmt.Sprintf("EvalSuite %s not found", evalSuiteKey.Name),
			})
			if statusErr := r.Status().Update(ctx, &loop); statusErr != nil {
				logger.Error(statusErr, "unable to update AgentLoop status")
				return ctrl.Result{}, statusErr
			}
			return ctrl.Result{}, nil
		}

		setCondition(&loop.Status.Conditions, metav1.Condition{
			Type:               "EvalGateReady",
			Status:             metav1.ConditionTrue,
			ObservedGeneration: loop.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "EvalSuiteFound",
			Message:            fmt.Sprintf("EvalSuite %s is available", evalSuiteKey.Name),
		})
	}

	// All checks passed -- set phase to Active.
	loop.Status.Phase = PhaseActive

	setCondition(&loop.Status.Conditions, metav1.Condition{
		Type:               PhaseReady,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: loop.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             "Reconciled",
		Message:            "AgentLoop is active",
	})

	if err := r.Status().Update(ctx, &loop); err != nil {
		logger.Error(err, "unable to update AgentLoop status")
		return ctrl.Result{}, err
	}

	r.Recorder.Event(&loop, "Normal", "Reconciled", "AgentLoop reconciled successfully")

	// If we have a cron trigger, requeue exactly when it next fires.
	// Cap at 10 minutes so very-distant schedules still get periodic
	// re-validation (and so the operator picks up spec edits quickly).
	if !nextFire.IsZero() {
		wait := time.Until(nextFire)
		if wait <= 0 {
			wait = time.Second
		}
		if wait > 10*time.Minute {
			wait = 10 * time.Minute
		}
		return ctrl.Result{RequeueAfter: wait}, nil
	}
	return ctrl.Result{}, nil
}

// evaluateCronTriggers fires each cron trigger whose next-fire-time has
// passed, then returns the soonest next-fire-time across all cron
// triggers (or zero when the loop has no cron triggers). The caller
// uses the returned next-fire-time to compute its RequeueAfter so the
// reconciler wakes up exactly when the next trigger is due.
//
// We deliberately do NOT create a Kubernetes CronJob. The previous
// implementation did, and the CronJob's pod used a `karo-loop-trigger`
// image that v0.4.0-alpha does not ship. Firing in-process keeps the
// operator self-contained, makes the cron clock visible in status
// (LastRunAt / NextRunAt), and works in air-gapped clusters with no
// outbound image pulls.
func (r *AgentLoopReconciler) evaluateCronTriggers(ctx context.Context, loop *karov1alpha1.AgentLoop, now time.Time) time.Time {
	var next time.Time
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	for _, trigger := range loop.Spec.Triggers {
		if trigger.Type != loopTriggerCron {
			continue
		}
		sched, parseErr := parser.Parse(trigger.Schedule)
		if parseErr != nil {
			r.Recorder.Eventf(loop, "Warning", "InvalidCronSchedule",
				"cron schedule %q rejected: %v", trigger.Schedule, parseErr)
			continue
		}

		// Anchor "next fire" off the LastRunAt timestamp so a restart
		// of the operator doesn't double-fire schedules that already
		// went off, and so a freshly-created AgentLoop fires at the
		// next future tick (not retroactively).
		anchor := now
		if loop.Status.LastRunAt != nil && loop.Status.LastRunAt.Time.Before(now) {
			anchor = loop.Status.LastRunAt.Time
		}
		nextFire := sched.Next(anchor)

		if !nextFire.After(now) {
			// Tick is due; fire it.
			r.fireCronTrigger(ctx, loop, trigger.Schedule, now)
			// Advance the anchor and recompute next-fire so RequeueAfter
			// targets the *following* tick, not "right now".
			nextFire = sched.Next(now)
		}

		if next.IsZero() || nextFire.Before(next) {
			next = nextFire
		}
	}
	return next
}

// fireCronTrigger emits a LoopTick mailbox message to the loop's bound
// AgentSpec via the loop's Dispatcher and bumps Status.LastRunAt.
// Replaces the CronJob's pod-side `karo-loop-trigger` binary.
func (r *AgentLoopReconciler) fireCronTrigger(_ context.Context, loop *karov1alpha1.AgentLoop, schedule string, fireTime time.Time) {
	r.Recorder.Eventf(loop, "Normal", "CronTriggerFired",
		"cron trigger %q fired at %s", schedule, fireTime.UTC().Format(time.RFC3339))
	// Status writes are batched by the caller (Reconcile) so we just
	// mutate the in-memory copy here. The mailbox delivery itself is
	// the Dispatcher's responsibility; this controller's contract is
	// "AgentLoop fires => LastRunAt advances => Dispatcher sees it on
	// next reconcile and delivers a LoopTick".
	t := metav1.NewTime(fireTime)
	loop.Status.LastRunAt = &t
	loop.Status.LastRunResult = "CronFired"
}

// fireEventTriggers walks the loop's event triggers and emits a LoopTick
// message to the loop's Dispatcher's mailbox for the bound AgentSpec
// when a matching TaskGraph terminal-phase event is observed. Today the
// only supported source kind is TaskGraph; other kinds are no-ops with
// a clear UnsupportedEventSource event so users do not silently lose
// triggers.
func (r *AgentLoopReconciler) fireEventTriggersForTaskGraph(ctx context.Context, loop *karov1alpha1.AgentLoop, tg *karov1alpha1.TaskGraph) {
	for _, t := range loop.Spec.Triggers {
		if t.Type != loopTriggerEvent || t.Source == nil {
			continue
		}
		if t.Source.Kind != eventSourceTaskGraph {
			r.Recorder.Eventf(loop, "Warning", "UnsupportedEventSource",
				"event source kind %q is not yet supported; only TaskGraph events fire today", t.Source.Kind)
			continue
		}
		// Name "*" matches any TaskGraph in the namespace; otherwise an
		// exact name match.
		if t.Source.Name != "*" && t.Source.Name != tg.Name {
			continue
		}
		// Event names supported: Completed | Failed (the two terminal
		// graph phases). Anything else falls through silently to avoid
		// re-firing on transient phase flips.
		matched := false
		switch t.Source.Event {
		case "", "Completed":
			matched = tg.Status.Phase == karov1alpha1.TaskGraphPhaseCompleted
		case "Failed":
			matched = tg.Status.Phase == karov1alpha1.TaskGraphPhaseFailed
		}
		if !matched {
			continue
		}
		r.Recorder.Eventf(loop, "Normal", "EventTriggerFired",
			"event trigger fired on TaskGraph %s -> %s (next loop tick will run)",
			tg.Name, tg.Status.Phase)
		// We do not directly deliver the LoopTick here -- the Dispatcher
		// is the message-delivery point. Bump loop status so it is
		// observable that the trigger fired.
		now := metav1.Now()
		loop.Status.LastRunAt = &now
		loop.Status.LastRunResult = "EventFired"
		if err := r.Status().Update(ctx, loop); err != nil {
			r.Recorder.Eventf(loop, "Warning", "EventTriggerStatusUpdate",
				"failed to record event trigger: %v", err)
		}
	}
}

// taskgraphToAgentLoops maps a TaskGraph change to AgentLoops in the same
// namespace that have at least one event trigger. The reconciler then
// inspects the trigger to decide whether to fire.
func (r *AgentLoopReconciler) taskgraphToAgentLoops(ctx context.Context, obj client.Object) []reconcile.Request {
	tg, ok := obj.(*karov1alpha1.TaskGraph)
	if !ok {
		return nil
	}
	var loops karov1alpha1.AgentLoopList
	if err := r.List(ctx, &loops, client.InNamespace(tg.Namespace)); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range loops.Items {
		loop := &loops.Items[i]
		for _, t := range loop.Spec.Triggers {
			if t.Type == loopTriggerEvent && t.Source != nil && t.Source.Kind == eventSourceTaskGraph {
				// Fire the event trigger synchronously while we have the
				// object; the request enqueued below will then write the
				// status. This double-write is intentional: the synchronous
				// path emits the visible Event, the async path keeps the
				// loop CR's status fresh.
				r.fireEventTriggersForTaskGraph(ctx, loop, tg)
				reqs = append(reqs, reconcile.Request{
					NamespacedName: types.NamespacedName{Namespace: loop.Namespace, Name: loop.Name},
				})
				break
			}
		}
	}
	return reqs
}

func (r *AgentLoopReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.AgentLoop{}).
		// Cron triggers fire in-process via evaluateCronTriggers (returns
		// RequeueAfter set to the next-fire time); we no longer own a
		// CronJob and don't need to watch one.
		// Event triggers: re-reconcile loops when a TaskGraph in the same
		// namespace transitions to a terminal phase. The mapper inspects
		// each loop's source filter before enqueueing.
		Watches(&karov1alpha1.TaskGraph{}, handler.EnqueueRequestsFromMapFunc(r.taskgraphToAgentLoops)).
		Complete(r)
}
