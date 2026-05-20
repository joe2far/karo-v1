package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type AgentTeamSpec struct {
	Description string `json:"description,omitempty"`
	// +kubebuilder:validation:MinItems=1
	Agents          []AgentTeamMember            `json:"agents"`
	SharedResources TeamSharedResources          `json:"sharedResources,omitempty"`
	DispatcherRef   corev1.LocalObjectReference  `json:"dispatcherRef"`
	PolicyRef       *corev1.LocalObjectReference `json:"policyRef,omitempty"`
	LoopRef         *corev1.LocalObjectReference `json:"loopRef,omitempty"`
	// Requires declares the logical resources this team needs a
	// TeamBinding to supply. The cornerstone of the sharing model: a
	// team chart can declare `requires: { models: [main], credentials:
	// [github] }` and ship without any concrete ModelConfig / Secret;
	// a TeamBinding in the same namespace then satisfies them.
	Requires *TeamRequires `json:"requires,omitempty"`
	// Skills lists namespace-scoped Skill CRs that apply to every member
	// of this team. The Dispatcher composes them by Skill.spec.kind
	// (defaults -> stack -> behavior -> memory -> karpathy -> custom)
	// and prepends the result ahead of any per-capability skill prompt
	// before it lands in the mailbox message. This is the equivalent of
	// a project-level CLAUDE.md applied to every agent in the team
	// without duplicating prompts in each AgentSpec.
	Skills []corev1.LocalObjectReference `json:"skills,omitempty"`
}

type AgentTeamMember struct {
	AgentSpecRef corev1.LocalObjectReference `json:"agentSpecRef"`
	// +kubebuilder:validation:Enum=orchestrator;executor;evaluator;reviewer
	Role string `json:"role"`
}

type TeamSharedResources struct {
	MemoryRef       *corev1.LocalObjectReference `json:"memoryRef,omitempty"`
	ToolSetRef      *corev1.LocalObjectReference `json:"toolSetRef,omitempty"`
	SandboxClassRef *corev1.LocalObjectReference `json:"sandboxClassRef,omitempty"`
	ModelConfigRef  *corev1.LocalObjectReference `json:"modelConfigRef,omitempty"`
}

type AgentTeamStatus struct {
	// Phase is Ready | Degraded | Partial | Unbound. Unbound is set when
	// spec.requires has non-optional entries no TeamBinding satisfies.
	Phase           string `json:"phase,omitempty"`
	ReadyAgents     int32  `json:"readyAgents,omitempty"`
	TotalAgents     int32  `json:"totalAgents,omitempty"`
	ActiveInstances int32  `json:"activeInstances,omitempty"`
	// BindingRef points at the TeamBinding the controller resolved for
	// this team (the first one in the namespace whose spec.teamRef
	// matches). Empty when no binding is present.
	BindingRef *corev1.LocalObjectReference `json:"bindingRef,omitempty"`
	// UnsatisfiedRequires lists "<kind>/<name>" tuples spec.requires
	// declared but the binding has not bound. Non-optional entries here
	// flip Phase to Unbound.
	UnsatisfiedRequires []string           `json:"unsatisfiedRequires,omitempty"`
	Conditions          []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyAgents`
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=`.status.totalAgents`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type AgentTeam struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              AgentTeamSpec   `json:"spec,omitempty"`
	Status            AgentTeamStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
type AgentTeamList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentTeam `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AgentTeam{}, &AgentTeamList{})
}
