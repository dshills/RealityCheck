package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const phasedPlan = `# Plan

1. Agree on naming conventions.

## Phase 1: Foundation

1. Create the module.
2. Add the schema package.

## Phase 2 — Parsing

1. Parse SPEC.md.

### Details

2. Parse PLAN.md.

Example of a plan the parser must handle:

  ## Phase 1

3. Add parser tests.

## Phase 3 — Code Analysis

1. Build the code index.
`

func parsePhased(t *testing.T) []Item {
	t.Helper()
	path := filepath.Join(t.TempDir(), "PLAN.md")
	if err := os.WriteFile(path, []byte(phasedPlan), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// required maps each item text to its ID ("" for context).
func required(items []Item) map[string]string {
	out := map[string]string{}
	for _, it := range items {
		out[strings.TrimSpace(it.Text)] = it.ID
	}
	return out
}

func TestPhases(t *testing.T) {
	var names []string
	for _, p := range Phases(parsePhased(t)) {
		names = append(names, p.String())
	}
	// The quoted "## Phase 1" inside phase 2 does not start a phase.
	if got := strings.Join(names, " | "); got != "Phase 1 — Foundation | Phase 2 — Parsing | Phase 3 — Code Analysis" {
		t.Errorf("phases = %s", got)
	}
}

func TestScopeToPhase(t *testing.T) {
	all := parsePhased(t)
	full := required(all)

	for _, sel := range []string{"2", "Phase 2", "phase 2", "parsing", "PARSING", "Phase 2 — Parsing", "pars"} {
		scoped, ph, err := ScopeToPhase(all, sel)
		if err != nil {
			t.Fatalf("%q: %v", sel, err)
		}
		if ph.Number != 2 || ph.String() != "Phase 2 — Parsing" {
			t.Errorf("%q selected %v", sel, ph)
		}
		got := required(scoped)
		// Phase 2's steps, including the one under a sub-heading and the
		// one after the quoted example, keep their full-run IDs.
		for _, text := range []string{"Parse SPEC.md.", "Parse PLAN.md.", "Add parser tests."} {
			if got[text] == "" || got[text] != full[text] {
				t.Errorf("%q: %q has ID %q, want %q", sel, text, got[text], full[text])
			}
		}
		// The preamble and phase 1 are context; phase 3 is gone.
		for _, text := range []string{"Agree on naming conventions.", "Create the module.", "Add the schema package."} {
			if id, ok := got[text]; !ok || id != "" {
				t.Errorf("%q: %q should be context (present, no ID), got present=%v id=%q", sel, text, ok, id)
			}
		}
		if _, ok := got["Build the code index."]; ok {
			t.Errorf("%q: a later phase must be left out", sel)
		}
	}
}

func TestScopeToPhase_Errors(t *testing.T) {
	all := parsePhased(t)
	for sel, want := range map[string]string{
		"7":     "no phase matches",
		"magic": "no phase matches",
		"a":     "matches Phase 1 — Foundation, Phase 2 — Parsing, Phase 3 — Code Analysis",
		"  ":    "--phase is empty",
	} {
		if _, _, err := ScopeToPhase(all, sel); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", sel, err, want)
		}
	}
	// The error lists what is available.
	if _, _, err := ScopeToPhase(all, "7"); !strings.Contains(err.Error(), "Phase 3 — Code Analysis") {
		t.Errorf("err should list the phases: %v", err)
	}
	if _, _, err := ScopeToPhase([]Item{{ID: "PLAN-001", Section: "Steps"}}, "1"); err == nil || !strings.Contains(err.Error(), "no \"Phase N\" headings") {
		t.Errorf("no phases: err = %v", err)
	}
}

// A phase whose steps all sit under a sub-heading is still found.
func TestScopeToPhase_SubHeadingRightAfterPhase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "PLAN.md")
	src := "## Phase 1\n\n### Setup\n\n1. Create the module.\n\n## Phase 2: Parsing\n\n### Implementation\n\n1. Parse SPEC.md.\n\n### Tests\n\n2. Test the parser.\n"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	items, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(Phases(items)); n != 2 {
		t.Fatalf("found %d phases, want 2", n)
	}
	scoped, ph, err := ScopeToPhase(items, "2")
	if err != nil {
		t.Fatal(err)
	}
	got := required(scoped)
	if ph.Name != "Parsing" || got["Parse SPEC.md."] == "" || got["Test the parser."] == "" || got["Create the module."] != "" {
		t.Errorf("phase %v, items %v", ph, got)
	}
}

// Items built by hand, without Headings, are phased by Section changes.
func TestScopeToPhase_HandBuiltItems(t *testing.T) {
	items := []Item{
		{ID: "PLAN-001", Section: "Phase 1", Text: "a"},
		{ID: "PLAN-002", Section: "Details", Text: "b"},
		{ID: "PLAN-003", Section: "Phase 2", Text: "c"},
	}
	scoped, _, err := ScopeToPhase(items, "1")
	if err != nil {
		t.Fatal(err)
	}
	if got := required(scoped); len(got) != 2 || got["a"] != "PLAN-001" || got["b"] != "PLAN-002" {
		t.Errorf("phase 1 = %v", got)
	}
}
