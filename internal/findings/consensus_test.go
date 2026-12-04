package findings

import (
	"slices"
	"testing"

	"github.com/dshills/realitycheck/internal/schema"
)

func drift(id, path, symbol string) schema.DriftFinding {
	return schema.DriftFinding{ID: id, Severity: schema.SeverityWarn, Description: id,
		Evidence: []schema.Evidence{{Path: path, Symbol: symbol, Confidence: schema.ConfidenceHigh}}}
}

func violation(id, path, symbol string) schema.Violation {
	return schema.Violation{ID: id, Severity: schema.SeverityCritical, Description: id,
		Evidence: []schema.Evidence{{Path: path, Symbol: symbol, Confidence: schema.ConfidenceHigh}}}
}

func TestMerge(t *testing.T) {
	primary := ModelFindings{Model: "a:1",
		Drift: []schema.DriftFinding{
			drift("DRIFT-001", "store.go", "(*Store).Purge"), // B cites the bare name
			drift("DRIFT-002", "cache.go", "Evict"),          // B calls it a violation
			drift("DRIFT-003", "log.go", "Debug"),            // only A
			{ID: "DRIFT-004", Description: "cites nothing"},
		},
		Violations: []schema.Violation{violation("VIOLATION-001", "auth.go", "Login")},
	}
	other := ModelFindings{Model: "b:2",
		Drift: []schema.DriftFinding{
			drift("DRIFT-001", "store.go", "Purge"),
			drift("DRIFT-002", "metrics.go", "Count"), // only B
			{ID: "DRIFT-003", Description: "cites nothing"},
		},
		Violations: []schema.Violation{
			violation("VIOLATION-001", "cache.go", "Evict"),
			violation("VIOLATION-002", "auth.go", "Login"),
		},
	}
	gotDrift, gotViol, unconfirmed := Merge([]ModelFindings{primary, other})

	type row struct {
		id, desc  string
		consensus bool
		models    string
	}
	var rows []row
	for _, d := range gotDrift {
		rows = append(rows, row{d.ID, d.Description, *d.Consensus, join(d.Models)})
	}
	for _, v := range gotViol {
		rows = append(rows, row{v.ID, v.Description, *v.Consensus, join(v.Models)})
	}
	want := []row{
		{"DRIFT-001", "DRIFT-001", true, "a:1 b:2"},
		{"DRIFT-002", "DRIFT-002", true, "a:1 b:2"}, // kind differs: still one issue, kept as A's drift
		{"DRIFT-003", "DRIFT-003", false, "a:1"},
		{"DRIFT-004", "cites nothing", false, "a:1"}, // cannot be matched
		{"DRIFT-005", "DRIFT-002", false, "b:2"}, // B's own, renumbered after A's
		{"DRIFT-006", "cites nothing", false, "b:2"},
		{"VIOLATION-001", "VIOLATION-001", true, "a:1 b:2"},
	}
	if !slices.Equal(rows, want) {
		t.Errorf("merged:\n got %v\nwant %v", rows, want)
	}
	if unconfirmed != 4 {
		t.Errorf("unconfirmed = %d, want 4", unconfirmed)
	}
	for _, d := range gotDrift {
		wantConf := schema.ConfidenceHigh
		if !*d.Consensus {
			wantConf = schema.ConfidenceLow
		}
		for _, ev := range d.Evidence {
			if ev.Confidence != wantConf {
				t.Errorf("%s evidence confidence %s, want %s", d.ID, ev.Confidence, wantConf)
			}
		}
		if d.Scored() != *d.Consensus {
			t.Errorf("%s: scored %v with consensus %v", d.ID, d.Scored(), *d.Consensus)
		}
	}
	if primary.Drift[2].Evidence[0].Confidence != schema.ConfidenceHigh {
		t.Error("the inputs' evidence must not be modified")
	}
}

func TestMerge_ThreeModels(t *testing.T) {
	runs := []ModelFindings{
		{Model: "a", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X")}},
		{Model: "b", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X"), drift("DRIFT-002", "y.go", "Y")}},
		{Model: "c", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X"), drift("DRIFT-002", "y.go", "Y")}},
	}
	d, _, unconfirmed := Merge(runs)
	if len(d) != 2 || !*d[0].Consensus || join(d[0].Models) != "a b c" || *d[1].Consensus || join(d[1].Models) != "b c" {
		t.Errorf("merged: %+v", d)
	}
	if unconfirmed != 1 {
		t.Errorf("unconfirmed = %d, want 1 (two of three models is not consensus)", unconfirmed)
	}
}

func TestMerge_OneCitationConfirmsEveryFindingItMatches(t *testing.T) {
	runs := []ModelFindings{
		{Model: "a", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X")}, Violations: []schema.Violation{violation("VIOLATION-001", "x.go", "X")}},
		{Model: "b", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X")}},
	}
	d, v, unconfirmed := Merge(runs)
	if len(d) != 1 || len(v) != 1 || !*d[0].Consensus || !*v[0].Consensus || unconfirmed != 0 {
		t.Errorf("drift %+v, violations %+v, unconfirmed %d", d, v, unconfirmed)
	}
}

func TestMerge_OneRunIsUnchanged(t *testing.T) {
	run := ModelFindings{Model: "a", Drift: []schema.DriftFinding{drift("DRIFT-007", "x.go", "X")}}
	d, _, unconfirmed := Merge([]ModelFindings{run})
	if len(d) != 1 || d[0].ID != "DRIFT-007" || d[0].Consensus != nil || d[0].Models != nil || unconfirmed != 0 {
		t.Errorf("merged: %+v", d)
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}

func TestMerge_SameModelFindingsStayApart(t *testing.T) {
	runs := []ModelFindings{
		{Model: "a"},
		{Model: "b", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X"), drift("DRIFT-002", "x.go", "X")}},
	}
	d, _, unconfirmed := Merge(runs)
	if len(d) != 2 || unconfirmed != 2 {
		t.Errorf("two findings of one model are two findings: %+v", d)
	}
}

func TestMerge_JoiningAddsLocations(t *testing.T) {
	// b cites X and Y, so it links a's X finding to c's Y finding.
	b := drift("DRIFT-001", "x.go", "X")
	b.Evidence = append(b.Evidence, schema.Evidence{Path: "y.go", Symbol: "Y"})
	runs := []ModelFindings{
		{Model: "a", Drift: []schema.DriftFinding{drift("DRIFT-001", "x.go", "X")}},
		{Model: "b", Drift: []schema.DriftFinding{b}},
		{Model: "c", Drift: []schema.DriftFinding{drift("DRIFT-001", "y.go", "Y")}},
	}
	d, _, unconfirmed := Merge(runs)
	if len(d) != 1 || !*d[0].Consensus || unconfirmed != 0 {
		t.Errorf("merged: %+v", d)
	}
}
