package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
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
	gitinjector "github.com/joe2far/karo/internal/git"
	"github.com/joe2far/karo/internal/metrics"
	"github.com/joe2far/karo/internal/policy"
)

// +kubebuilder:rbac:groups=karo.dev,resources=agentinstances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=agentinstances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=agentinstances/finalizers,verbs=update
// +kubebuilder:rbac:groups=karo.dev,resources=agentspecs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentteams,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=modelconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=memorystores,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=toolsets,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=sandboxclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentmailboxes,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentmailboxes/status,verbs=get
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=serviceaccounts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch;delete

// EffectiveBindings holds the resolved resource references for an AgentInstance,
// combining AgentSpec-level refs with AgentTeam shared resources as fallback.
type EffectiveBindings struct {
	ModelConfigRef  string
	MemoryRef       string
	ToolSetRef      string
	SandboxClassRef string

	// RuntimeClassName is resolved from the referenced SandboxClass at bind
	// time so buildPod can stamp it onto Pod.Spec.RuntimeClassName. Without
	// this, gVisor/Kata isolation declared in a SandboxClass would not apply.
	RuntimeClassName string

	// ServiceAccountName is the per-AgentSpec SA the operator ensures via
	// EnsureAgentRBAC. buildPod stamps this onto Pod.Spec.ServiceAccountName
	// so the sidecar's MCP tools have the karo.dev/* verbs they need.
	ServiceAccountName string

	// ModelConfig is the fully resolved ModelConfig for the agent. buildPod
	// reads its provider, apiKeySecret, bedrock/vertex blocks, and gateway
	// resolvedEndpoint to inject the right env vars onto the agent
	// container. nil if the AgentSpec's modelConfigRef can't be resolved.
	ModelConfig *karov1alpha1.ModelConfig

	// MailboxName is the actual AgentMailbox name for this AgentSpec,
	// resolved by spec.agentSpecRef. Avoids the legacy "{agentSpec}-mailbox"
	// vs AgentTeam's "{team}-{agentSpec}-mailbox" naming disagreement.
	// Falls back to the legacy "{agentSpec}-mailbox" when no mailbox has
	// been created yet so the sidecar's KARO_MAILBOX env still resolves
	// once the AgentTeam reconciler finishes its first pass.
	MailboxName string

	// Team is the AgentTeam this AgentSpec belongs to (nil for standalone
	// AgentSpecs). The AgentInstance reconciler reads Team.Status.Phase to
	// detect Unbound teams (TeamBinding-required resources not yet
	// supplied) and refuses to create a pod until the binding is in place.
	Team *karov1alpha1.AgentTeam
}

// AgentInstanceReconciler reconciles a AgentInstance object
type AgentInstanceReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

// handleOnDemandStart checks if an OnDemand agent should start based on mailbox state
func (r *AgentInstanceReconciler) handleOnDemandStart(ctx context.Context, instance *karov1alpha1.AgentInstance, agentSpec *karov1alpha1.AgentSpec) (ctrl.Result, bool, error) {
	if agentSpec.Spec.Scaling.StartPolicy != karov1alpha1.StartPolicyOnDemand {
		return ctrl.Result{}, false, nil
	}

	mailbox := FindMailboxForAgent(ctx, r.Client, instance.Namespace, agentSpec.Name)
	if mailbox == nil {
		if instance.Status.Phase == "" || instance.Status.Phase == karov1alpha1.AgentInstancePhasePending {
			instance.Status.Phase = karov1alpha1.AgentInstancePhaseHibernated
			setCondition(&instance.Status.Conditions, metav1.Condition{
				Type:               PhaseReady,
				Status:             metav1.ConditionFalse,
				ObservedGeneration: instance.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             "OnDemandNoMailbox",
				Message:            "OnDemand: mailbox not found, hibernating",
			})
			if statusErr := r.Status().Update(ctx, instance); statusErr != nil {
				return ctrl.Result{}, true, statusErr
			}
			return ctrl.Result{RequeueAfter: 30 * time.Second}, true, nil
		}
	} else if mailbox.Status.PendingCount == 0 {
		if instance.Status.Phase == "" || instance.Status.Phase == karov1alpha1.AgentInstancePhasePending {
			instance.Status.Phase = karov1alpha1.AgentInstancePhaseHibernated
			setCondition(&instance.Status.Conditions, metav1.Condition{
				Type:               PhaseReady,
				Status:             metav1.ConditionFalse,
				ObservedGeneration: instance.Generation,
				LastTransitionTime: metav1.Now(),
				Reason:             "OnDemandNoMessages",
				Message:            "OnDemand: no pending messages, hibernating",
			})
			if statusErr := r.Status().Update(ctx, instance); statusErr != nil {
				return ctrl.Result{}, true, statusErr
			}
			return ctrl.Result{RequeueAfter: 30 * time.Second}, true, nil
		}
	}
	return ctrl.Result{}, false, nil
}

// handleContextExhaustion checks and handles context token exhaustion
func (r *AgentInstanceReconciler) handleContextExhaustion(ctx context.Context, instance *karov1alpha1.AgentInstance, agentSpec *karov1alpha1.AgentSpec, existingPod *corev1.Pod, podExists bool) {
	logger := log.FromContext(ctx)
	if instance.Status.Phase != karov1alpha1.AgentInstancePhaseRunning {
		return
	}
	if agentSpec.Spec.MaxContextTokens <= 0 || instance.Status.ContextTokensUsed < agentSpec.Spec.MaxContextTokens {
		return
	}

	switch agentSpec.Spec.OnContextExhaustion {
	case "terminate":
		instance.Status.Phase = karov1alpha1.AgentInstancePhaseTerminated
		r.Recorder.Event(instance, corev1.EventTypeWarning, "ContextExhausted", "Context tokens exhausted, terminating agent")
	case "checkpoint":
		if podExists {
			if err := r.Delete(ctx, existingPod); err != nil && !errors.IsNotFound(err) {
				logger.Error(err, "failed to delete pod for checkpoint")
			}
		}
		instance.Status.Phase = karov1alpha1.AgentInstancePhaseHibernated
		instance.Status.PodRef = nil
		r.Recorder.Event(instance, corev1.EventTypeWarning, "ContextExhausted", "Context tokens exhausted, checkpointing agent")
	default: // "restart"
		if podExists {
			if err := r.Delete(ctx, existingPod); err != nil && !errors.IsNotFound(err) {
				logger.Error(err, "failed to delete pod for restart")
			}
		}
		instance.Status.ContextTokensUsed = 0
		instance.Status.PodRef = nil
		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
		r.Recorder.Event(instance, corev1.EventTypeWarning, "ContextExhausted", "Context tokens exhausted, restarting agent")
	}
}

// handleHibernation checks if an idle agent should be hibernated
func (r *AgentInstanceReconciler) handleHibernation(ctx context.Context, instance *karov1alpha1.AgentInstance, existingPod *corev1.Pod) error {
	logger := log.FromContext(ctx)
	if instance.Status.Phase != karov1alpha1.AgentInstancePhaseIdle {
		return nil
	}
	if instance.Spec.Hibernation.IdleAfter.Duration <= 0 || instance.Status.LastActiveAt == nil {
		return nil
	}

	idleDuration := time.Since(instance.Status.LastActiveAt.Time)
	if idleDuration > instance.Spec.Hibernation.IdleAfter.Duration {
		if err := r.Delete(ctx, existingPod); err != nil && !errors.IsNotFound(err) {
			logger.Error(err, "failed to delete pod for hibernation")
			return err
		}
		instance.Status.Phase = karov1alpha1.AgentInstancePhaseHibernated
		instance.Status.PodRef = nil
		r.Recorder.Eventf(instance, corev1.EventTypeNormal, "Hibernated", "Agent hibernated after %s idle", instance.Spec.Hibernation.IdleAfter.Duration)
	}
	return nil
}

func (r *AgentInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var instance karov1alpha1.AgentInstance
	if err := r.Get(ctx, req.NamespacedName, &instance); err != nil {
		if client.IgnoreNotFound(err) == nil {
			return ctrl.Result{}, nil
		}
		logger.Error(err, "unable to fetch AgentInstance")
		return ctrl.Result{}, err
	}

	// If terminated, do nothing
	if instance.Status.Phase == karov1alpha1.AgentInstancePhaseTerminated {
		return ctrl.Result{}, nil
	}

	// Fetch the referenced AgentSpec
	var agentSpec karov1alpha1.AgentSpec
	agentSpecKey := types.NamespacedName{
		Name:      instance.Spec.AgentSpecRef.Name,
		Namespace: instance.Namespace,
	}
	if err := r.Get(ctx, agentSpecKey, &agentSpec); err != nil {
		logger.Error(err, "referenced AgentSpec not found", "agentSpec", instance.Spec.AgentSpecRef.Name)
		r.Recorder.Eventf(&instance, corev1.EventTypeWarning, "AgentSpecNotFound",
			"Referenced AgentSpec %s not found", instance.Spec.AgentSpecRef.Name)
		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
		condition := metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: instance.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "AgentSpecNotFound",
			Message:            fmt.Sprintf("Referenced AgentSpec %s not found", instance.Spec.AgentSpecRef.Name),
		}
		setCondition(&instance.Status.Conditions, condition)
		if err := r.Status().Update(ctx, &instance); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Resolve effective bindings (AgentSpec + team fallback)
	bindings, err := r.resolveEffectiveBindings(ctx, &agentSpec)
	if err != nil {
		logger.Error(err, "failed to resolve effective bindings")
	}

	// If the AgentSpec belongs to a team with unsatisfied required bindings,
	// don't create the pod -- there's no credential, no model config, and
	// the pod would just sit failing. Surface a Blocked phase + condition
	// so the user sees the problem at the AgentInstance level (the spec
	// envisioned this as an admission-webhook rejection; C6 retired the
	// webhook plumbing for v0.4.0-alpha so we enforce it in the
	// reconciler instead). Requeue periodically so the pod comes up
	// automatically as soon as a matching TeamBinding lands.
	if bindings != nil && bindings.Team != nil && bindings.Team.Status.Phase == "Unbound" {
		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
		reason := "BindingUnsatisfied"
		message := fmt.Sprintf("AgentTeam %s has unsatisfied required bindings: %v -- apply a matching TeamBinding before the pod will start", bindings.Team.Name, bindings.Team.Status.UnsatisfiedRequires)
		setCondition(&instance.Status.Conditions, metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: instance.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             reason,
			Message:            message,
		})
		r.Recorder.Eventf(&instance, corev1.EventTypeWarning, reason, "%s", message)
		if err := r.Status().Update(ctx, &instance); err != nil {
			return ctrl.Result{}, err
		}
		// Re-reconcile when the TeamBinding lands (the bindingToTeam +
		// AgentTeam Watches() chain will requeue this AgentInstance).
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}

	// Surface a config-level error before we provision RBAC -- e.g.
	// provider=bedrock but no spec.bedrock block. We still proceed to create
	// the SA so the user can fix the ModelConfig in place, but the event
	// makes the problem visible without having to read agent-container logs.
	var modelConfig *karov1alpha1.ModelConfig
	if bindings != nil {
		modelConfig = bindings.ModelConfig
	}
	if err := validateProviderForCredentials(modelConfig); err != nil {
		r.Recorder.Eventf(&instance, corev1.EventTypeWarning, "ModelConfigInvalid",
			"%v", err)
	}

	// Ensure the per-AgentSpec ServiceAccount + Role + RoleBinding exist
	// before we create the pod, so the agent-runtime-mcp sidecar's MCP tool
	// calls land with karo.dev/* permissions instead of the namespace default
	// SA's empty permission set. The SA also receives provider-specific
	// annotations (IRSA arn for Bedrock, Workload Identity for Vertex) so
	// cloud SDKs in the agent container can exchange the projected token.
	saAnnotations := modelProviderSAAnnotations(modelConfig)
	saName, err := EnsureAgentRBAC(ctx, r.Client, r.Scheme, &agentSpec, saAnnotations)
	if err != nil {
		logger.Error(err, "unable to ensure agent RBAC")
		r.Recorder.Eventf(&instance, corev1.EventTypeWarning, "AgentRBACFailed",
			"Failed to ensure ServiceAccount/Role/RoleBinding: %v", err)
		return ctrl.Result{}, err
	}
	if bindings != nil {
		bindings.ServiceAccountName = saName
	}

	// OnDemand startPolicy: do not create a pod until there are pending mailbox messages.
	if result, handled, err := r.handleOnDemandStart(ctx, &instance, &agentSpec); handled {
		return result, err
	}

	// Build and ensure Pod exists
	podName := fmt.Sprintf("%s-pod", instance.Name)
	var existingPod corev1.Pod
	podKey := types.NamespacedName{Name: podName, Namespace: instance.Namespace}
	podExists := true
	if err := r.Get(ctx, podKey, &existingPod); err != nil {
		if !errors.IsNotFound(err) {
			logger.Error(err, "unable to fetch Pod")
			return ctrl.Result{}, err
		}
		podExists = false
	}

	if !podExists {
		pod := r.buildPod(&instance, &agentSpec, podName, bindings)
		// Set owner reference
		if err := ctrl.SetControllerReference(&instance, pod, r.Scheme); err != nil {
			logger.Error(err, "unable to set controller reference on Pod")
			return ctrl.Result{}, err
		}
		if err := r.Create(ctx, pod); err != nil {
			if !errors.IsAlreadyExists(err) {
				logger.Error(err, "unable to create Pod")
				r.Recorder.Eventf(&instance, corev1.EventTypeWarning, "PodCreateFailed",
					"Failed to create pod: %v", err)
				return ctrl.Result{}, err
			}
		} else {
			r.Recorder.Eventf(&instance, corev1.EventTypeNormal, "PodCreated",
				"Created pod %s for agent instance", podName)
		}

		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
		now := metav1.Now()
		instance.Status.StartedAt = &now
		instance.Status.PodRef = &corev1.ObjectReference{
			Kind:      "Pod",
			Name:      podName,
			Namespace: instance.Namespace,
		}
	} else {
		// Update status based on pod phase
		r.updatePhaseFromPod(&instance, &existingPod)

		// Handle hibernation: if Idle and hibernation policy is set, check idle duration.
		if err := r.handleHibernation(ctx, &instance, &existingPod); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Check context token exhaustion if running.
	r.handleContextExhaustion(ctx, &instance, &agentSpec, &existingPod, podExists)

	// Set Ready condition
	readyStatus := metav1.ConditionFalse
	readyReason := "PodNotReady"
	readyMessage := "Waiting for pod to become ready"
	if instance.Status.Phase == karov1alpha1.AgentInstancePhaseRunning {
		readyStatus = metav1.ConditionTrue
		readyReason = "PodRunning"
		readyMessage = "Agent instance pod is running"
	}
	condition := metav1.Condition{
		Type:               PhaseReady,
		Status:             readyStatus,
		ObservedGeneration: instance.Generation,
		LastTransitionTime: metav1.Now(),
		Reason:             readyReason,
		Message:            readyMessage,
	}
	setCondition(&instance.Status.Conditions, condition)

	// Emit metrics for the dashboard's context-token + agent-instance
	// gauges. agent_instances_total is a per-phase gauge: reset our own
	// label combination each reconcile so a phase transition deletes the
	// previous phase's label count for this instance.
	metrics.AgentContextTokensUsed.WithLabelValues(instance.Namespace, instance.Name).
		Set(float64(instance.Status.ContextTokensUsed))
	if max := agentSpec.Spec.MaxContextTokens; max > 0 {
		metrics.AgentContextTokensMax.WithLabelValues(instance.Namespace, instance.Name).
			Set(float64(max))
	}
	// Clear any stale phase label for this instance and set the current
	// one to 1. Cardinality stays bounded by (live instances * phases).
	for _, p := range []karov1alpha1.AgentInstancePhase{
		karov1alpha1.AgentInstancePhasePending,
		karov1alpha1.AgentInstancePhaseRunning,
		karov1alpha1.AgentInstancePhaseIdle,
		karov1alpha1.AgentInstancePhaseHibernated,
		karov1alpha1.AgentInstancePhaseTerminated,
	} {
		if p == instance.Status.Phase {
			metrics.AgentInstancesTotal.WithLabelValues(instance.Namespace, agentSpec.Name, string(p)).Set(1)
		} else {
			metrics.AgentInstancesTotal.DeleteLabelValues(instance.Namespace, agentSpec.Name, string(p))
		}
	}

	if err := r.Status().Update(ctx, &instance); err != nil {
		logger.Error(err, "unable to update AgentInstance status")
		metrics.ReconcileErrorTotal.WithLabelValues("AgentInstance").Inc()
		return ctrl.Result{}, err
	}
	metrics.ReconcileTotal.WithLabelValues("AgentInstance", "success").Inc()

	logger.Info("reconciled AgentInstance", "phase", instance.Status.Phase, "pod", podName)
	return ctrl.Result{}, nil
}

// resolveEffectiveBindings resolves resource references from AgentSpec,
// falling back to AgentTeam shared resources if the agent is a team member.
func (r *AgentInstanceReconciler) resolveEffectiveBindings(ctx context.Context, agentSpec *karov1alpha1.AgentSpec) (*EffectiveBindings, error) {
	bindings := &EffectiveBindings{
		ModelConfigRef: agentSpec.Spec.ModelConfigRef.Name,
	}

	if agentSpec.Spec.MemoryRef != nil {
		bindings.MemoryRef = agentSpec.Spec.MemoryRef.Name
	}
	if agentSpec.Spec.ToolSetRef != nil {
		bindings.ToolSetRef = agentSpec.Spec.ToolSetRef.Name
	}
	if agentSpec.Spec.SandboxClassRef != nil {
		bindings.SandboxClassRef = agentSpec.Spec.SandboxClassRef.Name
	}

	// Look for an AgentTeam that includes this AgentSpec as a member
	team, err := r.findTeamForAgent(ctx, agentSpec)
	if err != nil {
		return bindings, err
	}
	if team == nil {
		return bindings, nil
	}
	bindings.Team = team

	// Apply team shared resources as fallback where AgentSpec has no override
	if bindings.ModelConfigRef == "" && team.Spec.SharedResources.ModelConfigRef != nil {
		bindings.ModelConfigRef = team.Spec.SharedResources.ModelConfigRef.Name
	}
	if bindings.MemoryRef == "" && team.Spec.SharedResources.MemoryRef != nil {
		bindings.MemoryRef = team.Spec.SharedResources.MemoryRef.Name
	}
	if bindings.ToolSetRef == "" && team.Spec.SharedResources.ToolSetRef != nil {
		bindings.ToolSetRef = team.Spec.SharedResources.ToolSetRef.Name
	}
	if bindings.SandboxClassRef == "" && team.Spec.SharedResources.SandboxClassRef != nil {
		bindings.SandboxClassRef = team.Spec.SharedResources.SandboxClassRef.Name
	}

	if bindings.SandboxClassRef != "" {
		var sc karov1alpha1.SandboxClass
		if err := r.Get(ctx, types.NamespacedName{Name: bindings.SandboxClassRef, Namespace: agentSpec.Namespace}, &sc); err == nil {
			bindings.RuntimeClassName = sc.Spec.RuntimeClassName
		}
		// If the SandboxClass is missing we degrade rather than block pod
		// creation; the SandboxClass controller will surface the gap.
	}

	if bindings.ModelConfigRef != "" {
		var mc karov1alpha1.ModelConfig
		if err := r.Get(ctx, types.NamespacedName{Name: bindings.ModelConfigRef, Namespace: agentSpec.Namespace}, &mc); err == nil {
			bindings.ModelConfig = &mc
		}
		// Missing ModelConfig is a real problem -- the AgentSpec reconciler
		// already gates AgentSpec readiness on it. We let pod build proceed
		// here so the user can see the pod come up and the readiness signal
		// flow back through the AgentSpec/AgentInstance conditions.
	}

	// Resolve the mailbox name by AgentSpec ref so we agree with whichever
	// name the AgentTeam reconciler picked. Fall back to the legacy default
	// when no mailbox exists yet (AgentTeam reconcile is async; the
	// AgentInstance reconciler may run first on a cold cluster).
	if mb := FindMailboxForAgent(ctx, r.Client, agentSpec.Namespace, agentSpec.Name); mb != nil {
		bindings.MailboxName = mb.Name
	} else {
		bindings.MailboxName = MailboxName("", "", agentSpec.Name)
	}

	return bindings, nil
}

// findTeamForAgent searches for an AgentTeam that references the given AgentSpec.
func (r *AgentInstanceReconciler) findTeamForAgent(ctx context.Context, agentSpec *karov1alpha1.AgentSpec) (*karov1alpha1.AgentTeam, error) {
	var teamList karov1alpha1.AgentTeamList
	if err := r.List(ctx, &teamList, client.InNamespace(agentSpec.Namespace)); err != nil {
		return nil, err
	}
	for i := range teamList.Items {
		team := &teamList.Items[i]
		for _, member := range team.Spec.Agents {
			if member.AgentSpecRef.Name == agentSpec.Name {
				return team, nil
			}
		}
	}
	return nil, nil
}

// buildPod constructs a Pod specification for the AgentInstance.
func (r *AgentInstanceReconciler) buildPod(instance *karov1alpha1.AgentInstance, agentSpec *karov1alpha1.AgentSpec, podName string, bindings *EffectiveBindings) *corev1.Pod {
	labels := map[string]string{
		"karo.dev/agent-instance": instance.Name,
		"karo.dev/agent-spec":     agentSpec.Name,
	}
	// The SandboxClass NetworkPolicy selector matches this label; without
	// it, egress restrictions declared by SandboxClass would never apply
	// to the pod.
	if bindings != nil && bindings.SandboxClassRef != "" {
		labels["karo.dev/sandbox-class"] = bindings.SandboxClassRef
	}

	// Build environment variables
	envVars := []corev1.EnvVar{
		{Name: "KARO_AGENT_INSTANCE", Value: instance.Name},
		{Name: "KARO_AGENT_SPEC", Value: agentSpec.Name},
		{Name: "KARO_NAMESPACE", Value: instance.Namespace},
	}
	if bindings != nil {
		if bindings.ModelConfigRef != "" {
			envVars = append(envVars, corev1.EnvVar{Name: "KARO_MODEL_CONFIG", Value: bindings.ModelConfigRef})
		}
		if bindings.MemoryRef != "" {
			envVars = append(envVars, corev1.EnvVar{Name: "KARO_MEMORY_STORE", Value: bindings.MemoryRef})
		}
		if bindings.ToolSetRef != "" {
			envVars = append(envVars, corev1.EnvVar{Name: "KARO_TOOL_SET", Value: bindings.ToolSetRef})
		}
		if bindings.SandboxClassRef != "" {
			envVars = append(envVars, corev1.EnvVar{Name: "KARO_SANDBOX_CLASS", Value: bindings.SandboxClassRef})
		}
		// Provider-specific model env: ANTHROPIC_API_KEY / OPENAI_API_KEY
		// (valueFrom: secretKeyRef), AWS_REGION + AWS_BEDROCK_MODEL_ID for
		// Bedrock, CLOUD_ML_REGION + ANTHROPIC_VERTEX_PROJECT_ID for Vertex,
		// plus the gateway-resolved base URL when gatewayRef is in use.
		// Without this every harness errors at the first model call.
		envVars = append(envVars, modelProviderEnv(bindings.ModelConfig)...)
	}

	// Main agent container
	mainContainer := corev1.Container{
		Name:      "agent",
		Image:     agentSpec.Spec.Runtime.Image,
		Resources: agentSpec.Spec.Runtime.Resources,
		Env:       envVars,
	}

	// MCP sidecar container
	mailboxName := MailboxName("", "", agentSpec.Name)
	if bindings != nil && bindings.MailboxName != "" {
		mailboxName = bindings.MailboxName
	}
	sidecar := corev1.Container{
		Name:  "agent-runtime-mcp",
		Image: AgentRuntimeMCPImage(),
		Ports: []corev1.ContainerPort{
			{Name: "debug", ContainerPort: 9091, Protocol: corev1.ProtocolTCP},
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("50m"),
				corev1.ResourceMemory: resource.MustParse("64Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("200m"),
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
		},
		Env: []corev1.EnvVar{
			{Name: "KARO_AGENT_INSTANCE", Value: instance.Name},
			{Name: "KARO_AGENT_SPEC", Value: agentSpec.Name},
			{Name: "KARO_NAMESPACE", Value: instance.Namespace},
			{Name: "KARO_MAILBOX", Value: mailboxName},
			{Name: "KARO_MCP_TRANSPORT", Value: "stdio"},
		},
	}

	// Build init containers for git credentials if configured.
	var initContainers []corev1.Container
	var volumes []corev1.Volume
	if agentSpec.Spec.WorkspaceCredentials != nil && len(agentSpec.Spec.WorkspaceCredentials.Git) > 0 {
		gitInitContainer := gitinjector.BuildGitInitContainer(agentSpec, nil)
		initContainers = append(initContainers, gitInitContainer)
		volumes = append(volumes, corev1.Volume{
			Name: "home",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})
		// Mount home volume in main container too so git config is available.
		mainContainer.VolumeMounts = append(mainContainer.VolumeMounts, corev1.VolumeMount{
			Name: "home", MountPath: "/root",
		})
	}

	// Mount the policy ConfigMap if it exists.
	policyConfigMapName := policy.GetPolicyConfigMapName(agentSpec.Name)
	volumes = append(volumes, corev1.Volume{
		Name: "karo-policy",
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: policyConfigMapName},
				Optional:             boolPtrTrue(),
			},
		},
	})
	mainContainer.VolumeMounts = append(mainContainer.VolumeMounts, corev1.VolumeMount{
		Name: "karo-policy", MountPath: "/etc/karo/policy", ReadOnly: true,
	})
	sidecar.VolumeMounts = append(sidecar.VolumeMounts, corev1.VolumeMount{
		Name: "karo-policy", MountPath: "/etc/karo/policy", ReadOnly: true,
	})
	sidecar.Env = append(sidecar.Env, corev1.EnvVar{
		Name: "KARO_POLICY_PATH", Value: "/etc/karo/policy/policy.json",
	})

	// Mount agentConfigFiles from ConfigMaps.
	for _, acf := range agentSpec.Spec.AgentConfigFiles {
		if acf.Source.ConfigMapRef != nil {
			volName := fmt.Sprintf("agent-config-%s", acf.Name)
			volumes = append(volumes, corev1.Volume{
				Name: volName,
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{
							Name: acf.Source.ConfigMapRef.Name,
						},
					},
				},
			})
			mainContainer.VolumeMounts = append(mainContainer.VolumeMounts, corev1.VolumeMount{
				Name:      volName,
				MountPath: acf.MountPath,
			})
		}
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podName,
			Namespace: instance.Namespace,
			Labels:    labels,
		},
		Spec: corev1.PodSpec{
			InitContainers: initContainers,
			Containers:     []corev1.Container{mainContainer, sidecar},
			Volumes:        volumes,
			RestartPolicy:  corev1.RestartPolicyNever,
		},
	}

	// Stamp the per-AgentSpec ServiceAccount. The sidecar uses this SA's
	// token (mounted by Kubernetes at the default path) to authenticate to
	// the API server for its MCP-tool CRD operations. Falling back to a
	// deterministic name lets us reconcile even if EnsureAgentRBAC failed
	// transiently and was retried out of order.
	if bindings != nil && bindings.ServiceAccountName != "" {
		pod.Spec.ServiceAccountName = bindings.ServiceAccountName
	} else {
		pod.Spec.ServiceAccountName = AgentSAName(agentSpec.Name)
	}

	// Apply SandboxClass-selected pod runtime (e.g. gvisor, kata-containers).
	if bindings != nil && bindings.RuntimeClassName != "" {
		runtimeClassName := bindings.RuntimeClassName
		pod.Spec.RuntimeClassName = &runtimeClassName
	}

	return pod
}

// updatePhaseFromPod updates the AgentInstance phase based on the Pod status.
func (r *AgentInstanceReconciler) updatePhaseFromPod(instance *karov1alpha1.AgentInstance, pod *corev1.Pod) {
	switch pod.Status.Phase {
	case corev1.PodRunning:
		instance.Status.Phase = karov1alpha1.AgentInstancePhaseRunning
		now := metav1.Now()
		instance.Status.LastActiveAt = &now
	case corev1.PodPending:
		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
	case corev1.PodSucceeded, corev1.PodFailed:
		instance.Status.Phase = karov1alpha1.AgentInstancePhaseTerminated
	default:
		instance.Status.Phase = karov1alpha1.AgentInstancePhasePending
	}
}

func boolPtrTrue() *bool { t := true; return &t }

func (r *AgentInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.AgentInstance{}).
		Owns(&corev1.Pod{}).
		// Watch AgentMailbox status changes so an OnDemand hibernated agent
		// wakes promptly when its mailbox receives a message instead of
		// depending on AgentMailbox -> AgentInstance status patching plus
		// the default 10h watch resync. Maps a mailbox change to all
		// AgentInstances bound to its AgentSpec in the same namespace.
		Watches(
			&karov1alpha1.AgentMailbox{},
			handler.EnqueueRequestsFromMapFunc(r.mailboxToAgentInstances),
		).
		// Watch AgentTeam phase transitions so a BindingUnsatisfied -> Ready
		// flip (the operator applying a matching TeamBinding) unblocks the
		// AgentInstance promptly instead of waiting for the 30s requeue.
		Watches(
			&karov1alpha1.AgentTeam{},
			handler.EnqueueRequestsFromMapFunc(r.teamToAgentInstances),
		).
		Complete(r)
}

// teamToAgentInstances enqueues every AgentInstance whose AgentSpec is a
// member of the given AgentTeam. Used to wake blocked AgentInstances the
// instant a TeamBinding makes its team Ready.
func (r *AgentInstanceReconciler) teamToAgentInstances(ctx context.Context, obj client.Object) []reconcile.Request {
	team, ok := obj.(*karov1alpha1.AgentTeam)
	if !ok {
		return nil
	}
	memberSpecs := map[string]bool{}
	for _, m := range team.Spec.Agents {
		memberSpecs[m.AgentSpecRef.Name] = true
	}
	if len(memberSpecs) == 0 {
		return nil
	}
	var instList karov1alpha1.AgentInstanceList
	if err := r.List(ctx, &instList, client.InNamespace(team.Namespace)); err != nil {
		return nil
	}
	out := make([]reconcile.Request, 0, len(instList.Items))
	for i := range instList.Items {
		inst := &instList.Items[i]
		if !memberSpecs[inst.Spec.AgentSpecRef.Name] {
			continue
		}
		out = append(out, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      inst.Name,
				Namespace: inst.Namespace,
			},
		})
	}
	return out
}

// mailboxToAgentInstances returns the AgentInstances whose AgentSpec matches
// a given AgentMailbox. Used by the AgentMailbox watch so a status-only
// patch on the mailbox (e.g. pendingCount going from 0 to N) directly
// enqueues the agents that should consider waking.
func (r *AgentInstanceReconciler) mailboxToAgentInstances(ctx context.Context, obj client.Object) []reconcile.Request {
	mailbox, ok := obj.(*karov1alpha1.AgentMailbox)
	if !ok || mailbox.Spec.AgentSpecRef.Name == "" {
		return nil
	}
	var instList karov1alpha1.AgentInstanceList
	if err := r.List(ctx, &instList, client.InNamespace(mailbox.Namespace)); err != nil {
		return nil
	}
	out := make([]reconcile.Request, 0, len(instList.Items))
	for i := range instList.Items {
		inst := &instList.Items[i]
		if inst.Spec.AgentSpecRef.Name != mailbox.Spec.AgentSpecRef.Name {
			continue
		}
		out = append(out, reconcile.Request{
			NamespacedName: types.NamespacedName{
				Name:      inst.Name,
				Namespace: inst.Namespace,
			},
		})
	}
	return out
}
