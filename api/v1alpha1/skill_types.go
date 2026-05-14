package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// SkillSpec defines a reusable capability bundle that an AgentCapability
// can attach to. Today the bundle is a prompt + a list of advisory
// required tools + eval cases the skill is expected to pass. Future
// versions can add OCI / Git content references; the prompt field is
// where they would resolve to.
//
// A Skill is namespace-scoped and addressable as a LocalObjectReference
// from AgentCapability.skillRef. Cross-namespace sharing is by deliberate
// duplication or by an external publishing pipeline (publish to a
// shared-skills namespace, mirror into team namespaces) -- the operator
// does not chase cross-namespace refs.
type SkillSpec struct {
	// DisplayName is a human-readable label. Optional.
	DisplayName string `json:"displayName,omitempty"`
	// Description explains the skill's purpose. Optional.
	Description string `json:"description,omitempty"`
	// Prompt is the skill content: a single block of text the agent uses
	// when this skill is in scope. Either inline or via a ConfigMap.
	Prompt SystemPromptConfig `json:"prompt"`
	// RequiredTools lists tool names the skill assumes are available.
	// Advisory: AgentCapability.requiredTools is the enforcement point.
	RequiredTools []string `json:"requiredTools,omitempty"`
	// EvalCases are the assertion bundles the skill is expected to pass.
	// They reuse the EvalSuite Assertion type so the same runner can
	// exercise them. Treated as advisory in v1alpha1 -- a future
	// EvalSuite generator may auto-build an EvalSuite from these cases.
	EvalCases []SkillEvalCase `json:"evalCases,omitempty"`
}

// SkillEvalCase is a single example input + expected assertions for the
// skill. Mirrors EvalSuite's EvalCase to keep the assertion vocabulary
// consistent across CRDs.
type SkillEvalCase struct {
	// +kubebuilder:validation:MinLength=1
	ID         string      `json:"id"`
	Input      string      `json:"input"`
	Assertions []Assertion `json:"assertions"`
}

// SkillStatus reports validation state of a Skill. Skills do not have
// active reconciliation beyond config validation; the Dispatcher resolves
// AgentCapability.skillRef -> Skill.spec.prompt at dispatch time.
type SkillStatus struct {
	Phase      string             `json:"phase,omitempty"`
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="DisplayName",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type Skill struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              SkillSpec   `json:"spec,omitempty"`
	Status            SkillStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
type SkillList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Skill `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Skill{}, &SkillList{})
}

// AgentCapability uses *corev1.LocalObjectReference directly for its
// skillRef field (see agentspec_types.go) -- a type alias here is
// unused, and recent controller-gen versions try to generate DeepCopy
// methods on the alias which Go rejects ("cannot define new methods on
// non-local type"). Kept as a comment for breadcrumb purposes.
