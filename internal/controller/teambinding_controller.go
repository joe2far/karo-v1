package controller

import (
	"context"
	"fmt"
	"sort"

	corev1 "k8s.io/api/core/v1"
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

// +kubebuilder:rbac:groups=karo.dev,resources=teambindings,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=karo.dev,resources=teambindings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=karo.dev,resources=teambindings/finalizers,verbs=update
// +kubebuilder:rbac:groups=karo.dev,resources=agentteams,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=modelconfigs,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=agentchannels,verbs=get;list;watch
// +kubebuilder:rbac:groups=karo.dev,resources=sandboxclasses,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// TeamBindingReconciler validates that every binding entry points at a
// resource that exists, and triggers a reconcile of the referenced
// AgentTeam so its phase + unsatisfiedRequires reflect the binding.
//
// The controller does NOT mutate any other CRD. Resolution of
// `fromTeam: <name>` happens on the consumer side (AgentSpec / ToolSet /
// AgentChannel) at runtime; this controller just keeps the status truthful.
type TeamBindingReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder record.EventRecorder
}

func (r *TeamBindingReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	var tb karov1alpha1.TeamBinding
	if err := r.Get(ctx, req.NamespacedName, &tb); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	satisfied := []string{}
	problems := []string{}
	resolved := func(kind string) func(name string, exists bool) {
		return func(name string, exists bool) {
			if name == "" {
				return
			}
			if exists {
				satisfied = append(satisfied, kind+"/"+name)
			} else {
				problems = append(problems, fmt.Sprintf("%s/%s -> missing target", kind, name))
			}
		}
	}

	for _, b := range tb.Spec.Bindings.Models {
		var mc karov1alpha1.ModelConfig
		err := r.Get(ctx, types.NamespacedName{Namespace: tb.Namespace, Name: b.ModelConfigRef.Name}, &mc)
		resolved("models")(b.Name, err == nil)
	}
	for _, b := range tb.Spec.Bindings.Credentials {
		var s corev1.Secret
		err := r.Get(ctx, types.NamespacedName{Namespace: tb.Namespace, Name: b.SecretRef.Name}, &s)
		resolved("credentials")(b.Name, err == nil)
	}
	for _, b := range tb.Spec.Bindings.Channels {
		var ch karov1alpha1.AgentChannel
		err := r.Get(ctx, types.NamespacedName{Namespace: tb.Namespace, Name: b.AgentChannelRef.Name}, &ch)
		resolved("channels")(b.Name, err == nil)
	}
	for _, b := range tb.Spec.Bindings.Sandboxes {
		var sc karov1alpha1.SandboxClass
		err := r.Get(ctx, types.NamespacedName{Namespace: tb.Namespace, Name: b.SandboxClassRef.Name}, &sc)
		resolved("sandboxes")(b.Name, err == nil)
	}

	sort.Strings(satisfied)

	tb.Status.SatisfiedRequires = satisfied
	if len(problems) == 0 {
		tb.Status.Phase = PhaseReady
		setCondition(&tb.Status.Conditions, metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: tb.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "AllTargetsResolved",
			Message:            fmt.Sprintf("Resolved %d binding(s)", len(satisfied)),
		})
	} else {
		tb.Status.Phase = "Incomplete"
		setCondition(&tb.Status.Conditions, metav1.Condition{
			Type:               PhaseReady,
			Status:             metav1.ConditionFalse,
			ObservedGeneration: tb.Generation,
			LastTransitionTime: metav1.Now(),
			Reason:             "MissingTargets",
			Message:            fmt.Sprintf("%d binding(s) point at missing resources", len(problems)),
		})
		for _, p := range problems {
			r.Recorder.Event(&tb, corev1.EventTypeWarning, "MissingTarget", p)
		}
	}

	if err := r.Status().Update(ctx, &tb); err != nil {
		logger.Error(err, "unable to update TeamBinding status")
		return ctrl.Result{}, err
	}

	// We don't directly poke the AgentTeam reconciler; the AgentTeam
	// controller's Watches() entry (added below) catches our status write
	// and re-reconciles the team it's bound to.
	return ctrl.Result{}, nil
}

func (r *TeamBindingReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&karov1alpha1.TeamBinding{}).
		// Reconcile when one of the binding targets changes existence.
		Watches(&karov1alpha1.ModelConfig{}, handler.EnqueueRequestsFromMapFunc(r.bindingsForTarget("models"))).
		Watches(&karov1alpha1.AgentChannel{}, handler.EnqueueRequestsFromMapFunc(r.bindingsForTarget("channels"))).
		Watches(&karov1alpha1.SandboxClass{}, handler.EnqueueRequestsFromMapFunc(r.bindingsForTarget("sandboxes"))).
		Complete(r)
}

func (r *TeamBindingReconciler) bindingsForTarget(kind string) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		var list karov1alpha1.TeamBindingList
		if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
			return nil
		}
		want := obj.GetName()
		var out []reconcile.Request
		for i := range list.Items {
			tb := &list.Items[i]
			match := false
			switch kind {
			case "models":
				for _, b := range tb.Spec.Bindings.Models {
					if b.ModelConfigRef.Name == want {
						match = true
						break
					}
				}
			case "channels":
				for _, b := range tb.Spec.Bindings.Channels {
					if b.AgentChannelRef.Name == want {
						match = true
						break
					}
				}
			case "sandboxes":
				for _, b := range tb.Spec.Bindings.Sandboxes {
					if b.SandboxClassRef.Name == want {
						match = true
						break
					}
				}
			}
			if match {
				out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: tb.Namespace, Name: tb.Name}})
			}
		}
		return out
	}
}
