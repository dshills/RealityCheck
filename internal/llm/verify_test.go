package llm

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/schema"
)

const storeSrc = `package store

// Store keeps values.
type Store struct{ m map[string]string }

// Delete removes a key.
func (s *Store) Delete(key string) { delete(s.m, key) }

// Get returns a value.
func (s *Store) Get(key string) string { return s.m[key] }

// Archive marks a key archived. Despite its name it deletes nothing.
func (s *Store) Archive(key string) { s.m[key+":archived"] = "1" }
`

func sourceRoot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "store.go"), []byte(storeSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDeclSource(t *testing.T) {
	root := sourceRoot(t)
	if got, _ := declSource(root, "store.go", "Delete", ""); len(got) != 1 || got[0] != "func (s *Store) Delete(key string) { delete(s.m, key) }" {
		t.Errorf("Delete = %q", got)
	}
	if got, _ := declSource(root, "store.go", "Store", ""); len(got) != 1 || got[0] != "Store struct{ m map[string]string }" {
		t.Errorf("Store = %q", got)
	}
	for _, bad := range [][2]string{{"../store.go", "Delete"}, {"missing.go", "Delete"}, {"store.go", "Nope"}} {
		if got, _ := declSource(root, bad[0], bad[1], ""); got != nil {
			t.Errorf("declSource(%q, %q) = %q, want nothing", bad[0], bad[1], got)
		}
	}
	long := "package x\n\nfunc Big() {\n" + strings.Repeat("\t_ = 1\n", 2000) + "}\n"
	if err := os.WriteFile(filepath.Join(root, "big.go"), []byte(long), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, truncated := declSource(root, "big.go", "Big", ""); len(got) != 1 || !truncated || len(got[0]) > maxSnippetBytes+40 || !strings.HasSuffix(got[0], "(truncated)") {
		t.Errorf("long declaration not capped: %q", got)
	}
}

// scripted answers each Generate call in turn and records the prompts.
type scripted struct {
	responses []string
	errs      []error
	prompts   []string
}

func (s *scripted) Complete(context.Context, string, string, int, float64) (string, error) {
	return "", fmt.Errorf("Complete must not be called")
}

func (s *scripted) Generate(_ context.Context, req Request) (Response, error) {
	i := len(s.prompts)
	s.prompts = append(s.prompts, req.User)
	if i < len(s.errs) && s.errs[i] != nil {
		return Response{}, s.errs[i]
	}
	return Response{Text: s.responses[i]}, nil
}

const verifyReport = `{"drift":[{"id":"DRIFT-001","severity":"CRITICAL","description":"Archive deletes data","evidence":[{"path":"store.go","symbol":"Archive"}],"why_unjustified":"no deletes allowed"}],
"violations":[{"id":"VIOLATION-001","severity":"CRITICAL","spec_id":"SPEC-001","description":"Delete removes keys","evidence":[{"path":"store.go","symbol":"Store.Delete"}]},
{"id":"VIOLATION-002","severity":"WARN","spec_id":"SPEC-001","description":"a warning","evidence":[{"path":"store.go","symbol":"Get"}]}],
"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]}],"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]}}`

func verifyIndex() codeindex.Index {
	return codeindex.Index{
		Files:   []codeindex.FileEntry{{Path: "store.go", Language: "Go"}},
		Symbols: []codeindex.SymbolEntry{{Path: "store.go", Symbol: "Store"}, {Path: "store.go", Symbol: "Delete"}, {Path: "store.go", Symbol: "Get"}, {Path: "store.go", Symbol: "Archive"}},
	}
}

func TestAnalyze_IncludeSourceWithdrawsFindings(t *testing.T) {
	p := &scripted{responses: []string{verifyReport,
		`{"verdicts":[{"id":"VIOLATION-001","verdict":"confirmed","reason":"it calls delete"},{"id":"DRIFT-001","verdict":"withdrawn","reason":"Archive only sets a flag"}]}`}}
	orig := NewProvider
	NewProvider = func(string, string) (Provider, error) { return p, nil }
	t.Cleanup(func() { NewProvider = orig })

	r, err := Analyze(context.Background(), items("SPEC", 1), items("PLAN", 1), verifyIndex(), loadGeneralProfile(t),
		Options{Model: "m", MaxTokens: 100, IncludeSource: true, SourceRoot: sourceRoot(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Drift) != 0 || len(r.Violations) != 2 {
		t.Errorf("drift %d, violations %d; the withdrawn drift goes, the rest stay", len(r.Drift), len(r.Violations))
	}
	if r.Meta.FindingsVerified != 2 || r.Meta.FindingsWithdrawn != 1 || r.Meta.Usage.Calls != 2 {
		t.Errorf("meta = %+v", r.Meta)
	}
	prompt := p.prompts[1]
	for _, want := range []string{"FINDING VIOLATION-001 (violation, CRITICAL)", "It contradicts SPEC-001: SPEC text 1",
		"--- store.go: Delete ---\nfunc (s *Store) Delete(key string) { delete(s.m, key) }", "func (s *Store) Archive"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("verification prompt missing %q", want)
		}
	}
	if strings.Contains(prompt, "VIOLATION-002") || strings.Contains(prompt, "func (s *Store) Get") {
		t.Error("only CRITICAL findings are verified")
	}
}

func TestAnalyze_IncludeSourceFailureKeepsFindings(t *testing.T) {
	p := &scripted{responses: []string{verifyReport, ""}, errs: []error{nil, fmt.Errorf("boom")}}
	orig := NewProvider
	NewProvider = func(string, string) (Provider, error) { return p, nil }
	t.Cleanup(func() { NewProvider = orig })
	r, err := Analyze(context.Background(), items("SPEC", 1), items("PLAN", 1), verifyIndex(), loadGeneralProfile(t),
		Options{Model: "m", MaxTokens: 100, IncludeSource: true, SourceRoot: sourceRoot(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Drift) != 1 || len(r.Violations) != 2 || r.Meta.FindingsVerified != 0 {
		t.Errorf("a failed verification must keep every finding: drift %d, violations %d, meta %+v", len(r.Drift), len(r.Violations), r.Meta)
	}
}

func TestCacheKey_IncludeSourceCoversBodies(t *testing.T) {
	root := sourceRoot(t)
	opts := Options{Provider: "p", Model: "m", SourceRoot: root}
	plain := cacheKey("s", "u", verifyIndex(), opts)
	opts.IncludeSource = true
	withSource := cacheKey("s", "u", verifyIndex(), opts)
	if plain == withSource {
		t.Error("--include-source must change the key")
	}
	if err := os.WriteFile(filepath.Join(root, "store.go"), []byte(strings.Replace(storeSrc, "delete(s.m, key)", "s.m[key] = \"\"", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if cacheKey("s", "u", verifyIndex(), opts) == withSource {
		t.Error("with --include-source, a changed function body must change the key")
	}
	opts.IncludeSource = false
	if cacheKey("s", "u", verifyIndex(), opts) != plain {
		t.Error("without --include-source, bodies are not part of the key")
	}
}

func TestDeclSource_RefusesSymlinkOutsideRoot(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.go"), []byte("package s\n\nfunc Delete() { /* private */ }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := sourceRoot(t)
	if err := os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(root, "link.go")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if got, _ := declSource(root, "link.go", "Delete", ""); got != nil {
		t.Errorf("a symlink leaving the root was read: %q", got)
	}
	idx := codeindex.Index{Files: []codeindex.FileEntry{{Path: "store.go"}, {Path: "link.go"}}}
	if sourceDigest(root, idx) != "" {
		t.Error("a digest over a file outside the root must refuse, so the run is not cached")
	}
}

func TestAnalyze_IncludeSourceRejectsBadVerdicts(t *testing.T) {
	for name, verdicts := range map[string]string{
		"incomplete": `{"verdicts":[{"id":"VIOLATION-001","verdict":"withdrawn","reason":"x"}]}`,
		"duplicate":  `{"verdicts":[{"id":"VIOLATION-001","verdict":"confirmed","reason":"x"},{"id":"VIOLATION-001","verdict":"withdrawn","reason":"y"},{"id":"DRIFT-001","verdict":"withdrawn","reason":"z"}]}`,
		"bad value":  `{"verdicts":[{"id":"VIOLATION-001","verdict":"maybe","reason":"x"},{"id":"DRIFT-001","verdict":"withdrawn","reason":"z"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			// Run twice through a cache: the failed verification must not be
			// stored, so the second run calls the model again.
			store, err := cache.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			p := &scripted{responses: []string{verifyReport, verdicts, verifyReport, verdicts}}
			orig := NewProvider
			NewProvider = func(string, string) (Provider, error) { return p, nil }
			t.Cleanup(func() { NewProvider = orig })
			opts := Options{Provider: "p", Model: "m", MaxTokens: 100, IncludeSource: true, SourceRoot: sourceRoot(t), Cache: store}
			for run := 1; run <= 2; run++ {
				r, err := Analyze(context.Background(), items("SPEC", 1), items("PLAN", 1), verifyIndex(), loadGeneralProfile(t), opts)
				if err != nil {
					t.Fatal(err)
				}
				if len(r.Drift) != 1 || len(r.Violations) != 2 || r.Meta.FindingsVerified != 0 || r.Meta.Cached {
					t.Errorf("run %d: findings must all stay and nothing be cached: drift %d, violations %d, meta %+v", run, len(r.Drift), len(r.Violations), r.Meta)
				}
			}
			if len(p.prompts) != 4 {
				t.Errorf("%d model calls, want 4 (no cache hit after a failed verification)", len(p.prompts))
			}
		})
	}
}

func TestVerify_OnlyInventoryFiles(t *testing.T) {
	root := sourceRoot(t)
	report := &schema.PartialReport{Violations: []schema.Violation{{ID: "VIOLATION-001", Severity: schema.SeverityCritical,
		Evidence: []schema.Evidence{{Path: "store.go", Symbol: "Delete"}}}}}
	p := &scripted{}
	n, w, ok := verifyCritical(context.Background(), p, report, nil, codeindex.Index{}, Options{SourceRoot: root})
	if n != 0 || w != 0 || !ok || len(p.prompts) != 0 {
		t.Errorf("a file outside the inventory must not be read or sent: %d %d %v, %d calls", n, w, ok, len(p.prompts))
	}
}

func TestDeclSource_MatchesReceiver(t *testing.T) {
	root := t.TempDir()
	src := "package x\n\ntype Store struct{}\ntype Cache struct{}\ntype Set[T any] struct{}\n\nfunc (s *Store) Delete() { /* store */ }\n\nfunc (c Cache) Delete() { /* cache */ }\n\nfunc (s *Set[T]) Delete() { /* set */ }\n"
	if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	for symbol, want := range map[string]string{"Store.Delete": "store", "(*Store).Delete": "store", "Cache.Delete": "cache", "func (c Cache) Delete()": "cache",
		"(*Set[T]).Delete": "set", "(s *Set[T]) Delete": "set", "Set[T].Delete": "set", "func (s *Set[K, V]) Delete()": "set"} {
		got, _ := declSource(root, "x.go", citedName(symbol), citedReceiver(symbol))
		if len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("%s: got %q, want the %s method", symbol, got, want)
		}
	}
	if got, _ := declSource(root, "x.go", "Delete", ""); len(got) != 3 {
		t.Errorf("a bare name matches every method: %q", got)
	}
}

func TestVerify_AmbiguousCitationLeftUnverified(t *testing.T) {
	root := t.TempDir()
	src := "package x\n\ntype Store struct{}\ntype Cache struct{}\n\nfunc (s *Store) Delete() {}\n\nfunc (c Cache) Delete() {}\n"
	if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	report := &schema.PartialReport{Violations: []schema.Violation{{ID: "VIOLATION-001", Severity: schema.SeverityCritical,
		Evidence: []schema.Evidence{{Path: "x.go", Symbol: "Delete"}}}}}
	p := &scripted{}
	n, _, ok := verifyCritical(context.Background(), p, report, nil, codeindex.Index{Files: []codeindex.FileEntry{{Path: "x.go"}}}, Options{SourceRoot: root})
	if n != 0 || !ok || len(p.prompts) != 0 {
		t.Errorf("an ambiguous citation must not be sent: checked %d, ok %v, %d calls", n, ok, len(p.prompts))
	}
}

func TestDeclSource_PackageQualifiedFunction(t *testing.T) {
	root := t.TempDir()
	src := "package storage\n\ntype Store struct{}\n\nfunc Delete() { /* free */ }\n\nfunc (s *Store) Delete() { /* method */ }\n"
	if err := os.WriteFile(filepath.Join(root, "s.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	for symbol, want := range map[string]string{"storage.Delete": "free", "Store.Delete": "method", "storage.Store.Delete": "method"} {
		got, _ := declSource(root, "s.go", citedName(symbol), citedReceiver(symbol))
		if len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("%s: got %q, want the %s", symbol, got, want)
		}
	}
}

func TestVerify_IncompleteSourceLeftUnverified(t *testing.T) {
	root := t.TempDir()
	big := "package x\n\nfunc Big() {\n" + strings.Repeat("\t_ = 1\n", 2000) + "}\n\nfunc Small() {}\n"
	if err := os.WriteFile(filepath.Join(root, "x.go"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}
	report := &schema.PartialReport{Violations: []schema.Violation{{ID: "VIOLATION-001", Severity: schema.SeverityCritical,
		Evidence: []schema.Evidence{{Path: "x.go", Symbol: "Small"}, {Path: "x.go", Symbol: "Big"}}}}}
	p := &scripted{}
	n, _, ok := verifyCritical(context.Background(), p, report, nil, codeindex.Index{Files: []codeindex.FileEntry{{Path: "x.go"}}}, Options{SourceRoot: root})
	if n != 0 || !ok || len(p.prompts) != 0 {
		t.Errorf("a finding whose cited source is cut short must not be sent: checked %d, %d calls", n, len(p.prompts))
	}
}

func TestVerify_UnshowableCitationLeftUnverified(t *testing.T) {
	root := sourceRoot(t)
	report := &schema.PartialReport{Violations: []schema.Violation{{ID: "VIOLATION-001", Severity: schema.SeverityCritical,
		Evidence: []schema.Evidence{{Path: "store.go", Symbol: "Delete"}, {Path: "go.mod"}}}}}
	p := &scripted{}
	idx := codeindex.Index{Files: []codeindex.FileEntry{{Path: "store.go"}}, DependencyManifests: []codeindex.ManifestEntry{{Path: "go.mod"}}}
	n, _, ok := verifyCritical(context.Background(), p, report, nil, idx, Options{SourceRoot: root})
	if n != 0 || !ok || len(p.prompts) != 0 {
		t.Errorf("a finding with a citation that cannot be shown must not be sent: checked %d, %d calls", n, len(p.prompts))
	}
}

func TestSystemPrompt_AbsenceRule(t *testing.T) {
	if !strings.Contains(buildSystemPrompt(loadGeneralProfile(t), false), absenceRule) ||
		!strings.Contains(buildSystemPrompt(loadGeneralProfile(t), true), absenceRule) {
		t.Error("the analysis prompt must tell the model that absence is a coverage question, in every mode")
	}
}
