//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dshills/realitycheck/internal/findings"
	"github.com/dshills/realitycheck/internal/llm"
	"github.com/dshills/realitycheck/internal/schema"
)

// alignedMockResponse is the canned response for the aligned fixture.
const alignedMockResponse = `{
  "coverage": {
    "spec": [
      {"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]},
      {"id":"SPEC-002","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}]},
      {"id":"SPEC-003","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Delete","confidence":"HIGH"}]}
    ],
    "plan": [
      {"id":"PLAN-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]},
      {"id":"PLAN-002","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}]},
      {"id":"PLAN-003","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Delete","confidence":"HIGH"}]}
    ]
  },
  "drift": [],
  "violations": []
}`

// driftMockResponse is the canned response for the drift fixture.
const driftMockResponse = `{
  "coverage": {
    "spec": [
      {"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]},
      {"id":"SPEC-002","status":"IMPLEMENTED","evidence":[]}
    ],
    "plan": [
      {"id":"PLAN-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]}
    ]
  },
  "drift": [
    {"id":"DRIFT-001","severity":"CRITICAL","description":"Unauthorized write endpoint","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}],"why_unjustified":"Spec forbids writes","impact":"Spec violation","recommendation":"Remove Set"}
  ],
  "violations": []
}`

// mockMultiProvider returns successive responses from a list.
type mockMultiProvider struct {
	responses []string
	idx       int
}

func (m *mockMultiProvider) Complete(ctx context.Context, system, user string, maxTokens int, temp float64) (string, error) {
	if m.idx >= len(m.responses) {
		return "", fmt.Errorf("mock: no more responses")
	}
	r := m.responses[m.idx]
	m.idx++
	return r, nil
}

// errorProvider always returns an error from Complete.
type errorProvider struct{}

func (e *errorProvider) Complete(ctx context.Context, system, user string, maxTokens int, temp float64) (string, error) {
	return "", fmt.Errorf("simulated API error")
}

func injectMock(t *testing.T, responses []string) {
	t.Helper()
	orig := llm.NewProvider
	llm.NewProvider = func(provider, model string) (llm.Provider, error) {
		return &mockMultiProvider{responses: responses}, nil
	}
	t.Cleanup(func() { llm.NewProvider = orig })
}

func injectErrProvider(t *testing.T) {
	t.Helper()
	orig := llm.NewProvider
	llm.NewProvider = func(provider, model string) (llm.Provider, error) {
		return &errorProvider{}, nil
	}
	t.Cleanup(func() { llm.NewProvider = orig })
}

// baseFlags returns a checkFlags suitable for testing a given fixture.
func baseFlags(t *testing.T, fixture string) checkFlags {
	t.Helper()
	return checkFlags{
		specFile:    "../../testdata/" + fixture + "/SPEC.md",
		planFile:    "../../testdata/" + fixture + "/PLAN.md",
		codeRoot:    "../../testdata/" + fixture,
		format:      "json",
		out:         tempOut(t),
		profileName: "general",
		provider:    "anthropic",
		model:       "mock",
		maxTokens:   4096,
		temperature: 0.2,
		offline:     true, // skip API key pre-flight in tests
		concurrency: llm.DefaultConcurrency,
	}
}

// tempOut creates a temporary output file and returns its path.
func tempOut(t *testing.T) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "rc-out-*.json")
	if err != nil {
		t.Fatalf("create temp file: %v", err)
	}
	name := f.Name()
	f.Close()
	return name
}

func readOutput(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	return bytes.TrimRight(b, "\n")
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	return 1
}

func TestIntegration_Aligned(t *testing.T) {
	injectMock(t, []string{alignedMockResponse})
	f := baseFlags(t, "aligned")

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != 0 {
		t.Fatalf("expected exit 0, got %d: %v", code, err)
	}

	var report schema.Report
	if parseErr := json.Unmarshal(readOutput(t, f.out), &report); parseErr != nil {
		t.Fatalf("parse output JSON: %v", parseErr)
	}
	if report.Summary.Verdict != schema.VerdictAligned {
		t.Errorf("verdict: got %q, want ALIGNED", report.Summary.Verdict)
	}
	if report.Summary.Score != 100 {
		t.Errorf("score: got %d, want 100", report.Summary.Score)
	}
	if len(report.Coverage.Spec) == 0 {
		t.Error("expected non-empty spec coverage")
	}
}

func TestIntegration_FailOn(t *testing.T) {
	injectMock(t, []string{driftMockResponse})
	f := baseFlags(t, "drift")
	f.failOn = "DRIFT_DETECTED" // VIOLATION >= DRIFT_DETECTED → exit 2

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeFailOn {
		t.Errorf("expected exit %d (failOn), got %d: %v", exitCodeFailOn, code, err)
	}
}

func TestIntegration_MissingSpec_ExitsThree(t *testing.T) {
	f := baseFlags(t, "aligned")
	f.specFile = "" // missing required flag

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeBadInput {
		t.Errorf("expected exit %d (bad input), got %d: %v", exitCodeBadInput, code, err)
	}
}

func TestIntegration_ProviderError_ExitsFour(t *testing.T) {
	injectErrProvider(t)
	f := baseFlags(t, "aligned")

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeAPIError {
		t.Errorf("expected exit %d (API error), got %d: %v", exitCodeAPIError, code, err)
	}
}

func TestIntegration_InvalidOutput_ExitsFive(t *testing.T) {
	// Both initial and repair responses are invalid JSON → ErrInvalidModelOutput → exit 5.
	injectMock(t, []string{"not json at all", "still not json"})
	f := baseFlags(t, "aligned")

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeBadOutput {
		t.Errorf("expected exit %d (bad output), got %d: %v", exitCodeBadOutput, code, err)
	}
}

func TestIntegration_IncompleteCoverage_FilledAndProvisional(t *testing.T) {
	// The model covers only SPEC-001 and PLAN-001 of the aligned fixture's
	// 3+3 items. The mock has no second response, so the completion call
	// fails; that must not fail the run.
	partial := `{
  "coverage": {
    "spec": [{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]}],
    "plan": [{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]}]
  },
  "drift": [], "violations": []
}`
	injectMock(t, []string{partial})
	f := baseFlags(t, "aligned")
	f.failOn = "PARTIALLY_ALIGNED"

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeFailOn {
		t.Fatalf("expected exit %d (unevaluated items gate as PARTIALLY_ALIGNED), got %d: %v", exitCodeFailOn, code, err)
	}

	var report schema.Report
	if parseErr := json.Unmarshal(readOutput(t, f.out), &report); parseErr != nil {
		t.Fatalf("parse output JSON: %v", parseErr)
	}
	if report.Summary.Verdict != schema.VerdictPartiallyAligned {
		t.Errorf("verdict: got %q, want PARTIALLY_ALIGNED", report.Summary.Verdict)
	}
	if len(report.Coverage.Spec) != 3 || len(report.Coverage.Plan) != 3 {
		t.Errorf("coverage entries: got %d spec / %d plan, want 3 / 3", len(report.Coverage.Spec), len(report.Coverage.Plan))
	}
	if report.Meta.CoverageComplete || report.Meta.UnevaluatedCount != 4 {
		t.Errorf("meta: got complete=%v unevaluated=%d, want false / 4", report.Meta.CoverageComplete, report.Meta.UnevaluatedCount)
	}
}

// truncatingProvider reports every response as cut off at the token limit.
type truncatingProvider struct{}

func (truncatingProvider) Complete(context.Context, string, string, int, float64) (string, error) {
	return "", fmt.Errorf("unused")
}

func (truncatingProvider) Generate(context.Context, llm.Request) (llm.Response, error) {
	return llm.Response{Text: `{"drift":[{"id":"DRIFT-001"`, Truncated: true}, nil
}

func TestIntegration_TruncatedResponse_ExitsFourWithHint(t *testing.T) {
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return truncatingProvider{}, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	f := baseFlags(t, "aligned")
	f.maxTokens = 2048

	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeAPIError {
		t.Fatalf("expected exit %d, got %d: %v", exitCodeAPIError, code, err)
	}
	if !strings.Contains(err.Error(), "raise --max-tokens (currently 2048)") {
		t.Errorf("error should tell the agent what to do: %v", err)
	}
}

func TestIntegration_ProviderAliases(t *testing.T) {
	for alias, want := range map[string]string{"gemini": "google", "Claude": "anthropic", "OpenRouter": "openrouter"} {
		t.Run(alias, func(t *testing.T) {
			var gotProvider, gotModel string
			orig := llm.NewProvider
			llm.NewProvider = func(provider, model string) (llm.Provider, error) {
				gotProvider, gotModel = provider, model
				return &mockMultiProvider{responses: []string{alignedMockResponse}}, nil
			}
			t.Cleanup(func() { llm.NewProvider = orig })
			f := baseFlags(t, "aligned")
			f.provider = alias
			f.model = ""

			if err := runCheck(context.Background(), f); err != nil {
				t.Fatalf("alias %q rejected: %v", alias, err)
			}
			if gotProvider != want || gotModel != llm.DefaultModel(want) {
				t.Errorf("provider/model = %q/%q, want %q/%q", gotProvider, gotModel, want, llm.DefaultModel(want))
			}
		})
	}
}

func TestIntegration_UnknownProviderListsAliases(t *testing.T) {
	f := baseFlags(t, "aligned")
	f.provider = "vertex"
	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeBadInput {
		t.Fatalf("exit = %d, want %d", code, exitCodeBadInput)
	}
	if !strings.Contains(err.Error(), "google|gemini") {
		t.Errorf("error should list aliases: %v", err)
	}
}

func TestIntegration_AllItems(t *testing.T) {
	dir := t.TempDir()
	specPath := dir + "/SPEC.md"
	planPath := dir + "/PLAN.md"
	if err := os.WriteFile(specPath, []byte("Background prose about the service.\n\n- The store must support Get.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(planPath, []byte("1. Implement Get.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := `{"drift":[],"violations":[],"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[],"notes":""}],"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[],"notes":""}]}}`

	for _, tc := range []struct {
		all          bool
		wantSpec     int
		wantVerdict  schema.Verdict
		wantComplete bool
	}{
		{false, 1, schema.VerdictAligned, true},          // prose is context only
		{true, 2, schema.VerdictPartiallyAligned, false}, // prose numbered, unevaluated
	} {
		injectMock(t, []string{resp})
		f := baseFlags(t, "aligned")
		f.specFile, f.planFile, f.codeRoot = specPath, planPath, dir
		f.allItems = tc.all

		if err := runCheck(context.Background(), f); err != nil {
			t.Fatalf("all=%v: %v", tc.all, err)
		}
		var report schema.Report
		if err := json.Unmarshal(readOutput(t, f.out), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Coverage.Spec) != tc.wantSpec || report.Summary.Verdict != tc.wantVerdict || report.Meta.CoverageComplete != tc.wantComplete {
			t.Errorf("all=%v: spec entries=%d verdict=%s complete=%v; want %d %s %v",
				tc.all, len(report.Coverage.Spec), report.Summary.Verdict, report.Meta.CoverageComplete,
				tc.wantSpec, tc.wantVerdict, tc.wantComplete)
		}
	}
}

func TestIntegration_IgnoreLeavesFilesOutOfInventory(t *testing.T) {
	injectMock(t, []string{alignedMockResponse})
	f := baseFlags(t, "aligned")
	f.ignore = []string{"store.go"}

	if err := runCheck(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	var report schema.Report
	if err := json.Unmarshal(readOutput(t, f.out), &report); err != nil {
		t.Fatal(err)
	}
	// The canned response cites store.go, which is no longer in the
	// inventory, so its evidence must be downgraded.
	for _, e := range report.Coverage.Spec {
		for _, ev := range e.Evidence {
			if ev.Path == "store.go" && ev.Confidence != schema.ConfidenceLow {
				t.Errorf("%s cites ignored store.go at %s, want LOW", e.ID, ev.Confidence)
			}
		}
	}
}

func TestApplyEnvDefaults_InventoryFlags(t *testing.T) {
	t.Setenv("REALITYCHECK_IGNORE", "generated,*.pb.go")
	t.Setenv("REALITYCHECK_INCLUDE_TESTS", "false")
	cmd := newCheckCmd()
	if err := cmd.ParseFlags(nil); err != nil {
		t.Fatal(err)
	}
	f := checkFlags{includeTests: true}
	applyEnvDefaults(cmd, &f)
	if strings.Join(f.ignore, "|") != "generated|*.pb.go" || f.includeTests {
		t.Errorf("ignore=%q includeTests=%v", f.ignore, f.includeTests)
	}

	// Flags win over the environment.
	cmd = newCheckCmd()
	if err := cmd.ParseFlags([]string{"--ignore", "vendor2", "--include-tests=true"}); err != nil {
		t.Fatal(err)
	}
	f = checkFlags{ignore: []string{"vendor2"}, includeTests: true}
	applyEnvDefaults(cmd, &f)
	if strings.Join(f.ignore, "|") != "vendor2" || !f.includeTests {
		t.Errorf("flags should win: ignore=%q includeTests=%v", f.ignore, f.includeTests)
	}
}

// injectSharedMock installs one provider for every run, so its calls can be
// counted across runs (injectMock builds a fresh mock each time).
func injectSharedMock(t *testing.T, responses []string) *mockMultiProvider {
	t.Helper()
	m := &mockMultiProvider{responses: responses}
	orig := llm.NewProvider
	llm.NewProvider = func(provider, model string) (llm.Provider, error) { return m, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	return m
}

func TestIntegration_CacheServesRepeatRun(t *testing.T) {
	// One canned response: a second LLM call would fail.
	mock := injectSharedMock(t, []string{alignedMockResponse})
	cacheDir := t.TempDir()

	f := baseFlags(t, "aligned")
	f.cacheDir = cacheDir
	if err := runCheck(context.Background(), f); err != nil {
		t.Fatalf("first run: %v", err)
	}
	var first schema.Report
	if err := json.Unmarshal(readOutput(t, f.out), &first); err != nil {
		t.Fatal(err)
	}

	f.out = tempOut(t)
	if err := runCheck(context.Background(), f); err != nil {
		t.Fatalf("repeat run should be served from cache: %v", err)
	}
	var second schema.Report
	if err := json.Unmarshal(readOutput(t, f.out), &second); err != nil {
		t.Fatal(err)
	}
	if first.Meta.Cached || !second.Meta.Cached {
		t.Errorf("cached: first=%v second=%v, want false then true", first.Meta.Cached, second.Meta.Cached)
	}
	if second.Summary != first.Summary {
		t.Errorf("cached summary %+v differs from %+v", second.Summary, first.Summary)
	}
	if mock.idx != 1 {
		t.Errorf("provider called %d times, want 1", mock.idx)
	}

	// A different option is a different key, so it needs the provider.
	f.out = tempOut(t)
	f.strict = true
	if code := exitCode(runCheck(context.Background(), f)); code != exitCodeAPIError {
		t.Errorf("--strict should miss the cache and call the (exhausted) provider, got exit %d", code)
	}
}

// clearRealityCheckEnv blanks REALITYCHECK_* variables so a command run in
// a test sees only its own flags.
func clearRealityCheckEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "REALITYCHECK_") {
			t.Setenv(name, "")
		}
	}
}

func TestCheckCmd_CachesByDefaultAndNoCacheBypasses(t *testing.T) {
	clearRealityCheckEnv(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	mock := injectSharedMock(t, []string{alignedMockResponse})

	run := func(extra ...string) error {
		cmd := newCheckCmd()
		args := []string{
			"--spec", "../../testdata/aligned/SPEC.md", "--plan", "../../testdata/aligned/PLAN.md",
			"--code-root", "../../testdata/aligned", "--model", "mock", "--offline", "--out", tempOut(t),
		}
		cmd.SetArgs(append(args, extra...))
		return cmd.Execute()
	}
	if err := run(); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if err := run(); err != nil {
		t.Fatalf("repeat run should hit the default cache: %v", err)
	}
	if mock.idx != 1 {
		t.Errorf("provider called %d times, want 1", mock.idx)
	}
	if code := exitCode(run("--no-cache")); code != exitCodeAPIError {
		t.Errorf("--no-cache should call the (exhausted) provider, got exit %d", code)
	}
	t.Setenv("REALITYCHECK_NO_CACHE", "1")
	if code := exitCode(run()); code != exitCodeAPIError {
		t.Errorf("REALITYCHECK_NO_CACHE should bypass the cache, got exit %d", code)
	}
}

func TestCacheCmd_ShowAndClear(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", xdg)
	store, err := openDefaultCache()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(strings.Repeat("a", 64), []byte("{}")); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) string {
		var out bytes.Buffer
		cmd := newCacheCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cache %v: %v", args, err)
		}
		return out.String()
	}
	if got := run("show"); !strings.Contains(got, "entries:   1") || !strings.Contains(got, xdg) {
		t.Errorf("show output:\n%s", got)
	}
	if got := run("clear"); !strings.Contains(got, "removed 1 cached results") {
		t.Errorf("clear output:\n%s", got)
	}
	if got := run("show"); !strings.Contains(got, "entries:   0") {
		t.Errorf("show after clear:\n%s", got)
	}
}

// captureStderr runs fn with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1) // the reader can finish even if fn aborts
	go func() {
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r)
		done <- buf.String()
	}()
	func() {
		defer func() {
			os.Stderr = orig
			_ = w.Close()
		}()
		fn()
	}()
	return <-done
}

func TestIntegration_AgentFormatAndSummaryLine(t *testing.T) {
	injectMock(t, []string{driftMockResponse})
	f := baseFlags(t, "drift")
	f.format = "agent"

	var err error
	stderr := captureStderr(t, func() { err = runCheck(context.Background(), f) })
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(stderr, "realitycheck: verdict=VIOLATION score=80 critical=1 warn=0 info=0") {
		t.Errorf("stderr summary line missing even with --out:\n%s", stderr)
	}

	out := readOutput(t, f.out)
	if bytes.Count(out, []byte("\n")) != 0 {
		t.Error("agent output should be one line")
	}
	var a struct {
		Summary     struct{ Verdict string }
		Gaps        []struct{ ID string }
		NextActions []struct{ Action, Ref, Target string } `json:"next_actions"`
	}
	if err := json.Unmarshal(out, &a); err != nil {
		t.Fatalf("agent JSON: %v\n%s", err, out)
	}
	if a.Summary.Verdict != "VIOLATION" || len(a.Gaps) != 0 {
		t.Errorf("summary %+v, gaps %+v", a.Summary, a.Gaps)
	}
	if len(a.NextActions) != 1 || a.NextActions[0].Action != "remove_or_authorize" || a.NextActions[0].Target != "store.go:Set" {
		t.Errorf("next_actions = %+v", a.NextActions)
	}
}

func TestIntegration_MarkdownHidesAlignedUnlessAsked(t *testing.T) {
	for _, show := range []bool{false, true} {
		injectMock(t, []string{alignedMockResponse})
		f := baseFlags(t, "aligned")
		f.format, f.showAligned = "md", show
		if err := runCheck(context.Background(), f); err != nil {
			t.Fatal(err)
		}
		md := string(readOutput(t, f.out))
		listed := strings.Contains(md, "| SPEC-001 | IMPLEMENTED |")
		if listed != show {
			t.Errorf("--show-aligned=%v: IMPLEMENTED rows listed=%v\n%s", show, listed, md)
		}
		if !show && !strings.Contains(md, "3 of 3 spec items IMPLEMENTED") {
			t.Errorf("hidden rows should be counted:\n%s", md)
		}
	}
}

// promptRecorder answers with fixed responses and records each user prompt.
type promptRecorder struct {
	responses []string
	prompts   []string
}

func (p *promptRecorder) Complete(_ context.Context, _, user string, _ int, _ float64) (string, error) {
	if len(p.prompts) >= len(p.responses) {
		return "", fmt.Errorf("promptRecorder: no more responses")
	}
	p.prompts = append(p.prompts, user)
	return p.responses[len(p.prompts)-1], nil
}

func injectRecorder(t *testing.T, responses ...string) *promptRecorder {
	t.Helper()
	p := &promptRecorder{responses: responses}
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return p, nil }
	t.Cleanup(func() { llm.NewProvider = orig })
	return p
}

const phasedPlan = `# Plan

## Phase 1 — Reads

1. Implement Get for lookups.

## Phase 2 — Writes

1. Implement Set to store data.
2. Implement Delete to remove data.

## Phase 3 — Caching

1. Add an LRU cache in front of the store.
`

func TestIntegration_Phase(t *testing.T) {
	planFile := filepath.Join(t.TempDir(), "PLAN.md")
	if err := os.WriteFile(planFile, []byte(phasedPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	resp := `{"drift":[],"violations":[],"coverage":{"spec":[` +
		`{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]},{"id":"SPEC-002","status":"IMPLEMENTED","evidence":[]},` +
		`{"id":"SPEC-003","status":"IMPLEMENTED","evidence":[]}],` +
		`"plan":[{"id":"PLAN-002","status":"IMPLEMENTED","evidence":[]},{"id":"PLAN-003","status":"IMPLEMENTED","evidence":[]}]}}`
	rec := injectRecorder(t, resp)
	f := baseFlags(t, "aligned")
	f.planFile, f.phase = planFile, "writes"
	if err := runCheck(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	var report schema.Report
	if err := json.Unmarshal(readOutput(t, f.out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Input.Phase != "Phase 2 — Writes" || !report.Meta.CoverageComplete {
		t.Errorf("input.phase = %q, coverage complete = %v", report.Input.Phase, report.Meta.CoverageComplete)
	}
	var planIDs []string
	for _, e := range report.Coverage.Plan {
		planIDs = append(planIDs, e.ID)
	}
	if strings.Join(planIDs, ",") != "PLAN-002,PLAN-003" {
		t.Errorf("plan coverage = %v; only phase 2's steps, with their full-run IDs", planIDs)
	}
	prompt := rec.prompts[0]
	if !strings.Contains(prompt, "SCOPE: this run checks one plan phase, Phase 2 — Writes.") ||
		!strings.Contains(prompt, "· [5-5]: Implement Get for lookups.") || strings.Contains(prompt, "LRU cache") {
		t.Errorf("prompt should show phase 1 as context and leave phase 3 out:\n%s", prompt)
	}

	f.out, f.phase = tempOut(t), "9"
	if code := exitCode(runCheck(context.Background(), f)); code != exitCodeBadInput {
		t.Errorf("unknown phase: exit %d, want %d", code, exitCodeBadInput)
	}
}

func TestIntegration_SinceInputErrors(t *testing.T) {
	injectMock(t, []string{alignedMockResponse})
	f := baseFlags(t, "aligned")
	f.since, f.changedOnly = "main", true
	if code := exitCode(runCheck(context.Background(), f)); code != exitCodeBadInput {
		t.Errorf("--since with --changed-only: exit %d, want %d", code, exitCodeBadInput)
	}

	// Outside a git work tree.
	dir := t.TempDir()
	for _, name := range []string{"SPEC.md", "PLAN.md", "store.go"} {
		b, err := os.ReadFile(filepath.Join("../../testdata/aligned", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f = baseFlags(t, "aligned")
	f.codeRoot, f.changedOnly = dir, true
	err := runCheck(context.Background(), f)
	if code := exitCode(err); code != exitCodeBadInput || !strings.Contains(err.Error(), "not inside a git work tree") {
		t.Errorf("non-git root: exit %d, %v", code, err)
	}
}

func TestIntegration_ChangedOnly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	files := map[string]string{
		"store.go": "package store\n\nfunc Get() {}\n",
		"other.go": "package store\n\nfunc Other() {}\n",
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(dir, "store.go"), []byte("package store\n\nfunc Get() {}\n\nfunc Set() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	resp := `{"drift":[` +
		`{"id":"DRIFT-001","severity":"WARN","description":"new Set","evidence":[{"path":"store.go","symbol":"Set"}]},` +
		`{"id":"DRIFT-002","severity":"WARN","description":"old Other","evidence":[{"path":"other.go","symbol":"Other"}]}],` +
		`"violations":[],"coverage":{"spec":[` +
		`{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]},{"id":"SPEC-002","status":"IMPLEMENTED","evidence":[]},` +
		`{"id":"SPEC-003","status":"IMPLEMENTED","evidence":[]}],` +
		`"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]},{"id":"PLAN-002","status":"IMPLEMENTED","evidence":[]},` +
		`{"id":"PLAN-003","status":"IMPLEMENTED","evidence":[]}]}}`
	rec := injectRecorder(t, resp)
	f := baseFlags(t, "aligned")
	f.codeRoot, f.changedOnly = dir, true
	if err := runCheck(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	var report schema.Report
	if err := json.Unmarshal(readOutput(t, f.out), &report); err != nil {
		t.Fatal(err)
	}
	if report.Input.Since != "HEAD" || len(report.Drift) != 1 || report.Drift[0].ID != "DRIFT-001" || report.Meta.FindingsOutOfScope != 1 {
		t.Errorf("since=%q drift=%+v out-of-scope=%d", report.Input.Since, report.Drift, report.Meta.FindingsOutOfScope)
	}
	if !strings.Contains(rec.prompts[0], "CHANGED FILES (changed since HEAD)") || !strings.Contains(rec.prompts[0], "  store.go\n") ||
		strings.Contains(rec.prompts[0], "  other.go\n  ") {
		t.Errorf("prompt should list only store.go as changed:\n%s", rec.prompts[0])
	}
}

func TestIntegration_InvalidIncludeSource(t *testing.T) {
	f := baseFlags(t, "aligned")
	f.includeSource = "everything"
	if code := exitCode(runCheck(context.Background(), f)); code != exitCodeBadInput {
		t.Errorf("exit %d, want %d", code, exitCodeBadInput)
	}
}

// driftFixedResponse is driftMockResponse after the drift was removed.
const driftFixedResponse = `{
  "coverage": {
    "spec": [
      {"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]},
      {"id":"SPEC-002","status":"IMPLEMENTED","evidence":[]}
    ],
    "plan": [
      {"id":"PLAN-001","status":"IMPLEMENTED","evidence":[{"path":"store.go","symbol":"Get","confidence":"HIGH"}]}
    ]
  },
  "drift": [],
  "violations": []
}`

func TestIntegration_DeltaAndBaseline(t *testing.T) {
	clearRealityCheckEnv(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	// The baseline file lives outside the fixture, which is not ours to write.
	baselinePath := filepath.Join(t.TempDir(), "baseline.json")
	injectSharedMock(t, []string{driftMockResponse, driftMockResponse, driftMockResponse, driftFixedResponse})

	check := func(extra ...string) schema.Report {
		t.Helper()
		out := tempOut(t)
		cmd := newCheckCmd()
		cmd.SetArgs(append([]string{
			"--spec", "../../testdata/drift/SPEC.md", "--plan", "../../testdata/drift/PLAN.md",
			"--code-root", "../../testdata/drift", "--model", "mock", "--offline", "--no-cache",
			"--out", out, "--baseline", baselinePath,
		}, extra...))
		var err error
		stderr := captureStderr(t, func() { err = cmd.Execute() })
		if err != nil {
			t.Fatalf("check: %v\n%s", err, stderr)
		}
		var r schema.Report
		if err := json.Unmarshal(readOutput(t, out), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	baseline := func(args ...string) (string, error) {
		var out bytes.Buffer
		cmd := newBaselineCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(append(args, "--code-root", "../../testdata/drift", "--baseline", baselinePath))
		err := cmd.Execute()
		return out.String(), err
	}

	// An explicit baseline that does not exist is an input error, for
	// check and for the commands that only read it.
	if _, err := baseline("show"); exitCode(err) != exitCodeBadInput {
		t.Errorf("baseline show of a missing --baseline file: %v", err)
	}
	cmd := newCheckCmd()
	cmd.SetArgs([]string{"--spec", "../../testdata/drift/SPEC.md", "--plan", "../../testdata/drift/PLAN.md",
		"--code-root", "../../testdata/drift", "--offline", "--baseline", baselinePath})
	if code := exitCode(cmd.Execute()); code != exitCodeBadInput {
		t.Fatalf("missing --baseline file: exit %d, want %d", code, exitCodeBadInput)
	}
	if err := os.WriteFile(baselinePath, []byte(`{"version":1,"accepted":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	first := check()
	if first.Delta == nil || first.Delta.New != 1 || len(first.Drift) != 1 || first.Drift[0].Fingerprint == "" || first.Drift[0].Delta != schema.DeltaNew {
		t.Fatalf("first run: delta %+v drift %+v", first.Delta, first.Drift)
	}
	second := check()
	if second.Delta.New != 0 || second.Delta.Persisting != 1 || second.Drift[0].Delta != schema.DeltaPersisting {
		t.Errorf("second run: delta %+v", second.Delta)
	}

	fp := first.Drift[0].Fingerprint
	if _, err := baseline("add", "0000000000000000"); exitCode(err) != exitCodeBadInput {
		t.Errorf("adding an unknown fingerprint: %v", err)
	}
	if out, err := baseline("add", fp[:8], "--reason", "writes are planned"); err != nil || !strings.Contains(out, "accepted drift "+fp) {
		t.Fatalf("baseline add: %v\n%s", err, out)
	}
	if out, _ := baseline("show"); !strings.Contains(out, fp) || !strings.Contains(out, "reason: writes are planned") || !strings.Contains(out, "store.go:Set") {
		t.Errorf("baseline show:\n%s", out)
	}

	third := check()
	if len(third.Drift) != 0 || third.Meta.FindingsBaselined != 1 || third.Summary.Verdict != schema.VerdictAligned {
		t.Errorf("baselined run: drift %d baselined %d verdict %s", len(third.Drift), third.Meta.FindingsBaselined, third.Summary.Verdict)
	}
	if len(third.Delta.Resolved) != 0 {
		t.Errorf("an accepted finding is not resolved: %+v", third.Delta)
	}

	if _, err := baseline("remove", fp); err != nil {
		t.Fatal(err)
	}
	// The drift is fixed: with the baseline emptied, the last run's
	// (baselined, so unremembered) finding is not resolved either; the one
	// before it is gone from history, so the delta is empty.
	fourth := check()
	if len(fourth.Drift) != 0 || fourth.Delta.New != 0 || len(fourth.Delta.Resolved) != 0 {
		t.Errorf("fixed run: delta %+v", fourth.Delta)
	}

	if err := os.WriteFile(baselinePath, []byte(`{"accepted":[{"fingerprint":"x","kind":"drfit","locations":["a.go"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = newCheckCmd()
	cmd.SetArgs([]string{"--spec", "../../testdata/drift/SPEC.md", "--plan", "../../testdata/drift/PLAN.md",
		"--code-root", "../../testdata/drift", "--offline", "--baseline", baselinePath})
	if code := exitCode(cmd.Execute()); code != exitCodeBadInput {
		t.Errorf("malformed baseline: exit %d, want %d", code, exitCodeBadInput)
	}
}

func TestBaselineLookup(t *testing.T) {
	item := func(kind, id, fp string) findings.Item { return findings.Item{Kind: kind, ID: id, Fingerprint: fp} }
	newest := []findings.Item{
		item(findings.KindDrift, "DRIFT-001", "1111110000000000"),
		item(findings.KindDrift, "DRIFT-002", "abcdef0000000001"),
		item(findings.KindDrift, "DRIFT-003", "abcdef0000000002"),
		item(findings.KindViolation, "VIOLATION-001", "1111110000000000"),
	}
	older := []findings.Item{item(findings.KindDrift, "DRIFT-001", "abcdef9999999999"), item(findings.KindDrift, "DRIFT-002", "2222220000000000")}
	runs := [][]findings.Item{newest, older}

	got, err := lookup(runs, "1111110000000000")
	if err != nil || len(got) != 2 || got[0].ID != "DRIFT-001" || got[1].ID != "VIOLATION-001" {
		t.Errorf("one issue as drift and violation: both accepted, got %+v %v", got, err)
	}
	if got, err := lookup(runs, "111111"); err != nil || len(got) != 2 {
		t.Errorf("a unique prefix: %+v %v", got, err)
	}
	if got, err := lookup(runs, "2222220000000000"); err != nil || len(got) != 1 || got[0].ID != "DRIFT-002" {
		t.Errorf("found in an older run: %+v %v", got, err)
	}
	if _, err := lookup(runs, "22222"); err == nil {
		t.Error("a prefix shorter than 6 digits must not match")
	}
	// Ambiguous in the newest run: an error, though the older run has a
	// single match.
	if _, err := lookup(runs, "ABCDEF"); err == nil || !strings.Contains(err.Error(), "matches 2 findings") {
		t.Errorf("an ambiguous prefix: %v", err)
	}
	if got, err := lookup(runs, "abcdef0000000002"); err != nil || len(got) != 1 || got[0].ID != "DRIFT-003" {
		t.Errorf("a full fingerprint is never ambiguous: %+v %v", got, err)
	}
	if newest[1].ID != "DRIFT-002" || newest[3].ID != "VIOLATION-001" {
		t.Error("lookup must not modify the run")
	}
}

// hangingProvider answers only when the context ends.
type hangingProvider struct{}

func (hangingProvider) Complete(ctx context.Context, _, _ string, _ int, _ float64) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func TestIntegration_Timeout(t *testing.T) {
	clearRealityCheckEnv(t)
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return hangingProvider{}, nil }
	t.Cleanup(func() { llm.NewProvider = orig })

	f := baseFlags(t, "aligned")
	f.timeout = 50 * time.Millisecond
	err := runCheck(context.Background(), f)
	if exitCode(err) != exitCodeAPIError || !strings.Contains(err.Error(), "did not finish within --timeout 50ms") {
		t.Errorf("timeout: exit %d, %v", exitCode(err), err)
	}

	f.timeout = -time.Second
	if code := exitCode(runCheck(context.Background(), f)); code != exitCodeBadInput {
		t.Errorf("negative --timeout: exit %d, want %d", code, exitCodeBadInput)
	}

	// The environment sets it when the flag is not given.
	t.Setenv("REALITYCHECK_TIMEOUT", "40ms")
	cmd := newCheckCmd()
	cmd.SetArgs([]string{"--spec", "../../testdata/aligned/SPEC.md", "--plan", "../../testdata/aligned/PLAN.md",
		"--code-root", "../../testdata/aligned", "--offline", "--no-cache", "--out", tempOut(t)})
	if err := cmd.Execute(); !strings.Contains(fmt.Sprint(err), "--timeout 40ms") {
		t.Errorf("REALITYCHECK_TIMEOUT: %v", err)
	}
}

func TestIntegration_VerboseUsageLine(t *testing.T) {
	injectMock(t, []string{alignedMockResponse})
	f := baseFlags(t, "aligned")
	f.verbose = true
	var err error
	stderr := captureStderr(t, func() { err = runCheck(context.Background(), f) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "] usage: 1 call, 0 input tokens, 0 output tokens") {
		t.Errorf("--verbose should print the usage line:\n%s", stderr)
	}
	f.verbose = false
	f.out = tempOut(t)
	injectMock(t, []string{alignedMockResponse})
	if stderr := captureStderr(t, func() { _ = runCheck(context.Background(), f) }); strings.Contains(stderr, "usage:") {
		t.Errorf("without --verbose there is no usage line:\n%s", stderr)
	}
}

func TestIntegration_Compare(t *testing.T) {
	const agree = `{"drift":[{"id":"DRIFT-001","severity":"CRITICAL","description":"writes","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"z"}],"violations":[]}`
	const disagree = `{"drift":[],"violations":[]}`
	for _, tc := range []struct {
		name, other string
		code        int
		verdict     schema.Verdict
	}{
		{"agreeing models fail the gate", agree, exitCodeFailOn, schema.VerdictViolation},
		{"a finding one model reports does not", disagree, 0, schema.VerdictAligned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := llm.NewProvider
			llm.NewProvider = func(_, model string) (llm.Provider, error) {
				if model == "other" {
					return &mockMultiProvider{responses: []string{tc.other}}, nil
				}
				return &mockMultiProvider{responses: []string{driftMockResponse}}, nil
			}
			t.Cleanup(func() { llm.NewProvider = orig })
			f := baseFlags(t, "drift")
			f.failOn = "DRIFT_DETECTED"
			f.compare = []string{"openai:other"}
			if code := exitCode(runCheck(context.Background(), f)); code != tc.code {
				t.Fatalf("exit %d, want %d", code, tc.code)
			}
			var report schema.Report
			if err := json.Unmarshal(readOutput(t, f.out), &report); err != nil {
				t.Fatal(err)
			}
			if report.Summary.Verdict != tc.verdict || len(report.Drift) != 1 ||
				strings.Join(report.Meta.Models, " ") != "anthropic:mock openai:other" || report.Drift[0].Consensus == nil {
				t.Errorf("verdict %s, drift %+v, models %q", report.Summary.Verdict, report.Drift, report.Meta.Models)
			}
		})
	}
}

func TestIntegration_CompareInputErrors(t *testing.T) {
	for _, entry := range []string{"nope:x", "anthropic:mock", "openai:a,openai:a"} {
		f := baseFlags(t, "aligned")
		f.compare = strings.Split(entry, ",")
		err := runCheck(context.Background(), f)
		if code := exitCode(err); code != exitCodeBadInput || !strings.Contains(err.Error(), "--compare") {
			t.Errorf("--compare %s: exit %d (%v), want 3", entry, code, err)
		}
	}
}
