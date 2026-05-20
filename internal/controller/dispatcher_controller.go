package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/client-go/util/retry"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	"github.com/joe2far/karo/internal/metrics"
)

// +kubebuilder:rbac:groups=karo.dev,resources=dispatchers,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=dispatchers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=dispatchers/finalizers,verbs=update
// +kubebuilder:rbac:groups=karo.dev,resources=taskgraphs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=taskgraphs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=agentmailboxes,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentmailboxes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=agentinstances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=agentspecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=skills,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// DispatcherReconciler reconciles a Dispatcher object.
type DispatcherReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

func (r *DispatcherReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var dispatcher karov1alpha1.Dispatcher
	if err := r.Get(ctx, req.NamespacedName, &dispatcher); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// List TaskGraphs matching taskGraphSelector.
	selector, err := metav1.LabelSelectorAsSelector(&dispatcher.Spec.TaskGraphSelector)
	if err != nil {
		logger.Error(err, "invalid taskGraphSelector")
		return ctrl.Result{}, err
	}

	var taskGraphs karov1alpha1.TaskGraphList
	if err := r.List(ctx, &taskGraphs, &client.ListOptions{
		LabelSelector: selector,
		Namespace:     dispatcher.Namespace,
	}); err != nil {
		return ctrl.Result{}, err
	}

	var pendingTasks int32
	var totalDispatched int64

	// Count currently in-flight tasks across all TaskGraphs for maxConcurrent enforcement.
	var inFlight int32
	for i := range taskGraphs.Items {
		for _, ts := range taskGraphs.Items[i].Status.TaskStatuses {
			if ts.Phase == karov1alpha1.TaskPhaseDispatched || ts.Phase == karov1alpha1.TaskPhaseInProgress {
				inFlight++
			}
		}
	}

	for i := range taskGraphs.Items {
		tg := &taskGraphs.Items[i]
		if tg.Status.TaskStatuses == nil {
			continue
		}

		// Track the in-memory dispatch transitions we make in this pass so
		// we can re-apply them onto a freshly-fetched TaskGraph at write
		// time. Without this, we read the TG once at L57, mutate
		// tg.Status.TaskStatuses in memory, and write it back -- racing
		// against the TaskGraph controller's own status writes (e.g. a
		// task transitioning from InProgress to EvalPending). H6.
		dispatched := map[string]karov1alpha1.TaskRuntimeState{}
		anyDispatched := false

		// Build task lookup.
		taskByID := make(map[string]karov1alpha1.Task, len(tg.Spec.Tasks))
		for _, t := range tg.Spec.Tasks {
			taskByID[t.ID] = t
		}

		for taskID, ts := range tg.Status.TaskStatuses {
			if ts.Phase != karov1alpha1.TaskPhaseOpen {
				if ts.Phase == karov1alpha1.TaskPhaseDispatched || ts.Phase == karov1alpha1.TaskPhaseInProgress {
					totalDispatched++
				}
				continue
			}

			pendingTasks++

			// Enforce maxConcurrent limit from the TaskGraph's dispatch policy.
			if tg.Spec.DispatchPolicy.MaxConcurrent > 0 && inFlight >= tg.Spec.DispatchPolicy.MaxConcurrent {
				continue
			}

			task, ok := taskByID[taskID]
			if !ok {
				continue
			}

			// Route by capability mode: match task.Type to capabilityRoutes.
			agentSpecName := r.routeTask(&dispatcher, task)
			if agentSpecName == "" {
				logger.Info("no route found for task", "taskID", taskID, "taskType", task.Type)
				continue
			}

			// Look up the AgentSpec to check scaling limits and resolve skill prompt.
			var agentSpec karov1alpha1.AgentSpec
			agentSpecKey := types.NamespacedName{Name: agentSpecName, Namespace: dispatcher.Namespace}
			if err := r.Get(ctx, agentSpecKey, &agentSpec); err != nil {
				logger.Error(err, "failed to get AgentSpec for routing", "agentSpec", agentSpecName)
				continue
			}

			// Look up the team once so the skill composer (team-level
			// skills prepend to the per-capability skill) and the mailbox
			// name resolver ({team} token) share a single List call per
			// dispatched task instead of paying twice.
			team := findTeamForAgent(ctx, r.Client, dispatcher.Namespace, agentSpecName)
			teamName := ""
			if team != nil {
				teamName = team.Name
			}

			skillPrompt := r.resolveSkillPrompt(ctx, &dispatcher, &agentSpec, team, task)

			// Find the AgentMailbox for this agent. Resolve the name through
			// the dispatcher's messaging.mailboxPattern so the AgentTeam
			// reconciler (which uses the same helper) and the Dispatcher
			// agree on naming. Falls back to "{agentSpec}-mailbox" when
			// no pattern is configured.
			mailboxName := MailboxNameForDispatcher(&dispatcher, teamName, agentSpecName)
			var mailbox karov1alpha1.AgentMailbox
			mailboxKey := types.NamespacedName{Name: mailboxName, Namespace: dispatcher.Namespace}
			if err := r.Get(ctx, mailboxKey, &mailbox); err != nil {
				logger.Info("mailbox not found, skipping dispatch", "mailbox", mailboxName, "taskID", taskID)
				continue
			}

			// Check if we need to create an AgentInstance (no idle instance and under maxInstances).
			r.ensureAgentInstance(ctx, &dispatcher, &agentSpec, tg, task)

			// Deliver task to mailbox with skill prompt from routing.
			if err := r.deliverTask(ctx, &mailbox, tg, task, skillPrompt); err != nil {
				logger.Error(err, "failed to deliver task to mailbox", "taskID", taskID)
				continue
			}

			// Update task status to Dispatched in the TaskGraph.
			ts.Phase = karov1alpha1.TaskPhaseDispatched
			ts.AssignedTo = agentSpecName
			now := metav1.Now()
			ts.AssignedAt = &now
			tg.Status.TaskStatuses[taskID] = ts
			dispatched[taskID] = ts
			anyDispatched = true
			totalDispatched++
			inFlight++
			pendingTasks--

			metrics.TaskTransitionsTotal.WithLabelValues(
				dispatcher.Namespace, string(karov1alpha1.TaskPhaseOpen), string(karov1alpha1.TaskPhaseDispatched),
			).Inc()

			// Observe time from task definition (AddedAt) to mailbox
			// delivery. This is a coarse proxy for dispatch latency --
			// tasks blocked on deps will show higher values, which is
			// the right behaviour for the dashboard's tail-latency panel.
			if !task.AddedAt.IsZero() {
				metrics.DispatchLatencySeconds.WithLabelValues(dispatcher.Namespace).
					Observe(now.Sub(task.AddedAt.Time).Seconds())
			}

			r.Recorder.Event(&dispatcher, "Normal", "TaskDispatched",
				fmt.Sprintf("Task %s dispatched to %s", taskID, agentSpecName))
		}

		// Skip the TaskGraph status write entirely when we didn't dispatch
		// anything from this graph in this reconcile. Avoids the hot etcd
		// loop the original unconditional update produced. H6.
		if !anyDispatched {
			continue
		}

		// Re-apply our dispatched transitions onto a fresh copy of the
		// TaskGraph under retry-on-conflict so concurrent status writes
		// from the TaskGraph controller (e.g. an eval-gate transition
		// landing on a different taskID) don't get overwritten.
		if err := r.persistDispatchedTransitions(ctx, tg.Namespace, tg.Name, dispatched); err != nil {
			logger.Error(err, "failed to persist dispatched transitions", "taskGraph", tg.Name)
		}
	}

	// Update Dispatcher status.
	dispatcher.Status.Phase = PhaseActive
	dispatcher.Status.PendingTasks = pendingTasks
	dispatcher.Status.TotalDispatched = totalDispatched
	now := metav1.Now()
	dispatcher.Status.LastDispatchedAt = &now

	setCondition(&dispatcher.Status.Conditions, metav1.Condition{
		Type:               PhaseReady,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: dispatcher.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             "Reconciled",
		Message:            "Dispatcher is active and processing tasks",
	})

	if err := r.Status().Update(ctx, &dispatcher); err != nil {
		logger.Error(err, "unable to update Dispatcher status")
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: 15 * time.Second}, nil
}

// routeTask finds the AgentSpec name for a task based on the dispatcher's
// mode. capability matches the task.Type against capabilityRoutes;
// round-robin picks among configured routes in a stable index based on
// the dispatcher's TotalDispatched count; llm-route is a v1beta1 feature
// that is currently a no-op -- it logs a Warning, increments a routing
// counter, and falls through to capability matching so users see useful
// behaviour rather than silent fallback to the single fallback agent.
func (r *DispatcherReconciler) routeTask(dispatcher *karov1alpha1.Dispatcher, task karov1alpha1.Task) string {
	switch dispatcher.Spec.Mode {
	case karov1alpha1.DispatchModeCapability:
		return r.routeByCapability(dispatcher, task)

	case karov1alpha1.DispatchModeRoundRobin:
		return r.routeRoundRobin(dispatcher)

	case karov1alpha1.DispatchModeLLMRoute:
		// llm-route is declared in the spec but the routing model call is
		// a v1beta1 deliverable; running an HTTP request per dispatch from
		// the reconcile hot path needs caching, retries, and a real model
		// client integration that is out of scope for v1alpha1. Emit a
		// one-time-per-dispatch warning and fall through to capability
		// routing so the dispatcher remains usable.
		r.Recorder.Eventf(dispatcher, corev1.EventTypeWarning, "LLMRouteUnimplemented",
			"mode=llm-route is a v1beta1 feature; falling through to capability routing for task %s", task.ID)
		return r.routeByCapability(dispatcher, task)

	default:
		if dispatcher.Spec.FallbackAgentSpecRef != nil {
			return dispatcher.Spec.FallbackAgentSpecRef.Name
		}
	}
	return ""
}

func (r *DispatcherReconciler) routeByCapability(dispatcher *karov1alpha1.Dispatcher, task karov1alpha1.Task) string {
	for _, route := range dispatcher.Spec.CapabilityRoutes {
		if route.Capability == string(task.Type) {
			return route.AgentSpecRef.Name
		}
	}
	if dispatcher.Spec.FallbackAgentSpecRef != nil {
		return dispatcher.Spec.FallbackAgentSpecRef.Name
	}
	return ""
}

func (r *DispatcherReconciler) routeRoundRobin(dispatcher *karov1alpha1.Dispatcher) string {
	if n := len(dispatcher.Spec.CapabilityRoutes); n > 0 {
		idx := int(dispatcher.Status.TotalDispatched % int64(n))
		return dispatcher.Spec.CapabilityRoutes[idx].AgentSpecRef.Name
	}
	if dispatcher.Spec.FallbackAgentSpecRef != nil {
		return dispatcher.Spec.FallbackAgentSpecRef.Name
	}
	return ""
}

// ensureAgentInstance creates an AgentInstance if no idle instance exists
// and we are under the maxInstances limit for the AgentSpec.
func (r *DispatcherReconciler) ensureAgentInstance(ctx context.Context, dispatcher *karov1alpha1.Dispatcher, agentSpec *karov1alpha1.AgentSpec, tg *karov1alpha1.TaskGraph, task karov1alpha1.Task) {
	logger := log.FromContext(ctx)

	// List existing AgentInstances for this AgentSpec.
	var instances karov1alpha1.AgentInstanceList
	if err := r.List(ctx, &instances, &client.ListOptions{
		Namespace: dispatcher.Namespace,
	}); err != nil {
		logger.Error(err, "failed to list AgentInstances")
		return
	}

	// Count instances belonging to this AgentSpec and check for idle ones.
	var count int32
	hasIdle := false
	for _, inst := range instances.Items {
		if inst.Spec.AgentSpecRef.Name == agentSpec.Name {
			count++
			if inst.Status.Phase == karov1alpha1.AgentInstancePhaseIdle {
				hasIdle = true
			}
		}
	}

	// If there is an idle instance or we are at maxInstances, skip creation.
	if hasIdle || count >= agentSpec.Spec.Scaling.MaxInstances {
		return
	}

	// Create a new AgentInstance.
	instance := &karov1alpha1.AgentInstance{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: fmt.Sprintf("%s-", agentSpec.Name),
			Namespace:    dispatcher.Namespace,
			Labels: map[string]string{
				"karo.dev/agentspec":  agentSpec.Name,
				"karo.dev/dispatcher": dispatcher.Name,
			},
			OwnerReferences: []metav1.OwnerReference{
				{
					APIVersion: dispatcher.APIVersion,
					Kind:       dispatcher.Kind,
					Name:       dispatcher.Name,
					UID:        dispatcher.UID,
				},
			},
		},
		Spec: karov1alpha1.AgentInstanceSpec{
			AgentSpecRef: corev1.LocalObjectReference{Name: agentSpec.Name},
			CurrentTaskRef: &karov1alpha1.TaskRef{
				TaskGraph: tg.Name,
				TaskID:    task.ID,
			},
		},
	}

	if err := r.Create(ctx, instance); err != nil {
		logger.Error(err, "failed to create AgentInstance", "agentSpec", agentSpec.Name)
		return
	}

	r.Recorder.Event(dispatcher, "Normal", "AgentInstanceCreated",
		fmt.Sprintf("Created AgentInstance for %s to handle task %s", agentSpec.Name, task.ID))
}

// deliverTask appends a TaskAssigned message to the AgentMailbox's pending messages.
func (r *DispatcherReconciler) deliverTask(ctx context.Context, mailbox *karov1alpha1.AgentMailbox, tg *karov1alpha1.TaskGraph, task karov1alpha1.Task, skillPrompt string) error {
	// Check max pending messages (default 100).
	maxPending := mailbox.Spec.MaxPendingMessages
	if maxPending == 0 {
		maxPending = 100
	}

	// Dedup on retry: messageID is deterministic from (taskGraph, taskID,
	// generation, retryCount). If this exact assignment is already in the
	// mailbox we no-op rather than enqueue a duplicate. A previous
	// implementation generated a fresh time-based ID per call, so a partial
	// failure (mailbox update succeeded, downstream TaskGraph status update
	// failed) caused the same task to be delivered twice on retry.
	msgID := taskAssignmentMessageID(tg, task.ID)
	for _, existing := range mailbox.Status.PendingMessages {
		if existing.MessageID == msgID {
			return nil
		}
	}

	if mailbox.Status.PendingCount >= maxPending {
		return fmt.Errorf("mailbox %s is full (%d/%d)", mailbox.Name, mailbox.Status.PendingCount, maxPending)
	}

	// Read prior failure notes and (H11) the previous task's result artifact
	// from TaskGraph status so a reviewer/evaluator agent sees what to
	// review without having to re-read the TaskGraph.
	var priorFailureNotes string
	var priorResultArtifactRef string
	if ts, ok := tg.Status.TaskStatuses[task.ID]; ok {
		priorFailureNotes = ts.FailureNotes
	}
	if ref := upstreamResultArtifact(tg, task); ref != "" {
		priorResultArtifactRef = ref
	}

	payload := karov1alpha1.TaskAssignedPayload{
		TaskGraphRef:           corev1.LocalObjectReference{Name: tg.Name},
		TaskID:                 task.ID,
		TaskTitle:              task.Title,
		TaskType:               task.Type,
		TaskDescription:        task.Description,
		AcceptanceCriteria:     task.AcceptanceCriteria,
		EvalGateEnabled:        task.EvalGate != nil,
		Priority:               task.Priority,
		PriorFailureNotes:      priorFailureNotes,
		PriorResultArtifactRef: priorResultArtifactRef,
		SkillPrompt:            skillPrompt,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal task payload: %w", err)
	}

	rawPayload := &runtime.RawExtension{Raw: payloadBytes}
	msg := karov1alpha1.MailboxMessage{
		MessageType: karov1alpha1.MessageTypeTaskAssigned,
		MessageID:   msgID,
		Timestamp:   metav1.Now(),
		Payload:     rawPayload,
	}

	mailbox.Status.PendingMessages = append(mailbox.Status.PendingMessages, msg)
	mailbox.Status.PendingCount = int32(len(mailbox.Status.PendingMessages))
	mailbox.Status.TotalReceived++

	if err := r.Status().Update(ctx, mailbox); err != nil {
		return fmt.Errorf("failed to update mailbox status: %w", err)
	}

	return nil
}

// persistDispatchedTransitions merges our `Open -> Dispatched` transitions
// into a freshly-fetched TaskGraph status, retrying on conflict. Each
// transition is applied only if the on-disk task is still in Open phase --
// if another controller has already moved it (e.g. the user manually
// transitioned it to Closed, or the TaskGraph controller flipped it on a
// retry), we skip that taskID rather than clobber the other writer.
func (r *DispatcherReconciler) persistDispatchedTransitions(ctx context.Context, ns, name string, dispatched map[string]karov1alpha1.TaskRuntimeState) error {
	if len(dispatched) == 0 {
		return nil
	}
	return retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var fresh karov1alpha1.TaskGraph
		if err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &fresh); err != nil {
			return err
		}
		if fresh.Status.TaskStatuses == nil {
			fresh.Status.TaskStatuses = map[string]karov1alpha1.TaskRuntimeState{}
		}
		changed := false
		for id, want := range dispatched {
			cur, ok := fresh.Status.TaskStatuses[id]
			if !ok || cur.Phase == karov1alpha1.TaskPhaseOpen {
				fresh.Status.TaskStatuses[id] = want
				changed = true
			}
		}
		if !changed {
			return nil
		}
		now := metav1.Now()
		fresh.Status.LastDispatchedAt = &now
		return r.Status().Update(ctx, &fresh)
	})
}

// teamSkillSeparator joins composed Skill bodies. A blank-line-fenced
// horizontal rule is deliberate: it survives Markdown rendering inside
// agent harnesses that display the skill prompt verbatim, and gives the
// model a clear cue that adjacent blocks were authored separately
// (one bundle per kind).
const teamSkillSeparator = "\n\n---\n\n"

// resolveSkillPrompt builds the skill prompt for a task by composing
// team-level skills (AgentTeam.spec.skills, sorted by Skill.spec.kind)
// ahead of the per-capability skill on the matched AgentSpec.
// Precedence inside a capability: inline SkillPrompt > SkillRef. The
// team-level bundle always sits in front so per-task capability skills
// can ground the model on the concrete work, with project-level
// defaults / stack / behavior / memory rules already in scope.
func (r *DispatcherReconciler) resolveSkillPrompt(ctx context.Context, dispatcher *karov1alpha1.Dispatcher, agentSpec *karov1alpha1.AgentSpec, team *karov1alpha1.AgentTeam, task karov1alpha1.Task) string {
	parts := r.resolveTeamSkillBundle(ctx, dispatcher, team)
	if cap := r.resolveCapabilitySkill(ctx, dispatcher, agentSpec, task); cap != "" {
		parts = append(parts, cap)
	}
	return strings.Join(parts, teamSkillSeparator)
}

// resolveCapabilitySkill returns the per-capability skill prompt for the
// matched task type. Same precedence the dispatcher has always used:
// inline SkillPrompt wins over SkillRef. Missing SkillRef emits a
// warning event and returns empty.
func (r *DispatcherReconciler) resolveCapabilitySkill(ctx context.Context, dispatcher *karov1alpha1.Dispatcher, agentSpec *karov1alpha1.AgentSpec, task karov1alpha1.Task) string {
	for _, cap := range agentSpec.Spec.Capabilities {
		if cap.Name != string(task.Type) {
			continue
		}
		if cap.SkillPrompt != nil && cap.SkillPrompt.Inline != "" {
			return cap.SkillPrompt.Inline
		}
		if cap.SkillRef != nil && cap.SkillRef.Name != "" {
			var skill karov1alpha1.Skill
			skillKey := types.NamespacedName{Name: cap.SkillRef.Name, Namespace: dispatcher.Namespace}
			if err := r.Get(ctx, skillKey, &skill); err != nil {
				r.Recorder.Eventf(dispatcher, corev1.EventTypeWarning, "SkillNotFound",
					"AgentCapability %s.skillRef points at missing Skill %s: %v", cap.Name, cap.SkillRef.Name, err)
				return ""
			}
			return skill.Spec.Prompt.Inline
		}
		return ""
	}
	return ""
}

// resolveTeamSkillBundle reads AgentTeam.spec.skills, resolves each
// Skill in the dispatcher's namespace, and returns the inline prompts
// in composition order (Skill.spec.kind: defaults -> stack -> behavior
// -> memory -> karpathy -> custom). Missing skills emit a warning event
// and are skipped so a typo doesn't take down dispatch -- the team's
// per-capability skill still runs and the harness still gets a usable
// prompt. Returns nil when team is nil or has no skills attached.
func (r *DispatcherReconciler) resolveTeamSkillBundle(ctx context.Context, dispatcher *karov1alpha1.Dispatcher, team *karov1alpha1.AgentTeam) []string {
	if team == nil || len(team.Spec.Skills) == 0 {
		return nil
	}
	type resolved struct {
		kind   karov1alpha1.SkillKind
		body   string
		source string
	}
	out := make([]resolved, 0, len(team.Spec.Skills))
	for _, ref := range team.Spec.Skills {
		if ref.Name == "" {
			continue
		}
		var skill karov1alpha1.Skill
		key := types.NamespacedName{Name: ref.Name, Namespace: dispatcher.Namespace}
		if err := r.Get(ctx, key, &skill); err != nil {
			r.Recorder.Eventf(dispatcher, corev1.EventTypeWarning, "TeamSkillNotFound",
				"AgentTeam %s/%s.spec.skills points at missing Skill %s: %v", team.Namespace, team.Name, ref.Name, err)
			continue
		}
		body := skill.Spec.Prompt.Inline
		if body == "" {
			// ConfigMap-backed prompts are resolved by a future webhook /
			// the skill controller -- the dispatcher only sees inline
			// today (the dispatcher does not have a ConfigMap reader on
			// the hot path). Skip with a single Info event so the
			// operator notices.
			r.Recorder.Eventf(dispatcher, corev1.EventTypeNormal, "TeamSkillEmpty",
				"AgentTeam %s/%s skill %s has no inline body (configMapRef resolution is not implemented for team skills yet)", team.Namespace, team.Name, ref.Name)
			continue
		}
		out = append(out, resolved{kind: skill.Spec.Kind, body: body, source: ref.Name})
	}
	if len(out) == 0 {
		return nil
	}
	sort.SliceStable(out, func(i, j int) bool {
		ri := karov1alpha1.SkillKindOrder(out[i].kind)
		rj := karov1alpha1.SkillKindOrder(out[j].kind)
		if ri != rj {
			return ri < rj
		}
		return out[i].source < out[j].source
	})
	parts := make([]string, 0, len(out))
	for _, r := range out {
		parts = append(parts, r.body)
	}
	return parts
}

// taskAssignmentMessageID is the deterministic dedup key for a task
// assignment. Including the TaskGraph generation lets a true respec
// (spec mutation) produce a new key while a transient reconcile retry
// reuses the existing one. Including the task's retryCount lets the
// retry policy re-enqueue the same task after a Failed -> Open transition.
func taskAssignmentMessageID(tg *karov1alpha1.TaskGraph, taskID string) string {
	retry := int32(0)
	if ts, ok := tg.Status.TaskStatuses[taskID]; ok {
		retry = ts.RetryCount
	}
	return fmt.Sprintf("msg-%s-%s-g%d-r%d", tg.Name, taskID, tg.Generation, retry)
}

// upstreamResultArtifact returns the resultArtifactRef of a Closed direct
// dependency of `task`, if any. For multi-dep tasks this picks the first
// Closed dep that has a non-empty artifact; the reviewer/evaluator
// downstream gets one concrete artifact to look at without having to walk
// the dependency graph. Empty if no Closed dep has an artifact set.
func upstreamResultArtifact(tg *karov1alpha1.TaskGraph, task karov1alpha1.Task) string {
	for _, depID := range task.Deps {
		ts, ok := tg.Status.TaskStatuses[depID]
		if !ok || ts.Phase != karov1alpha1.TaskPhaseClosed {
			continue
		}
		if ts.ResultArtifactRef != "" {
			return ts.ResultArtifactRef
		}
	}
	return ""
}

// findDispatcherForTaskGraph maps a TaskGraph event to the Dispatchers that
// should be reconciled. It lists all Dispatchers in the same namespace and
// checks if their taskGraphSelector matches the TaskGraph's labels.
func (r *DispatcherReconciler) findDispatcherForTaskGraph(ctx context.Context, obj client.Object) []reconcile.Request {
	logger := log.FromContext(ctx)
	tg, ok := obj.(*karov1alpha1.TaskGraph)
	if !ok {
		return nil
	}

	var dispatchers karov1alpha1.DispatcherList
	if err := r.List(ctx, &dispatchers, &client.ListOptions{
		Namespace: tg.Namespace,
	}); err != nil {
		logger.Error(err, "failed to list dispatchers")
		return nil
	}

	var requests []reconcile.Request
	for _, d := range dispatchers.Items {
		selector, err := metav1.LabelSelectorAsSelector(&d.Spec.TaskGraphSelector)
		if err != nil {
			continue
		}
		if selector.Matches(labels.Set(tg.Labels)) {
			requests = append(requests, reconcile.Request{
				NamespacedName: types.NamespacedName{
					Name:      d.Name,
					Namespace: d.Namespace,
				},
			})
		}
	}
	return requests
}

func (r *DispatcherReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.Dispatcher{}).
		Watches(&karov1alpha1.TaskGraph{},
			handler.EnqueueRequestsFromMapFunc(r.findDispatcherForTaskGraph)).
		Complete(r)
}
