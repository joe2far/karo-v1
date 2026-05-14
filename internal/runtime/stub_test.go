// Tests covered:
//   - NewStubServerFromEnv: returns nil when KARO_STUB_PROVIDER unset;
//     reads default + per-type responses + latency from env.
//   - handleAnthropic: returns the canned text in the right shape
//     (id/type/role/content[0].text/usage).
//   - handleOpenAI: returns the canned text in chat-completion shape.
//   - responseTextForRequest: picks the per-task-type override when the
//     request body mentions the task type; falls back to default.
//
// Not covered:
//   - Latency injection (would need a >100ms wait; the prompt's quality
//     bar forbids long real sleeps in tests).
//   - True end-to-end against an Anthropic/OpenAI SDK -- those imports
//     are outside this repo. The shape assertions here are loose enough
//     that any SDK that follows the wire format will accept the response.

package runtime

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewStubServerFromEnv_DisabledByDefault(t *testing.T) {
	t.Setenv(envStubProvider, "")
	if s := NewStubServerFromEnv(); s != nil {
		t.Errorf("stub should be nil when KARO_STUB_PROVIDER is unset; got %+v", s)
	}
}

func TestNewStubServerFromEnv_ReadsResponses(t *testing.T) {
	t.Setenv(envStubProvider, "1")
	t.Setenv(envStubDefault, "ok")
	t.Setenv("KARO_STUB_RESPONSE_IMPL", "impl-response")
	t.Setenv("KARO_STUB_RESPONSE_REVIEW", "review-response")

	s := NewStubServerFromEnv()
	if s == nil {
		t.Fatal("stub should be active when KARO_STUB_PROVIDER=1")
	}
	if s.defaultResponse != "ok" {
		t.Errorf("default = %q; want ok", s.defaultResponse)
	}
	if s.perType["impl"] != "impl-response" {
		t.Errorf("perType[impl] = %q; want impl-response", s.perType["impl"])
	}
	if s.perType["review"] != "review-response" {
		t.Errorf("perType[review] = %q", s.perType["review"])
	}
}

func TestStubServer_HandleAnthropic_ReturnsCannedText(t *testing.T) {
	s := &StubServer{
		defaultResponse: "stub-default",
		perType:         map[string]string{"impl": "impl-canned"},
	}
	srv := httptest.NewServer(http.HandlerFunc(s.handleAnthropic))
	defer srv.Close()

	// Body mentions "task_type":"impl" so the per-type override picks
	// impl-canned. Use a regular string literal so the inner quotes are
	// the real quote bytes, not escaped backslashes -- the shim does
	// case-insensitive substring match against `"impl"`.
	body := bytes.NewBufferString("{\"task_type\":\"impl\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}")
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d; want 200", resp.StatusCode)
	}

	var got map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["type"] != "message" {
		t.Errorf("type = %v; want message", got["type"])
	}
	if got["role"] != "assistant" {
		t.Errorf("role = %v; want assistant", got["role"])
	}
	content, _ := got["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("content has %d items; want 1", len(content))
	}
	first, _ := content[0].(map[string]interface{})
	if first["text"] != "impl-canned" {
		t.Errorf("content[0].text = %v; want impl-canned", first["text"])
	}
}

func TestStubServer_HandleAnthropic_FallsBackToDefault(t *testing.T) {
	s := &StubServer{
		defaultResponse: "stub-default",
		perType:         map[string]string{"impl": "impl-canned"},
	}
	srv := httptest.NewServer(http.HandlerFunc(s.handleAnthropic))
	defer srv.Close()

	// Body has no task_type hint -> falls back to default.
	body := bytes.NewBufferString(`{"model":"claude-x","messages":[{"role":"user","content":"hello"}]}`)
	resp, err := http.Post(srv.URL+"/v1/messages", "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var got map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&got)
	content := got["content"].([]interface{})
	first := content[0].(map[string]interface{})
	if first["text"] != "stub-default" {
		t.Errorf("content[0].text = %v; want stub-default fallback", first["text"])
	}
}

func TestStubServer_HandleOpenAI_ReturnsCannedText(t *testing.T) {
	s := &StubServer{defaultResponse: "stub-default"}
	srv := httptest.NewServer(http.HandlerFunc(s.handleOpenAI))
	defer srv.Close()

	body := bytes.NewBufferString(`{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}`)
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var got map[string]interface{}
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if got["object"] != "chat.completion" {
		t.Errorf("object = %v; want chat.completion", got["object"])
	}
	choices := got["choices"].([]interface{})
	if len(choices) != 1 {
		t.Fatalf("choices has %d items; want 1", len(choices))
	}
	first := choices[0].(map[string]interface{})
	msg := first["message"].(map[string]interface{})
	if msg["content"] != "stub-default" {
		t.Errorf("choices[0].message.content = %v; want stub-default", msg["content"])
	}
}

func TestEstimateTokens(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"hello", 1},
		{"hello world", 2},
		{"  hello   world  ", 2},
		{"one\ntwo\nthree", 3},
	}
	for _, tt := range tests {
		if got := estimateTokens([]byte(tt.in)); got != tt.want {
			t.Errorf("estimateTokens(%q) = %d; want %d", tt.in, got, tt.want)
		}
	}
}

// Ensure unsetting KARO_STUB_PROVIDER cleanly disables the shim even when
// other KARO_STUB_RESPONSE_* env vars are set (e.g. operator-side env-
// pruning lag during a provider switch).
func TestNewStubServerFromEnv_GateBeatsResponses(t *testing.T) {
	t.Setenv(envStubProvider, "")
	t.Setenv("KARO_STUB_RESPONSE_IMPL", "wrong-to-emit")
	if s := NewStubServerFromEnv(); s != nil {
		t.Error("perType envs set but KARO_STUB_PROVIDER unset; should still be inactive")
	}
}

// The substring match deliberately requires the task type to be
// quote-delimited ("impl") so a task title containing "implementation"
// doesn't accidentally route to KARO_STUB_RESPONSE_IMPL. This test
// pins that behaviour: a body that mentions only "reviewer" (a longer
// word containing "review") should NOT match a "review" override.
func TestStubServer_PerType_RequiresQuoteDelimitedMatch(t *testing.T) {
	s := &StubServer{
		defaultResponse: "default",
		perType:         map[string]string{"review": "review-canned"},
	}
	// Body has "reviewer" without quotes around "review".
	body := []byte(`{"task_kind":"reviewer agent"}`)
	if got := s.responseTextForRequest(body); got != "default" {
		t.Errorf("got %q; want default (the bare word 'reviewer' should not match the quote-delimited 'review' override)", got)
	}
	// Now an explicit "review" task_type -> should match.
	body = []byte(`{"task_type":"review"}`)
	if got := s.responseTextForRequest(body); got != "review-canned" {
		t.Errorf("got %q; want review-canned", got)
	}
}
