package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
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

// +kubebuilder:rbac:groups=karo.dev,resources=agentteams,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=agentteams/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=agentteams/finalizers,verbs=update
// +kubebuilder:rbac:groups=karo.dev,resources=agentspecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentmailboxes,verbs=get;list;watch;create;update;patch

// AgentTeamReconciler reconciles a AgentTeam object
type AgentTeamReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

func (r *AgentTeamReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var team karov1alpha1.AgentTeam
	if err := r.Get(ctx, req.NamespacedName, &team); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "unable to fetch AgentTeam")
		return ctrl.Result{}, err
	}

	totalAgents := int32(len(team.Spec.Agents))
	readyAgents := int32(0)
	var degradedReasons []string

	// Validate all agentSpecRef entries exist and count ready agents
	for _, member := range team.Spec.Agents {
		var agentSpec karov1alpha1.AgentSpec
		key := types.NamespacedName{
			Name:      member.AgentSpecRef.Name,
			Namespace: team.Namespace,
		}
		if err := r.Get(ctx, key, &agentSpec); err != nil {
			degradedReasons = append(degradedReasons, fmt.Sprintf("AgentSpec %q not found", member.AgentSpecRef.Name))
			r.Recorder.Eventf(&team, corev1.EventTypeWarning, "AgentSpecNotFound",
				"Referenced AgentSpec %s not found", member.AgentSpecRef.Name)
			continue
		}

		if agentSpec.Status.Phase == PhaseReady {
			readyAgents++
		} else {
			degradedReasons = append(degradedReasons, fmt.Sprintf("AgentSpec %q is not Ready (phase: %s)", agentSpec.Name, agentSpec.Status.Phase))
		}

		// Ensure an AgentMailbox exists for this member
		if err := r.ensureMailboxForMember(ctx, &team, &member); err != nil {
			logger.Error(err, "failed to ensure mailbox for member", "agentSpec", member.AgentSpecRef.Name)
			degradedReasons = append(degradedReasons, fmt.Sprintf("failed to ensure mailbox for %q: %v", member.AgentSpecRef.Name, err))
		}
	}

	// Update status counts
	team.Status.TotalAgents = totalAgents
	team.Status.ReadyAgents = readyAgents

	// Resolve TeamBinding (if any) and compute unsatisfiedRequires. The
	// AgentTeam controller does not mutate the binding -- it just reads
	// its status to compute the team's own phase.
	r.resolveBindingStatus(ctx, &team)

	// Determine phase: Unbound takes precedence over Degraded/Partial
	// because no agent can usefully run if its requires aren't bound.
	switch {
	case hasUnboundRequired(team.Status.UnsatisfiedRequires, team.Spec.Requires):
		team.Status.Phase = "Unbound"
	case readyAgents == 0 && totalAgents > 0:
		team.Status.Phase = PhaseDegraded
	case readyAgents < totalAgents:
		team.Status.Phase = "Partial"
	default:
		team.Status.Phase = PhaseReady
	}

	// Set AllAgentsReady condition
	if readyAgents == totalAgents && len(degradedReasons) == 0 {
		condition := metav1.Condition{
			Type:               "AllAgentsReady",
			Status:             metav1.ConditionTrue,
			ObservedGeneration: team.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "AllReady",
			Message:            fmt.Sprintf("All %d agents are ready", totalAgents),
		}
		setCondition(&team.Status.Conditions, condition)
	} else {
		condition := metav1.Condition{
			Type:               "AllAgentsReady",
			Status:             metav1.ConditionFalse,
			ObservedGeneration: team.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "NotAllReady",
			Message:            fmt.Sprintf("%d/%d agents ready: %v", readyAgents, totalAgents, degradedReasons),
		}
		setCondition(&team.Status.Conditions, condition)
	}

	if err := r.Status().Update(ctx, &team); err != nil {
		logger.Error(err, "unable to update AgentTeam status")
		return ctrl.Result{}, err
	}

	logger.Info("reconciled AgentTeam", "phase", team.Status.Phase, "ready", readyAgents, "total", totalAgents)
	return ctrl.Result{}, nil
}

// ensureMailboxForMember ensures an AgentMailbox exists for the given team member.
// If one already exists (by spec.agentSpecRef, regardless of its name) it is
// left unchanged. Otherwise we create one whose name follows the team's
// Dispatcher mailboxPattern (default "{agentSpec}-mailbox") so the
// Dispatcher and AgentInstance reconcilers find it on the first try.
func (r *AgentTeamReconciler) ensureMailboxForMember(ctx context.Context, team *karov1alpha1.AgentTeam, member *karov1alpha1.AgentTeamMember) error {
	// Bail out if a mailbox is already bound to this AgentSpec, regardless
	// of its name. This handles legacy team mailboxes named
	// "<team>-<agent>-mailbox" without creating a duplicate under the new
	// pattern.
	if existing := FindMailboxForAgent(ctx, r.Client, team.Namespace, member.AgentSpecRef.Name); existing != nil {
		return nil
	}

	// Resolve the mailbox name from the team's Dispatcher pattern when
	// available. Falls back to "{agentSpec}-mailbox".
	mailboxName := r.resolveMailboxNameForMember(ctx, team, member)

	var existingMailbox karov1alpha1.AgentMailbox
	key := types.NamespacedName{Name: mailboxName, Namespace: team.Namespace}
	if err := r.Get(ctx, key, &existingMailbox); err != nil {
		if !errors.IsNotFound(err) {
			return err
		}

		// Create the mailbox
		mailbox := &karov1alpha1.AgentMailbox{
			ObjectMeta: metav1.ObjectMeta{
				Name:      mailboxName,
				Namespace: team.Namespace,
				Labels: map[string]string{
					"karo.dev/agent-team": team.Name,
					"karo.dev/agent-spec": member.AgentSpecRef.Name,
				},
			},
			Spec: karov1alpha1.AgentMailboxSpec{
				AgentSpecRef: member.AgentSpecRef,
				AcceptedMessageTypes: []karov1alpha1.MessageType{
					karov1alpha1.MessageTypeTaskAssigned,
					karov1alpha1.MessageTypeTaskDepUnblocked,
					karov1alpha1.MessageTypeAgentToAgent,
				},
				MaxPendingMessages: 100,
				Delivery: karov1alpha1.DeliveryConfig{
					Type: "pull",
				},
			},
		}

		// Set owner reference so mailbox is cleaned up with the team
		if err := ctrl.SetControllerReference(team, mailbox, r.Scheme); err != nil {
			return fmt.Errorf("failed to set controller reference on mailbox: %w", err)
		}

		if err := r.Create(ctx, mailbox); err != nil {
			if errors.IsAlreadyExists(err) {
				return nil
			}
			return fmt.Errorf("failed to create mailbox: %w", err)
		}

		r.Recorder.Eventf(team, corev1.EventTypeNormal, "MailboxCreated",
			"Created AgentMailbox %s for member %s", mailboxName, member.AgentSpecRef.Name)
	}

	return nil
}

// resolveMailboxNameForMember looks up the team's Dispatcher (if any) and
// resolves its messaging.mailboxPattern to a concrete mailbox name. Returns
// the legacy default ("<agentSpec>-mailbox") when no dispatcher exists or
// when fetching it fails -- we don't want to block mailbox creation on a
// transient Get error.
func (r *AgentTeamReconciler) resolveMailboxNameForMember(ctx context.Context, team *karov1alpha1.AgentTeam, member *karov1alpha1.AgentTeamMember) string {
	pattern := ""
	if team.Spec.DispatcherRef.Name != "" {
		var d karov1alpha1.Dispatcher
		key := types.NamespacedName{Name: team.Spec.DispatcherRef.Name, Namespace: team.Namespace}
		if err := r.Get(ctx, key, &d); err == nil {
			pattern = d.Spec.Messaging.MailboxPattern
		}
	}
	return MailboxName(pattern, team.Name, member.AgentSpecRef.Name)
}

// resolveBindingStatus finds the first TeamBinding in the namespace whose
// teamRef matches the team, computes the set of (<kind>/<name>) tuples it
// satisfies, and writes Status.BindingRef + Status.UnsatisfiedRequires.
// Does not mutate the binding.
func (r *AgentTeamReconciler) resolveBindingStatus(ctx context.Context, team *karov1alpha1.AgentTeam) {
	team.Status.BindingRef = nil
	team.Status.UnsatisfiedRequires = nil

	if team.Spec.Requires == nil {
		return
	}

	var bindings karov1alpha1.TeamBindingList
	if err := r.List(ctx, &bindings, client.InNamespace(team.Namespace)); err != nil {
		return
	}
	var binding *karov1alpha1.TeamBinding
	for i := range bindings.Items {
		if bindings.Items[i].Spec.TeamRef.Name == team.Name {
			binding = &bindings.Items[i]
			break
		}
	}

	satisfied := map[string]bool{}
	if binding != nil {
		team.Status.BindingRef = &corev1.LocalObjectReference{Name: binding.Name}
		for _, k := range binding.Status.SatisfiedRequires {
			satisfied[k] = true
		}
	}

	var missing []string
	add := func(kind string, entries []karov1alpha1.TeamRequiresEntry) {
		for _, e := range entries {
			if !satisfied[kind+"/"+e.Name] {
				missing = append(missing, kind+"/"+e.Name)
			}
		}
	}
	add("models", team.Spec.Requires.Models)
	add("credentials", team.Spec.Requires.Credentials)
	add("channels", team.Spec.Requires.Channels)
	add("sandboxes", team.Spec.Requires.Sandboxes)
	team.Status.UnsatisfiedRequires = missing
}

// hasUnboundRequired reports whether `missing` contains at least one
// require entry that is NOT marked optional in `req`. Optional misses
// still appear in UnsatisfiedRequires so the operator can see them, but
// they don't flip the team's phase to Unbound.
func hasUnboundRequired(missing []string, req *karov1alpha1.TeamRequires) bool {
	if req == nil {
		return false
	}
	optional := map[string]bool{}
	mark := func(kind string, entries []karov1alpha1.TeamRequiresEntry) {
		for _, e := range entries {
			if e.Optional {
				optional[kind+"/"+e.Name] = true
			}
		}
	}
	mark("models", req.Models)
	mark("credentials", req.Credentials)
	mark("channels", req.Channels)
	mark("sandboxes", req.Sandboxes)
	for _, key := range missing {
		if !optional[key] {
			return true
		}
	}
	return false
}

func (r *AgentTeamReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.AgentTeam{}).
		Owns(&karov1alpha1.AgentMailbox{}).
		// Re-reconcile a team when its TeamBinding's status changes. The
		// AgentTeam controller reads binding.status.satisfiedRequires to
		// compute its own unsatisfiedRequires + phase.
		Watches(&karov1alpha1.TeamBinding{}, handler.EnqueueRequestsFromMapFunc(r.bindingToTeam)).
		Complete(r)
}

// bindingToTeam maps a TeamBinding change to the AgentTeam it satisfies.
func (r *AgentTeamReconciler) bindingToTeam(ctx context.Context, obj client.Object) []reconcile.Request {
	tb, ok := obj.(*karov1alpha1.TeamBinding)
	if !ok || tb.Spec.TeamRef.Name == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: types.NamespacedName{Namespace: tb.Namespace, Name: tb.Spec.TeamRef.Name},
	}}
}
