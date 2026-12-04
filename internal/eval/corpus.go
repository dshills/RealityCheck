// Package eval measures how well a model, through RealityCheck, finds
// defects seeded into code whose spec and plan it otherwise matches, and
// how often it raises findings on the unchanged code.
package eval

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Defect kinds.
const (
	KindDrift     = "drift"     // code the spec and plan do not authorize
	KindViolation = "violation" // code that contradicts a spec constraint
	KindGap       = "gap"       // a requirement the code no longer implements
)

// Case is one corpus project: a spec, a plan, code that matches them, and
// the mutations that seed defects into the code.
type Case struct {
	ID        string            `json:"id"`
	Mutations []Mutation        `json:"mutations"`
	Dir       string            `json:"-"`
	Spec      string            `json:"-"`
	Plan      string            `json:"-"`
	Code      map[string]string `json:"-"` // path relative to code/ -> content
}

// Mutation seeds one defect.
type Mutation struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	// Severity is what a reviewer should assign a drift or violation
	// finding for this defect.
	Severity string `json:"severity,omitempty"`
	Edits    []Edit `json:"edits"`
	// Evidence lists code locations of which any one, cited by a drift or
	// violation finding, means the defect was found.
	Evidence []Location `json:"evidence,omitempty"`
	// Item is text from the spec requirement a gap leaves unimplemented.
	Item string `json:"item,omitempty"`
}

// Edit changes one code file: Find, which must occur exactly once, is
// replaced by Replace; or the file Create names is written.
type Edit struct {
	File    string  `json:"file"`
	Find    string  `json:"find,omitempty"`
	Replace string  `json:"replace,omitempty"`
	Create  *string `json:"create,omitempty"`
}

// Location is a code file and, optionally, a symbol in it.
type Location struct {
	Path   string `json:"path"`
	Symbol string `json:"symbol,omitempty"`
}

// LoadCorpus reads every case under dir: one directory per case holding
// SPEC.md, PLAN.md, code/, and defects.json.
func LoadCorpus(dir string) ([]Case, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("eval: read corpus: %w", err)
	}
	var cases []Case
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		c, err := loadCase(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		cases = append(cases, c)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("eval: no cases in %s", dir)
	}
	return cases, nil
}

func loadCase(dir string) (Case, error) {
	var c Case
	raw, err := os.ReadFile(filepath.Join(dir, "defects.json"))
	if err != nil {
		return c, fmt.Errorf("eval: %w", err)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("eval: %s/defects.json: %w", dir, err)
	}
	if c.ID != filepath.Base(dir) {
		return c, fmt.Errorf("eval: %s/defects.json has id %q, want the directory name", dir, c.ID)
	}
	c.Dir = dir
	for name, dst := range map[string]*string{"SPEC.md": &c.Spec, "PLAN.md": &c.Plan} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return c, fmt.Errorf("eval: %w", err)
		}
		*dst = string(b)
	}
	c.Code = map[string]string{}
	codeDir := filepath.Join(dir, "code")
	err = filepath.WalkDir(codeDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(codeDir, path)
		c.Code[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		return c, fmt.Errorf("eval: read %s: %w", codeDir, err)
	}
	return c, nil
}

// CodeFor returns the case's code, clean or with every mutation applied in
// order. Every edit must apply: a Find that does not occur exactly once,
// or a Create of a file that exists, is an error.
func (c Case) CodeFor(seeded bool) (map[string]string, error) {
	code := maps.Clone(c.Code)
	if !seeded {
		return code, nil
	}
	for _, m := range c.Mutations {
		for i, e := range m.Edits {
			if err := apply(code, e); err != nil {
				return nil, fmt.Errorf("eval: %s/%s edit %d: %w", c.ID, m.ID, i+1, err)
			}
		}
	}
	return code, nil
}

func apply(code map[string]string, e Edit) error {
	if e.Create != nil {
		if _, exists := code[e.File]; exists {
			return fmt.Errorf("create %s: file exists", e.File)
		}
		code[e.File] = *e.Create
		return nil
	}
	src, ok := code[e.File]
	if !ok {
		return fmt.Errorf("no file %s", e.File)
	}
	if n := strings.Count(src, e.Find); n != 1 {
		return fmt.Errorf("%s: find text occurs %d times, want 1", e.File, n)
	}
	code[e.File] = strings.Replace(src, e.Find, e.Replace, 1)
	return nil
}

// Materialize writes the case's spec, plan, and code (clean or seeded) to
// dir, which RealityCheck then checks with code root dir/code.
func (c Case) Materialize(dir string, seeded bool) error {
	code, err := c.CodeFor(seeded)
	if err != nil {
		return err
	}
	files := map[string]string{"SPEC.md": c.Spec, "PLAN.md": c.Plan}
	for path, src := range code {
		rel := filepath.FromSlash(path)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("eval: %s: code path %q leaves the case directory", c.ID, path)
		}
		files[filepath.Join("code", rel)] = src
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		full := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(files[n]), 0o644); err != nil {
			return err
		}
	}
	return nil
}
