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

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
)

func TestBuildUserPromptParts(t *testing.T) {
	scope := Scope{Phase: "Phase 2", Since: "HEAD", ChangedFiles: []string{"changed.go"}}
	prefix, rest := buildUserPromptParts(items("SPEC", 2), items("PLAN", 1), "INVENTORY-TEXT", scope)
	if !strings.Contains(prefix, "SPEC-001") || !strings.Contains(prefix, "PLAN-001") {
		t.Errorf("the prefix holds the spec and plan:\n%s", prefix)
	}
	for _, varying := range []string{"INVENTORY-TEXT", "changed.go", "SCOPE", "Produce the JSON report"} {
		if strings.Contains(prefix, varying) || !strings.Contains(rest, varying) {
			t.Errorf("%q changes between runs and belongs after the prefix", varying)
		}
	}
	if buildUserPrompt(items("SPEC", 2), items("PLAN", 1), "INVENTORY-TEXT", scope) != prefix+rest {
		t.Error("buildUserPrompt is the two parts joined")
	}
	// The prefix does not depend on the inventory or the changed files.
	other, _ := buildUserPromptParts(items("SPEC", 2), items("PLAN", 1), "OTHER", Scope{Phase: "Phase 2", Since: "main"})
	if other != prefix {
		t.Error("the prefix must stay the same when only code and scope change")
	}
}

func cacheRequest() Request {
	return Request{System: "SYS", User: "PREFIX|REST", MaxTokens: 10, Cache: true, CachePrefix: len("PREFIX|")}
}

func TestAnthropicParams_CacheMarkers(t *testing.T) {
	marked := func(r Request) map[string]any {
		params, err := anthropicParams("m", r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(params)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m
	}
	m := marked(cacheRequest())
	sys := m["system"].([]any)[0].(map[string]any)
	if sys["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Errorf("system = %v", sys)
	}
	content := m["messages"].([]any)[0].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("user content = %v", content)
	}
	first, second := content[0].(map[string]any), content[1].(map[string]any)
	if first["text"] != "PREFIX|" || first["cache_control"] == nil || second["text"] != "REST" || second["cache_control"] != nil {
		t.Errorf("user blocks = %v", content)
	}

	plain := cacheRequest()
	plain.Cache = false
	m = marked(plain)
	if strings.Contains(mustJSON(m), "cache_control") || len(m["messages"].([]any)[0].(map[string]any)["content"].([]any)) != 1 {
		t.Errorf("without Cache nothing is marked: %s", mustJSON(m))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestOpenRouter_CacheMarkersOnlyForAnthropicModels(t *testing.T) {
	var (
		mu     sync.Mutex
		bodies []map[string]any
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var b map[string]any
		_ = json.Unmarshal(raw, &b)
		mu.Lock()
		bodies = append(bodies, b)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"x","object":"chat.completion","created":0,"model":"m",`+
			`"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}],`+
			`"usage":{"prompt_tokens":3000,"completion_tokens":5,"total_tokens":3005,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":2900}}}`)
	}))
	t.Cleanup(srv.Close)
	orig := openRouterBaseURL
	openRouterBaseURL = srv.URL
	t.Cleanup(func() { openRouterBaseURL = orig })
	t.Setenv("OPENROUTER_API_KEY", "k")
	t.Setenv("OPENAI_API_KEY", "k")

	call := func(p Provider) map[string]any {
		t.Helper()
		resp, err := p.(Generator).Generate(context.Background(), cacheRequest())
		if err != nil {
			t.Fatal(err)
		}
		if resp.Usage.CacheWriteTokens != 2900 {
			t.Errorf("cache writes = %d, want 2900", resp.Usage.CacheWriteTokens)
		}
		mu.Lock()
		defer mu.Unlock()
		return bodies[len(bodies)-1]
	}

	claude, _ := newOpenRouterProvider("anthropic/claude-sonnet-5.5")
	b := call(claude)
	msgs := b["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	user := msgs[1].(map[string]any)["content"].([]any)
	if sys["text"] != "SYS" || sys["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Errorf("system = %v", msgs[0])
	}
	if len(user) != 2 || user[0].(map[string]any)["cache_control"] == nil || user[1].(map[string]any)["text"] != "REST" {
		t.Errorf("user = %v", user)
	}
	session, _ := b["session_id"].(string)
	if !strings.HasPrefix(session, "realitycheck-") {
		t.Errorf("session_id = %v", b["session_id"])
	}
	changed := cacheRequest()
	changed.User = "PREFIX|OTHER INVENTORY"
	if cacheSession("anthropic/claude-sonnet-5.5", changed) != session {
		t.Error("the session must not change when only the inventory does")
	}
	changed.User = "PREFIX2|REST"
	if cacheSession("anthropic/claude-sonnet-5.5", changed) == session {
		t.Error("another spec is another session")
	}

	// Models that cache on their own get the plain request.
	gpt, _ := newOpenRouterProvider("openai/gpt-6.1-sol")
	if s := mustJSON(call(gpt)); strings.Contains(s, "cache_control") || strings.Contains(s, "session_id") {
		t.Errorf("an OpenAI model through OpenRouter is not marked: %s", s)
	}
}

// recordingGen records every request and answers in turn.
type recordingGen struct {
	responses []string
	got       []Request
}

func (g *recordingGen) Complete(context.Context, string, string, int, float64) (string, error) {
	panic("Generate is used")
}

func (g *recordingGen) Generate(_ context.Context, req Request) (Response, error) {
	g.got = append(g.got, req)
	return Response{Text: g.responses[min(len(g.got), len(g.responses))-1]}, nil
}

func TestAnalyze_MarksOnlyTheMainAndRepairCalls(t *testing.T) {
	full := `{"drift":[],"violations":[],"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]}],` +
		`"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]}}`
	partial := `{"drift":[],"violations":[],"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]}],"plan":[]}}`
	completion := `{"spec":[],"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]}`
	run := func(cache bool, responses ...string) []Request {
		g := &recordingGen{responses: responses}
		orig := NewProvider
		NewProvider = func(string, string) (Provider, error) { return g, nil }
		t.Cleanup(func() { NewProvider = orig })
		if _, err := Analyze(context.Background(), items("SPEC", 1), items("PLAN", 1), testIndex(), loadGeneralProfile(t),
			Options{Model: "m", MaxTokens: 100, PromptCache: cache}); err != nil {
			t.Fatal(err)
		}
		return g.got
	}

	// A repair resends the same prompt start, so it is marked too.
	got := run(true, "not json", full)
	if len(got) != 2 {
		t.Fatalf("calls = %d", len(got))
	}
	for i, r := range got {
		if !r.Cache || r.CachePrefix <= 0 || !strings.Contains(r.User[:r.CachePrefix], "SPEC-001") || strings.Contains(r.User[:r.CachePrefix], "CODE INVENTORY") {
			t.Errorf("call %d: cache %v prefix %d", i+1, r.Cache, r.CachePrefix)
		}
	}
	if got[0].User[:got[0].CachePrefix] != got[1].User[:got[1].CachePrefix] {
		t.Error("the repair's prefix is the first call's")
	}

	// The coverage follow-up has its own prompt and is not marked.
	got = run(true, partial, completion)
	if len(got) != 2 || !got[0].Cache || got[1].Cache {
		t.Errorf("follow-up marked: %+v", got)
	}

	if got := run(false, full); got[0].Cache {
		t.Error("PromptCache off marks nothing")
	}
}

func TestAnthropicGenerate_SendsCacheMarkers(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Replace(anthropicOK, `"usage":{"input_tokens":1,"output_tokens":0}`,
			`"usage":{"input_tokens":1,"cache_creation_input_tokens":4000,"cache_read_input_tokens":0,"output_tokens":0}`, 1))
	}))
	t.Cleanup(srv.Close)
	p := &anthropicProvider{client: anthropic.NewClient(option.WithAPIKey("k"), option.WithBaseURL(srv.URL), option.WithMaxRetries(0)), model: "m"}
	resp, err := p.Generate(context.Background(), cacheRequest())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(mustJSON(body["system"]), "ephemeral") || !strings.Contains(mustJSON(body["messages"]), "ephemeral") {
		t.Errorf("request = %s", mustJSON(body))
	}
	if resp.Usage.CacheWriteTokens != 4000 || resp.Usage.InputTokens != 4001 {
		t.Errorf("usage = %+v", resp.Usage)
	}
}

func TestOpenAIParams_PromptCacheKey(t *testing.T) {
	key := func(req Request, keyCache bool) string {
		t.Helper()
		params, err := openaiParams("gpt-x", req, false, keyCache)
		if err != nil {
			t.Fatal(err)
		}
		v, _ := mustJSONMap(t, params)["prompt_cache_key"].(string)
		return v
	}
	got := key(cacheRequest(), true)
	if got != cacheSession("gpt-x", cacheRequest()) || !strings.HasPrefix(got, "realitycheck-") {
		t.Errorf("prompt_cache_key = %q", got)
	}
	plain := cacheRequest()
	plain.Cache = false
	if key(plain, true) != "" || key(cacheRequest(), false) != "" {
		t.Error("only a cache request to OpenAI names a key")
	}
}

func mustJSONMap(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
