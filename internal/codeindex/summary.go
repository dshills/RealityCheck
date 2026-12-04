package codeindex

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/mod/modfile"
)

// maxSummaryBytes is the maximum byte length of the rendered inventory. The
// encoding is compact (symbols and tests grouped by file), so hitting it
// means a large repository; what is left out past it is counted and
// reported.
const maxSummaryBytes = 80_000

// Section budgets, in bytes, once the inventory has to be cut. Together
// they leave at least 5/16 of the limit for symbols, which matter most as
// evidence.
const (
	fileTreeBudget  = maxSummaryBytes / 4
	testsBudget     = maxSummaryBytes / 4
	manifestsBudget = maxSummaryBytes / 8
	configBudget    = maxSummaryBytes / 16
)

// collapseNonCodeOver is how many non-code files (Markdown and unclassified
// files) one directory may list before they are shown as a count by
// extension instead, e.g. "docs/ (14 .md, 2 .txt)".
const collapseNonCodeOver = 8

const (
	symbolSectionHeader = "\n=== Symbols ===\n"
	// signaturesOmittedNotice tells the model why Go symbols appear without
	// signatures when the signature listing did not fit.
	signaturesOmittedNotice = "[SIGNATURES OMITTED: symbols listed by name only, without signatures or imports, to fit context limit]\n"
	// docsOmittedNotice says why Go declarations appear without doc
	// comment summaries.
	docsOmittedNotice = "[DOC COMMENTS OMITTED: declarations listed without doc comments to fit context limit]\n"
	symbolsNotice     = "[TRUNCATED: %d symbols omitted to fit context limit]\n"
	filesNotice       = "  [TRUNCATED: %d file tree entries omitted to fit context limit]\n"
	testsNotice       = "  [TRUNCATED: %d tests omitted to fit context limit]\n"
	manifestsNotice   = "[TRUNCATED: %d manifest lines omitted to fit context limit]\n"
	configNotice      = "  [TRUNCATED: %d config files omitted to fit context limit]\n"
)

// Rendered is the inventory text sent to the model and what was left out of
// it to fit within maxSummaryBytes.
type Rendered struct {
	Text string
	// DocsOmitted is true when Go doc comment summaries were left out.
	DocsOmitted bool
	// SignaturesOmitted is true when Go symbols are listed by name only,
	// without signatures or imports.
	SignaturesOmitted bool
	// Entries dropped entirely. FilesOmitted counts file tree entries (a
	// collapsed directory is one entry) and config files.
	SymbolsOmitted       int
	TestsOmitted         int
	FilesOmitted         int
	ManifestLinesOmitted int
}

// Truncated reports whether anything beyond signatures was left out.
func (r Rendered) Truncated() bool {
	return r.SymbolsOmitted+r.TestsOmitted+r.FilesOmitted+r.ManifestLinesOmitted > 0
}

// Summary returns the rendered inventory text. See Render.
func (idx Index) Summary() string { return idx.Render().Text }

// Render produces the inventory for LLM consumption, at most
// maxSummaryBytes long. Symbols and tests are grouped by file, and Go
// symbols are listed by signature. The file tree lists only files no other
// section names, with a count by language of those it leaves to them. When
// that does not fit, Go symbols are listed by name only. When names do not
// fit either, each section keeps the longest prefix of its entries that
// fits its budget, and the symbols get the rest; a file whose symbols and
// tests are all cut goes back into the file tree. Every omission adds a
// notice for the model and is counted, and a warning is emitted to stderr.
func (idx Index) Render() Rendered {
	sections := idx.sections()
	imports := map[string][]string{}
	for _, im := range idx.Imports {
		imports[im.Path] = im.Packages
	}
	importOnly, importOnlyPaths := importOnlyLines(idx)
	symbolPaths := pathsOf(idx.Symbols, func(s SymbolEntry) string { return s.Path })
	testPaths := pathsOf(idx.Tests, func(t TestEntry) string { return t.Path })
	withImports := union(symbolPaths, testPaths, importOnlyPaths)

	full := sections.compose(idx.Files, withImports, symbolLines(idx.Symbols, detailFull, imports)+importOnly)
	if len(full) <= maxSummaryBytes {
		return Rendered{Text: full}
	}

	hasDocs := slices.ContainsFunc(idx.Symbols, func(s SymbolEntry) bool { return s.Doc != "" })
	if hasDocs {
		noDocs := sections.compose(idx.Files, withImports, symbolLines(idx.Symbols, detailSignatures, imports)+importOnly) + docsOmittedNotice
		if len(noDocs) <= maxSummaryBytes {
			fmt.Fprintf(os.Stderr,
				"codeindex: WARNING: doc comments omitted to fit context limit (%d chars with them > %d limit)\n",
				len(full), maxSummaryBytes)
			return Rendered{Text: noDocs, DocsOmitted: true}
		}
	}

	// Names only also drops imports, so their presence counts as signatures,
	// and import-only files go back into the file tree.
	hasSigs := len(idx.Imports) > 0 || slices.ContainsFunc(idx.Symbols, func(s SymbolEntry) bool { return s.Signature != "" })
	sigNotice := ""
	if hasSigs {
		sigNotice = signaturesOmittedNotice
	}
	if hasDocs {
		sigNotice += docsOmittedNotice
	}
	r := Rendered{SignaturesOmitted: hasSigs, DocsOmitted: hasDocs}
	names := sections.compose(idx.Files, union(symbolPaths, testPaths), symbolLines(idx.Symbols, detailNames, nil)) + sigNotice
	if len(names) <= maxSummaryBytes {
		fmt.Fprintf(os.Stderr,
			"codeindex: WARNING: signatures omitted to fit context limit (%d chars with signatures > %d limit)\n",
			len(full), maxSummaryBytes)
		r.Text = names
		return r
	}

	// A large repository: bound each section, then give symbols the rest.
	var configOmitted int
	sections.tests, r.TestsOmitted = keepPrefix(len(idx.Tests), testsBudget, testsNotice,
		func(k int) string { return testLines(idx.Tests[:k]) })
	sections.manifests, r.ManifestLinesOmitted = keepPrefix(len(sections.manifestLines), manifestsBudget, manifestsNotice,
		func(k int) string { return strings.Join(sections.manifestLines[:k], "") })
	sections.config, configOmitted = keepPrefix(len(idx.ConfigFiles), configBudget, configNotice,
		func(k int) string { return configLines(idx.ConfigFiles[:k]) })
	testsShown := pathsOf(idx.Tests[:len(idx.Tests)-r.TestsOmitted], func(t TestEntry) string { return t.Path })

	// With k symbols kept, the file tree leaves out the code files that they
	// or the kept tests name, and lists the rest within its own budget.
	// Adding a symbol can shorten the text (its file's tree line may be
	// longer than its entry), so the length is computed for every k and the
	// largest k that fits is kept.
	n := len(idx.Symbols)
	firstSymbol := map[string]int{}
	for i, sym := range idx.Symbols {
		if _, ok := firstSymbol[sym.Path]; !ok {
			firstSymbol[sym.Path] = i
		}
	}
	ft := newFileTree(idx.Files, func(path string) int {
		if testsShown[path] {
			return 0
		}
		if i, ok := firstSymbol[path]; ok {
			return i + 1 // listed once Symbols[:k] includes it
		}
		return neverListed
	})
	sections.fileTree = ""
	fixed := len(sections.join()) + len(symbolSectionHeader) + len(sigNotice)
	treeLens := ft.lengths(n, fileTreeBudget)
	symLens := symbolNameLengths(idx.Symbols)
	kept := 0
	for k := n; k >= 0; k-- {
		if fixed+treeLens[k]+symLens[k] <= maxSummaryBytes {
			kept = k
			break
		}
	}
	var treeOmitted int
	sections.fileTree, treeOmitted = ft.render(kept, fileTreeBudget)
	symbols := symbolLines(idx.Symbols[:kept], detailNames, nil)
	if kept < n {
		symbols += fmt.Sprintf(symbolsNotice, n-kept)
	}
	r.Text = sections.join() + symbolSectionHeader + symbols + sigNotice
	r.SymbolsOmitted = n - kept
	r.FilesOmitted = treeOmitted + configOmitted
	fmt.Fprintf(os.Stderr,
		"codeindex: WARNING: summary truncated: %d symbols, %d tests, %d files omitted (total %d chars > %d limit)\n",
		r.SymbolsOmitted, r.TestsOmitted, r.FilesOmitted, len(names), maxSummaryBytes)
	return r
}

// pathsOf is the set of paths of entries.
func pathsOf[E any](entries []E, path func(E) string) map[string]bool {
	set := make(map[string]bool, len(entries))
	for _, e := range entries {
		set[path(e)] = true
	}
	return set
}

func union(sets ...map[string]bool) map[string]bool {
	all := map[string]bool{}
	for _, s := range sets {
		for p := range s {
			all[p] = true
		}
	}
	return all
}

// keepPrefix returns render(n) if it fits in budget bytes. Otherwise it
// returns the longest render(k) that fits with notice (formatted with the
// omitted count n-k) appended, and that count.
func keepPrefix(n, budget int, notice string, render func(k int) string) (string, int) {
	if all := render(n); len(all) <= budget {
		return all, 0
	}
	cut := func(k int) string { return render(k) + fmt.Sprintf(notice, n-k) }
	kept := sort.Search(n, func(k int) bool { return len(cut(k)) > budget }) - 1
	kept = max(kept, 0)
	return cut(kept), n - kept
}

// sections holds the rendered non-symbol sections and the manifest lines
// they are built from.
type sections struct {
	manifestLines                      []string
	fileTree, tests, manifests, config string
}

// sections renders the tests, manifests, and config sections in full; the
// file tree depends on what the others list (see compose).
func (idx Index) sections() sections {
	var s sections
	s.tests = testLines(idx.Tests)
	for _, m := range idx.DependencyManifests {
		content := m.Content
		if filepath.Base(m.Path) == "go.mod" {
			content = directGoMod(content)
		}
		block := fmt.Sprintf("--- %s ---\n%s\n", m.Path, content)
		// The block ends with a newline; drop the empty element after it.
		lines := strings.SplitAfter(block, "\n")
		s.manifestLines = append(s.manifestLines, lines[:len(lines)-1]...)
	}
	s.manifests = strings.Join(s.manifestLines, "")
	s.config = configLines(idx.ConfigFiles)
	return s
}

// compose renders the whole inventory with the file tree leaving out the
// files in listed, which the symbols text or tests name.
func (s sections) compose(files []FileEntry, listed map[string]bool, symbols string) string {
	s.fileTree, _ = newFileTree(files, func(path string) int {
		if listed[path] {
			return 0
		}
		return neverListed
	}).render(0, -1)
	return s.join() + symbolSectionHeader + symbols
}

// join assembles the sections under their headers; empty optional sections
// are left out.
func (s sections) join() string {
	var sb strings.Builder
	sb.WriteString("=== File Tree ===\n")
	sb.WriteString(s.fileTree)
	for _, sec := range []struct{ title, body string }{
		{"Tests", s.tests}, {"Dependency Manifests", s.manifests}, {"Config Files", s.config},
	} {
		if sec.body != "" {
			fmt.Fprintf(&sb, "\n=== %s ===\n%s", sec.title, sec.body)
		}
	}
	return sb.String()
}

// detail is how much symbolLines shows of each symbol.
type detail int

const (
	detailNames      detail = iota // names only, a file per line
	detailSignatures               // Go signatures and imports
	detailFull                     // Go signatures, imports, and doc summaries
)

// symbolLines lists symbols grouped by file. Above detailNames, a file
// whose symbols carry signatures gets an imports line, when it has
// imports, and one indented declaration per line, followed at detailFull
// by its doc summary ("  // ..."); otherwise a file's names share one
// line: "  path: a, b, c".
func symbolLines(symbols []SymbolEntry, level detail, imports map[string][]string) string {
	withSigs := level >= detailSignatures
	var sb strings.Builder
	for start := 0; start < len(symbols); {
		end := start + 1
		for end < len(symbols) && symbols[end].Path == symbols[start].Path {
			end++
		}
		group := symbols[start:end]
		if withSigs && slices.ContainsFunc(group, func(s SymbolEntry) bool { return s.Signature != "" }) {
			fmt.Fprintf(&sb, "  %s:\n", group[0].Path)
			if pkgs := imports[group[0].Path]; len(pkgs) > 0 {
				fmt.Fprintf(&sb, "    imports: %s\n", strings.Join(pkgs, ", "))
			}
			for _, s := range group {
				sig := s.Signature
				if sig == "" {
					sig = s.Symbol
				}
				if level == detailFull && s.Doc != "" {
					sig += "  // " + s.Doc
				}
				fmt.Fprintf(&sb, "    %s\n", sig)
			}
		} else {
			names := make([]string, len(group))
			for i, s := range group {
				names[i] = s.Symbol
			}
			fmt.Fprintf(&sb, "  %s: %s\n", group[0].Path, strings.Join(names, ", "))
		}
		start = end
	}
	return sb.String()
}

// importOnlyLines lists the Go files that import packages but declare
// nothing (a blank import that registers a driver, say), which symbolLines,
// grouping by symbol, would otherwise leave out, and returns their paths.
func importOnlyLines(idx Index) (string, map[string]bool) {
	declares := map[string]bool{}
	for _, s := range idx.Symbols {
		declares[s.Path] = true
	}
	var sb strings.Builder
	paths := map[string]bool{}
	for _, im := range idx.Imports {
		if !declares[im.Path] {
			fmt.Fprintf(&sb, "  %s:\n    imports: %s\n", im.Path, strings.Join(im.Packages, ", "))
			paths[im.Path] = true
		}
	}
	return sb.String(), paths
}

// testLines lists test names grouped by file: "  path: TestA, TestB".
func testLines(tests []TestEntry) string {
	var sb strings.Builder
	for start := 0; start < len(tests); {
		end := start + 1
		for end < len(tests) && tests[end].Path == tests[start].Path {
			end++
		}
		names := make([]string, 0, end-start)
		for _, t := range tests[start:end] {
			names = append(names, t.Function)
		}
		fmt.Fprintf(&sb, "  %s: %s\n", tests[start].Path, strings.Join(names, ", "))
		start = end
	}
	return sb.String()
}

func configLines(paths []string) string {
	var sb strings.Builder
	for _, c := range paths {
		fmt.Fprintf(&sb, "  %s\n", c)
	}
	return sb.String()
}

// isNonCode reports whether a file is documentation or otherwise
// unclassified, as opposed to source in a known language.
func isNonCode(f FileEntry) bool {
	return f.Language == "Markdown" || f.Language == "Other"
}

// neverListed is the listedAt of a file no other section names.
const neverListed = math.MaxInt

// treeLine is a file tree line, left out of the tree from k = listedAt on,
// where k is how many symbols are kept: from then on another section names
// its file. For a code file, text is the line and lang its language.
type treeLine struct {
	text, lang string
	listedAt   int
}

// fileTree is the file tree before code files named elsewhere are left
// out. Each code file has a line, and a directory with more than
// collapseNonCodeOver non-code files has one line of counts by extension,
// where its first such file would be; other non-code files have a line
// each. Only code files are ever left out.
type fileTree struct {
	lines []treeLine
}

// newFileTree lays out files; listedAt gives the k from which another
// section names a code file, 0 for already and neverListed for never.
func newFileTree(files []FileEntry, listedAt func(path string) int) fileTree {
	nonCode := map[string]map[string]int{} // dir -> extension -> count
	totals := map[string]int{}             // dir -> non-code files
	for _, f := range files {
		if isNonCode(f) {
			dir := filepath.Dir(f.Path)
			if nonCode[dir] == nil {
				nonCode[dir] = map[string]int{}
			}
			nonCode[dir][extLabel(f.Path)]++
			totals[dir]++
		}
	}
	var t fileTree
	written := map[string]bool{}
	for _, f := range files {
		dir := filepath.Dir(f.Path)
		switch {
		case !isNonCode(f):
			t.lines = append(t.lines, treeLine{text: fmt.Sprintf("  %s (%s)\n", f.Path, f.Language), lang: f.Language, listedAt: listedAt(f.Path)})
		case totals[dir] <= collapseNonCodeOver:
			t.lines = append(t.lines, treeLine{text: fmt.Sprintf("  %s (%s)\n", f.Path, f.Language), listedAt: neverListed})
		case !written[dir]:
			written[dir] = true
			t.lines = append(t.lines, treeLine{text: fmt.Sprintf("  %s/ (%s)\n", filepath.ToSlash(dir), formatCounts(nonCode[dir])), listedAt: neverListed})
		}
	}
	return t
}

// countLine says how many files, by language, the tree leaves to other
// sections when k symbols are kept; empty when none.
func countLine(listed int, byLang map[string]int) string {
	if listed == 0 {
		return ""
	}
	return fmt.Sprintf("  (%d files listed under Tests or Symbols, not repeated here: %s)\n", listed, formatCounts(byLang))
}

// render returns the tree for k symbols kept: the count line, then the
// remaining lines, cut to budget bytes (with a notice) unless budget is
// negative, and how many lines the cut left out.
func (t fileTree) render(k, budget int) (string, int) {
	byLang := map[string]int{}
	listed := 0
	var lines []string
	for _, l := range t.lines {
		if l.listedAt <= k {
			byLang[l.lang]++
			listed++
			continue
		}
		lines = append(lines, l.text)
	}
	if budget < 0 {
		return countLine(listed, byLang) + strings.Join(lines, ""), 0
	}
	body, omitted := keepPrefix(len(lines), budget, filesNotice, func(j int) string { return strings.Join(lines[:j], "") })
	return countLine(listed, byLang) + body, omitted
}

// lengths returns len(render(k, budget)) for every k from 0 to n in one
// pass. Raising k only removes lines, which never shortens the kept
// prefix, so the prefix is extended as lines go.
func (t fileTree) lengths(n, budget int) []int {
	notice := func(omitted int) int { return len(fmt.Sprintf(filesNotice, omitted)) }
	at := make([][]int, n+1) // k -> lines removed at k
	for i, l := range t.lines {
		if l.listedAt <= n {
			k := max(l.listedAt, 0)
			at[k] = append(at[k], i)
		}
	}
	removed := make([]bool, len(t.lines))
	byLang := map[string]int{}
	var listed, total, present, p, prefix, inPrefix int
	for _, l := range t.lines {
		total += len(l.text)
	}
	present = len(t.lines)
	out := make([]int, n+1)
	countLen := 0
	for k := 0; k <= n; k++ {
		for _, i := range at[k] {
			removed[i] = true
			present--
			total -= len(t.lines[i].text)
			if i < p {
				prefix -= len(t.lines[i].text)
				inPrefix--
			}
			byLang[t.lines[i].lang]++
			listed++
		}
		if len(at[k]) > 0 {
			countLen = len(countLine(listed, byLang))
		}
		for p < len(t.lines) {
			if removed[p] {
				p++
				continue
			}
			if prefix+len(t.lines[p].text)+notice(present-inPrefix-1) > budget {
				break
			}
			prefix += len(t.lines[p].text)
			inPrefix++
			p++
		}
		if total <= budget {
			out[k] = countLen + total
		} else {
			out[k] = countLen + prefix + notice(present-inPrefix)
		}
	}
	return out
}

// symbolNameLengths returns, for every k from 0 to len(symbols), the length
// of symbolLines(symbols[:k], detailNames, nil) plus the truncation notice
// when k < len(symbols).
func symbolNameLengths(symbols []SymbolEntry) []int {
	n := len(symbols)
	out := make([]int, n+1)
	size := 0
	for k := 0; k <= n; k++ {
		if k > 0 {
			s := symbols[k-1]
			if k > 1 && symbols[k-2].Path == s.Path {
				size += len(", ") + len(s.Symbol)
			} else {
				size += len("  ") + len(s.Path) + len(": ") + len(s.Symbol) + len("\n")
			}
		}
		out[k] = size
		if k < n {
			out[k] += len(fmt.Sprintf(symbolsNotice, n-k))
		}
	}
	return out
}

// extLabel is the extension a collapsed file is counted under; files
// without one are counted as "other".
func extLabel(path string) string {
	if ext := filepath.Ext(path); ext != "" {
		return ext
	}
	return "other"
}

// formatCounts renders counts most common first: "14 .md, 2 .txt" or
// "40 Go, 3 Python".
func formatCounts(counts map[string]int) string {
	labels := make([]string, 0, len(counts))
	for l := range counts {
		labels = append(labels, l)
	}
	sort.Slice(labels, func(i, j int) bool {
		if counts[labels[i]] != counts[labels[j]] {
			return counts[labels[i]] > counts[labels[j]]
		}
		return labels[i] < labels[j]
	})
	parts := make([]string, len(labels))
	for i, l := range labels {
		parts[i] = fmt.Sprintf("%d %s", counts[l], l)
	}
	return strings.Join(parts, ", ")
}

// directGoMod drops indirect requirements from go.mod: they are
// transitive, numerous, and say nothing about what the code itself uses.
// Everything else, comments included, is kept. A go.mod that does not
// parse is returned as is.
func directGoMod(content string) string {
	f, err := modfile.Parse("go.mod", []byte(content), nil)
	if err != nil {
		return content
	}
	var indirect []string
	for _, r := range f.Require {
		if r.Indirect {
			indirect = append(indirect, r.Mod.Path)
		}
	}
	for _, path := range indirect {
		if err := f.DropRequire(path); err != nil {
			return content
		}
	}
	f.Cleanup()
	return string(modfile.Format(f.Syntax))
}
