// Package runtime — stub model provider HTTP shim.
//
// When ModelConfig.spec.provider=stub, the AgentInstance reconciler stamps
//
//	KARO_STUB_PROVIDER=1
//	ANTHROPIC_BASE_URL=http://localhost:<port>
//	OPENAI_BASE_URL=http://localhost:<port>
//
// onto the agent pod env. This package runs an HTTP server inside the
// agent-runtime-mcp sidecar that listens on that port and impersonates the
// Anthropic Messages API and the OpenAI Chat Completions API just enough
// to return canned responses to the agent's harness. This is what makes
// `karo dev up` work offline with no API keys.
//
// The canned responses come from env vars stamped by buildPod:
//
//	KARO_STUB_DEFAULT          — fallback string when no per-type match
//	KARO_STUB_RESPONSE_<TYPE>  — per-task-type override (e.g.
//	                             KARO_STUB_RESPONSE_IMPL, _REVIEW, _EVAL)
//	KARO_STUB_LATENCY_MS       — artificial latency (default 0)
//
// The shim only activates when KARO_STUB_PROVIDER=1. In any production
// deployment it sits idle.

package runtime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	envStubProvider  = "KARO_STUB_PROVIDER"
	envStubDefault   = "KARO_STUB_DEFAULT"
	envStubLatencyMS = "KARO_STUB_LATENCY_MS"
	stubResponsePfx  = "KARO_STUB_RESPONSE_"
)

// StubServer impersonates the Anthropic + OpenAI HTTP APIs just enough to
// return a canned response so harnesses don't need real API keys for
// `karo dev up`. Activated by KARO_STUB_PROVIDER=1.
type StubServer struct {
	// defaultResponse is the fallback canned text when no per-type
	// override matches.
	defaultResponse string
	// perType[t] is the canned response for task type t (lowercase).
	perType map[string]string
	// latency is the synthetic delay applied to every response. Useful
	// for tutorials that want to demonstrate the dispatch tail-latency
	// panel without a real model.
	latency time.Duration
}

// NewStubServerFromEnv builds a StubServer from KARO_STUB_* env vars.
// Returns nil when KARO_STUB_PROVIDER != "1" so the caller can skip
// starting the listener in production.
func NewStubServerFromEnv() *StubServer {
	if os.Getenv(envStubProvider) != "1" {
		return nil
	}
	s := &StubServer{
		defaultResponse: os.Getenv(envStubDefault),
		perType:         map[string]string{},
	}
	if s.defaultResponse == "" {
		s.defaultResponse = "stub: KARO is running offline (no API key required)."
	}
	if ms := os.Getenv(envStubLatencyMS); ms != "" {
		if n, err := strconv.Atoi(ms); err == nil && n >= 0 {
			s.latency = time.Duration(n) * time.Millisecond
		}
	}
	for _, kv := range os.Environ() {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		k, v := kv[:eq], kv[eq+1:]
		if rest := strings.TrimPrefix(k, stubResponsePfx); rest != k {
			s.perType[strings.ToLower(rest)] = v
		}
	}
	return s
}

// Serve binds and serves the stub HTTP server. Blocks until ListenAndServe
// returns; intended to run in a background goroutine started by
// cmd/agent-runtime-mcp/main.go.
func (s *StubServer) Serve(addr string) error {
	mux := http.NewServeMux()
	// Anthropic Messages API.
	mux.HandleFunc("/v1/messages", s.handleAnthropic)
	// OpenAI Chat Completions API.
	mux.HandleFunc("/v1/chat/completions", s.handleOpenAI)
	// Identity / healthcheck endpoint -- harnesses sometimes probe a
	// base URL before issuing requests.
	mux.HandleFunc("/", s.handleIdentity)
	return http.ListenAndServe(addr, mux)
}

// responseTextForRequest picks the canned response. Looks for a hint in
// the request body matching KARO_STUB_RESPONSE_<TYPE> (e.g. "task_type":
// "impl" -> KARO_STUB_RESPONSE_IMPL), falling back to defaultResponse.
func (s *StubServer) responseTextForRequest(body []byte) string {
	if len(s.perType) > 0 {
		// Cheap substring match: "task_type":"X" or "type":"X". Avoids
		// importing a full JSON parser for the hot path; harnesses
		// typically include the task type verbatim in the system prompt.
		lower := strings.ToLower(string(body))
		for ty, resp := range s.perType {
			needle := `"` + ty + `"`
			if strings.Contains(lower, needle) {
				return resp
			}
		}
	}
	return s.defaultResponse
}

func (s *StubServer) handleAnthropic(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if s.latency > 0 {
		time.Sleep(s.latency)
	}
	text := s.responseTextForRequest(body)
	// Minimal Anthropic Messages API response shape -- the fields
	// clients actually parse: id, type, role, content[].text,
	// stop_reason, usage.
	resp := map[string]interface{}{
		"id":            fmt.Sprintf("msg_stub_%d", time.Now().UnixNano()),
		"type":          "message",
		"role":          "assistant",
		"model":         "karo-stub",
		"stop_reason":   "end_turn",
		"stop_sequence": nil,
		"content": []map[string]interface{}{
			{"type": "text", "text": text},
		},
		"usage": map[string]interface{}{
			"input_tokens":  estimateTokens(body),
			"output_tokens": estimateTokens([]byte(text)),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *StubServer) handleOpenAI(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if s.latency > 0 {
		time.Sleep(s.latency)
	}
	text := s.responseTextForRequest(body)
	// Minimal OpenAI Chat Completions response shape.
	resp := map[string]interface{}{
		"id":      fmt.Sprintf("chatcmpl_stub_%d", time.Now().UnixNano()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   "karo-stub",
		"choices": []map[string]interface{}{
			{
				"index":         0,
				"finish_reason": "stop",
				"message": map[string]interface{}{
					"role":    "assistant",
					"content": text,
				},
			},
		},
		"usage": map[string]interface{}{
			"prompt_tokens":     estimateTokens(body),
			"completion_tokens": estimateTokens([]byte(text)),
			"total_tokens":      estimateTokens(body) + estimateTokens([]byte(text)),
		},
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *StubServer) handleIdentity(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"provider": "karo-stub",
		"note":     "Stub model provider — set KARO_STUB_PROVIDER=0 in production.",
	})
}

// estimateTokens is a deliberately-rough word-count tokens estimator so
// the response usage fields look plausible without pulling in a real
// tokenizer.
func estimateTokens(b []byte) int {
	n := 0
	inWord := false
	for _, c := range b {
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			inWord = false
			continue
		}
		if !inWord {
			n++
			inWord = true
		}
	}
	return n
}
