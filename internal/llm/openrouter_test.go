package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// openRouterServer stands in for OpenRouter: it records each request and
// answers with status and body.
type openRouterServer struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []map[string]any
}

func startOpenRouter(t *testing.T, status int, body string) (*openRouterServer, Provider) {
	t.Helper()
	rec := &openRouterServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		rec.mu.Lock()
		rec.requests = append(rec.requests, r)
		rec.bodies = append(rec.bodies, b)
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	orig := openRouterBaseURL
	openRouterBaseURL = srv.URL
	t.Cleanup(func() { openRouterBaseURL = orig })
	t.Setenv("OPENROUTER_API_KEY", "or-key")
	p, err := newOpenRouterProvider("anthropic/claude-sonnet-5.5")
	if err != nil {
		t.Fatal(err)
	}
	// The tests answer 200 or 400, which the SDK never retries, so request
	// counts are exact.
	return rec, p
}

func (s *openRouterServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func TestOpenRouter_RequestShape(t *testing.T) {
	rec, p := startOpenRouter(t, http.StatusOK, openaiOK)
	resp, err := p.(Generator).Generate(context.Background(),
		Request{System: "s", User: "u", MaxTokens: 123, Temperature: 0.2, Schema: reportSchema})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if resp.Text != "{}" {
		t.Errorf("text = %q", resp.Text)
	}
	r, b := rec.requests[0], rec.bodies[0]
	if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer or-key" {
		t.Errorf("request %s with auth %q", r.URL.Path, r.Header.Get("Authorization"))
	}
	if r.Header.Get("X-OpenRouter-Title") != "RealityCheck" {
		t.Errorf("attribution header = %q", r.Header.Get("X-OpenRouter-Title"))
	}
	if b["model"] != "anthropic/claude-sonnet-5.5" || b["max_completion_tokens"] != float64(123) || b["temperature"] != 0.2 {
		t.Errorf("body = %v", b)
	}
	if rf, _ := b["response_format"].(map[string]any); rf["type"] != "json_schema" {
		t.Errorf("response_format = %v", b["response_format"])
	}
}

func TestOpenRouter_MissingKey(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	if _, err := newOpenRouterProvider("m"); err == nil || !strings.Contains(err.Error(), "OPENROUTER_API_KEY") {
		t.Errorf("err = %v", err)
	}
}

func TestOpenRouter_InBandErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want string
	}{
		"top-level error": {
			`{"error":{"code":502,"message":"upstream provider down"},"choices":[]}`,
			"openrouter: model error (code 502): upstream provider down",
		},
		"choice error": {
			`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"finish_reason":"error",` +
				`"message":{"role":"assistant","content":"{\"partial\":"},"error":{"code":"server_error","message":"stream reset"}}]}`,
			"openrouter: model error (code server_error): stream reset",
		},
		"finish_reason error": {
			`{"id":"x","object":"chat.completion","created":0,"model":"m","choices":[{"index":0,"finish_reason":"error",` +
				`"message":{"role":"assistant","content":"{\"partial\":"}}]}`,
			`generation failed (finish_reason "error")`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, p := startOpenRouter(t, http.StatusOK, tc.body)
			_, err := p.(Generator).Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestOpenRouter_HTTPErrorWithNumericCode(t *testing.T) {
	// OpenRouter's error code is a number, unlike OpenAI's string codes.
	rec, p := startOpenRouter(t, http.StatusBadRequest,
		`{"error":{"message":"Expected temperature to be at most 2, received 3","code":400,"metadata":{"provider_name":null}}}`)
	_, err := p.(Generator).Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10, Temperature: 3})
	if err == nil || !strings.Contains(err.Error(), "at most 2") || !strings.HasPrefix(err.Error(), "openrouter: ") {
		t.Errorf("err = %v", err)
	}
	if rec.count() != 1 {
		t.Errorf("requests = %d; an out-of-range temperature must not be retried", rec.count())
	}
}

func TestInBandError_NormalResponses(t *testing.T) {
	for _, raw := range []string{"", openaiOK, `{"error":null,"choices":[{"finish_reason":"length"}]}`, "not json"} {
		if err := inBandError(raw); err != nil {
			t.Errorf("inBandError(%.40q) = %v", raw, err)
		}
	}
}

func TestOpenRouter_ReportsUsageAndCost(t *testing.T) {
	body := `{"id":"x","object":"chat.completion","created":0,"model":"m",` +
		`"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}],` +
		`"usage":{"prompt_tokens":1200,"completion_tokens":300,"total_tokens":1500,"cost":0.0042,` +
		`"prompt_tokens_details":{"cached_tokens":1024}}}`
	_, p := startOpenRouter(t, http.StatusOK, body)
	resp, err := p.(Generator).Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10})
	if err != nil {
		t.Fatal(err)
	}
	if u := resp.Usage; u.InputTokens != 1200 || u.CacheReadTokens != 1024 || u.OutputTokens != 300 || !u.CostKnown || u.CostUSD != 0.0042 {
		t.Errorf("usage = %+v", u)
	}
	if _, known := reportedCost(openaiOK); known {
		t.Error("a response without usage.cost has no known cost")
	}
}
