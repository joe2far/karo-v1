package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TeamBindingSpec satisfies an AgentTeam's spec.requires block with concrete,
// environment-specific resources. The team chart can publish without
// secrets; the binding lives in a private repo and supplies the real
// ModelConfig / Secret / AgentChannel / SandboxClass per environment.
type TeamBindingSpec struct {
	// TeamRef points at the AgentTeam this binding satisfies. The
	// AgentTeam must live in the same namespace.
	TeamRef corev1.LocalObjectReference `json:"teamRef"`
	// Bindings carries the per-resource-kind bindings the team requires.
	Bindings TeamBindings `json:"bindings"`
}

// TeamBindings is a per-kind map of logical-name -> concrete resource
// reference. Logical names are arbitrary strings the team's AgentSpec /
// ToolSet / AgentChannel reference via `fromTeam: <logical-name>`.
type TeamBindings struct {
	Models      []ModelBinding      `json:"models,omitempty"`
	Credentials []CredentialBinding `json:"credentials,omitempty"`
	Channels    []ChannelBinding    `json:"channels,omitempty"`
	Sandboxes   []SandboxBinding    `json:"sandboxes,omitempty"`
}

type ModelBinding struct {
	// +kubebuilder:validation:MinLength=1
	Name           string                      `json:"name"`
	ModelConfigRef corev1.LocalObjectReference `json:"modelConfigRef"`
}

type CredentialBinding struct {
	// +kubebuilder:validation:MinLength=1
	Name      string                      `json:"name"`
	SecretRef corev1.LocalObjectReference `json:"secretRef"`
}

type ChannelBinding struct {
	// +kubebuilder:validation:MinLength=1
	Name             string                      `json:"name"`
	AgentChannelRef  corev1.LocalObjectReference `json:"agentChannelRef"`
}

type SandboxBinding struct {
	// +kubebuilder:validation:MinLength=1
	Name            string                      `json:"name"`
	SandboxClassRef corev1.LocalObjectReference `json:"sandboxClassRef"`
}

// TeamBindingStatus reports which of the AgentTeam.spec.requires keys
// this binding satisfies. The AgentTeam controller cross-references this
// to set its own Ready / Unbound phase + unsatisfiedRequires list.
type TeamBindingStatus struct {
	// Phase is Ready | Incomplete | Conflicting.
	Phase string `json:"phase,omitempty"`
	// SatisfiedRequires is the union of all bound (kind, name) keys, in
	// the form "<kind>/<name>" (e.g. "models/main"). The AgentTeam
	// controller uses this to compute its own unsatisfiedRequires.
	SatisfiedRequires []string           `json:"satisfiedRequires,omitempty"`
	Conditions        []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Team",type=string,JSONPath=`.spec.teamRef.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type TeamBinding struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              TeamBindingSpec   `json:"spec,omitempty"`
	Status            TeamBindingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
type TeamBindingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TeamBinding `json:"items"`
}

func init() {
	SchemeBuilder.Register(&TeamBinding{}, &TeamBindingList{})
}

// TeamRequires declares the logical resources an AgentTeam needs a
// TeamBinding to supply. Per-kind lists of "what the team needs"; the
// TeamBinding then maps them to concrete resources.
type TeamRequires struct {
	Models      []TeamRequiresEntry `json:"models,omitempty"`
	Credentials []TeamRequiresEntry `json:"credentials,omitempty"`
	Channels    []TeamRequiresEntry `json:"channels,omitempty"`
	Sandboxes   []TeamRequiresEntry `json:"sandboxes,omitempty"`
}

// TeamRequiresEntry is one logical name a team needs satisfied. Optional
// requires emit warnings but do not block readiness.
type TeamRequiresEntry struct {
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Optional marks this require as non-blocking. AgentTeam stays Ready
	// even if it is unbound; the controller emits an OptionalRequireUnbound
	// event instead.
	Optional bool `json:"optional,omitempty"`
	// Description is a free-text hint for the operator / TeamBinding author.
	Description string `json:"description,omitempty"`
}
