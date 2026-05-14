package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:XValidation:rule="self.provider in ['anthropic','openai','bedrock','aws-bedrock','vertex','google-vertex','ollama','stub']",message="provider must be one of: anthropic, openai, bedrock (aws-bedrock), vertex (google-vertex), ollama, stub"
// +kubebuilder:validation:XValidation:rule="!(self.provider in ['bedrock','aws-bedrock']) || has(self.bedrock)",message="bedrock config is required when provider is bedrock"
// +kubebuilder:validation:XValidation:rule="!(self.provider in ['vertex','google-vertex']) || has(self.vertex)",message="vertex config is required when provider is vertex"
// +kubebuilder:validation:XValidation:rule="(self.provider in ['bedrock','aws-bedrock','vertex','google-vertex','ollama','stub']) || has(self.apiKeySecret)",message="apiKeySecret is required for anthropic and openai providers"
type ModelConfigSpec struct {
	// +kubebuilder:validation:MinLength=1
	Provider string `json:"provider"`
	// +kubebuilder:validation:MinLength=1
	Name         string                    `json:"name"`
	APIKeySecret *corev1.SecretKeySelector `json:"apiKeySecret,omitempty"`
	Endpoint     string                    `json:"endpoint,omitempty"`
	Bedrock      *BedrockConfig            `json:"bedrock,omitempty"`
	Vertex       *VertexConfig             `json:"vertex,omitempty"`
	Stub         *StubConfig               `json:"stub,omitempty"`
	Parameters   ModelParameters           `json:"parameters,omitempty"`
	RateLimit    ModelRateLimit            `json:"rateLimit,omitempty"`
	// GatewayRef points at a native Gateway API resource
	// (gateway.networking.k8s.io/v1 Gateway) running the agentgateway.dev
	// data plane. When set, the ModelConfig controller renders an
	// `AgentgatewayBackend` (agentgateway.dev/v1alpha1) plus an `HTTPRoute`
	// attaching this ModelConfig's provider config to that Gateway. Agents
	// consuming this ModelConfig dial the gateway endpoint (published in
	// status.resolvedEndpoint) instead of the provider directly.
	GatewayRef *corev1.LocalObjectReference `json:"gatewayRef,omitempty"`
}

type BedrockConfig struct {
	// +kubebuilder:validation:MinLength=1
	Region string `json:"region"`
	// +kubebuilder:validation:MinLength=1
	IRSARoleArn      string `json:"irsaRoleArn"`
	EndpointOverride string `json:"endpointOverride,omitempty"`
}

type VertexConfig struct {
	// +kubebuilder:validation:MinLength=1
	Project string `json:"project"`
	// +kubebuilder:validation:MinLength=1
	Location          string `json:"location"`
	GCPServiceAccount string `json:"gcpServiceAccount"`
	EndpointOverride  string `json:"endpointOverride,omitempty"`
}

// StubConfig configures a local-development-only model provider that
// returns canned responses without making any external API call. Required
// for `karo dev up` to work without real cloud credentials. Gated off in
// production via the `karo.dev/disable-stub-provider: "true"` namespace
// annotation -- the ModelConfig controller refuses to reach Ready phase
// for a stub provider in such a namespace.
type StubConfig struct {
	// Responses maps a task type (e.g. "impl", "review") to the literal
	// string the stub provider returns when that task type is dispatched.
	// Keys are matched against TaskAssignedPayload.TaskType. Unmatched
	// types fall through to DefaultResponse.
	Responses map[string]string `json:"responses,omitempty"`
	// DefaultResponse is returned when no Responses key matches the
	// dispatched task type. Defaults to a stable placeholder if unset.
	DefaultResponse string `json:"defaultResponse,omitempty"`
	// LatencyMs simulates model latency so eval gates / timeouts can be
	// exercised offline. Bounded to [0, 60000].
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=60000
	LatencyMs int32 `json:"latencyMs,omitempty"`
}

// DisableStubProviderAnnotation is the namespace annotation that gates the
// stub provider off in production. Setting it to "true" on a namespace
// causes the ModelConfig controller to mark any stub-provider ModelConfig
// in that namespace as Degraded with reason StubProviderDisabled.
const DisableStubProviderAnnotation = "karo.dev/disable-stub-provider"

type ModelParameters struct {
	// +kubebuilder:validation:Minimum=1
	MaxTokens   int32   `json:"maxTokens,omitempty"`
	Temperature float64 `json:"temperature,omitempty"`
	TopP        float64 `json:"topP,omitempty"`
}

type ModelRateLimit struct {
	// +kubebuilder:validation:Minimum=0
	RequestsPerMinute int32 `json:"requestsPerMinute,omitempty"`
	// +kubebuilder:validation:Minimum=0
	TokensPerMinute int64 `json:"tokensPerMinute,omitempty"`
	// +kubebuilder:validation:Minimum=0
	TokensPerDay int64 `json:"tokensPerDay,omitempty"`
}

type ModelConfigStatus struct {
	Phase            string             `json:"phase,omitempty"`
	Provider         string             `json:"provider,omitempty"`
	ResolvedEndpoint string             `json:"resolvedEndpoint,omitempty"`
	LastValidatedAt  *metav1.Time       `json:"lastValidatedAt,omitempty"`
	Conditions       []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Provider",type=string,JSONPath=`.spec.provider`
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=`.spec.name`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type ModelConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ModelConfigSpec   `json:"spec,omitempty"`
	Status            ModelConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
type ModelConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelConfig `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ModelConfig{}, &ModelConfigList{})
}
