package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/schema"
)

func TestParseCompare(t *testing.T) {
	got, err := ParseCompare([]string{" openai:gpt-6.1-sol ", "claude", "openrouter:deepseek/deepseek-v4.1-flash:free", ""}, "anthropic", "claude-sonnet-5.5")
	if err != nil {
		t.Fatal(err)
	}
	var labels []string
	for _, c := range got {
		labels = append(labels, c.Label())
	}
	want := "openai:gpt-6.1-sol anthropic:" + DefaultModel("anthropic") + " openrouter:deepseek/deepseek-v4.1-flash:free"
	if strings.Join(labels, " ") != want {
		t.Errorf("parsed %q, want %q", labels, want)
	}
	for _, tc := range []struct {
		entries []string
		want    string
	}{
		{[]string{"nope:m"}, "not valid"},
		{[]string{"anthropic:claude-sonnet-5.5"}, "the --provider and --model of the run itself"},
		{[]string{"claude:claude-sonnet-5.5"}, "the --provider and --model of the run itself"},
		{[]string{"openai:x", "openai:x"}, "listed twice"},
	} {
		if _, err := ParseCompare(tc.entries, "anthropic", "claude-sonnet-5.5"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: err %v, want %q", tc.entries, err, tc.want)
		}
	}
}

const twoDrift = `{"drift":[` +
	`{"id":"DRIFT-001","severity":"WARN","description":"same issue","evidence":[{"path":"internal/store/store.go","symbol":"Foo","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"z"},` +
	`{"id":"DRIFT-002","severity":"CRITICAL","description":"only the compared model","evidence":[{"path":"internal/other/other.go","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"z"}` +
	`],"violations":[]}`

func runCompare(t *testing.T, opts Options, gens map[string]*batchGen, compare []CompareModel) (*schema.PartialReport, []string, error) {
	t.Helper()
	orig := NewProvider
	NewProvider = func(_, model string) (Provider, error) {
		g, ok := gens[model]
		if !ok {
			return nil, fmt.Errorf("no model %q", model)
		}
		return g, nil
	}
	t.Cleanup(func() { NewProvider = orig })
	var mu sync.Mutex
	var warnings []string
	opts.Warnf = func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		warnings = append(warnings, fmt.Sprintf(f, a...))
	}
	opts.MaxTokens = 100
	report, err := AnalyzeCompare(context.Background(), items("SPEC", 5), items("PLAN", 4), testIndex(), loadGeneralProfile(t), opts, compare)
	return report, warnings, err
}

func TestAnalyzeCompare(t *testing.T) {
	primary := &batchGen{model: "m", findings: oneDrift}
	other := &batchGen{model: "c", findings: twoDrift}
	report, warnings, err := runCompare(t, Options{Provider: "anthropic", Model: "m", CoverageBatch: 4, Concurrency: 2},
		map[string]*batchGen{"m": primary, "c": other}, []CompareModel{{Provider: "openai", Model: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Drift) != 2 || !*report.Drift[0].Consensus || *report.Drift[1].Consensus ||
		report.Drift[1].Description != "only the compared model" || report.Drift[1].ID != "DRIFT-002" {
		t.Fatalf("drift: %+v", report.Drift)
	}
	if strings.Join(report.Meta.Models, " ") != "anthropic:m openai:c" || report.Meta.FindingsUnconfirmed != 1 || len(report.Meta.ModelsFailed) != 0 {
		t.Errorf("meta: models %q, unconfirmed %d, failed %v", report.Meta.Models, report.Meta.FindingsUnconfirmed, report.Meta.ModelsFailed)
	}
	if !report.Meta.CoverageComplete || len(report.Coverage.Spec) != 5 || len(report.Coverage.Plan) != 4 {
		t.Errorf("coverage comes from --model: complete %v, %d+%d", report.Meta.CoverageComplete, len(report.Coverage.Spec), len(report.Coverage.Plan))
	}
	// The --model run: a findings pass and three batches; the compared
	// model: one findings call and nothing about coverage.
	if report.Meta.Usage == nil || report.Meta.Usage.Calls != 5 {
		t.Errorf("usage %+v, want 5 calls in all", report.Meta.Usage)
	}
	if len(other.reqs) != 1 || strings.Contains(other.reqs[0].User, "ASSESS ONLY") || !strings.Contains(other.reqs[0].User, "report only drift and violations") {
		t.Errorf("compared model requests: %d", len(other.reqs))
	}
	if len(warnings) != 0 {
		t.Errorf("warnings: %q", warnings)
	}
}

func TestAnalyzeCompare_FailedModelIsLeftOut(t *testing.T) {
	gens := map[string]*batchGen{
		"m":   {model: "m", findings: oneDrift},
		"c":   {model: "c", findings: oneDrift},
		"bad": {model: "bad", findings: "not json"},
	}
	report, warnings, err := runCompare(t, Options{Provider: "anthropic", Model: "m", CoverageBatch: 4},
		gens, []CompareModel{{Provider: "openai", Model: "bad"}, {Provider: "openai", Model: "c"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(report.Meta.Models, " ") != "anthropic:m openai:c" {
		t.Errorf("models %q", report.Meta.Models)
	}
	if len(report.Meta.ModelsFailed) != 1 || report.Meta.ModelsFailed[0].Model != "openai:bad" || !strings.Contains(report.Meta.ModelsFailed[0].Error, "invalid") {
		t.Errorf("failed: %+v", report.Meta.ModelsFailed)
	}
	if len(report.Drift) != 1 || !*report.Drift[0].Consensus {
		t.Errorf("the two models that answered agree: %+v", report.Drift)
	}
	// --model: a findings pass and 3 batches; c: 1; bad: 1 and its repair.
	if report.Meta.Usage == nil || report.Meta.Usage.Calls != 7 {
		t.Errorf("usage %+v, want 7 calls: a failed model's calls count too", report.Meta.Usage)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "compare openai:bad failed") {
		t.Errorf("warnings: %q", warnings)
	}
}

func TestAnalyzeCompare_AllComparedModelsFail(t *testing.T) {
	report, _, err := runCompare(t, Options{Provider: "anthropic", Model: "m", CoverageBatch: 4},
		map[string]*batchGen{"m": {model: "m", findings: oneDrift}}, []CompareModel{{Provider: "openai", Model: "missing"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Drift) != 1 || report.Drift[0].Consensus != nil || !report.Drift[0].Scored() || report.Meta.FindingsUnconfirmed != 0 {
		t.Errorf("with no model to compare, findings count as in a single run: %+v", report.Drift)
	}
	if len(report.Meta.ModelsFailed) != 1 {
		t.Errorf("failed: %+v", report.Meta.ModelsFailed)
	}
}

func TestAnalyzeCompare_PrimaryFailureFailsTheRun(t *testing.T) {
	_, _, err := runCompare(t, Options{Provider: "anthropic", Model: "m", CoverageBatch: 4},
		map[string]*batchGen{"m": {model: "m", findings: "not json"}, "c": {model: "c", findings: oneDrift}},
		[]CompareModel{{Provider: "openai", Model: "c"}})
	if !errors.Is(err, ErrInvalidModelOutput) {
		t.Errorf("err = %v, want the --model run's error", err)
	}
}

func TestAnalyzeCompare_Cached(t *testing.T) {
	store, err := cache.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gens := map[string]*batchGen{"m": {model: "m", findings: oneDrift}, "c": {model: "c", findings: twoDrift}}
	opts := Options{Provider: "anthropic", Model: "m", CoverageBatch: 4, Cache: store}
	compare := []CompareModel{{Provider: "openai", Model: "c"}}
	first, _, err := runCompare(t, opts, gens, compare)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(gens["m"].reqs) + len(gens["c"].reqs)
	second, _, err := runCompare(t, opts, gens, compare)
	if err != nil {
		t.Fatal(err)
	}
	if len(gens["m"].reqs)+len(gens["c"].reqs) != calls {
		t.Errorf("a repeated run made calls")
	}
	if !second.Meta.Cached || second.Meta.Usage != nil || first.Meta.Cached {
		t.Errorf("cached: first %v, second %v (usage %+v)", first.Meta.Cached, second.Meta.Cached, second.Meta.Usage)
	}
	if len(second.Drift) != 2 || second.Meta.FindingsUnconfirmed != 1 || *second.Drift[1].Consensus {
		t.Errorf("cached merge differs: %+v", second.Drift)
	}
}

func TestSumUsage(t *testing.T) {
	cost := func(f float64) *float64 { return &f }
	got := sumUsage([]*schema.Usage{{Calls: 2, InputTokens: 10, CostUSD: cost(0.5)}, nil, {Calls: 1, InputTokens: 5, Retries: 1, CostUSD: cost(0.25)}})
	if got.Calls != 3 || got.InputTokens != 15 || got.Retries != 1 || got.CostUSD == nil || *got.CostUSD != 0.75 {
		t.Errorf("sum %+v", got)
	}
	if got := sumUsage([]*schema.Usage{{Calls: 1, CostUSD: cost(1)}, {Calls: 1}}); got.CostUSD != nil {
		t.Error("cost is unknown when one run did not report it")
	}
	if sumUsage([]*schema.Usage{nil, nil}) != nil {
		t.Error("all cached: no usage")
	}
}
