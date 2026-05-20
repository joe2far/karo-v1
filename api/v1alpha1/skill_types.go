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
	// Kind classifies the skill so the Dispatcher can compose multiple
	// team-level skills in a deterministic order ahead of any
	// capability-specific skill. The order is:
	// defaults -> stack -> behavior -> memory -> karpathy -> custom.
	// Modelled on the CLAUDE.md categories ("defaults", "behavior",
	// "memory + stack") so a team can ship a bundle that reads like a
	// project-level CLAUDE.md without invoking any new CRDs.
	//
	// +kubebuilder:validation:Enum=defaults;behavior;memory;stack;karpathy;custom
	// +kubebuilder:default=custom
	Kind SkillKind `json:"kind,omitempty"`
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

// SkillKind classifies a Skill for composition ordering. Used by the
// Dispatcher when an AgentTeam attaches multiple skills via
// spec.skills[] -- the team-level bundle is composed in a fixed order so
// per-agent capability skills always sit at the tail and can override
// upstream guidance with concrete task framing.
type SkillKind string

const (
	SkillKindDefaults SkillKind = "defaults"
	SkillKindStack    SkillKind = "stack"
	SkillKindBehavior SkillKind = "behavior"
	SkillKindMemory   SkillKind = "memory"
	SkillKindKarpathy SkillKind = "karpathy"
	SkillKindCustom   SkillKind = "custom"
)

// skillKindOrder is the fixed composition order. Smaller = earlier in
// the composed prompt. Unknown kinds sort as custom (the tail).
var skillKindOrder = map[SkillKind]int{
	SkillKindDefaults: 0,
	SkillKindStack:    1,
	SkillKindBehavior: 2,
	SkillKindMemory:   3,
	SkillKindKarpathy: 4,
	SkillKindCustom:   5,
}

// SkillKindOrder returns the composition rank for a SkillKind. Unknown
// or empty kinds rank as custom so handwritten skills without an
// explicit kind still compose deterministically.
func SkillKindOrder(k SkillKind) int {
	if rank, ok := skillKindOrder[k]; ok {
		return rank
	}
	return skillKindOrder[SkillKindCustom]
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
