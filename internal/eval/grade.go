package eval

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dshills/realitycheck/internal/mdparse"
	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/internal/spec"
)

// Grade is one graded run.
type Grade struct {
	Verdict     schema.Verdict `json:"verdict"`
	Score       int            `json:"score"`
	Provisional bool           `json:"provisional,omitempty"`
	// Findings counts drift findings and violations; Critical is true when
	// any of them is CRITICAL.
	Findings int  `json:"findings"`
	Critical bool `json:"critical,omitempty"`
	// NotImplemented counts spec and plan items reported PARTIAL or
	// NOT_IMPLEMENTED. On clean code each is a false gap.
	NotImplemented int `json:"not_implemented"`
	// Found and FoundCritical are keyed by mutation ID, for seeded runs.
	// FoundCritical holds violations a CRITICAL finding matched.
	Found         map[string]bool `json:"found,omitempty"`
	FoundCritical map[string]bool `json:"found_critical,omitempty"`
	// Unmatched lists findings that match no label: on a clean run, every
	// finding.
	Unmatched []string `json:"unmatched,omitempty"`
}

// requirementIDs returns a spec's numbered requirements.
func requirementIDs(specPath string) ([]spec.Item, error) {
	items, err := spec.Parse(specPath)
	if err != nil {
		return nil, err
	}
	return mdparse.RequiredItems(items), nil
}

// matchItem returns the ID of the one requirement whose text contains
// anchor, case-insensitively.
func matchItem(items []spec.Item, anchor string) (string, error) {
	want := strings.ToLower(anchor)
	var ids []string
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Text), want) {
			ids = append(ids, it.ID)
		}
	}
	if len(ids) != 1 {
		return "", fmt.Errorf("item %q matches %d requirements %v, want 1", anchor, len(ids), ids)
	}
	return ids[0], nil
}

// GradeReport grades a report on a case, clean or seeded. specItems are the
// spec's numbered requirements, which locate each gap's item.
func GradeReport(c Case, seeded bool, r *schema.Report, specItems []spec.Item) Grade {
	g := Grade{
		Verdict:     r.Summary.Verdict,
		Score:       r.Summary.Score,
		Provisional: !r.Meta.CoverageComplete,
	}
	type finding struct {
		desc     string
		severity schema.Severity
		evidence []schema.Evidence
		specID   string // violations only
	}
	// Only scored findings are graded: with --compare, those not every
	// model reported do not affect the verdict, so they are not counted.
	var findings []finding
	for _, d := range r.Drift {
		if d.Scored() {
			findings = append(findings, finding{"drift: " + d.Description, d.Severity, d.Evidence, ""})
		}
	}
	for _, v := range r.Violations {
		if v.Scored() {
			findings = append(findings, finding{"violation: " + v.Description, v.Severity, v.Evidence, v.SpecID})
		}
	}
	g.Findings = len(findings)
	for _, f := range findings {
		if f.severity == schema.SeverityCritical {
			g.Critical = true
		}
	}
	status := map[string]schema.CoverageStatus{}
	for _, e := range r.Coverage.Spec {
		status[e.ID] = e.Status
		if gapStatus(e.Status) {
			g.NotImplemented++
		}
	}
	for _, e := range r.Coverage.Plan {
		if gapStatus(e.Status) {
			g.NotImplemented++
		}
	}
	if !seeded {
		for _, f := range findings {
			g.Unmatched = append(g.Unmatched, f.desc)
		}
		return g
	}

	g.Found = map[string]bool{}
	g.FoundCritical = map[string]bool{}
	matched := make([]bool, len(findings))
	for _, m := range c.Mutations {
		switch m.Kind {
		case KindGap:
			// A gap is found when its requirement's coverage shows it, or a
			// violation names the requirement (models often report a missing
			// requirement as a violation of it).
			id, err := matchItem(specItems, m.Item)
			if err != nil {
				continue
			}
			if gapStatus(status[id]) {
				g.Found[m.ID] = true
			}
			for i, f := range findings {
				if f.specID == id {
					matched[i] = true
					g.Found[m.ID] = true
				}
			}
		default:
			for i, f := range findings {
				if len(m.Evidence) > 0 && cites(f.evidence, m.Evidence) {
					matched[i] = true
					g.Found[m.ID] = true
					if m.Kind == KindViolation && f.severity == schema.SeverityCritical {
						g.FoundCritical[m.ID] = true
					}
				}
			}
		}
	}
	for i, f := range findings {
		if !matched[i] {
			g.Unmatched = append(g.Unmatched, f.desc)
		}
	}
	return g
}

func gapStatus(s schema.CoverageStatus) bool {
	return s == schema.StatusNotImplemented || s == schema.StatusPartial
}

// cites reports whether any evidence names one of the labeled locations: the
// same file and, when the label has a symbol, the same declared name.
func cites(evidence []schema.Evidence, labels []Location) bool {
	for _, ev := range evidence {
		for _, l := range labels {
			if filepath.Clean(ev.Path) != filepath.Clean(filepath.FromSlash(l.Path)) {
				continue
			}
			if l.Symbol == "" || bareSymbol(ev.Symbol) == l.Symbol {
				return true
			}
		}
	}
	return false
}

// bareSymbol reduces a cited symbol to its declared name: "Store.Delete",
// "(*Store).Delete", and "Delete()" all become "Delete".
func bareSymbol(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "func ")
	s = strings.TrimPrefix(s, "type ")
	if strings.HasPrefix(s, "(") {
		if i := strings.Index(s, ")"); i >= 0 {
			s = strings.TrimLeft(s[i+1:], " .")
		}
	}
	if i := strings.IndexAny(s, "( ["); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "."); i >= 0 {
		s = s[i+1:]
	}
	return strings.Trim(s, "*")
}
