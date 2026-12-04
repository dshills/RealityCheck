package eval

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/dshills/realitycheck/internal/schema"
)

// Rate is hits out of trials.
type Rate struct{ Hits, Trials int }

func (r *Rate) add(hit bool) {
	r.Trials++
	if hit {
		r.Hits++
	}
}

// String is "9/12 (75%)", or "—" with no trials.
func (r Rate) String() string {
	if r.Trials == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", r.Hits, r.Trials, 100*float64(r.Hits)/float64(r.Trials))
}

// Interval is the Wilson 95% interval, in percent.
func (r Rate) Interval() string {
	if r.Trials == 0 {
		return ""
	}
	const z = 1.96
	n := float64(r.Trials)
	p := float64(r.Hits) / n
	den := 1 + z*z/n
	mid := (p + z*z/(2*n)) / den
	half := z * math.Sqrt(p*(1-p)/n+z*z/(4*n*n)) / den
	return fmt.Sprintf("%.0f–%.0f%%", 100*math.Max(0, mid-half), 100*math.Min(1, mid+half))
}

// ModelSummary aggregates one model's results.
type ModelSummary struct {
	Model string
	// Over seeded runs, per defect kind and overall.
	Found        map[string]*Rate
	AllFound     Rate
	CriticalHits Rate // violations matched by a CRITICAL finding
	Precision    Rate // seeded-run findings that match a label
	// Over clean runs.
	CleanFlagged  Rate // any drift or violation
	CleanCritical Rate // any CRITICAL finding
	CleanAligned  Rate // verdict ALIGNED
	FalseGaps     int  // items reported PARTIAL or NOT_IMPLEMENTED on clean code
	Expected      Rate // seeded: VIOLATION; clean: below DRIFT_DETECTED
	Provisional   int
	Failed        int
	Runs          int
	ByDefect      map[string]*Rate // "case/mutation"
	Errors        []string
	Unmatched     []string
	CleanFindings []string
	Seconds       float64
	Cost          float64
	CostKnown     bool
	Succeeded     int
}

// Summarize aggregates results per model, in the order models first appear.
func Summarize(results []Result, cases []Case) []*ModelSummary {
	byCase := map[string]Case{}
	for _, c := range cases {
		byCase[c.ID] = c
	}
	var order []string
	sums := map[string]*ModelSummary{}
	for _, r := range results {
		s, ok := sums[r.Model]
		if !ok {
			s = &ModelSummary{Model: r.Model, Found: map[string]*Rate{KindDrift: {}, KindViolation: {}, KindGap: {}}, ByDefect: map[string]*Rate{}, CostKnown: true}
			sums[r.Model] = s
			order = append(order, r.Model)
		}
		s.Runs++
		if r.Error != "" || r.Grade == nil {
			s.Failed++
			s.Errors = append(s.Errors, fmt.Sprintf("%s-%s #%d: %s", r.Case, variantName(r.Seeded), r.Run, firstLine(r.Error)))
			continue
		}
		s.Succeeded++
		s.Seconds += r.Seconds
		if r.CostUSD != nil {
			s.Cost += *r.CostUSD
		} else {
			s.CostKnown = false
		}
		g := r.Grade
		if g.Provisional {
			s.Provisional++
		}
		escalated := g.Verdict == schema.VerdictDriftDetected || g.Verdict == schema.VerdictViolation
		if !r.Seeded {
			s.CleanFlagged.add(g.Findings > 0)
			s.CleanCritical.add(g.Critical)
			s.CleanAligned.add(g.Verdict == schema.VerdictAligned)
			s.FalseGaps += g.NotImplemented
			s.Expected.add(!escalated)
			for _, u := range g.Unmatched {
				s.CleanFindings = append(s.CleanFindings, fmt.Sprintf("%s #%d: %s", r.Case, r.Run, firstLine(u)))
			}
			continue
		}
		s.Expected.add(g.Verdict == schema.VerdictViolation)
		for _, m := range byCase[r.Case].Mutations {
			hit := g.Found[m.ID]
			s.Found[m.Kind].add(hit)
			s.AllFound.add(hit)
			key := r.Case + "/" + m.ID
			if s.ByDefect[key] == nil {
				s.ByDefect[key] = &Rate{}
			}
			s.ByDefect[key].add(hit)
			if m.Kind == KindViolation {
				s.CriticalHits.add(g.FoundCritical[m.ID])
			}
		}
		matched := g.Findings - len(g.Unmatched)
		for i := 0; i < g.Findings; i++ {
			s.Precision.add(i < matched)
		}
		for _, u := range g.Unmatched {
			s.Unmatched = append(s.Unmatched, fmt.Sprintf("%s #%d: %s", r.Case, r.Run, firstLine(u)))
		}
	}
	out := make([]*ModelSummary, 0, len(order))
	for _, m := range order {
		out = append(out, sums[m])
	}
	return out
}

// costPerRun is the average reported cost of a successful run, or "—".
func (s *ModelSummary) costPerRun() string {
	if !s.CostKnown || s.Succeeded == 0 {
		return "—"
	}
	return fmt.Sprintf("%.4f", s.Cost/float64(s.Succeeded))
}

func (s *ModelSummary) falseGapsPerRun() string {
	if s.CleanFlagged.Trials == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f", float64(s.FalseGaps)/float64(s.CleanFlagged.Trials))
}

func (s *ModelSummary) secondsPerRun() string {
	if s.Succeeded == 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f", s.Seconds/float64(s.Succeeded))
}

// Markdown renders the comparison table and each model's details.
func Markdown(sums []*ModelSummary, provider string, runs int) string {
	var sb strings.Builder
	sb.WriteString("# RealityCheck eval\n\n")
	fmt.Fprintf(&sb, "Provider `%s`, %d runs of each case variant per model. Seeded runs carry every defect of a case at once; clean runs carry none.\n\n", provider, runs)
	sb.WriteString("| Model | Defects found | Violations | Drift | Gaps | Violations rated CRITICAL | Clean runs flagged | False gaps per clean run | Expected verdict | Failed runs | $ per run | Seconds per run |\n")
	sb.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, s := range sums {
		fmt.Fprintf(&sb, "| `%s` | %s | %s | %s | %s | %s | %s | %s | %s | %d/%d | %s | %s |\n",
			s.Model, s.AllFound, s.Found[KindViolation], s.Found[KindDrift], s.Found[KindGap],
			s.CriticalHits, s.CleanFlagged, s.falseGapsPerRun(), s.Expected, s.Failed, s.Runs, s.costPerRun(), s.secondsPerRun())
	}
	sb.WriteString("\nDefects found: a drift or violation defect is found when a drift finding or violation cites its file and symbol; a gap, when its spec requirement is reported PARTIAL or NOT_IMPLEMENTED. Clean runs flagged: clean runs with any drift finding or violation. False gaps per clean run: spec and plan items reported PARTIAL or NOT_IMPLEMENTED on clean code, on average; a model that marks everything PARTIAL would find every gap, and this is what it would cost. Expected verdict: VIOLATION on seeded runs, below DRIFT_DETECTED on clean ones.\n")

	for _, s := range sums {
		fmt.Fprintf(&sb, "\n## `%s`\n\n", s.Model)
		sb.WriteString("| Measure | Result | 95% interval |\n|---|---|---|\n")
		row := func(name string, r Rate) { fmt.Fprintf(&sb, "| %s | %s | %s |\n", name, r, r.Interval()) }
		row("Defects found", s.AllFound)
		row("Violations found", *s.Found[KindViolation])
		row("Drift found", *s.Found[KindDrift])
		row("Gaps found", *s.Found[KindGap])
		row("Violations rated CRITICAL", s.CriticalHits)
		row("Seeded-run findings that match a label", s.Precision)
		row("Clean runs flagged", s.CleanFlagged)
		row("Clean runs with a CRITICAL", s.CleanCritical)
		row("Clean runs ALIGNED", s.CleanAligned)
		row("Expected verdict", s.Expected)
		fmt.Fprintf(&sb, "\nFalse gaps on clean code: %d. Provisional runs: %d. Failed runs: %d of %d. Per successful run: $%s, %s s.\n",
			s.FalseGaps, s.Provisional, s.Failed, s.Runs, s.costPerRun(), s.secondsPerRun())

		keys := make([]string, 0, len(s.ByDefect))
		for k := range s.ByDefect {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		sb.WriteString("\n| Defect | Found |\n|---|---|\n")
		for _, k := range keys {
			fmt.Fprintf(&sb, "| %s | %s |\n", k, s.ByDefect[k])
		}
		if len(s.Errors) > 0 {
			sb.WriteString("\nFailed runs:\n\n")
			for _, e := range s.Errors {
				fmt.Fprintf(&sb, "- %s\n", e)
			}
		}
		if len(s.CleanFindings) > 0 {
			sb.WriteString("\nFindings on clean code (each is a false alarm unless the clean case has a real gap):\n\n")
			for _, u := range s.CleanFindings {
				fmt.Fprintf(&sb, "- %s\n", u)
			}
		}
		if len(s.Unmatched) > 0 {
			sb.WriteString("\nSeeded-run findings that match no label (read before trusting the precision figure):\n\n")
			for _, u := range s.Unmatched {
				fmt.Fprintf(&sb, "- %s\n", u)
			}
		}
	}
	return sb.String()
}
