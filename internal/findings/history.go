package findings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dshills/realitycheck/internal/schema"
)

// Check identifies a check whose runs are compared: the same spec, plan,
// and code root, checked with the same --phase and --since. Paths are
// absolute.
type Check struct {
	Spec     string `json:"spec"`
	Plan     string `json:"plan"`
	CodeRoot string `json:"code_root"`
	Phase    string `json:"phase,omitempty"`
	Since    string `json:"since,omitempty"`
}

func (c Check) key() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{c.Spec, c.Plan, c.CodeRoot, c.Phase, c.Since}, "\x00")))
	return hex.EncodeToString(sum[:])
}

// Entry is a remembered run: its check, when it ran, and its findings
// after the baseline was applied.
type Entry struct {
	Check Check     `json:"check"`
	Time  time.Time `json:"time"`
	// ChangedFiles is the --since scope of the run, if it had one.
	ChangedFiles []string              `json:"changed_files,omitempty"`
	Drift        []schema.DriftFinding `json:"drift"`
	Violations   []schema.Violation    `json:"violations"`
}

// History remembers the last run of each check, one file per check.
type History struct{ dir string }

// OpenHistory returns the history kept in dir, which is created on save.
func OpenHistory(dir string) *History { return &History{dir: dir} }

func (h *History) path(c Check) string { return filepath.Join(h.dir, c.key()+".json") }

// Last returns the previous run of the check, if one was remembered and
// can be read.
func (h *History) Last(c Check) (*Entry, bool) {
	b, err := os.ReadFile(h.path(c))
	if err != nil {
		return nil, false
	}
	var e Entry
	if json.Unmarshal(b, &e) != nil || e.Check != c {
		return nil, false
	}
	return &e, true
}

// Save remembers a run as the check's last.
func (h *History) Save(c Check, r *schema.PartialReport, changed []string) error {
	e := Entry{Check: c, Time: time.Now().UTC(), ChangedFiles: changed, Drift: r.Drift, Violations: r.Violations}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return fmt.Errorf("history: %w", err)
	}
	tmp, err := os.CreateTemp(h.dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("history: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("history: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("history: %w", err)
	}
	if err := os.Rename(tmp.Name(), h.path(c)); err != nil {
		return fmt.Errorf("history: %w", err)
	}
	return nil
}

// ForRoot returns the remembered runs over a code root, newest first.
func (h *History) ForRoot(root string) []Entry {
	dirents, err := os.ReadDir(h.dir)
	if err != nil {
		return nil
	}
	var out []Entry
	for _, d := range dirents {
		if !strings.HasSuffix(d.Name(), ".json") || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(h.dir, d.Name()))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(b, &e) == nil && e.Check.CodeRoot == root {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b Entry) int { return b.Time.Compare(a.Time) })
	return out
}

// Items lists the entry's findings.
func (e *Entry) Items() []Item {
	return Items(&schema.PartialReport{Drift: e.Drift, Violations: e.Violations})
}

// Diff marks each current finding new or persisting against the previous
// run and lists the previous findings that are resolved. A previous
// finding matches a current one when they share a cited location,
// whatever their kinds; a model may report one issue as drift in one run
// and as a violation in the next. With inScope set (a --since run), a
// previous finding citing no file in scope is counted out of scope rather
// than resolved; one the baseline now accepts is neither.
func Diff(prev []Item, r *schema.PartialReport, inScope func(path string) bool, baseline *Baseline) *schema.Delta {
	d := &schema.Delta{}
	cur := Items(r)
	mark := func(locs []string) string {
		for _, p := range prev {
			if shares(p.Locations, locs) {
				return schema.DeltaPersisting
			}
		}
		return schema.DeltaNew
	}
	for i := range r.Drift {
		r.Drift[i].Delta = mark(Locations(r.Drift[i].Evidence))
	}
	for i := range r.Violations {
		r.Violations[i].Delta = mark(Locations(r.Violations[i].Evidence))
	}
	for _, it := range cur {
		if mark(it.Locations) == schema.DeltaNew {
			d.New++
		} else {
			d.Persisting++
		}
	}
	for _, p := range prev {
		matched := slices.ContainsFunc(cur, func(c Item) bool { return shares(p.Locations, c.Locations) })
		switch {
		case matched:
		case baseline != nil && baseline.accepts(p.Kind, p.Locations):
		case inScope != nil && !slices.ContainsFunc(p.Locations, func(loc string) bool { return inScope(locationPath(loc)) }):
			d.OutOfScope++
		default:
			d.Resolved = append(d.Resolved, schema.ResolvedFinding{Fingerprint: p.Fingerprint, Kind: p.Kind, Description: p.Description})
		}
	}
	return d
}

// locationPath is the file part of a location ("store.go:Delete" -> "store.go").
func locationPath(loc string) string {
	if i := strings.LastIndex(loc, ":"); i >= 0 {
		return loc[:i]
	}
	return loc
}
