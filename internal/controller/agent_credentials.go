package controller

import (
	"fmt"
	"strings"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

// Provider names (canonical + aliases) shared by the credential helpers and
// the ModelConfig reconciler so the same strings don't drift in two places.
const (
	providerAnthropic    = "anthropic"
	providerOpenAI       = "openai"
	providerBedrock      = "bedrock"
	providerAWSBedrock   = "aws-bedrock" // alias for providerBedrock
	providerVertex       = "vertex"
	providerGoogleVertex = "google-vertex" // alias for providerVertex
	providerVertexAI     = "vertex-ai"     // alias for providerVertex
	providerOllama       = "ollama"
	providerStub         = "stub"
)

// ServiceAccount annotations the operator stamps onto the per-AgentSpec SA
// to enable Workload Identity (GKE Vertex) and IRSA (EKS Bedrock). The
// agent's pod gets a token mounted; the cloud SDKs read these annotations
// off the SA at runtime and exchange for cloud creds.
const (
	saAnnotationIRSA             = "eks.amazonaws.com/role-arn"
	saAnnotationWorkloadIdentity = "iam.gke.io/gcp-service-account"
)

// modelProviderSAAnnotations returns the annotation(s) that need to be on
// the agent's ServiceAccount for the given ModelConfig provider to obtain
// cloud credentials. Anthropic/OpenAI direct providers return an empty map
// (they use an API key in env, not workload identity).
func modelProviderSAAnnotations(mc *karov1alpha1.ModelConfig) map[string]string {
	out := map[string]string{}
	if mc == nil {
		return out
	}
	switch normalizeProvider(mc.Spec.Provider) {
	case providerBedrock:
		if mc.Spec.Bedrock != nil && mc.Spec.Bedrock.IRSARoleArn != "" {
			out[saAnnotationIRSA] = mc.Spec.Bedrock.IRSARoleArn
		}
	case providerVertex:
		if mc.Spec.Vertex != nil && mc.Spec.Vertex.GCPServiceAccount != "" {
			out[saAnnotationWorkloadIdentity] = mc.Spec.Vertex.GCPServiceAccount
		}
	}
	return out
}

// modelProviderEnv returns the env entries the agent container needs to
// reach the model API. Behavior by provider:
//
//	anthropic   -> ANTHROPIC_API_KEY from apiKeySecret; ANTHROPIC_BASE_URL
//	               from gateway resolvedEndpoint if set
//	openai      -> OPENAI_API_KEY from apiKeySecret; OPENAI_BASE_URL from
//	               ModelConfig.spec.endpoint (e.g. Ollama/vLLM) or the
//	               gateway endpoint
//	bedrock     -> AWS_REGION, AWS_BEDROCK_MODEL_ID, CLAUDE_CODE_USE_BEDROCK=1
//	               (the cloud SDK reads IRSA off the SA we annotated)
//	vertex      -> CLOUD_ML_REGION, ANTHROPIC_VERTEX_PROJECT_ID,
//	               CLAUDE_CODE_USE_VERTEX=1 (cloud SDK reads Workload
//	               Identity off the SA)
//
// We also expose the ModelConfig's model name as KARO_MODEL_NAME so harnesses
// that map our env to their own (goose, codex, gemini) have a stable handle.
func modelProviderEnv(mc *karov1alpha1.ModelConfig) []corev1.EnvVar {
	if mc == nil {
		return nil
	}
	env := []corev1.EnvVar{
		{Name: "KARO_MODEL_NAME", Value: mc.Spec.Name},
		{Name: "KARO_MODEL_PROVIDER", Value: mc.Spec.Provider},
	}
	switch normalizeProvider(mc.Spec.Provider) {
	case providerAnthropic:
		if sel := mc.Spec.APIKeySecret; sel != nil {
			env = append(env, secretEnv("ANTHROPIC_API_KEY", sel))
		}
		if base := preferredBaseURL(mc); base != "" {
			env = append(env, corev1.EnvVar{Name: "ANTHROPIC_BASE_URL", Value: base})
		}
	case providerOpenAI:
		if sel := mc.Spec.APIKeySecret; sel != nil {
			env = append(env, secretEnv("OPENAI_API_KEY", sel))
		}
		// Self-hosted (Ollama/vLLM) is `provider: openai` with an explicit
		// endpoint. The gateway resolvedEndpoint also flows here when set.
		if base := preferredBaseURL(mc); base != "" {
			env = append(env, corev1.EnvVar{Name: "OPENAI_BASE_URL", Value: base})
		}
	case providerBedrock:
		if bc := mc.Spec.Bedrock; bc != nil {
			env = append(env,
				corev1.EnvVar{Name: "AWS_REGION", Value: bc.Region},
				corev1.EnvVar{Name: "AWS_BEDROCK_MODEL_ID", Value: mc.Spec.Name},
				corev1.EnvVar{Name: "CLAUDE_CODE_USE_BEDROCK", Value: "1"},
			)
		}
	case providerVertex:
		if vc := mc.Spec.Vertex; vc != nil {
			env = append(env,
				corev1.EnvVar{Name: "CLOUD_ML_REGION", Value: vc.Location},
				corev1.EnvVar{Name: "ANTHROPIC_VERTEX_PROJECT_ID", Value: vc.Project},
				corev1.EnvVar{Name: "GOOGLE_CLOUD_PROJECT", Value: vc.Project},
				corev1.EnvVar{Name: "GOOGLE_CLOUD_LOCATION", Value: vc.Location},
				corev1.EnvVar{Name: "CLAUDE_CODE_USE_VERTEX", Value: "1"},
				corev1.EnvVar{Name: "GOOGLE_GENAI_USE_VERTEXAI", Value: "true"},
			)
		}
	case providerStub:
		// Stub provider: serialize the canned responses + default into env
		// vars the agent-runtime-mcp sidecar (and harnesses) can short-
		// circuit on. The harness contract is:
		//
		//   KARO_STUB_PROVIDER=1          marker switch
		//   KARO_STUB_DEFAULT             default reply for unmatched task types
		//   KARO_STUB_LATENCY_MS          simulated latency
		//   KARO_STUB_RESPONSE_<TYPE>     per-task-type canned reply
		//
		// A harness that does not understand KARO_STUB_PROVIDER will still
		// run but will hit the real model API -- which will fail because
		// no API key is configured. The marker switch lets the harness
		// detect stub mode without parsing ModelConfig from the API.
		env = append(env, corev1.EnvVar{Name: "KARO_STUB_PROVIDER", Value: "1"})
		// Point the harnesses' Anthropic / OpenAI clients at the sidecar's
		// stub HTTP shim (internal/runtime/stub.go) so a harness that
		// blindly issues an Anthropic / OpenAI request lands on the canned
		// response instead of trying to reach api.anthropic.com without
		// credentials. The shim listens on KARO_STUB_PORT (default 9876)
		// inside the pod; localhost works because the sidecar shares the
		// pod's network namespace with the harness container.
		env = append(env,
			corev1.EnvVar{Name: "ANTHROPIC_BASE_URL", Value: "http://localhost:9876"},
			corev1.EnvVar{Name: "OPENAI_BASE_URL", Value: "http://localhost:9876/v1"},
			// A dummy API key so harnesses that refuse to issue a call
			// without one happily continue. The stub shim ignores it.
			corev1.EnvVar{Name: "ANTHROPIC_API_KEY", Value: "stub"},
			corev1.EnvVar{Name: "OPENAI_API_KEY", Value: "stub"},
		)
		if sc := mc.Spec.Stub; sc != nil {
			if sc.DefaultResponse != "" {
				env = append(env, corev1.EnvVar{Name: "KARO_STUB_DEFAULT", Value: sc.DefaultResponse})
			}
			if sc.LatencyMs > 0 {
				env = append(env, corev1.EnvVar{Name: "KARO_STUB_LATENCY_MS", Value: fmt.Sprintf("%d", sc.LatencyMs)})
			}
			for k, v := range sc.Responses {
				env = append(env, corev1.EnvVar{Name: "KARO_STUB_RESPONSE_" + strings.ToUpper(k), Value: v})
			}
		}
	}
	return env
}

func secretEnv(name string, sel *corev1.SecretKeySelector) corev1.EnvVar {
	return corev1.EnvVar{
		Name: name,
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: sel.LocalObjectReference,
				Key:                  sel.Key,
				Optional:             sel.Optional,
			},
		},
	}
}

// preferredBaseURL prefers the gateway-resolved endpoint, then the explicit
// ModelConfig.spec.endpoint, then empty.
func preferredBaseURL(mc *karov1alpha1.ModelConfig) string {
	if mc == nil {
		return ""
	}
	if mc.Spec.GatewayRef != nil && mc.Status.ResolvedEndpoint != "" {
		return mc.Status.ResolvedEndpoint
	}
	return mc.Spec.Endpoint
}

// normalizeProvider collapses the spec's textual variations (the CRD type's
// Go enum lags the spec doc) so the env/annotation logic only has to know
// four canonical names.
func normalizeProvider(p string) string {
	switch p {
	case providerAWSBedrock:
		return providerBedrock
	case providerGoogleVertex, providerVertexAI:
		return providerVertex
	}
	return p
}

// validateProviderForCredentials returns an error if the provider config is
// inconsistent in a way that would silently produce non-functional pods (e.g.
// provider: bedrock with no Bedrock block). The AgentInstance reconciler can
// surface this via an event rather than building a pod that can't auth.
func validateProviderForCredentials(mc *karov1alpha1.ModelConfig) error {
	if mc == nil {
		return nil
	}
	switch normalizeProvider(mc.Spec.Provider) {
	case providerBedrock:
		if mc.Spec.Bedrock == nil || mc.Spec.Bedrock.IRSARoleArn == "" {
			return fmt.Errorf("ModelConfig %s provider=bedrock requires spec.bedrock.irsaRoleArn", mc.Name)
		}
	case providerVertex:
		if mc.Spec.Vertex == nil || mc.Spec.Vertex.GCPServiceAccount == "" {
			return fmt.Errorf("ModelConfig %s provider=vertex requires spec.vertex.gcpServiceAccount", mc.Name)
		}
	case providerAnthropic, providerOpenAI:
		// API key is allowed to be missing when using a gateway that
		// applies its own auth. We don't reject this; the user gets to
		// decide whether the gateway covers it.
	}
	return nil
}
