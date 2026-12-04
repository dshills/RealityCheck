package findings

import (
	"fmt"
	"slices"

	"github.com/dshills/realitycheck/internal/schema"
)

// ModelFindings is one model's drift findings and violations, for Merge.
type ModelFindings struct {
	Model      string // "provider:model"
	Drift      []schema.DriftFinding
	Violations []schema.Violation
}

// Merge combines the findings of several models (--compare). runs[0] is
// the --model run; the others are the compared models in order.
//
// Two findings from different models are the same issue when they share a
// cited location, the rule the delta uses across runs; the kind is not
// compared, since models report one issue as drift or as a violation. A
// finding joins every group started by another model that it shares a
// location with, adding its locations to the group's, or starts a group of
// its own; a model's own findings are never merged with each other. Each group is reported once, as its first member (the --model
// version when that model reported it), with Models listing the models
// that reported it and Consensus true when all of them did. A finding
// without consensus keeps its place but its evidence is marked LOW
// confidence, and it does not count toward the score or verdict. A finding
// that cites no code cannot be matched, so it has consensus only when a
// single model was compared.
//
// IDs are renumbered DRIFT-001, VIOLATION-001, … in report order. With one
// run, the findings are returned unchanged.
func Merge(runs []ModelFindings) (drift []schema.DriftFinding, violations []schema.Violation, unconfirmed int) {
	if len(runs) == 0 {
		return nil, nil, 0
	}
	if len(runs) == 1 {
		return runs[0].Drift, runs[0].Violations, 0
	}
	type group struct {
		drift     *schema.DriftFinding
		violation *schema.Violation
		origin    int      // the run whose finding started the group
		locs      []string // every location its members cite
		models    []bool
	}
	var groups []*group
	add := func(run int, d *schema.DriftFinding, v *schema.Violation, evidence []schema.Evidence) {
		locs := Locations(evidence)
		joined := false
		for _, g := range groups {
			// A model's own findings stay apart, as they would in a run
			// without --compare.
			if g.origin != run && len(locs) > 0 && shares(g.locs, locs) {
				g.models[run] = true
				g.locs = union(g.locs, locs)
				joined = true
			}
		}
		if joined {
			return
		}
		g := &group{drift: d, violation: v, origin: run, locs: locs, models: make([]bool, len(runs))}
		g.models[run] = true
		groups = append(groups, g)
	}
	for i, r := range runs {
		for j := range r.Drift {
			add(i, &r.Drift[j], nil, r.Drift[j].Evidence)
		}
		for j := range r.Violations {
			add(i, nil, &r.Violations[j], r.Violations[j].Evidence)
		}
	}

	for _, g := range groups {
		var models []string
		for i, ok := range g.models {
			if ok {
				models = append(models, runs[i].Model)
			}
		}
		consensus := len(models) == len(runs)
		if !consensus {
			unconfirmed++
		}
		switch {
		case g.violation != nil:
			v := *g.violation
			v.Models, v.Consensus = models, &consensus
			v.Evidence = slices.Clone(v.Evidence)
			if !consensus {
				lowConfidence(v.Evidence)
			}
			v.ID = fmt.Sprintf("VIOLATION-%03d", len(violations)+1)
			violations = append(violations, v)
		default:
			d := *g.drift
			d.Models, d.Consensus = models, &consensus
			d.Evidence = slices.Clone(d.Evidence)
			if !consensus {
				lowConfidence(d.Evidence)
			}
			d.ID = fmt.Sprintf("DRIFT-%03d", len(drift)+1)
			drift = append(drift, d)
		}
	}
	return drift, violations, unconfirmed
}

// union returns the sorted locations in a or b.
func union(a, b []string) []string {
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

func lowConfidence(evidence []schema.Evidence) {
	for i := range evidence {
		evidence[i].Confidence = schema.ConfidenceLow
	}
}
