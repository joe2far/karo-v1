package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	karov1alpha1 "github.com/joe2far/karo/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// mem0Endpoint is the public mem0 API base. Overridable via env so an
// air-gapped install can point at a self-hosted mem0 deployment without
// recompiling the sidecar.
const (
	envMem0Endpoint     = "KARO_MEM0_ENDPOINT"
	defaultMem0Endpoint = "https://api.mem0.ai/v1"
)

func mem0BaseURL() string {
	if v := os.Getenv(envMem0Endpoint); v != "" {
		return v
	}
	return defaultMem0Endpoint
}

type mem0Memory struct {
	ID       string                 `json:"id"`
	Memory   string                 `json:"memory"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// callMem0Query queries the mem0 API for memories matching `query` and
// scoped to the agent's user_id (defaulting to the AgentSpec name). The
// returned slice has the same shape ToolHandler.readMemoriesFromStore
// produces so call-site code can stay backend-agnostic. Returns
// (nil, nil) when the MemoryStore is not mem0-backed; the caller falls
// back to the annotation store.
func callMem0Query(ctx context.Context, c client.Client, ns string, ms *karov1alpha1.MemoryStore, userID, query string, limit int) ([]map[string]interface{}, error) {
	if ms == nil || ms.Spec.Backend.Type != "mem0" || ms.Spec.Backend.Mem0 == nil {
		return nil, nil
	}
	cfg := ms.Spec.Backend.Mem0
	apiKey, err := resolveSecretKey(ctx, c, ns, cfg.APIKeySecret)
	if err != nil {
		return nil, fmt.Errorf("mem0: load api key: %w", err)
	}
	body, err := json.Marshal(map[string]interface{}{
		"query":        query,
		"user_id":      userID,
		"limit":        limit,
		"organization": cfg.OrganizationID,
		"project_id":   cfg.ProjectID,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", mem0BaseURL()+"/memories/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Token "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := mem0HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mem0 search: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("mem0 search: HTTP %d: %s", resp.StatusCode, truncate(string(b), 200))
	}
	var raw []mem0Memory
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("mem0 decode: %w", err)
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, m := range raw {
		out = append(out, map[string]interface{}{
			"id":       m.ID,
			"content":  m.Memory,
			"metadata": m.Metadata,
		})
	}
	return out, nil
}

// callMem0Store stores a memory via the mem0 API. Returns the mem0 id of
// the stored memory. Returns ("", nil) when the backend is not mem0.
func callMem0Store(ctx context.Context, c client.Client, ns string, ms *karov1alpha1.MemoryStore, userID, content, category string, metadata map[string]interface{}) (string, error) {
	if ms == nil || ms.Spec.Backend.Type != "mem0" || ms.Spec.Backend.Mem0 == nil {
		return "", nil
	}
	cfg := ms.Spec.Backend.Mem0
	apiKey, err := resolveSecretKey(ctx, c, ns, cfg.APIKeySecret)
	if err != nil {
		return "", fmt.Errorf("mem0: load api key: %w", err)
	}
	if metadata == nil {
		metadata = map[string]interface{}{}
	}
	if category != "" {
		metadata["category"] = category
	}
	body, err := json.Marshal(map[string]interface{}{
		"messages":     []map[string]string{{"role": "user", "content": content}},
		"user_id":      userID,
		"metadata":     metadata,
		"organization": cfg.OrganizationID,
		"project_id":   cfg.ProjectID,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", mem0BaseURL()+"/memories", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Token "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := mem0HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("mem0 store: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("mem0 store: HTTP %d: %s", resp.StatusCode, truncate(string(b), 200))
	}
	var raw struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return "", fmt.Errorf("mem0 decode: %w", err)
	}
	return raw.ID, nil
}

// resolveSecretKey loads a secret's value through the controller-runtime
// client. Keeps the mem0 calls testable without a Kubernetes fake.
func resolveSecretKey(ctx context.Context, c client.Client, ns string, sel corev1.SecretKeySelector) (string, error) {
	var s corev1.Secret
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: sel.Name}, &s); err != nil {
		return "", err
	}
	v, ok := s.Data[sel.Key]
	if !ok {
		return "", fmt.Errorf("secret %s/%s has no key %q", ns, sel.Name, sel.Key)
	}
	return string(v), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// mem0HTTPClient is package-level so tests can swap it. 15s timeout
// matches the rest of the sidecar's network defaults.
var mem0HTTPClient = &http.Client{Timeout: 15 * time.Second}
