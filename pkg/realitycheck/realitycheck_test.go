package realitycheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dshills/realitycheck/internal/llm"
)

// recordingGenerator captures the request Check sends and returns a fixed
// response.
type recordingGenerator struct {
	response llm.Response
	err      error
	got      []llm.Request
}

func (g *recordingGenerator) Complete(context.Context, string, string, int, float64) (string, error) {
	return "", fmt.Errorf("Complete must not be called")
}

func (g *recordingGenerator) Generate(_ context.Context, req llm.Request) (llm.Response, error) {
	g.got = append(g.got, req)
	return g.response, g.err
}

func install(t *testing.T, g *recordingGenerator) {
	t.Helper()
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return g, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
}

const completeResponse = `{"drift":[],"violations":[],"coverage":{
  "spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[],"notes":""}],
  "plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[],"notes":""}]}}`

func baseOptions(t *testing.T) CheckOptions {
	return CheckOptions{
		SpecText: "- The store must support Get.\n",
		PlanText: "1. Implement Get.\n",
		CodeRoot: t.TempDir(),
		Offline:  true,
	}
}

func TestDefaultCheckOptions_MatchesCLI(t *testing.T) {
	if got := DefaultCheckOptions().MaxTokens; got != llm.DefaultMaxTokens {
		t.Errorf("MaxTokens = %d, want %d", got, llm.DefaultMaxTokens)
	}
	if got := DefaultCheckOptions().Timeout; got != llm.DefaultTimeout {
		t.Errorf("Timeout = %s, want %s", got, llm.DefaultTimeout)
	}
}

func TestCheck_Timeout(t *testing.T) {
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return hanging{}, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	opts := baseOptions(t)
	opts.Timeout = 30 * time.Millisecond
	_, err := Check(context.Background(), opts)
	if !isKind(err, ErrorProvider) || !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v, want a provider error wrapping ErrTimeout", err)
	}
	opts.Timeout = -1
	if _, err := Check(context.Background(), opts); !isKind(err, ErrorInput) {
		t.Errorf("negative timeout: %v", err)
	}
}

type hanging struct{}

func (hanging) Complete(ctx context.Context, _, _ string, _ int, _ float64) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestCheck_DefaultsAndStructuredOutput(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)

	res, err := Check(context.Background(), baseOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(g.got) != 1 {
		t.Fatalf("calls = %d, want 1", len(g.got))
	}
	req := g.got[0]
	if req.MaxTokens != llm.DefaultMaxTokens {
		t.Errorf("MaxTokens = %d, want default %d", req.MaxTokens, llm.DefaultMaxTokens)
	}
	if req.Schema == nil {
		t.Error("structured output should be on by default")
	}
	r := res.Report
	if r.Summary.Verdict != "ALIGNED" || !r.Meta.CoverageComplete || r.Meta.Model != DefaultModelForProvider("anthropic") {
		t.Errorf("report summary/meta = %+v / %+v", r.Summary, r.Meta)
	}
}

func TestCheck_DisableStructuredOutput(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)
	opts.DisableStructuredOutput = true

	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if g.got[0].Schema != nil {
		t.Error("DisableStructuredOutput should send no schema")
	}
}

func TestCheck_ErrorKinds(t *testing.T) {
	tests := []struct {
		name string
		gen  *recordingGenerator
		opts func(*CheckOptions)
		want ErrorKind
	}{
		{"missing spec", nil, func(o *CheckOptions) { o.SpecText = "" }, ErrorInput},
		{"spec path and text", nil, func(o *CheckOptions) { o.SpecPath = "x.md" }, ErrorInput},
		{"bad provider", nil, func(o *CheckOptions) { o.Provider = "nope" }, ErrorInput},
		{"bad compare provider", nil, func(o *CheckOptions) { o.Compare = []string{"nope:m"} }, ErrorInput},
		{"compare names the run itself", nil, func(o *CheckOptions) { o.Provider, o.Model, o.Compare = "anthropic", "m", []string{"claude:m"} }, ErrorInput},
		{"compare key missing", nil, func(o *CheckOptions) {
			o.Offline = false
			o.Compare = []string{"openai:x"}
			t.Setenv("ANTHROPIC_API_KEY", "k")
			t.Setenv("OPENAI_API_KEY", "")
		}, ErrorProvider},
		{"provider failure", &recordingGenerator{err: fmt.Errorf("boom")}, nil, ErrorProvider},
		{"truncated", &recordingGenerator{response: llm.Response{Text: `{"drift":[`, Truncated: true}}, nil, ErrorProvider},
		{"invalid output", &recordingGenerator{response: llm.Response{Text: "not json"}}, nil, ErrorModelOutput},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.gen != nil {
				install(t, tc.gen)
			}
			opts := baseOptions(t)
			if tc.opts != nil {
				tc.opts(&opts)
			}
			_, err := Check(context.Background(), opts)
			var appErr *Error
			if !errors.As(err, &appErr) {
				t.Fatalf("err = %v, want *Error", err)
			}
			if appErr.Kind != tc.want {
				t.Errorf("kind = %s, want %s (%v)", appErr.Kind, tc.want, err)
			}
		})
	}
}

func TestCheck_TruncatedErrorWrapsSentinel(t *testing.T) {
	install(t, &recordingGenerator{response: llm.Response{Text: `{"drift":[`, Truncated: true}})
	_, err := Check(context.Background(), baseOptions(t))
	if !errors.Is(err, llm.ErrResponseTruncated) || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("err = %v, want it to wrap llm.ErrResponseTruncated", err)
	}
}

func TestFilterReportBySeverity_DoesNotMutateInput(t *testing.T) {
	report := &Report{Drift: []DriftFinding{{ID: "DRIFT-001", Severity: "INFO"}, {ID: "DRIFT-002", Severity: "CRITICAL"}}}
	filtered := FilterReportBySeverity(report, "warn")
	if len(filtered.Drift) != 1 || filtered.Drift[0].ID != "DRIFT-002" {
		t.Errorf("filtered = %+v", filtered.Drift)
	}
	if len(report.Drift) != 2 {
		t.Error("input report was mutated")
	}
}

func TestCheck_ReportsInputNamesNotTempPaths(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)
	opts.SpecName = "specs/SPEC.md"

	res, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.Input.SpecFile != "specs/SPEC.md" || res.Report.Input.PlanFile != "PLAN.md" {
		t.Errorf("input = %+v, want caller name and PLAN.md fallback", res.Report.Input)
	}
}

func TestCheck_NormalizesProvider(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	var gotProvider, gotModel string
	orig := llm.NewProvider
	llm.NewProvider = func(p, m string) (llm.Provider, error) { gotProvider, gotModel = p, m; return g, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	opts := baseOptions(t)
	opts.Provider = " OpenAI "

	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if gotProvider != "openai" || gotModel != DefaultModelForProvider("openai") {
		t.Errorf("provider/model = %q/%q, want openai/%s", gotProvider, gotModel, DefaultModelForProvider("openai"))
	}
	if APIKeyEnvVar(" openai ") != "OPENAI_API_KEY" {
		t.Error("APIKeyEnvVar should normalize")
	}
}

func TestCheck_HonorsZeroTemperature(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)
	opts.Temperature = 0

	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if g.got[0].Temperature != 0 {
		t.Errorf("temperature = %v, want explicit 0", g.got[0].Temperature)
	}
	if DefaultCheckOptions().Temperature != 0.2 {
		t.Error("DefaultCheckOptions should still default to 0.2")
	}
}

func TestVerdictMeetsThreshold(t *testing.T) {
	tests := []struct {
		actual    Verdict
		threshold string
		want      bool
	}{
		{"VIOLATION", "drift_detected", true},
		{"PARTIALLY_ALIGNED", "DRIFT_DETECTED", false},
		{"ALIGNED", "ALIGNED", true},
		{"VIOLATION", "DRIFTED", false}, // misspelled threshold
		{"VIOLATION", "", false},
		{"BOGUS", "ALIGNED", false}, // unknown actual
		{"BOGUS", "NOPE", false},
	}
	for _, tc := range tests {
		if got := VerdictMeetsThreshold(tc.actual, tc.threshold); got != tc.want {
			t.Errorf("VerdictMeetsThreshold(%q, %q) = %v, want %v", tc.actual, tc.threshold, got, tc.want)
		}
	}
}

func TestProviderAliases(t *testing.T) {
	if !IsSupportedProvider("gemini") || !IsSupportedProvider(" Claude ") || IsSupportedProvider("vertex") {
		t.Error("IsSupportedProvider should accept aliases and reject unknown names")
	}
	if APIKeyEnvVar("gemini") != "GOOGLE_API_KEY" || DefaultModelForProvider("claude") != DefaultModelForProvider("anthropic") {
		t.Error("lookups should resolve aliases")
	}
}

func TestCheck_GeminiAliasWithGeminiKey(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "k")
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	var gotProvider string
	orig := llm.NewProvider
	llm.NewProvider = func(p, _ string) (llm.Provider, error) { gotProvider = p; return g, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	opts := baseOptions(t)
	opts.Offline = false // exercise the API key pre-flight
	opts.Provider = "Gemini"

	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatalf("gemini alias with GEMINI_API_KEY should pass pre-flight: %v", err)
	}
	if gotProvider != "google" {
		t.Errorf("provider = %q, want google", gotProvider)
	}
}

func TestCheck_AllItemsOption(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)
	opts.SpecText = "Background prose.\n\n- The store must support Get.\n"

	res, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.Coverage.Spec) != 1 {
		t.Errorf("default: spec entries = %d, want 1 (prose is context)", len(res.Report.Coverage.Spec))
	}

	opts.AllItems = true
	res, err = Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.Coverage.Spec) != 2 {
		t.Errorf("AllItems: spec entries = %d, want 2", len(res.Report.Coverage.Spec))
	}
}

func TestCheck_InventoryOptions(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "store.go"), []byte("package s\nfunc Get() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := `{"drift":[],"violations":[],"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}],"notes":""}],"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[],"notes":""}]}}`
	for _, tc := range []struct {
		ignore []string
		want   Confidence
	}{
		{nil, "HIGH"},
		{[]string{"store.go"}, "LOW"},
	} {
		install(t, &recordingGenerator{response: llm.Response{Text: resp}})
		opts := baseOptions(t)
		opts.CodeRoot = root
		opts.IgnorePatterns = tc.ignore

		res, err := Check(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Report.Coverage.Spec[0].Evidence[0].Confidence; got != tc.want {
			t.Errorf("ignore=%v: confidence = %s, want %s", tc.ignore, got, tc.want)
		}
	}
}

func TestCheck_CacheDirIsOptIn(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)

	// Without CacheDir, every run calls the provider.
	for i := 0; i < 2; i++ {
		if _, err := Check(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.got) != 2 {
		t.Fatalf("provider calls without CacheDir = %d, want 2", len(g.got))
	}

	opts.CacheDir = filepath.Join(t.TempDir(), "cache")
	first, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.got) != 3 {
		t.Errorf("provider calls with CacheDir = %d, want 3 (one more)", len(g.got))
	}
	if first.Report.Meta.Cached || !second.Report.Meta.Cached {
		t.Errorf("cached: first=%v second=%v", first.Report.Meta.Cached, second.Report.Meta.Cached)
	}
}

func TestCheck_PhaseAndSince(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: `{"drift":[],"violations":[],"coverage":{` +
		`"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]}],` +
		`"plan":[{"id":"PLAN-002","status":"IMPLEMENTED","evidence":[]}]}}`}}
	install(t, g)
	opts := baseOptions(t)
	opts.PlanText = "## Phase 1\n\n1. Implement Get.\n\n## Phase 2\n\n1. Implement Set.\n"
	opts.Phase = "2"
	res, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.Input.Phase != "Phase 2" || len(res.Report.Coverage.Plan) != 1 || res.Report.Coverage.Plan[0].ID != "PLAN-002" {
		t.Errorf("phase=%q plan=%+v", res.Report.Input.Phase, res.Report.Coverage.Plan)
	}

	opts.Phase, opts.Since = "", "HEAD" // CodeRoot is a temp dir, not a git work tree
	var appErr *Error
	if _, err := Check(context.Background(), opts); !errors.As(err, &appErr) || appErr.Kind != ErrorInput {
		t.Errorf("Since outside git: err = %v, want an input error", err)
	}
}

func TestCheck_DocCommentsInInventory(t *testing.T) {
	for _, exclude := range []bool{false, true} {
		g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
		install(t, g)
		opts := baseOptions(t)
		src := "package x\n\nimport \"net/http\"\n\n// Handle serves the home page.\nfunc Handle(w http.ResponseWriter, r *http.Request) {}\n"
		if err := os.WriteFile(filepath.Join(opts.CodeRoot, "x.go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		opts.ExcludeDocComments = exclude
		if _, err := Check(context.Background(), opts); err != nil {
			t.Fatal(err)
		}
		prompt := g.got[0].User
		if !strings.Contains(prompt, "imports: net/http") {
			t.Errorf("exclude=%v: imports missing from the inventory", exclude)
		}
		if hasDoc := strings.Contains(prompt, "// Handle serves the home page."); hasDoc == exclude {
			t.Errorf("exclude=%v: doc comment in prompt = %v", exclude, hasDoc)
		}
	}
}

func TestCheck_HistoryAndBaselineAreOptIn(t *testing.T) {
	const driftResponse = `{"violations":[],"coverage":{
  "spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[],"notes":""}],
  "plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[],"notes":""}]},
  "drift":[{"id":"DRIFT-001","severity":"WARN","description":"Set writes.","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}],
    "why_unjustified":"read-only","impact":"writes","recommendation":"remove"}]}`
	g := &recordingGenerator{response: llm.Response{Text: driftResponse}}
	install(t, g)
	opts := baseOptions(t)
	if err := os.WriteFile(filepath.Join(opts.CodeRoot, "store.go"), []byte("package store\n\nfunc Set() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.Delta != nil || len(res.Report.Drift) != 1 || res.Report.Drift[0].Fingerprint == "" {
		t.Fatalf("without HistoryDir: delta %+v, drift %+v", res.Report.Delta, res.Report.Drift)
	}

	opts.HistoryDir = t.TempDir()
	for i, want := range []string{DeltaNew, DeltaPersisting} {
		res, err := Check(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if res.Report.Delta == nil || res.Report.Drift[0].Delta != want {
			t.Errorf("run %d: delta %+v, finding delta %q, want %q", i+1, res.Report.Delta, res.Report.Drift[0].Delta, want)
		}
	}

	opts.BaselinePath = filepath.Join(t.TempDir(), "baseline.json")
	if _, err := Check(context.Background(), opts); !isKind(err, ErrorInput) {
		t.Errorf("a missing baseline file is an input error, got %v", err)
	}
	bl := fmt.Sprintf(`{"version":1,"accepted":[{"fingerprint":%q,"kind":"drift","locations":["store.go:Set"]}]}`, res.Report.Drift[0].Fingerprint)
	if err := os.WriteFile(opts.BaselinePath, []byte(bl), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = Check(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.Drift) != 0 || res.Report.Meta.FindingsBaselined != 1 || res.Report.Summary.Score != 100 {
		t.Errorf("baselined: drift %d, baselined %d, score %d", len(res.Report.Drift), res.Report.Meta.FindingsBaselined, res.Report.Summary.Score)
	}
}

func isKind(err error, kind ErrorKind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == kind
}

func TestCheck_PromptCacheOnByDefault(t *testing.T) {
	g := &recordingGenerator{response: llm.Response{Text: completeResponse}}
	install(t, g)
	opts := baseOptions(t)
	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	opts.DisablePromptCache = true
	if _, err := Check(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if len(g.got) != 2 {
		t.Fatalf("requests = %d, want 2", len(g.got))
	}
	if !g.got[0].Cache || g.got[0].CachePrefix == 0 || g.got[1].Cache {
		t.Errorf("cache flags: %+v / %+v", g.got[0].Cache, g.got[1].Cache)
	}
}
