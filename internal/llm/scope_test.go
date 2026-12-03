package llm

import (
	"context"
	"strings"
	"testing"

	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/schema"
)

func TestBuildUserPrompt_Scope(t *testing.T) {
	none := buildUserPrompt(items("SPEC", 1), items("PLAN", 1), "", Scope{})
	if strings.Contains(none, "SCOPE") || strings.Contains(none, "CHANGED FILES") {
		t.Error("an unscoped prompt should say nothing about scope")
	}

	got := buildUserPrompt(items("SPEC", 1), items("PLAN", 1), "",
		Scope{Phase: "Phase 3 — Code Analysis", Since: "HEAD", ChangedFiles: []string{"a.go", "b/c.go"}})
	for _, want := range []string{
		"SCOPE: this run checks one plan phase, Phase 3 — Code Analysis.",
		"CHANGED FILES (changed since HEAD)",
		"  a.go\n  b/c.go\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q:\n%s", want, got)
		}
	}

	empty := buildUserPrompt(items("SPEC", 1), items("PLAN", 1), "", Scope{Since: "main", ChangedFiles: nil})
	if !strings.Contains(empty, "(none: report no drift or violations)") {
		t.Error("no changed files should be stated explicitly")
	}
}

func TestAnalyze_SinceDropsOutOfScopeFindings(t *testing.T) {
	idx := codeindex.Index{
		Files: []codeindex.FileEntry{{Path: "changed.go", Language: "Go"}, {Path: "old.go", Language: "Go"}},
		Symbols: []codeindex.SymbolEntry{{Path: "changed.go", Symbol: "New"}, {Path: "old.go", Symbol: "Old"}},
	}
	resp := `{"drift":[` +
		`{"id":"DRIFT-001","severity":"WARN","description":"in scope","evidence":[{"path":"changed.go","symbol":"New"}]},` +
		`{"id":"DRIFT-002","severity":"WARN","description":"out of scope","evidence":[{"path":"old.go","symbol":"Old"}]},` +
		`{"id":"DRIFT-003","severity":"WARN","description":"both","evidence":[{"path":"old.go"},{"path":"changed.go"}]}],` +
		`"violations":[{"id":"VIOLATION-001","severity":"CRITICAL","spec_id":"SPEC-001","description":"no evidence","evidence":[]}],` +
		`"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[{"path":"old.go","symbol":"Old"}]}],` +
		`"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]}}`
	p := &recordingProvider{responses: []string{resp}}
	installRecorder(t, p)

	r, err := Analyze(context.Background(), items("SPEC", 1), items("PLAN", 1), idx, loadGeneralProfile(t),
		Options{Model: "m", MaxTokens: 100, Scope: Scope{Since: "HEAD", ChangedFiles: []string{"changed.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range r.Drift {
		ids = append(ids, d.ID)
	}
	if strings.Join(ids, ",") != "DRIFT-001,DRIFT-003" || len(r.Violations) != 0 {
		t.Errorf("kept drift %v and %d violations; want DRIFT-001,DRIFT-003 and none", ids, len(r.Violations))
	}
	if r.Meta.FindingsOutOfScope != 2 {
		t.Errorf("FindingsOutOfScope = %d, want 2", r.Meta.FindingsOutOfScope)
	}
	// Coverage is not scoped: evidence in unchanged files stays.
	if r.Coverage.Spec[0].Status != schema.StatusImplemented || len(r.Coverage.Spec[0].Evidence) != 1 {
		t.Errorf("coverage changed: %+v", r.Coverage.Spec[0])
	}
}
