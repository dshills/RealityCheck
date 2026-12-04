package codeindex

import (
	"fmt"
	"strings"
	"testing"
)

func TestSummary_GroupsByFile(t *testing.T) {
	idx, err := Build(fixtureDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := idx.Render()
	for _, want := range []string{
		// Go: one declaration per line under the file.
		"  main/store.go:\n    type Store struct\n    func NewStore() *Store\n    func (s *Store) Get(key string) string\n",
		// Other languages: names on one line.
		"  scripts/helper.py: process_data, test_process, Processor\n",
		// Tests: names on one line.
		"  main/store_test.go: TestGet, TestSet\n",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("summary missing %q:\n%s", want, r.Text)
		}
	}
	if r.SignaturesOmitted || r.SymbolsOmitted != 0 || strings.Contains(r.Text, "OMITTED") {
		t.Errorf("small fixture should render in full: %+v", r)
	}
}

func TestSymbolLines_MixedSignatureGroup(t *testing.T) {
	got := symbolLines([]SymbolEntry{
		{Path: "x.go", Symbol: "Plain"},
		{Path: "x.go", Symbol: "Get", Signature: "func Get() int"},
	}, detailSignatures, nil)
	if want := "  x.go:\n    Plain\n    func Get() int\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRender_DropsSignaturesBeforeSymbols(t *testing.T) {
	// Names fit within the limit; signatures do not.
	long := "func (s *Store) Method(" + strings.Repeat("x", 120) + " int)"
	n := maxSummaryBytes / 100
	var symbols []SymbolEntry
	for i := 0; i < n; i++ {
		symbols = append(symbols, SymbolEntry{Path: "big.go", Symbol: "Method", Signature: long})
	}
	r := Index{
		Files:   []FileEntry{{Path: "big.go", Language: "Go"}, {Path: "drivers.go", Language: "Go"}},
		Symbols: symbols,
		Imports: []ImportEntry{{Path: "drivers.go", Packages: []string{"github.com/lib/pq"}}},
	}.Render()
	// Names only drops imports, so the import-only file is back in the tree.
	if !strings.Contains(r.Text, "  drivers.go (Go)\n") || strings.Contains(r.Text, "big.go (Go)") {
		t.Errorf("file tree:\n%s", r.Text[:strings.Index(r.Text, "=== Symbols")])
	}
	if !r.SignaturesOmitted || r.SymbolsOmitted != 0 {
		t.Errorf("want signatures omitted and no symbols dropped, got %+v", Rendered{SignaturesOmitted: r.SignaturesOmitted, SymbolsOmitted: r.SymbolsOmitted})
	}
	if !strings.Contains(r.Text, signaturesOmittedNotice) || strings.Contains(r.Text, "[TRUNCATED") {
		t.Error("expected only the signatures-omitted notice")
	}
	if strings.Contains(r.Text, long) {
		t.Error("signatures should be omitted")
	}
	if got := strings.Count(r.Text, "Method"); got != n {
		t.Errorf("got %d names, want %d", got, n)
	}
	if len(r.Text) > maxSummaryBytes {
		t.Errorf("summary %d bytes exceeds limit %d", len(r.Text), maxSummaryBytes)
	}
}

func TestRender_TruncatesSymbolsToFit(t *testing.T) {
	const n = 5000
	var symbols []SymbolEntry
	for i := 0; i < n; i++ {
		// Spread across files so the cut lands mid-list with several groups.
		symbols = append(symbols, SymbolEntry{
			Path:   fmt.Sprintf("internal/big/f%d.go", i/50),
			Symbol: fmt.Sprintf("VeryLongFunctionNameThatTakesUpSpace%d", i),
		})
	}
	var files []FileEntry
	for i := 0; i < n/50; i++ {
		files = append(files, FileEntry{Path: fmt.Sprintf("internal/big/f%d.go", i), Language: "Go"})
	}
	r := Index{Files: files, Symbols: symbols}.Render()
	if r.SymbolsOmitted == 0 || r.SymbolsOmitted >= n {
		t.Fatalf("SymbolsOmitted = %d, want some but not all of %d", r.SymbolsOmitted, n)
	}
	// A file with symbols kept is named under Symbols only; one whose
	// symbols were all cut is back in the file tree.
	last := n/50 - 1
	if strings.Contains(r.Text, "internal/big/f0.go (Go)") || !strings.Contains(r.Text, fmt.Sprintf("internal/big/f%d.go (Go)", last)) {
		t.Errorf("file tree should list only files whose symbols were cut:\n%s", r.Text[:strings.Index(r.Text, "=== Symbols")])
	}
	if !strings.Contains(r.Text, fmt.Sprintf("[TRUNCATED: %d symbols omitted", r.SymbolsOmitted)) {
		t.Error("truncation notice should state the omitted count")
	}
	if len(r.Text) > maxSummaryBytes {
		t.Errorf("summary %d bytes exceeds limit %d", len(r.Text), maxSummaryBytes)
	}
	// The kept prefix is listed in order, and the next symbol would not fit.
	kept := n - r.SymbolsOmitted
	if !strings.Contains(r.Text, fmt.Sprintf("Space%d\n", kept-1)) || strings.Contains(r.Text, fmt.Sprintf("Space%d\n", kept)) {
		t.Errorf("kept prefix should end at symbol %d", kept-1)
	}
}

func TestWriteFileTree_CollapsesCrowdedNonCodeDirs(t *testing.T) {
	var files []FileEntry
	for i := 0; i < collapseNonCodeOver+2; i++ {
		files = append(files, FileEntry{Path: fmt.Sprintf("docs/page%02d.md", i), Language: "Markdown"})
	}
	files = append(files,
		FileEntry{Path: "docs/notes.txt", Language: "Other"},
		FileEntry{Path: "docs/gen.go", Language: "Go"},
		FileEntry{Path: "README.md", Language: "Markdown"},
		FileEntry{Path: "migrations/001.sql", Language: "Other"},
	)
	got, _ := newFileTree(files, func(string) int { return neverListed }).render(0, -1)
	want := fmt.Sprintf("  docs/ (%d .md, 1 .txt)\n", collapseNonCodeOver+2) +
		"  docs/gen.go (Go)\n" +
		"  README.md (Markdown)\n" +
		"  migrations/001.sql (Other)\n"
	if got != want {
		t.Errorf("file tree:\n%s\nwant:\n%s", got, want)
	}
}

func TestDirectGoMod(t *testing.T) {
	in := `module example.com/x

go 1.26.0

require (
	github.com/direct/a v1.0.0
	github.com/indirect/b v1.0.0 // indirect
)

require ( // transitive
	github.com/indirect/c v1.0.0 // indirect
	github.com/indirect/d v1.0.0 // indirect
) // end

require github.com/indirect/e v1.0.0 // indirect

replace github.com/direct/a => ../a
replace github.com/other/b => ../b // indirect
`
	got := directGoMod(in)
	for _, gone := range []string{"indirect/b", "indirect/c", "indirect/d", "indirect/e"} {
		if strings.Contains(got, gone) {
			t.Errorf("%s should be dropped:\n%s", gone, got)
		}
	}
	for _, kept := range []string{"module example.com/x", "go 1.26.0", "github.com/direct/a v1.0.0",
		"replace github.com/direct/a => ../a", "replace github.com/other/b => ../b // indirect"} {
		if !strings.Contains(got, kept) {
			t.Errorf("%q should be kept:\n%s", kept, got)
		}
	}
	if bad := "not a go.mod {"; directGoMod(bad) != bad {
		t.Error("unparseable content should be returned unchanged")
	}
}

func TestRender_TruncationKeepsSignaturesNotice(t *testing.T) {
	var symbols []SymbolEntry
	for i := 0; i < 5000; i++ {
		symbols = append(symbols, SymbolEntry{
			Path: "big.go", Symbol: fmt.Sprintf("VeryLongFunctionNameThatTakesUpSpace%d", i),
			Signature: fmt.Sprintf("func VeryLongFunctionNameThatTakesUpSpace%d(ctx context.Context) error", i),
		})
	}
	r := Index{Symbols: symbols}.Render()
	if !r.SignaturesOmitted || r.SymbolsOmitted == 0 {
		t.Fatalf("want signatures and symbols omitted, got %+v", Rendered{SignaturesOmitted: r.SignaturesOmitted, SymbolsOmitted: r.SymbolsOmitted})
	}
	for _, notice := range []string{signaturesOmittedNotice, "[TRUNCATED: "} {
		if !strings.Contains(r.Text, notice) {
			t.Errorf("missing notice %q", notice)
		}
	}
	if len(r.Text) > maxSummaryBytes {
		t.Errorf("summary %d bytes exceeds limit %d", len(r.Text), maxSummaryBytes)
	}
}

func TestRender_BoundsTestsSection(t *testing.T) {
	var tests []TestEntry
	for i := 0; i < 8000; i++ {
		tests = append(tests, TestEntry{Path: fmt.Sprintf("pkg%d/x_test.go", i/20), Function: fmt.Sprintf("TestSomethingFairlyDescriptive%d", i)})
	}
	symbols := []SymbolEntry{{Path: "x.go", Symbol: "Keep", Signature: "func Keep()"}}
	r := Index{Tests: tests, Symbols: symbols}.Render()
	if r.TestsOmitted == 0 || r.TestsOmitted >= len(tests) {
		t.Fatalf("TestsOmitted = %d, want some of %d", r.TestsOmitted, len(tests))
	}
	if r.SymbolsOmitted != 0 || !strings.Contains(r.Text, "x.go: Keep") {
		t.Error("bounding the tests should leave room for the symbols")
	}
	if !strings.Contains(r.Text, fmt.Sprintf("[TRUNCATED: %d tests omitted", r.TestsOmitted)) {
		t.Error("tests section should carry its own notice")
	}
	if !r.Truncated() || len(r.Text) > maxSummaryBytes {
		t.Errorf("truncated=%v, %d bytes (limit %d)", r.Truncated(), len(r.Text), maxSummaryBytes)
	}
}

func TestRender_BoundsOversizedFileTree(t *testing.T) {
	var files []FileEntry
	for i := 0; i < 5000; i++ {
		files = append(files, FileEntry{Path: fmt.Sprintf("internal/generated/package%d/file.go", i), Language: "Go"})
	}
	idx := Index{
		Files:               files,
		Symbols:             []SymbolEntry{{Path: "a.go", Symbol: "Keep"}},
		Tests:               []TestEntry{{Path: "a_test.go", Function: "TestKeep"}},
		DependencyManifests: []ManifestEntry{{Path: "go.mod", Content: "module example.com/x\n"}},
		ConfigFiles:         []string{"config.yaml"},
	}
	r := idx.Render()
	if r.FilesOmitted == 0 || r.FilesOmitted >= len(files) {
		t.Fatalf("FilesOmitted = %d, want some of %d", r.FilesOmitted, len(files))
	}
	// Bounding the file tree keeps every other section whole.
	if r.SymbolsOmitted != 0 || r.TestsOmitted != 0 || r.ManifestLinesOmitted != 0 {
		t.Errorf("only the file tree should be cut: %+v", Rendered{SymbolsOmitted: r.SymbolsOmitted, TestsOmitted: r.TestsOmitted, ManifestLinesOmitted: r.ManifestLinesOmitted})
	}
	for _, want := range []string{
		fmt.Sprintf("[TRUNCATED: %d file tree entries omitted", r.FilesOmitted),
		"a.go: Keep", "a_test.go: TestKeep", "module example.com/x", "config.yaml",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("summary missing %q", want)
		}
	}
	if !r.Truncated() || len(r.Text) > maxSummaryBytes {
		t.Errorf("truncated=%v, %d bytes (limit %d)", r.Truncated(), len(r.Text), maxSummaryBytes)
	}
}

func TestKeepPrefix(t *testing.T) {
	render := func(k int) string { return strings.Repeat("x", 10*k) }
	if got, omitted := keepPrefix(5, 50, " [%d]", render); got != strings.Repeat("x", 50) || omitted != 0 {
		t.Errorf("everything fits: got %q, %d", got, omitted)
	}
	// The notice counts against the budget: 3 entries (30) + " [2]" (4) fit in 40.
	if got, omitted := keepPrefix(5, 40, " [%d]", render); got != strings.Repeat("x", 30)+" [2]" || omitted != 2 {
		t.Errorf("cut: got %q, %d", got, omitted)
	}
	if got, omitted := keepPrefix(5, 2, " [%d]", render); got != " [5]" || omitted != 5 {
		t.Errorf("nothing fits: got %q, %d", got, omitted)
	}
}

func TestSections_ManifestLinesHaveNoPhantoms(t *testing.T) {
	s := Index{DependencyManifests: []ManifestEntry{{Path: "package.json", Content: "{\n  \"name\": \"x\"\n}\n"}}}.sections()
	for i, l := range s.manifestLines {
		if l == "" || !strings.HasSuffix(l, "\n") {
			t.Errorf("line %d = %q: every line should be non-empty and end in a newline", i, l)
		}
	}
	if want := 5; len(s.manifestLines) != want { // header, 3 content lines, blank separator
		t.Errorf("got %d lines, want %d: %q", len(s.manifestLines), want, s.manifestLines)
	}
}

func TestSymbolLines_ImportsAndDocs(t *testing.T) {
	syms := []SymbolEntry{
		{Path: "srv.go", Symbol: "Serve", Signature: "func Serve(addr string) error", Doc: "Serve listens on addr."},
		{Path: "srv.go", Symbol: "helper", Signature: "func helper()"},
	}
	imports := map[string][]string{"srv.go": {"net/http", "database/sql"}}
	full := symbolLines(syms, detailFull, imports)
	if want := "  srv.go:\n    imports: net/http, database/sql\n    func Serve(addr string) error  // Serve listens on addr.\n    func helper()\n"; full != want {
		t.Errorf("full:\n%q\nwant\n%q", full, want)
	}
	if sigs := symbolLines(syms, detailSignatures, imports); strings.Contains(sigs, "//") || !strings.Contains(sigs, "imports: net/http") {
		t.Errorf("signatures level keeps imports and drops docs:\n%s", sigs)
	}
	if names := symbolLines(syms, detailNames, imports); names != "  srv.go: Serve, helper\n" {
		t.Errorf("names level = %q", names)
	}
}

func TestRender_DropsDocsBeforeSignatures(t *testing.T) {
	// Signatures fit within the limit; signatures with docs do not.
	doc := strings.Repeat("d", 150)
	n := maxSummaryBytes / 120
	var symbols []SymbolEntry
	for i := 0; i < n; i++ {
		symbols = append(symbols, SymbolEntry{Path: "big.go", Symbol: "M", Signature: "func M()", Doc: doc})
	}
	r := Index{Files: []FileEntry{{Path: "big.go", Language: "Go"}}, Symbols: symbols}.Render()
	if !r.DocsOmitted || r.SignaturesOmitted || r.SymbolsOmitted != 0 {
		t.Errorf("want only docs omitted, got docs=%v sigs=%v symbols=%d", r.DocsOmitted, r.SignaturesOmitted, r.SymbolsOmitted)
	}
	if !strings.Contains(r.Text, docsOmittedNotice) || strings.Contains(r.Text, doc) || strings.Count(r.Text, "func M()") != n {
		t.Error("expected every signature, no docs, and the docs notice")
	}
	if len(r.Text) > maxSummaryBytes {
		t.Errorf("summary %d bytes exceeds limit %d", len(r.Text), maxSummaryBytes)
	}
}

func TestRender_ImportOnlyFile(t *testing.T) {
	idx := Index{
		Files:   []FileEntry{{Path: "drivers.go", Language: "Go"}, {Path: "a.go", Language: "Go"}},
		Symbols: []SymbolEntry{{Path: "a.go", Symbol: "A", Signature: "func A()"}},
		Imports: []ImportEntry{{Path: "drivers.go", Packages: []string{"github.com/lib/pq"}}},
	}
	if r := idx.Render(); !strings.Contains(r.Text, "  drivers.go:\n    imports: github.com/lib/pq\n") {
		t.Errorf("an import-only file should be listed:\n%s", r.Text)
	}
}

func TestRender_FileTreeSkipsListedFiles(t *testing.T) {
	idx := Index{
		Files: []FileEntry{
			{Path: "a.go", Language: "Go"}, {Path: "a_test.go", Language: "Go"}, {Path: "drivers.go", Language: "Go"},
			{Path: "helper_test.go", Language: "Go"}, {Path: "web/app.ts", Language: "TypeScript"},
			{Path: "run.sh", Language: "Shell"}, {Path: "README.md", Language: "Markdown"},
		},
		Symbols: []SymbolEntry{{Path: "a.go", Symbol: "A", Signature: "func A()"}, {Path: "web/app.ts", Symbol: "App"}},
		Tests:   []TestEntry{{Path: "a_test.go", Function: "TestA"}},
		Imports: []ImportEntry{{Path: "drivers.go", Packages: []string{"github.com/lib/pq"}}},
	}
	r := idx.Render()
	tree := r.Text[:strings.Index(r.Text, "=== Symbols")]
	want := "=== File Tree ===\n" +
		"  (4 files listed under Tests or Symbols, not repeated here: 3 Go, 1 TypeScript)\n" +
		"  helper_test.go (Go)\n" + // declares no test
		"  run.sh (Shell)\n" +
		"  README.md (Markdown)\n"
	if !strings.HasPrefix(tree, want) {
		t.Errorf("file tree:\n%s\nwant:\n%s", tree, want)
	}
	for _, named := range []string{"  a.go:\n", "  a_test.go: TestA\n", "  drivers.go:\n    imports:", "  web/app.ts: App\n"} {
		if !strings.Contains(r.Text, named) {
			t.Errorf("%q should be named in its own section:\n%s", named, r.Text)
		}
	}
	// Nothing listed elsewhere: no count line.
	if tree, _ := newFileTree(idx.Files[5:], func(string) int { return neverListed }).render(0, -1); strings.Contains(tree, "not repeated") {
		t.Errorf("no count line without listed files: %q", tree)
	}
}

// The lengths computed in one pass must be those of the real renders, for
// every k, with and without a cut, including where adding a symbol makes
// the text shorter.
func TestFileTreeAndSymbolLengths(t *testing.T) {
	var files []FileEntry
	var symbols []SymbolEntry
	for i := 0; i < 120; i++ {
		lang := []string{"Go", "TypeScript", "Python"}[i%3]
		path := fmt.Sprintf("pkg%d/a_rather_long_file_name_%d.x", i%7, i)
		files = append(files, FileEntry{Path: path, Language: lang})
		if i%4 != 0 { // some code files declare nothing
			for j := 0; j <= i%3; j++ {
				symbols = append(symbols, SymbolEntry{Path: path, Symbol: fmt.Sprintf("S%d", j)})
			}
		}
		if i%10 == 0 {
			files = append(files, FileEntry{Path: fmt.Sprintf("docs/page%d.md", i), Language: "Markdown"})
		}
	}
	files = append(files, FileEntry{Path: "README.md", Language: "Markdown"})
	first := map[string]int{}
	for i, s := range symbols {
		if _, ok := first[s.Path]; !ok {
			first[s.Path] = i
		}
	}
	listedAt := func(path string) int {
		if strings.HasSuffix(path, "_3.x") {
			return 0 // named by a kept test
		}
		if i, ok := first[path]; ok {
			return i + 1
		}
		return neverListed
	}
	ft := newFileTree(files, listedAt)
	n := len(symbols)
	symLens := symbolNameLengths(symbols)
	shorter := false
	for _, budget := range []int{1 << 20, 3000, 600, 10} {
		lens := ft.lengths(n, budget)
		for k := 0; k <= n; k++ {
			tree, _ := ft.render(k, budget)
			if len(tree) != lens[k] {
				t.Fatalf("budget %d, k %d: computed %d, rendered %d", budget, k, lens[k], len(tree))
			}
			syms := symbolLines(symbols[:k], detailNames, nil)
			if k < n {
				syms += fmt.Sprintf(symbolsNotice, n-k)
			}
			if len(syms) != symLens[k] {
				t.Fatalf("k %d: symbol length computed %d, rendered %d", k, symLens[k], len(syms))
			}
			if k > 0 && lens[k]+symLens[k] < lens[k-1]+symLens[k-1] {
				shorter = true
			}
		}
	}
	if !shorter {
		t.Error("the fixture should include a symbol whose addition shortens the text")
	}
}
