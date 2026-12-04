package findings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/dshills/realitycheck/internal/schema"
)

// DefaultBaselineName is the baseline file looked for in the code root,
// meant to be committed with the code.
const DefaultBaselineName = ".realitycheck-baseline.json"

// Baseline is the set of findings the user has accepted.
type Baseline struct {
	Version  int        `json:"version"`
	Accepted []Accepted `json:"accepted"`
}

// Accepted is one accepted finding. A later finding of the same kind that
// cites any of its locations is suppressed. The kind must match: accepting
// a drift finding on a helper must not hide a violation found in that code
// later.
type Accepted struct {
	Fingerprint string   `json:"fingerprint"`
	Kind        string   `json:"kind"`
	Locations   []string `json:"locations"`
	Description string   `json:"description,omitempty"`
	Reason      string   `json:"reason,omitempty"`
}

// LoadBaseline reads a baseline. A missing file is an empty baseline when
// optional is true, as for the default file; otherwise, and for any file
// that does not parse, it is an error: a baseline that silently stopped
// applying would let accepted findings fail a gate, or worse, hide that a
// typo disabled it.
func LoadBaseline(path string, optional bool) (*Baseline, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && optional {
		return &Baseline{Version: 1}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("baseline: %w", err)
	}
	var bl Baseline
	if err := json.Unmarshal(b, &bl); err != nil {
		return nil, fmt.Errorf("baseline: %s: %w", path, err)
	}
	for i, a := range bl.Accepted {
		if (a.Kind != KindDrift && a.Kind != KindViolation) || len(a.Locations) == 0 {
			return nil, fmt.Errorf("baseline: %s: entry %d needs kind drift or violation and at least one location", path, i+1)
		}
	}
	return &bl, nil
}

// Save writes the baseline, sorted by fingerprint so diffs stay small.
func (b *Baseline) Save(path string) error {
	b.Version = 1
	slices.SortFunc(b.Accepted, func(x, y Accepted) int {
		if x.Fingerprint != y.Fingerprint {
			if x.Fingerprint < y.Fingerprint {
				return -1
			}
			return 1
		}
		if x.Kind < y.Kind {
			return -1
		}
		if x.Kind > y.Kind {
			return 1
		}
		return 0
	})
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Add accepts an item, replacing an entry with the same fingerprint and
// kind. It reports whether the entry is new.
func (b *Baseline) Add(it Item, reason string) bool {
	entry := Accepted{Fingerprint: it.Fingerprint, Kind: it.Kind, Locations: it.Locations, Description: it.Description, Reason: reason}
	for i, a := range b.Accepted {
		if a.Fingerprint == it.Fingerprint && a.Kind == it.Kind {
			if reason == "" {
				entry.Reason = a.Reason
			}
			b.Accepted[i] = entry
			return false
		}
	}
	b.Accepted = append(b.Accepted, entry)
	return true
}

// Remove drops every entry with the fingerprint and reports how many.
func (b *Baseline) Remove(fingerprint string) int {
	n := len(b.Accepted)
	b.Accepted = slices.DeleteFunc(b.Accepted, func(a Accepted) bool { return a.Fingerprint == fingerprint })
	return n - len(b.Accepted)
}

// accepts reports whether the baseline accepts a finding of kind citing
// locs.
func (b *Baseline) accepts(kind string, locs []string) bool {
	for _, a := range b.Accepted {
		if a.Kind == kind && shares(a.Locations, locs) {
			return true
		}
	}
	return false
}

// Suppress removes the findings the baseline accepts and returns how many.
func (b *Baseline) Suppress(r *schema.PartialReport) int {
	if b == nil || len(b.Accepted) == 0 {
		return 0
	}
	before := len(r.Drift) + len(r.Violations)
	r.Drift = slices.DeleteFunc(r.Drift, func(d schema.DriftFinding) bool {
		return b.accepts(KindDrift, Locations(d.Evidence))
	})
	r.Violations = slices.DeleteFunc(r.Violations, func(v schema.Violation) bool {
		return b.accepts(KindViolation, Locations(v.Evidence))
	})
	return before - len(r.Drift) - len(r.Violations)
}
