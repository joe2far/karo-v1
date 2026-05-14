package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

type AgentMailboxSpec struct {
	AgentSpecRef corev1.LocalObjectReference `json:"agentSpecRef"`
	// +kubebuilder:validation:MinItems=1
	AcceptedMessageTypes []MessageType `json:"acceptedMessageTypes"`
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10000
	// +kubebuilder:default=100
	MaxPendingMessages int32 `json:"maxPendingMessages,omitempty"`
	// +kubebuilder:validation:Minimum=0
	MaxMessageSizeBytes int32          `json:"maxMessageSizeBytes,omitempty"`
	Delivery            DeliveryConfig `json:"delivery"`
}

type DeliveryConfig struct {
	// Delivery type. Spec doc names polling | webhook | env-inject and code
	// historically used pull | push; both spellings are accepted here so
	// existing manifests keep applying. The runtime treats polling/pull
	// equivalently; webhook is reserved for future use; env-inject is
	// noted as deferred.
	//
	// +kubebuilder:validation:Enum=pull;push;polling;webhook;env-inject
	Type string `json:"type"`
	// +kubebuilder:validation:Minimum=1
	PollingIntervalSeconds int32 `json:"pollingIntervalSeconds,omitempty"`
}

const (
	// DeliveryTypePull is the legacy spelling (Go enum); equivalent to
	// DeliveryTypePolling. Either form is accepted.
	DeliveryTypePull       = "pull"
	DeliveryTypePush       = "push"
	DeliveryTypePolling    = "polling"
	DeliveryTypeWebhook    = "webhook"
	DeliveryTypeEnvInject  = "env-inject"
)

// IsPollingDelivery reports whether the configured delivery type means the
// agent polls its mailbox (pull or polling spelling).
func (d DeliveryConfig) IsPollingDelivery() bool {
	return d.Type == DeliveryTypePull || d.Type == DeliveryTypePolling || d.Type == ""
}

type MessageType string

const (
	MessageTypeTaskAssigned     MessageType = "TaskAssigned"
	MessageTypeTaskDepUnblocked MessageType = "TaskDepUnblocked"
	MessageTypeHumanOverride    MessageType = "HumanOverride"
	MessageTypeLoopTick         MessageType = "LoopTick"
	MessageTypeEvalResult       MessageType = "EvalResult"
	MessageTypeAgentToAgent     MessageType = "AgentToAgent"
)

type AgentMailboxStatus struct {
	Phase                string             `json:"phase,omitempty"`
	PendingMessages      []MailboxMessage   `json:"pendingMessages,omitempty"`
	PendingCount         int32              `json:"pendingCount"`
	TotalReceived        int64              `json:"totalReceived"`
	TotalProcessed       int64              `json:"totalProcessed"`
	OldestPendingMessage *metav1.Time       `json:"oldestPendingMessage,omitempty"`
	Conditions           []metav1.Condition `json:"conditions,omitempty"`
}

type MailboxMessage struct {
	MessageType MessageType `json:"messageType"`
	// +kubebuilder:validation:MinLength=1
	MessageID string                `json:"messageId"`
	Timestamp metav1.Time           `json:"timestamp"`
	Payload   *runtime.RawExtension `json:"payload"`
}

type TaskAssignedPayload struct {
	TaskGraphRef       corev1.LocalObjectReference `json:"taskGraphRef"`
	TaskID             string                      `json:"taskId"`
	TaskTitle          string                      `json:"taskTitle"`
	TaskType           TaskType                    `json:"taskType"`
	TaskDescription    string                      `json:"taskDescription,omitempty"`
	AcceptanceCriteria []string                    `json:"acceptanceCriteria,omitempty"`
	EvalGateEnabled    bool                        `json:"evalGateEnabled"`
	Priority           TaskPriority                `json:"priority"`
	PriorFailureNotes  string                      `json:"priorFailureNotes,omitempty"`
	// PriorResultArtifactRef is the resultArtifactRef of a Closed direct
	// dependency of this task (populated by the Dispatcher). For multi-dep
	// tasks the first Closed dep with an artifact wins. Lets a reviewer/
	// evaluator/etc. agent immediately access the upstream task's output
	// (e.g. a PR URL) without re-reading the TaskGraph status.
	PriorResultArtifactRef string       `json:"priorResultArtifactRef,omitempty"`
	SkillPrompt            string       `json:"skillPrompt,omitempty"`
	ContextRefs            []ContextRef `json:"contextRefs,omitempty"`
}

type ContextRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=`.spec.agentSpecRef.name`
// +kubebuilder:printcolumn:name="Pending",type=integer,JSONPath=`.status.pendingCount`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type AgentMailbox struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              AgentMailboxSpec   `json:"spec,omitempty"`
	Status            AgentMailboxStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
type AgentMailboxList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentMailbox `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AgentMailbox{}, &AgentMailboxList{})
}
