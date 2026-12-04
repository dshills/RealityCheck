package findings

import (
	"path/filepath"

	"github.com/dshills/realitycheck/internal/schema"
)

// Options configures Apply. Every field is optional.
type Options struct {
	// Baseline suppresses accepted findings.
	Baseline *Baseline
	// History, with Check, compares this run with the check's previous one
	// and then remembers this run as its last.
	History *History
	Check   Check
	// Scoped is true for a --since run; ChangedFiles is then its scope.
	Scoped       bool
	ChangedFiles []string
}

// Apply runs after the analysis: it fingerprints every finding, removes
// those the baseline accepts (Meta.FindingsBaselined), and, with a history,
// sets each finding's delta and the report's Delta before remembering the
// run. A first run of a check marks every finding new. The error reports
// only a failure to remember the run; the report is complete regardless.
func Apply(r *schema.PartialReport, o Options) error {
	Stamp(r)
	r.Meta.FindingsBaselined = o.Baseline.Suppress(r)
	if o.History == nil {
		return nil
	}
	var prev []Item
	if last, ok := o.History.Last(o.Check); ok {
		prev = last.Items()
	}
	var inScope func(string) bool
	if o.Scoped {
		scope := map[string]bool{}
		for _, f := range o.ChangedFiles {
			scope[filepath.ToSlash(f)] = true
		}
		inScope = func(path string) bool { return scope[path] }
	}
	r.Delta = Diff(prev, r, inScope, o.Baseline)
	return o.History.Save(o.Check, r, o.ChangedFiles)
}
