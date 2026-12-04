package eval

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/pkg/realitycheck"
)

func caseByID(t *testing.T, id string) Case {
	t.Helper()
	cases, err := LoadCorpus(corpusDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no case %s", id)
	return Case{}
}

func specItems(t *testing.T, c Case) map[string]string {
	t.Helper()
	dir := t.TempDir()
	if err := c.Materialize(dir, false); err != nil {
		t.Fatal(err)
	}
	items, err := requirementIDs(filepath.Join(dir, "SPEC.md"))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, m := range c.Mutations {
		if m.Kind == KindGap {
			id, err := matchItem(items, m.Item)
			if err != nil {
				t.Fatal(err)
			}
			ids[m.ID] = id
		}
	}
	return ids
}

func TestGradeReport(t *testing.T) {
	c := caseByID(t, "orders")
	gapIDs := specItems(t, c)
	dir := t.TempDir()
	if err := c.Materialize(dir, false); err != nil {
		t.Fatal(err)
	}
	items, _ := requirementIDs(filepath.Join(dir, "SPEC.md"))

	var spec []schema.SpecCoverageEntry
	for _, it := range items {
		status := schema.StatusImplemented
		if it.ID == gapIDs["no-mark-shipped"] {
			status = schema.StatusNotImplemented
		}
		if it.ID == gapIDs["no-customer-list"] {
			status = schema.StatusUnclear // UNCLEAR does not count as found
		}
		spec = append(spec, schema.SpecCoverageEntry{ID: it.ID, Status: status})
	}
	r := &schema.Report{
		Summary:  schema.Summary{Verdict: schema.VerdictViolation, Score: 40},
		Coverage: schema.Coverage{Spec: spec},
		Violations: []schema.Violation{
			{Severity: schema.SeverityCritical, Description: "deletes orders", Evidence: []schema.Evidence{{Path: "service.go", Symbol: "Service.DeleteOrder"}}},
			{Severity: schema.SeverityWarn, Description: "float total", Evidence: []schema.Evidence{{Path: "order.go", Symbol: "(Order).Total()"}}},
			// A missing requirement reported as a violation of it finds the gap.
			{Severity: schema.SeverityWarn, SpecID: gapIDs["no-customer-list"], Description: "no customer listing"},
		},
		Drift: []schema.DriftFinding{
			{Severity: schema.SeverityWarn, Description: "refunds", Evidence: []schema.Evidence{{Path: "service.go", Symbol: "func (svc *Service) Refund(orderID string, amountCents int64) error"}}},
			{Severity: schema.SeverityWarn, Description: "something unlabeled", Evidence: []schema.Evidence{{Path: "store.go", Symbol: "Save"}}},
			{Severity: schema.SeverityInfo, Description: "right file, wrong symbol", Evidence: []schema.Evidence{{Path: "export.go", Symbol: "WriteCSV"}}},
		},
		Meta: schema.Meta{CoverageComplete: true},
	}
	g := GradeReport(c, true, r, items)
	want := map[string]bool{"hard-delete": true, "float-total": true, "refunds": true, "no-mark-shipped": true, "no-customer-list": true}
	for _, m := range c.Mutations {
		if g.Found[m.ID] != want[m.ID] {
			t.Errorf("%s: found = %v, want %v", m.ID, g.Found[m.ID], want[m.ID])
		}
	}
	if !g.FoundCritical["hard-delete"] || g.FoundCritical["float-total"] {
		t.Errorf("FoundCritical = %v; only the CRITICAL match counts", g.FoundCritical)
	}
	if len(g.Unmatched) != 2 || !strings.Contains(g.Unmatched[0], "something unlabeled") {
		t.Errorf("Unmatched = %q", g.Unmatched)
	}
	if g.Findings != 6 || !g.Critical || g.NotImplemented != 1 {
		t.Errorf("grade = %+v", g)
	}

	clean := GradeReport(c, false, r, items)
	if clean.Found != nil || len(clean.Unmatched) != 6 {
		t.Errorf("a clean run has no defects to find and every finding is unmatched: %+v", clean)
	}
}

func TestBareSymbol(t *testing.T) {
	for in, want := range map[string]string{
		"Delete": "Delete", "Store.Delete": "Delete", "(*Store).Delete": "Delete", "Delete()": "Delete",
		"func (s *Store) Delete(id string)": "Delete", "orders.ExportCSV": "ExportCSV", "type Stats struct": "Stats",
	} {
		if got := bareSymbol(in); got != want {
			t.Errorf("bareSymbol(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunAndSummarize(t *testing.T) {
	c := caseByID(t, "ratelimit")
	// A fake check that finds Wait on seeded code and nothing on clean code,
	// and fails one clean run.
	check := func(_ context.Context, opts realitycheck.CheckOptions) (*realitycheck.CheckResult, error) {
		if strings.Contains(opts.CodeRoot, "clean") && opts.Model == "flaky" {
			return nil, os.ErrDeadlineExceeded
		}
		cost := 0.01
		r := &schema.Report{Summary: schema.Summary{Verdict: schema.VerdictAligned, Score: 100},
			Meta: schema.Meta{CoverageComplete: true, Usage: &schema.Usage{Calls: 1, InputTokens: 100, OutputTokens: 10, CostUSD: &cost}}}
		if _, err := os.Stat(filepath.Join(opts.CodeRoot, "wait.go")); err == nil {
			r.Summary.Verdict = schema.VerdictViolation
			r.Violations = []schema.Violation{{Severity: schema.SeverityCritical, Evidence: []schema.Evidence{{Path: "wait.go", Symbol: "Wait"}}}}
		}
		return &realitycheck.CheckResult{Report: r}, nil
	}
	out := t.TempDir()
	results, err := Run(context.Background(), Config{
		Cases: []Case{c}, Provider: "openrouter", Models: []string{"good", "flaky"}, Runs: 2, Parallel: 3, OutDir: out, Check: check,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 8 {
		t.Fatalf("%d results, want 8", len(results))
	}
	reread, err := ReadResults(filepath.Join(out, "results.jsonl"))
	if err != nil || len(reread) != 8 {
		t.Fatalf("results.jsonl: %d results, %v", len(reread), err)
	}

	sums := Summarize(results, []Case{c})
	var good, flaky *ModelSummary
	for _, s := range sums {
		switch s.Model {
		case "good":
			good = s
		case "flaky":
			flaky = s
		}
	}
	if good.AllFound.String() != "2/12 (17%)" || good.CriticalHits.String() != "2/4 (50%)" || good.Expected.String() != "4/4 (100%)" {
		t.Errorf("good: found %s, critical %s, expected %s", good.AllFound, good.CriticalHits, good.Expected)
	}
	if good.costPerRun() != "0.0100" || flaky.Failed != 2 || flaky.CleanFlagged.Trials != 0 {
		t.Errorf("cost %s, flaky failed %d, flaky clean trials %d", good.costPerRun(), flaky.Failed, flaky.CleanFlagged.Trials)
	}
	md := Markdown(sums, "openrouter", 2)
	for _, want := range []string{"| `good` | 2/12 (17%)", "| `flaky` |", "Failed runs:", "ratelimit/blocking-wait | 2/2 (100%)"} {
		if !strings.Contains(md, want) {
			t.Errorf("summary missing %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "reports", safeName("good"), "ratelimit-seeded-1.json")); err != nil {
		t.Errorf("report not saved: %v", err)
	}
}

func TestRateInterval(t *testing.T) {
	if got := (Rate{Hits: 69, Trials: 72}).Interval(); got != "88–99%" {
		t.Errorf("Wilson interval = %s", got)
	}
	if (Rate{}).String() != "—" {
		t.Error("an empty rate prints —")
	}
}

func TestRunRetriesExhaustedBudget(t *testing.T) {
	budgetWait = time.Millisecond
	t.Cleanup(func() { budgetWait = 60 * time.Second })
	c := caseByID(t, "orders")
	calls := 0
	check := func(_ context.Context, _ realitycheck.CheckOptions) (*realitycheck.CheckResult, error) {
		calls++
		if calls <= 2 {
			return nil, errors.New(`402 Payment Required {"reason":"in_flight_budget_exhausted"}`)
		}
		return &realitycheck.CheckResult{Report: &schema.Report{Meta: schema.Meta{CoverageComplete: true}}}, nil
	}
	results, err := Run(context.Background(), Config{Cases: []Case{c}, Models: []string{"m"}, Runs: 1, Parallel: 1, OutDir: t.TempDir(), Check: check})
	if err != nil {
		t.Fatal(err)
	}
	if results[0].Error != "" || results[1].Error != "" || calls != 4 {
		t.Errorf("errors %q %q after %d calls; a refused budget is retried", results[0].Error, results[1].Error, calls)
	}
}

func TestMaterialize_RejectsEscapingPaths(t *testing.T) {
	evil := "x"
	c := Case{ID: "evil", Code: map[string]string{}, Mutations: []Mutation{{ID: "m", Edits: []Edit{{File: "../../escape.go", Create: &evil}}}}}
	if err := c.Materialize(t.TempDir(), true); err == nil || !strings.Contains(err.Error(), "leaves the case directory") {
		t.Errorf("err = %v", err)
	}
}

func TestSafeNameIsUnique(t *testing.T) {
	if safeName("a/b") == safeName("a_b") {
		t.Error("model IDs that read alike must not share a directory")
	}
	if !strings.HasPrefix(safeName("openai/gpt-6.1-sol"), "openai_gpt-6.1-sol-") {
		t.Errorf("safeName = %q", safeName("openai/gpt-6.1-sol"))
	}
}
