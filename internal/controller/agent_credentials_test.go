package controller

import (
	"testing"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

func mc(provider string, mutate func(*karov1alpha1.ModelConfig)) *karov1alpha1.ModelConfig {
	c := &karov1alpha1.ModelConfig{}
	c.Name = "test"
	c.Spec.Provider = provider
	c.Spec.Name = "claude-sonnet-4-5"
	if mutate != nil {
		mutate(c)
	}
	return c
}

func envByName(env []corev1.EnvVar, name string) *corev1.EnvVar {
	for i := range env {
		if env[i].Name == name {
			return &env[i]
		}
	}
	return nil
}

func TestModelProviderSAAnnotations(t *testing.T) {
	tests := []struct {
		name string
		mc   *karov1alpha1.ModelConfig
		want map[string]string
	}{
		{"nil model config", nil, map[string]string{}},
		{"anthropic gets no SA annotations", mc("anthropic", nil), map[string]string{}},
		{"openai gets no SA annotations", mc("openai", nil), map[string]string{}},
		{
			"bedrock surfaces IRSA",
			mc("bedrock", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Bedrock = &karov1alpha1.BedrockConfig{IRSARoleArn: "arn:aws:iam::1:role/karo"}
			}),
			map[string]string{"eks.amazonaws.com/role-arn": "arn:aws:iam::1:role/karo"},
		},
		{
			"aws-bedrock alias also surfaces IRSA",
			mc("aws-bedrock", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Bedrock = &karov1alpha1.BedrockConfig{IRSARoleArn: "arn:aws:iam::1:role/karo"}
			}),
			map[string]string{"eks.amazonaws.com/role-arn": "arn:aws:iam::1:role/karo"},
		},
		{
			"vertex surfaces Workload Identity",
			mc("vertex", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Vertex = &karov1alpha1.VertexConfig{GCPServiceAccount: "karo@proj.iam.gserviceaccount.com"}
			}),
			map[string]string{"iam.gke.io/gcp-service-account": "karo@proj.iam.gserviceaccount.com"},
		},
		{
			"google-vertex alias also surfaces Workload Identity",
			mc("google-vertex", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Vertex = &karov1alpha1.VertexConfig{GCPServiceAccount: "karo@proj.iam.gserviceaccount.com"}
			}),
			map[string]string{"iam.gke.io/gcp-service-account": "karo@proj.iam.gserviceaccount.com"},
		},
		{
			"bedrock with no IRSA produces no annotation",
			mc("bedrock", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Bedrock = &karov1alpha1.BedrockConfig{Region: "us-east-1"}
			}),
			map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := modelProviderSAAnnotations(tt.mc)
			if len(got) != len(tt.want) {
				t.Fatalf("len(annotations)=%d want=%d (got=%v)", len(got), len(tt.want), got)
			}
			for k, v := range tt.want {
				if got[k] != v {
					t.Errorf("annotation %s = %q want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestModelProviderEnv_Anthropic(t *testing.T) {
	c := mc("anthropic", func(c *karov1alpha1.ModelConfig) {
		c.Spec.APIKeySecret = &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "anthropic-api-key"},
			Key:                  "ANTHROPIC_API_KEY",
		}
	})
	env := modelProviderEnv(c)

	apiKey := envByName(env, "ANTHROPIC_API_KEY")
	if apiKey == nil {
		t.Fatal("ANTHROPIC_API_KEY not present")
	}
	if apiKey.ValueFrom == nil || apiKey.ValueFrom.SecretKeyRef == nil {
		t.Fatal("ANTHROPIC_API_KEY should be sourced from a SecretKeyRef")
	}
	if apiKey.ValueFrom.SecretKeyRef.Name != "anthropic-api-key" {
		t.Errorf("secret name = %q want anthropic-api-key", apiKey.ValueFrom.SecretKeyRef.Name)
	}
}

func TestModelProviderEnv_OpenAI_SelfHosted(t *testing.T) {
	c := mc("openai", func(c *karov1alpha1.ModelConfig) {
		c.Spec.Endpoint = "http://vllm.svc:8000/v1"
		c.Spec.APIKeySecret = &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "k"},
			Key:                  "k",
		}
	})
	env := modelProviderEnv(c)
	if got := envByName(env, "OPENAI_BASE_URL"); got == nil || got.Value != "http://vllm.svc:8000/v1" {
		t.Errorf("OPENAI_BASE_URL not set from spec.endpoint (got %+v)", got)
	}
	if got := envByName(env, "OPENAI_API_KEY"); got == nil {
		t.Errorf("OPENAI_API_KEY missing")
	}
}

func TestModelProviderEnv_Bedrock(t *testing.T) {
	c := mc("bedrock", func(c *karov1alpha1.ModelConfig) {
		c.Spec.Name = "anthropic.claude-sonnet-4-v1:0"
		c.Spec.Bedrock = &karov1alpha1.BedrockConfig{
			Region:      "us-east-1",
			IRSARoleArn: "arn:aws:iam::1:role/karo",
		}
	})
	env := modelProviderEnv(c)
	for k, want := range map[string]string{
		"AWS_REGION":              "us-east-1",
		"AWS_BEDROCK_MODEL_ID":    "anthropic.claude-sonnet-4-v1:0",
		"CLAUDE_CODE_USE_BEDROCK": "1",
	} {
		got := envByName(env, k)
		if got == nil {
			t.Errorf("%s not set", k)
			continue
		}
		if got.Value != want {
			t.Errorf("%s=%q want %q", k, got.Value, want)
		}
	}
}

func TestModelProviderEnv_Vertex(t *testing.T) {
	c := mc("vertex", func(c *karov1alpha1.ModelConfig) {
		c.Spec.Vertex = &karov1alpha1.VertexConfig{
			Project:           "my-proj",
			Location:          "us-central1",
			GCPServiceAccount: "karo@my-proj.iam.gserviceaccount.com",
		}
	})
	env := modelProviderEnv(c)
	for k, want := range map[string]string{
		"CLOUD_ML_REGION":             "us-central1",
		"ANTHROPIC_VERTEX_PROJECT_ID": "my-proj",
		"GOOGLE_CLOUD_PROJECT":        "my-proj",
		"GOOGLE_CLOUD_LOCATION":       "us-central1",
		"CLAUDE_CODE_USE_VERTEX":      "1",
		"GOOGLE_GENAI_USE_VERTEXAI":   "true",
	} {
		got := envByName(env, k)
		if got == nil {
			t.Errorf("%s not set", k)
			continue
		}
		if got.Value != want {
			t.Errorf("%s=%q want %q", k, got.Value, want)
		}
	}
}

func TestModelProviderEnv_GatewayOverridesBaseURL(t *testing.T) {
	c := mc("anthropic", func(c *karov1alpha1.ModelConfig) {
		c.Spec.APIKeySecret = &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: "k"},
			Key:                  "k",
		}
		c.Spec.GatewayRef = &corev1.LocalObjectReference{Name: "ai-gateway"}
		c.Status.ResolvedEndpoint = "https://gateway.svc/v1/models/claude-via-gateway"
	})
	env := modelProviderEnv(c)
	got := envByName(env, "ANTHROPIC_BASE_URL")
	if got == nil || got.Value != "https://gateway.svc/v1/models/claude-via-gateway" {
		t.Errorf("ANTHROPIC_BASE_URL should be the gateway-resolved endpoint (got %+v)", got)
	}
}

func TestModelProviderEnv_Stub(t *testing.T) {
	c := mc("stub", func(c *karov1alpha1.ModelConfig) {
		c.Spec.Stub = &karov1alpha1.StubConfig{
			Responses: map[string]string{
				"impl":   "stub: implemented",
				"review": "stub: LGTM",
			},
			DefaultResponse: "stub: ack",
			LatencyMs:       250,
		}
	})
	env := modelProviderEnv(c)
	if got := envByName(env, "KARO_STUB_PROVIDER"); got == nil || got.Value != "1" {
		t.Errorf("KARO_STUB_PROVIDER missing or wrong (%+v)", got)
	}
	if got := envByName(env, "KARO_STUB_DEFAULT"); got == nil || got.Value != "stub: ack" {
		t.Errorf("KARO_STUB_DEFAULT missing or wrong (%+v)", got)
	}
	if got := envByName(env, "KARO_STUB_LATENCY_MS"); got == nil || got.Value != "250" {
		t.Errorf("KARO_STUB_LATENCY_MS missing or wrong (%+v)", got)
	}
	if got := envByName(env, "KARO_STUB_RESPONSE_IMPL"); got == nil || got.Value != "stub: implemented" {
		t.Errorf("KARO_STUB_RESPONSE_IMPL missing or wrong (%+v)", got)
	}
	if got := envByName(env, "KARO_STUB_RESPONSE_REVIEW"); got == nil {
		t.Errorf("KARO_STUB_RESPONSE_REVIEW missing")
	}
}

func TestModelProviderEnv_Stub_DefaultOnly(t *testing.T) {
	// Marker switch present even when no Responses or default are set.
	c := mc("stub", nil)
	env := modelProviderEnv(c)
	if got := envByName(env, "KARO_STUB_PROVIDER"); got == nil || got.Value != "1" {
		t.Errorf("KARO_STUB_PROVIDER must always be set under provider=stub")
	}
}

func TestValidateProviderForCredentials(t *testing.T) {
	cases := []struct {
		name    string
		mc      *karov1alpha1.ModelConfig
		wantErr bool
	}{
		{"nil is ok", nil, false},
		{"anthropic no key is ok (might be gatewayed)", mc("anthropic", nil), false},
		{
			"bedrock without IRSA errors",
			mc("bedrock", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Bedrock = &karov1alpha1.BedrockConfig{Region: "us-east-1"}
			}),
			true,
		},
		{
			"vertex without GCP SA errors",
			mc("vertex", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Vertex = &karov1alpha1.VertexConfig{Project: "p", Location: "us-central1"}
			}),
			true,
		},
		{
			"bedrock with IRSA is ok",
			mc("bedrock", func(c *karov1alpha1.ModelConfig) {
				c.Spec.Bedrock = &karov1alpha1.BedrockConfig{Region: "us-east-1", IRSARoleArn: "arn"}
			}),
			false,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			err := validateProviderForCredentials(tt.mc)
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v wantErr=%v", err, tt.wantErr)
			}
		})
	}
}
