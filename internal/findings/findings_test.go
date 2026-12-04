package findings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dshills/realitycheck/internal/schema"
)

func ev(path, sym string) schema.Evidence { return schema.Evidence{Path: path, Symbol: sym} }

func TestFingerprint(t *testing.T) {
	a := Fingerprint([]schema.Evidence{ev("store.go", "Store.Delete"), ev("service.go", "func DeleteOrder(id string) error")})
	b := Fingerprint([]schema.Evidence{ev("service.go", "DeleteOrder()"), ev("store.go", "(*Store).Delete"), ev("store.go", "func (s *Store) Delete(id string)")})
	if a == "" || a != b || len(a) != 16 {
		t.Errorf("same locations in any order and spelling must share a fingerprint: %q %q", a, b)
	}
	if a == Fingerprint([]schema.Evidence{ev("store.go", "Delete")}) {
		t.Error("different locations must differ")
	}
	if Fingerprint(nil) != "" || Fingerprint([]schema.Evidence{{Symbol: "X"}}) != "" {
		t.Error("a finding citing no path has no fingerprint")
	}
	if got := Locations([]schema.Evidence{ev("go.mod", ""), ev("./a/b.go", "T.M()")}); strings.Join(got, ",") != "a/b.go:T.M,go.mod" {
		t.Errorf("Locations = %v", got)
	}
}

func TestSymbolKey(t *testing.T) {
	for in, want := range map[string]string{
		"Store.Delete":    "Store.Delete",
		"(*Store).Delete": "Store.Delete",
		"Store.Delete()":  "Store.Delete",
		"func (s *Store) Delete(id string) error": "Store.Delete",
		"func (c *Cache[K, V]) Get(k K) V":        "Cache.Get",
		"Delete()":                                "Delete",
		"func DeleteOrder(id string) error":       "DeleteOrder",
		"type Store struct":                       "Store",
		"*Store":                                  "Store",
		"store.New":                               "store.New",
		"Store[T].Delete":                         "Store.Delete",
		"(*Store[T]).Get":                         "Store.Get",
		"Store[map[K]V].Get":                      "Store.Get",
		"func Map[T any, U any](xs []T) []U":      "Map",
		"(*pkg.Store).Delete":                     "Store.Delete",
		"pkg.Store.Delete":                        "Store.Delete",
		"":                                        "",
	} {
		if got := symbolKey(in); got != want {
			t.Errorf("symbolKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSameLocation_Receivers(t *testing.T) {
	store := []string{"cache.go:Store.Delete"}
	if shares(store, []string{"cache.go:Cache.Delete"}) {
		t.Error("same-named methods of two types are different code")
	}
	if !shares(store, []string{"cache.go:Delete"}) || !shares([]string{"cache.go:Delete"}, store) {
		t.Error("a bare name matches the qualified one")
	}
	if shares(store, []string{"other.go:Store.Delete"}) || shares(store, []string{"cache.go:Store.Get"}) {
		t.Error("another file or name is different code")
	}

	// A drift finding on Store.Delete is accepted; one on Cache.Delete in
	// the same file is not hidden by it.
	bl := &Baseline{}
	bl.Add(Item{Kind: KindDrift, Fingerprint: "f", Locations: store}, "")
	r := &schema.PartialReport{Drift: []schema.DriftFinding{
		{ID: "DRIFT-001", Evidence: []schema.Evidence{ev("cache.go", "(*Store).Delete")}},
		{ID: "DRIFT-002", Evidence: []schema.Evidence{ev("cache.go", "Cache.Delete")}},
	}}
	if bl.Suppress(r) != 1 || r.Drift[0].ID != "DRIFT-002" {
		t.Errorf("suppressed the wrong finding: %+v", r.Drift)
	}
}

func report() *schema.PartialReport {
	return &schema.PartialReport{
		Drift: []schema.DriftFinding{
			{ID: "DRIFT-001", Description: "refunds", Evidence: []schema.Evidence{ev("service.go", "Refund")}},
			{ID: "DRIFT-002", Description: "export", Evidence: []schema.Evidence{ev("export.go", "ExportCSV")}},
		},
		Violations: []schema.Violation{
			{ID: "VIOLATION-001", Description: "deletes", Evidence: []schema.Evidence{ev("store.go", "Delete"), ev("service.go", "DeleteOrder")}},
		},
	}
}

func TestBaselineSuppress(t *testing.T) {
	bl := &Baseline{}
	bl.Add(Item{Kind: KindDrift, Fingerprint: "f1", Locations: []string{"service.go:Refund"}}, "refunds are planned")
	// Same location, other kind: a violation found there later is not hidden.
	bl.Add(Item{Kind: KindDrift, Fingerprint: "f2", Locations: []string{"store.go:Delete"}}, "")
	r := report()
	if n := bl.Suppress(r); n != 1 {
		t.Fatalf("suppressed %d, want 1", n)
	}
	if len(r.Drift) != 1 || r.Drift[0].ID != "DRIFT-002" || len(r.Violations) != 1 {
		t.Errorf("drift %+v, violations %d", r.Drift, len(r.Violations))
	}
	var nilBaseline *Baseline
	if nilBaseline.Suppress(report()) != 0 {
		t.Error("no baseline suppresses nothing")
	}
}

func TestBaselineFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DefaultBaselineName)
	if bl, err := LoadBaseline(path, true); err != nil || len(bl.Accepted) != 0 {
		t.Errorf("a missing default baseline is empty: %v %v", bl, err)
	}
	if _, err := LoadBaseline(path, false); err == nil {
		t.Error("a missing explicit baseline is an error")
	}
	bl := &Baseline{}
	if !bl.Add(Item{Kind: KindViolation, Fingerprint: "bbb", Locations: []string{"b.go:B"}, Description: "b"}, "why b") ||
		!bl.Add(Item{Kind: KindDrift, Fingerprint: "aaa", Locations: []string{"a.go:A"}}, "") {
		t.Fatal("new entries")
	}
	if bl.Add(Item{Kind: KindViolation, Fingerprint: "bbb", Locations: []string{"b.go:B"}, Description: "b2"}, "") {
		t.Error("re-adding replaces")
	}
	if err := bl.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadBaseline(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Accepted) != 2 || got.Accepted[0].Fingerprint != "aaa" || got.Accepted[1].Reason != "why b" || got.Accepted[1].Description != "b2" {
		t.Errorf("round trip: %+v", got.Accepted)
	}
	if got.Remove("aaa") != 1 || len(got.Accepted) != 1 {
		t.Error("Remove")
	}
	for _, bad := range []string{"{not json", `{"accepted":[{"fingerprint":"x","kind":"oops","locations":["a"]}]}`, `{"accepted":[{"fingerprint":"x","kind":"drift"}]}`} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadBaseline(path, true); err == nil {
			t.Errorf("a malformed baseline must fail, not be ignored: %s", bad)
		}
	}
}

func TestApplyAndDiff(t *testing.T) {
	h := OpenHistory(t.TempDir())
	check := Check{Spec: "/p/SPEC.md", Plan: "/p/PLAN.md", CodeRoot: "/p"}

	first := report()
	if err := Apply(first, Options{History: h, Check: check}); err != nil {
		t.Fatal(err)
	}
	if first.Delta == nil || first.Delta.New != 3 || first.Delta.Persisting != 0 || len(first.Delta.Resolved) != 0 {
		t.Errorf("first run: every finding new, got %+v", first.Delta)
	}
	if first.Drift[0].Fingerprint == "" || first.Drift[0].Delta != schema.DeltaNew {
		t.Errorf("findings are stamped: %+v", first.Drift[0])
	}

	// Second run: the refund drift is fixed; the deletion is now reported
	// as drift citing only one of the two files (a kind flip and different
	// evidence); a new finding appears.
	second := &schema.PartialReport{
		Drift: []schema.DriftFinding{
			{ID: "DRIFT-001", Description: "export", Evidence: []schema.Evidence{ev("export.go", "ExportCSV")}},
			{ID: "DRIFT-002", Description: "deletes (reworded)", Evidence: []schema.Evidence{ev("store.go", "Delete")}},
			{ID: "DRIFT-003", Description: "new", Evidence: []schema.Evidence{ev("cache.go", "Purge")}},
		},
	}
	if err := Apply(second, Options{History: h, Check: check}); err != nil {
		t.Fatal(err)
	}
	d := second.Delta
	if d.New != 1 || d.Persisting != 2 || len(d.Resolved) != 1 || d.Resolved[0].Description != "refunds" {
		t.Errorf("second run delta = %+v", d)
	}
	if second.Drift[1].Delta != schema.DeltaPersisting || second.Drift[2].Delta != schema.DeltaNew {
		t.Errorf("deltas: %q %q", second.Drift[1].Delta, second.Drift[2].Delta)
	}

	// A different check (another phase) has its own history.
	other := report()
	if err := Apply(other, Options{History: h, Check: Check{Spec: "/p/SPEC.md", Plan: "/p/PLAN.md", CodeRoot: "/p", Phase: "Phase 2"}}); err != nil {
		t.Fatal(err)
	}
	if other.Delta.New != 3 {
		t.Errorf("another check starts fresh: %+v", other.Delta)
	}
	if got := h.ForRoot("/p"); len(got) != 2 {
		t.Errorf("ForRoot = %d entries, want 2", len(got))
	}
}

func TestDiff_ScopeAndBaseline(t *testing.T) {
	prev := Items(report())
	empty := &schema.PartialReport{}
	// Scoped to service.go: refund (service.go) and deletion (cites
	// service.go too) are resolved; export.go is out of scope.
	inScope := func(p string) bool { return p == "service.go" }
	d := Diff(prev, empty, inScope, nil)
	if len(d.Resolved) != 2 || d.OutOfScope != 1 {
		t.Errorf("scoped diff = %+v", d)
	}
	// Accepted in the meantime: neither resolved nor out of scope.
	bl := &Baseline{}
	bl.Add(Item{Kind: KindDrift, Fingerprint: "x", Locations: []string{"export.go:ExportCSV"}}, "")
	d = Diff(prev, empty, nil, bl)
	if len(d.Resolved) != 2 || d.OutOfScope != 0 {
		t.Errorf("baselined finding counted: %+v", d)
	}
}
