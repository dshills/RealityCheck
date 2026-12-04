package eval

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

const corpusDir = "../../eval/testdata"

// declared returns the top-level function, method, and type names of each
// Go file, failing the test on a file that does not parse.
func declared(t *testing.T, label string, code map[string]string) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for path, src := range code {
		if !strings.HasSuffix(path, ".go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
		if err != nil {
			t.Errorf("%s: %s does not parse: %v", label, path, err)
			continue
		}
		names := map[string]bool{}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				names[d.Name.Name] = true
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if ts, ok := s.(*ast.TypeSpec); ok {
						names[ts.Name.Name] = true
					}
				}
			}
		}
		out[path] = names
	}
	return out
}

// TestCorpus checks every case: each edit applies, both variants parse,
// each finding label names a symbol the seeded code declares, and each gap
// names exactly one spec requirement.
func TestCorpus(t *testing.T) {
	cases, err := LoadCorpus(corpusDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			clean, err := c.CodeFor(false)
			if err != nil {
				t.Fatal(err)
			}
			declared(t, "clean", clean)
			seeded, err := c.CodeFor(true)
			if err != nil {
				t.Fatal(err)
			}
			decls := declared(t, "seeded", seeded)

			dir := t.TempDir()
			if err := c.Materialize(dir, false); err != nil {
				t.Fatal(err)
			}
			items, err := requirementIDs(filepath.Join(dir, "SPEC.md"))
			if err != nil {
				t.Fatal(err)
			}

			ids := map[string]bool{}
			for _, m := range c.Mutations {
				if ids[m.ID] {
					t.Errorf("duplicate mutation id %q", m.ID)
				}
				ids[m.ID] = true
				switch m.Kind {
				case KindDrift, KindViolation:
					if m.Severity == "" || len(m.Evidence) == 0 {
						t.Errorf("%s: a %s needs a severity and evidence", m.ID, m.Kind)
					}
					for _, ev := range m.Evidence {
						if ev.Symbol != "" && !decls[ev.Path][ev.Symbol] {
							t.Errorf("%s: seeded %s does not declare %s", m.ID, ev.Path, ev.Symbol)
						}
						if _, ok := seeded[ev.Path]; !ok {
							t.Errorf("%s: no seeded file %s", m.ID, ev.Path)
						}
					}
				case KindGap:
					if _, err := matchItem(items, m.Item); err != nil {
						t.Errorf("%s: %v", m.ID, err)
					}
				default:
					t.Errorf("%s: unknown kind %q", m.ID, m.Kind)
				}
			}
		})
	}
}
