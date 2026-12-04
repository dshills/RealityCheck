package llm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dshills/realitycheck/internal/schema"
)

func TestCoverageBatches(t *testing.T) {
	got := coverageBatches(items("SPEC", 5), items("PLAN", 4), 4)
	var shape []string
	for _, b := range got {
		shape = append(shape, fmt.Sprintf("%d+%d", len(b.spec), len(b.plan)))
	}
	if strings.Join(shape, " ") != "4+0 1+3 0+1" {
		t.Errorf("batches = %v, want spec first, in order, 4 at most", shape)
	}
	if got[1].spec[0].ID != "SPEC-005" || got[1].plan[0].ID != "PLAN-001" || got[2].plan[0].ID != "PLAN-004" {
		t.Errorf("order: %+v", got)
	}
	if one := coverageBatches(items("SPEC", 5), items("PLAN", 4), 0); len(one) != 1 || len(one[0].spec)+len(one[0].plan) != 9 {
		t.Errorf("size 0 is one batch: %+v", one)
	}
}

func TestSplitCoverage(t *testing.T) {
	for _, tc := range []struct {
		opts  Options
		items int
		want  bool
	}{
		{Options{CoverageBatch: 40}, 40, false},
		{Options{CoverageBatch: 40}, 41, true},
		{Options{CoverageBatch: 0}, 500, false},
		{Options{Model: "big", CoverageModel: "small"}, 3, true},
		{Options{Model: "big", CoverageModel: "big", CoverageBatch: 40}, 3, false},
	} {
		if got := tc.opts.splitCoverage(tc.items); got != tc.want {
			t.Errorf("%+v with %d items: %v, want %v", tc.opts, tc.items, got, tc.want)
		}
	}
}

// batchGen answers the findings pass with findings, each coverage batch
// with an entry for every ID it was asked about, and the coverage follow-up
// likewise. It records requests and the most calls in flight at once.
type batchGen struct {
	model    string
	findings string
	// failBatch makes the batch asking about this ID answer garbage;
	// stray adds an entry for this ID to every batch's answer.
	failBatch, stray string
	delay            time.Duration

	mu                    sync.Mutex
	reqs                  []Request
	models                []string
	inFlight, maxInFlight int
	// batchesDone counts finished batch calls; doneAtStart records it as
	// each batch call starts.
	batchesDone int
	doneAtStart []int
}

func (g *batchGen) Complete(context.Context, string, string, int, float64) (string, error) {
	panic("Generate is used")
}

var (
	batchIDLine    = regexp.MustCompile(`(?m)^  (SPEC|PLAN): (.*)$`)
	followUpIDLine = regexp.MustCompile(`(?m)^  ((?:SPEC|PLAN)-\d+) \[`)
)

func (g *batchGen) Generate(ctx context.Context, req Request) (Response, error) {
	g.mu.Lock()
	g.reqs = append(g.reqs, req)
	g.models = append(g.models, g.model)
	if strings.Contains(req.User, "ASSESS ONLY THESE IDS") {
		g.doneAtStart = append(g.doneAtStart, g.batchesDone)
	}
	g.inFlight++
	g.maxInFlight = max(g.maxInFlight, g.inFlight)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inFlight--
		g.mu.Unlock()
	}()
	select {
	case <-time.After(g.delay):
	case <-ctx.Done():
		return Response{}, ctx.Err()
	}

	var ids []string
	switch {
	case strings.Contains(req.User, "ASSESS ONLY THESE IDS"):
		defer func() {
			g.mu.Lock()
			g.batchesDone++
			g.mu.Unlock()
		}()
		tail := req.User[strings.Index(req.User, "ASSESS ONLY THESE IDS"):]
		for _, m := range batchIDLine.FindAllStringSubmatch(tail, -1) {
			ids = append(ids, strings.Split(m[2], ", ")...)
		}
		if g.failBatch != "" && strings.Contains(tail, g.failBatch) {
			return Response{Text: "not json"}, nil
		}
		if g.stray != "" {
			ids = append(ids, g.stray)
		}
	case strings.Contains(req.User, "did not assess the items below"):
		for _, m := range followUpIDLine.FindAllStringSubmatch(req.User, -1) {
			ids = append(ids, m[1])
		}
	default:
		return Response{Text: g.findings}, nil
	}
	var specIDs, planIDs []string
	for _, id := range ids {
		if strings.HasPrefix(id, "SPEC") {
			specIDs = append(specIDs, id)
		} else {
			planIDs = append(planIDs, id)
		}
	}
	return Response{Text: coverageJSON(specIDs, planIDs)}, nil
}

const oneDrift = `{"drift":[{"id":"DRIFT-001","severity":"WARN","description":"extra","evidence":[{"path":"internal/store/store.go","symbol":"Foo","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"z"}],"violations":[]}`

func runBatched(t *testing.T, opts Options, gens map[string]*batchGen, specN, planN int) (*schema.PartialReport, []string, error) {
	t.Helper()
	orig := NewProvider
	NewProvider = func(_, model string) (Provider, error) { return gens[model], nil }
	t.Cleanup(func() { NewProvider = orig })
	var mu sync.Mutex
	var warnings []string
	opts.Warnf = func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		warnings = append(warnings, fmt.Sprintf(f, a...))
	}
	opts.MaxTokens = 100
	report, err := Analyze(context.Background(), items("SPEC", specN), items("PLAN", planN), testIndex(), loadGeneralProfile(t), opts)
	return report, warnings, err
}

func TestAnalyze_Batched(t *testing.T) {
	g := &batchGen{model: "m", findings: oneDrift, delay: 20 * time.Millisecond}
	report, warnings, err := runBatched(t, Options{Provider: "anthropic", Model: "m", CoverageBatch: 4, Concurrency: 2, PromptCache: true},
		map[string]*batchGen{"m": g}, 5, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Drift) != 1 || !report.Meta.CoverageComplete || len(report.Coverage.Spec) != 5 || len(report.Coverage.Plan) != 4 {
		t.Fatalf("report: drift %d, complete %v, coverage %d+%d", len(report.Drift), report.Meta.CoverageComplete, len(report.Coverage.Spec), len(report.Coverage.Plan))
	}
	if report.Meta.CoverageBatches != 3 || report.Meta.CoverageModel != "" || report.Meta.Usage.Calls != 4 {
		t.Errorf("meta: batches %d, coverage model %q, calls %d", report.Meta.CoverageBatches, report.Meta.CoverageModel, report.Meta.Usage.Calls)
	}
	if g.maxInFlight != 2 {
		t.Errorf("at most %d calls in flight, want 2", g.maxInFlight)
	}
	// With prompt caching, the first batch has finished, writing the
	// shared documents to the cache, before any other starts.
	if !slices.Equal(g.doneAtStart[:2], []int{0, 1}) {
		t.Errorf("batches finished when each started: %v, want the second to wait for the first", g.doneAtStart)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings: %q", warnings)
	}
	// One findings pass, asking for no coverage, and three batches, each
	// asking about its own IDs; every call starts with the same cacheable
	// documents.
	var findings []Request
	var asked []string
	for _, r := range g.reqs {
		i := strings.Index(r.User, "ASSESS ONLY")
		if i < 0 {
			findings = append(findings, r)
			continue
		}
		var lines []string
		for _, l := range batchIDLine.FindAllString(r.User[i:], -1) {
			lines = append(lines, strings.ReplaceAll(strings.TrimSpace(l), " ", ""))
		}
		asked = append(asked, strings.Join(lines, ";"))
	}
	if len(findings) != 1 || !strings.Contains(findings[0].User, "report only drift and violations") ||
		strings.Contains(findings[0].System, `"coverage"`) {
		t.Fatalf("want one findings pass with no coverage, got %d", len(findings))
	}
	for _, r := range g.reqs {
		if !r.Cache || r.User[:r.CachePrefix] != findings[0].User[:findings[0].CachePrefix] || !strings.Contains(r.User, "CODE INVENTORY") {
			t.Errorf("every call shares the cached documents and sends the inventory")
		}
	}
	slices.Sort(asked)
	if want := []string{"PLAN:PLAN-004", "SPEC:SPEC-001,SPEC-002,SPEC-003,SPEC-004", "SPEC:SPEC-005;PLAN:PLAN-001,PLAN-002,PLAN-003"}; !slices.Equal(asked, want) {
		t.Errorf("batches asked %q, want %q", asked, want)
	}
}

func TestAnalyze_BatchFailureGoesToFollowUp(t *testing.T) {
	g := &batchGen{model: "m", findings: oneDrift, failBatch: "SPEC-005"}
	report, warnings, err := runBatched(t, Options{Model: "m", CoverageBatch: 4, Concurrency: 4}, map[string]*batchGen{"m": g}, 5, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Meta.CoverageComplete || report.Meta.Usage.Calls != 5 {
		t.Errorf("the follow-up should cover the failed batch: complete %v, calls %d", report.Meta.CoverageComplete, report.Meta.Usage.Calls)
	}
	if !strings.Contains(strings.Join(warnings, "\n"), "coverage batch 2 of 3 failed") {
		t.Errorf("warnings: %q", warnings)
	}
}

func TestAnalyze_BatchEntriesOutsideTheBatchAreDropped(t *testing.T) {
	// Every batch also answers for SPEC-001: the first batch's own entry
	// is kept, and the others drop theirs.
	g := &batchGen{model: "m", findings: oneDrift, stray: "SPEC-001"}
	report, warnings, err := runBatched(t, Options{Model: "m", CoverageBatch: 4, Concurrency: 4}, map[string]*batchGen{"m": g}, 5, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Coverage.Spec) != 5 {
		t.Errorf("spec coverage = %d entries", len(report.Coverage.Spec))
	}
	var outside int
	for _, w := range warnings {
		if strings.Contains(w, `dropped entry "SPEC-001": not one of the batch's IDs`) {
			outside++
		}
	}
	if outside != 2 {
		t.Errorf("want the stray entry dropped by batches 2 and 3, warnings: %q", warnings)
	}
}

func TestAnalyze_FindingsFailureFailsTheRun(t *testing.T) {
	g := &batchGen{model: "m", findings: "not json either", delay: 10 * time.Millisecond}
	_, _, err := runBatched(t, Options{Model: "m", CoverageBatch: 4, Concurrency: 4}, map[string]*batchGen{"m": g}, 5, 4)
	if !errors.Is(err, ErrInvalidModelOutput) {
		t.Errorf("err = %v, want ErrInvalidModelOutput", err)
	}
}

func TestAnalyze_CoverageModel(t *testing.T) {
	big := &batchGen{model: "big", findings: oneDrift}
	small := &batchGen{model: "small"}
	// Three items fit one batch, but a coverage model splits them off.
	report, _, err := runBatched(t, Options{Model: "big", CoverageModel: "small", CoverageBatch: 40, Concurrency: 4},
		map[string]*batchGen{"big": big, "small": small}, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(big.reqs) != 1 || len(small.reqs) != 1 || !strings.Contains(small.reqs[0].User, "ASSESS ONLY") {
		t.Errorf("big made %d calls, small %d", len(big.reqs), len(small.reqs))
	}
	if report.Meta.CoverageModel != "small" || report.Meta.Model != "big" || report.Meta.Usage.Calls != 2 || !report.Meta.CoverageComplete {
		t.Errorf("meta: %+v, usage %+v", report.Meta, report.Meta.Usage)
	}
}

func TestAnalyze_FewItemsStayOneCall(t *testing.T) {
	g := &batchGen{model: "m"}
	g.findings = `{"drift":[],"violations":[],"coverage":` + strings.TrimPrefix(coverageJSON([]string{"SPEC-001"}, []string{"PLAN-001"}), `{"coverage":`)
	report, _, err := runBatched(t, Options{Model: "m", CoverageBatch: 40, Concurrency: 4}, map[string]*batchGen{"m": g}, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.reqs) != 1 || report.Meta.CoverageBatches != 0 || !report.Meta.CoverageComplete {
		t.Errorf("calls %d, batches %d, complete %v", len(g.reqs), report.Meta.CoverageBatches, report.Meta.CoverageComplete)
	}
	if !strings.HasSuffix(g.reqs[0].User, "Produce the JSON report now.") || strings.Contains(g.reqs[0].User, "separate calls") {
		t.Error("a single call keeps the original prompt")
	}
}

func TestMarksPromptCache(t *testing.T) {
	for _, tc := range []struct {
		provider, model string
		want            bool
	}{
		{"anthropic", "claude-x", true},
		{"claude", "claude-x", true},
		{"openrouter", "anthropic/claude-sonnet-5.5", true},
		{"openrouter", "openai/gpt-6.1-sol", false},
		{"openai", "gpt-6.1-sol", false},
		{"google", "gemini-x", false},
	} {
		if got := marksPromptCache(tc.provider, tc.model); got != tc.want {
			t.Errorf("%s %s: %v, want %v", tc.provider, tc.model, got, tc.want)
		}
	}
}

func TestCacheParts(t *testing.T) {
	r := Request{User: "DOCS|INVENTORY|IDS", Cache: true, CachePrefix: 5, CacheShared: 15}
	got := cacheParts(r)
	if len(got) != 3 || got[0] != (cachePart{"DOCS|", true}) || got[1] != (cachePart{"INVENTORY|", true}) || got[2] != (cachePart{"IDS", false}) {
		t.Errorf("parts = %+v", got)
	}
	r.CacheShared = 0
	if got := cacheParts(r); len(got) != 2 || !got[0].marked || got[1].marked {
		t.Errorf("one mark: %+v", got)
	}
	r.Cache = false
	if got := cacheParts(r); len(got) != 1 || got[0].marked {
		t.Errorf("no cache: %+v", got)
	}
	// Anthropic sends the marks as cache_control on the blocks.
	r = Request{System: "S", User: "DOCS|INVENTORY|IDS", MaxTokens: 10, Cache: true, CachePrefix: 5, CacheShared: 15}
	params, err := anthropicParams("m", r)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(mustJSON(params.Messages), "ephemeral"); n != 2 {
		t.Errorf("user blocks carry %d markers, want 2: %s", n, mustJSON(params.Messages))
	}
}

func TestValidateResponse_FindingsOnlyNeedsBothArrays(t *testing.T) {
	for _, raw := range []string{`{}`, `{"drift":[]}`, `{"violations":[],"unrelated":1}`} {
		if r, errs := validateResponse(raw, testIndex(), false); r != nil || !needsRepair(errs) {
			t.Errorf("%s should need repair, got %v", raw, errs)
		}
	}
	if r, errs := validateResponse(`{"drift":[],"violations":[]}`, testIndex(), false); r == nil || len(errs) != 0 {
		t.Errorf("no findings is a valid answer: %v", errs)
	}
}

func TestAnalyze_FindingsEmptyObjectIsRepaired(t *testing.T) {
	g := &batchGen{model: "m", findings: `{}`}
	_, _, err := runBatched(t, Options{Model: "m", CoverageBatch: 4, Concurrency: 4}, map[string]*batchGen{"m": g}, 5, 4)
	if !errors.Is(err, ErrInvalidModelOutput) {
		t.Errorf("err = %v, want ErrInvalidModelOutput after a repair", err)
	}
	var repairs int
	for _, r := range g.reqs {
		if strings.Contains(r.User, "That response was invalid") {
			repairs++
		}
	}
	if repairs != 1 {
		t.Errorf("repairs = %d, want 1", repairs)
	}
}

func TestAnalyze_CancelDuringBatchesFails(t *testing.T) {
	// The findings pass answers at once; the batches wait until the caller
	// gives up.
	g := &batchGen{model: "m", findings: oneDrift, delay: time.Hour}
	orig := NewProvider
	NewProvider = func(string, string) (Provider, error) { return &fastFindings{g}, nil }
	t.Cleanup(func() { NewProvider = orig })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := Analyze(ctx, items("SPEC", 5), items("PLAN", 4), testIndex(), loadGeneralProfile(t),
		Options{Model: "m", MaxTokens: 100, CoverageBatch: 4, Concurrency: 4, Timeout: time.Hour})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the caller's deadline, not a report", err)
	}

	// --timeout running out during the batches gives a provisional report.
	report, err := Analyze(context.Background(), items("SPEC", 5), items("PLAN", 4), testIndex(), loadGeneralProfile(t),
		Options{Model: "m", MaxTokens: 100, CoverageBatch: 4, Concurrency: 4, Timeout: 50 * time.Millisecond})
	if err != nil || report.Meta.CoverageComplete || len(report.Drift) != 1 {
		t.Errorf("err %v; want a provisional report with the findings", err)
	}
}

// fastFindings answers the findings pass at once and leaves the rest to g.
type fastFindings struct{ g *batchGen }

func (f *fastFindings) Complete(context.Context, string, string, int, float64) (string, error) {
	panic("Generate is used")
}

func (f *fastFindings) Generate(ctx context.Context, req Request) (Response, error) {
	if !strings.Contains(req.User, "ASSESS ONLY") && !strings.Contains(req.User, "did not assess") {
		return Response{Text: f.g.findings}, nil
	}
	return f.g.Generate(ctx, req)
}
