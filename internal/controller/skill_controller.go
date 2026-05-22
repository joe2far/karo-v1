package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
)

// +kubebuilder:rbac:groups=karo.dev,resources=skills,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=skills/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=skills/finalizers,verbs=update

// SkillReconciler validates Skill CRs. There is no active wiring: the
// Dispatcher resolves AgentCapability.skillRef -> Skill.spec.prompt at
// dispatch time on demand. This controller exists so a Skill that is
// missing a prompt or has obviously-malformed eval cases gets a Ready=false
// condition users can read with `kubectl get skill`.
type SkillReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

func (r *SkillReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var skill karov1alpha1.Skill
	if err := r.Get(ctx, req.NamespacedName, &skill); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Validate: a skill needs either inline or ConfigMap-backed prompt
	// content. We don't dereference the ConfigMap here -- the Dispatcher
	// does that at lookup time -- but an empty prompt is unambiguously a
	// bug.
	var problems []string
	if skill.Spec.Prompt.Inline == "" && skill.Spec.Prompt.ConfigMapRef == nil {
		problems = append(problems, "spec.prompt must set either inline or configMapRef")
	}
	switch skill.Spec.Kind {
	case "",
		karov1alpha1.SkillKindDefaults,
		karov1alpha1.SkillKindStack,
		karov1alpha1.SkillKindBehavior,
		karov1alpha1.SkillKindMemory,
		karov1alpha1.SkillKindKarpathy,
		karov1alpha1.SkillKindCustom:
		// Allowed (empty defaults to custom via kubebuilder default).
	default:
		problems = append(problems, fmt.Sprintf("spec.kind %q is not a recognised SkillKind", skill.Spec.Kind))
	}
	for i, c := range skill.Spec.EvalCases {
		if c.ID == "" {
			problems = append(problems, fmt.Sprintf("evalCases[%d]: id is required", i))
		}
		if len(c.Assertions) == 0 {
			problems = append(problems, fmt.Sprintf("evalCases[%d] (%s): at least one assertion is required", i, c.ID))
		}
	}

	if len(problems) == 0 {
		skill.Status.Phase = PhaseReady
		setCondition(&skill.Status.Conditions, metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: skill.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "Validated",
			Message:            "Skill configuration is valid",
		})
	} else {
		skill.Status.Phase = PhaseDegraded
		setCondition(&skill.Status.Conditions, metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: skill.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "ValidationFailed",
			Message:            fmt.Sprintf("%d validation issue(s); see events", len(problems)),
		})
		for _, p := range problems {
			r.Recorder.Event(&skill, corev1.EventTypeWarning, "InvalidSkill", p)
		}
	}

	if err := r.Status().Update(ctx, &skill); err != nil {
		logger.Error(err, "unable to update Skill status")
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *SkillReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.Skill{}).
		Complete(r)
}
