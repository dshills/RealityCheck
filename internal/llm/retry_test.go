package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	anthropic "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"google.golang.org/genai"

	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/profile"
)

// fastRetries shortens the backoff so tests do not wait.
func fastRetries(t *testing.T) {
	t.Helper()
	orig := retryBase
	retryBase = time.Millisecond
	t.Cleanup(func() { retryBase = orig })
}

// step is one scripted answer; hangup closes the connection unanswered.
type step struct {
	status int
	header map[string]string
	ctype  string
	body   string
	hangup bool
}

// scripted serves the steps in order, repeating the last, and counts
// requests.
func scriptedServer(t *testing.T, steps ...step) (url string, count func() int) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		i := int(n.Add(1)) - 1
		s := steps[min(i, len(steps)-1)]
		if s.hangup {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		for k, v := range s.header {
			w.Header().Set(k, v)
		}
		ctype := s.ctype
		if ctype == "" {
			ctype = "application/json"
		}
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(s.status)
		_, _ = io.WriteString(w, s.body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() int { return int(n.Load()) }
}

func openRouterAt(t *testing.T, url string) Provider {
	t.Helper()
	orig := openRouterBaseURL
	openRouterBaseURL = url
	t.Cleanup(func() { openRouterBaseURL = orig })
	t.Setenv("OPENROUTER_API_KEY", "k")
	p, err := newOpenRouterProvider("m")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func anthropicAt(url string) Provider {
	return &anthropicProvider{client: anthropic.NewClient(option.WithAPIKey("k"), option.WithBaseURL(url), option.WithMaxRetries(0)), model: "m"}
}

const openRouterCost = `{"id":"x","object":"chat.completion","created":0,"model":"m",
"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}],
"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12,"cost":0.5}}`

func TestRetry_Providers(t *testing.T) {
	fastRetries(t)
	ok := step{status: 200, body: openRouterCost}
	overloaded := step{status: 200, ctype: "text/event-stream", body: "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"Overloaded\"}}\n\n"}
	anthropicOKStep := step{status: 200, ctype: "text/event-stream", body: anthropicOK}
	for _, tc := range []struct {
		name      string
		anthropic bool
		steps     []step
		requests  int
		wantErr   bool
		costKnown bool
	}{
		{name: "429 then ok", steps: []step{{status: 429, header: map[string]string{"Retry-After-Ms": "5"}, body: `{"error":{"message":"slow down"}}`}, ok}, requests: 2, costKnown: true},
		{name: "Retry-After beyond the cap is not waited for", steps: []step{{status: 429, header: map[string]string{"Retry-After": "3600"}, body: `{}`}}, requests: 1, wantErr: true},
		{name: "503 three times", steps: []step{{status: 503, body: `{}`}}, requests: 3, wantErr: true},
		{name: "400 is final", steps: []step{{status: 400, body: `{"error":{"message":"bad"}}`}}, requests: 1, wantErr: true},
		{name: "server says do not retry", steps: []step{{status: 500, header: map[string]string{"x-should-retry": "false"}, body: `{}`}}, requests: 1, wantErr: true},
		{name: "in-flight budget", steps: []step{{status: 402, body: `{"error":{"message":"in_flight_budget_exhausted","code":402}}`}, ok}, requests: 2, costKnown: true},
		{name: "payment required is final", steps: []step{{status: 402, body: `{"error":{"message":"insufficient credits","code":402}}`}}, requests: 1, wantErr: true},
		{name: "in-band 502 then ok", steps: []step{{status: 200, body: `{"error":{"message":"upstream","code":502}}`}, ok}, requests: 2},
		{name: "in-band client error is final", steps: []step{{status: 200, body: `{"error":{"message":"bad","code":"invalid_prompt"}}`}}, requests: 1, wantErr: true},
		{name: "dropped connection", steps: []step{{hangup: true}, ok}, requests: 2, costKnown: false},
		{name: "anthropic 529", anthropic: true, steps: []step{{status: 529, body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}, anthropicOKStep}, requests: 2},
		{name: "anthropic overload mid-stream", anthropic: true, steps: []step{overloaded, anthropicOKStep}, requests: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, count := scriptedServer(t, tc.steps...)
			var p Provider
			if tc.anthropic {
				p = anthropicAt(url)
			} else {
				p = openRouterAt(t, url)
			}
			var warnings []string
			m := &meter{p: p, warnf: func(f string, a ...any) { warnings = append(warnings, fmt.Sprintf(f, a...)) }}
			_, err := m.Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if count() != tc.requests {
				t.Errorf("requests = %d, want %d", count(), tc.requests)
			}
			u := m.usage()
			if u.Calls != 1 || u.Retries != tc.requests-1 || len(warnings) != tc.requests-1 {
				t.Errorf("calls %d, retries %d, warnings %q", u.Calls, u.Retries, warnings)
			}
			if !tc.wantErr && !tc.anthropic && (u.CostUSD != nil) != tc.costKnown {
				t.Errorf("cost known = %v, want %v (a rejected request is not charged; a dropped one may be)", u.CostUSD != nil, tc.costKnown)
			}
		})
	}
}

func TestTransient_Classification(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("google: generate content: %w", genai.APIError{Code: 503}), true},
		{fmt.Errorf("google: generate content: %w", genai.APIError{Code: 429}), true},
		{fmt.Errorf("google: generate content: %w", genai.APIError{Code: 400}), false},
		{fmt.Errorf("x: %w", io.ErrUnexpectedEOF), true},
		{errors.New("anthropic: messages stream: received error while streaming: {\"error\":{\"type\":\"invalid_request_error\"}}"), false},
		{ErrResponseTruncated, false},
		{errors.New("llm: create provider: no key"), false},
	} {
		if got, _, _ := transient(ctx, tc.err); got != tc.want {
			t.Errorf("transient(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, _, _ := transient(canceled, genai.APIError{Code: 503}); got {
		t.Error("nothing is retried once the context is done")
	}

	h := http.Header{}
	h.Set("Retry-After", "7")
	if retryAfter(h) != 7*time.Second {
		t.Errorf("Retry-After seconds: %s", retryAfter(h))
	}
	h.Set("Retry-After-Ms", "250")
	if retryAfter(h) != 250*time.Millisecond {
		t.Errorf("Retry-After-Ms wins: %s", retryAfter(h))
	}
	if d := backoff(1, 0); d < 1500*time.Millisecond || d > 2500*time.Millisecond {
		t.Errorf("first backoff %s, want about 2s", d)
	}
	if backoff(7, 0) != maxRetryWait {
		t.Error("the computed backoff is capped")
	}
	if backoff(1, 50*time.Second) != 50*time.Second {
		t.Error("Retry-After is never shortened")
	}
}

func TestRetry_StopsAtDeadline(t *testing.T) {
	url, count := scriptedServer(t, step{status: 503, body: `{}`})
	p := openRouterAt(t, url)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, err := (&meter{p: p}).Generate(ctx, Request{System: "s", User: "u", MaxTokens: 10})
	if err == nil || count() != 1 || time.Since(start) > 500*time.Millisecond {
		t.Errorf("a wait past the deadline is not started: err %v, requests %d, took %s", err, count(), time.Since(start))
	}
}

// blockingProvider never answers before ctx is done.
type blockingProvider struct{}

func (blockingProvider) Complete(ctx context.Context, _, _ string, _ int, _ float64) (string, error) {
	<-ctx.Done()
	return "", fmt.Errorf("blocked: %w", ctx.Err())
}

func TestAnalyze_Timeout(t *testing.T) {
	orig := NewProvider
	NewProvider = func(string, string) (Provider, error) { return blockingProvider{}, nil }
	t.Cleanup(func() { NewProvider = orig })
	prof, err := profile.Load("general")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Analyze(context.Background(), nil, nil, codeindex.Index{}, prof, Options{MaxTokens: 10, Timeout: 20 * time.Millisecond})
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), "20ms") {
		t.Errorf("err = %v, want ErrTimeout naming the limit", err)
	}

	// The caller's own cancellation is not reported as the timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = Analyze(ctx, nil, nil, codeindex.Index{}, prof, Options{MaxTokens: 10, Timeout: time.Hour})
	if err == nil || errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want the caller's deadline", err)
	}
}

func TestRetry_CancelDuringWaitKeepsBothErrors(t *testing.T) {
	url, _ := scriptedServer(t, step{status: 503, body: `{}`})
	p := openRouterAt(t, url)
	ctx, cancel := context.WithCancel(context.Background())
	orig := sleep
	sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
	t.Cleanup(func() { sleep = orig })
	_, err := (&meter{p: p}).Generate(ctx, Request{System: "s", User: "u", MaxTokens: 10})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "503") {
		t.Errorf("err = %v, want the provider error and the cancellation", err)
	}
}

func TestRateLimitReset(t *testing.T) {
	in := func(d time.Duration) int64 { return time.Now().Add(d).UnixMilli() }
	body := func(ms int64) string {
		return fmt.Sprintf(`{"message":"Rate limit exceeded","code":429,"metadata":{"headers":{"X-RateLimit-Limit":"20","X-RateLimit-Remaining":"0","X-RateLimit-Reset":"%d"}}}`, ms)
	}
	near := func(got, want time.Duration) bool { return got > want-time.Second && got <= want }
	for _, tc := range []struct {
		name   string
		header http.Header
		body   string
		want   time.Duration // 0: none; otherwise an upper bound within a second
	}{
		{name: "error object from the SDK", body: body(in(10 * time.Second)), want: 10*time.Second + resetPad},
		{name: "whole response body", body: `{"error":` + body(in(10*time.Second)) + `}`, want: 10*time.Second + resetPad},
		{name: "number, not string", body: fmt.Sprintf(`{"metadata":{"headers":{"x-ratelimit-reset":%d}}}`, in(5*time.Second)), want: 5*time.Second + resetPad},
		{name: "response header", header: http.Header{"X-Ratelimit-Reset": {fmt.Sprint(in(8 * time.Second))}}, want: 8*time.Second + resetPad},
		{name: "seconds since the epoch", body: fmt.Sprintf(`{"metadata":{"headers":{"X-RateLimit-Reset":"%d"}}}`, time.Now().Add(20*time.Second).Unix()), want: 20*time.Second + resetPad},
		{name: "the pad stops at the cap", body: body(in(maxRetryWait - 200*time.Millisecond)), want: maxRetryWait},
		{name: "past", body: body(in(-5 * time.Second))},
		{name: "small number is ambiguous", body: `{"metadata":{"headers":{"X-RateLimit-Reset":"30"}}}`},
		{name: "not a number", body: `{"metadata":{"headers":{"X-RateLimit-Reset":"soon"}}}`},
		{name: "no metadata", body: `{"message":"slow down"}`},
		{name: "not JSON", body: `<html>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := tc.header
			if h == nil {
				h = http.Header{}
			}
			got := rateLimitReset(h, tc.body)
			if tc.want == 0 {
				if got != 0 {
					t.Errorf("got %s, want 0", got)
				}
				return
			}
			if !near(got, tc.want) {
				t.Errorf("got %s, want about %s", got, tc.want)
			}
		})
	}
	if got := rateLimitReset(http.Header{}, body(in(2*maxRetryWait))); got <= maxRetryWait {
		t.Errorf("a reset beyond the cap must be reported as is so the call gives up, got %s", got)
	}
}

func TestRetry_OpenRouterRateLimitResetInBody(t *testing.T) {
	var waits []time.Duration
	orig := sleep
	sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	t.Cleanup(func() { sleep = orig })
	limited := func(d time.Duration) step {
		return step{status: 429, body: fmt.Sprintf(`{"error":{"message":"Rate limit exceeded: new-account-rpm","code":429,"metadata":{"headers":{"X-RateLimit-Limit":"20","X-RateLimit-Remaining":"0","X-RateLimit-Reset":"%d"},"limit_source":"openrouter_new_account"}}}`, time.Now().Add(d).UnixMilli())}
	}

	url, count := scriptedServer(t, limited(30*time.Second), step{status: 200, body: openRouterCost})
	m := &meter{p: openRouterAt(t, url), warnf: func(string, ...any) {}}
	if _, err := m.Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10}); err != nil {
		t.Fatal(err)
	}
	if count() != 2 || len(waits) != 1 {
		t.Fatalf("requests %d, waits %v", count(), waits)
	}
	if waits[0] < 29*time.Second || waits[0] > 30*time.Second+resetPad {
		t.Errorf("waited %s, want until the reset (about 31s), not the 2s backoff", waits[0])
	}

	waits = nil
	withRetryHeader := limited(30 * time.Second)
	withRetryHeader.header = map[string]string{"x-should-retry": "true"}
	url, count = scriptedServer(t, withRetryHeader, step{status: 200, body: openRouterCost})
	m = &meter{p: openRouterAt(t, url), warnf: func(string, ...any) {}}
	if _, err := m.Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10}); err != nil {
		t.Fatal(err)
	}
	if count() != 2 || len(waits) != 1 || waits[0] < 29*time.Second {
		t.Errorf("x-should-retry: true must still wait for the reset: requests %d, waits %v", count(), waits)
	}

	waits = nil
	url, count = scriptedServer(t, limited(5*time.Minute))
	m = &meter{p: openRouterAt(t, url), warnf: func(string, ...any) {}}
	if _, err := m.Generate(context.Background(), Request{System: "s", User: "u", MaxTokens: 10}); err == nil {
		t.Fatal("a reset beyond the cap should fail at once")
	}
	if count() != 1 || len(waits) != 0 {
		t.Errorf("requests %d, waits %v; want one request and no wait", count(), waits)
	}
}
