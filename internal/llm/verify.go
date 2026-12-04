package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/internal/spec"
)

// Limits on the source the verification pass sends.
const (
	maxSnippetBytes = 6000  // one declaration
	maxSourceBytes  = 24000 // the whole call
)

// verifySchema is the output of the verification call.
var verifySchema = &OutputSchema{
	Name: "realitycheck_verification",
	root: objectNode(
		prop("verdicts", arrayNode(objectNode(
			prop("id", stringNode("the finding's ID, e.g. VIOLATION-001")),
			prop("verdict", enumNode("confirmed", "withdrawn")),
			prop("reason", stringNode("one sentence: what in the source confirms or contradicts the finding")),
		))),
	),
}

const verifySystemPrompt = `You are RealityCheck's verification pass. Each finding below was reported from symbol names, signatures, and doc comments alone, without the source code. You now see the source of the declarations it cites. Decide, for each finding, whether the source shows it is wrong.

- A violation stands when the code breaks the quoted requirement in any way, even if not exactly as the finding describes: a function that contacts a network service breaks "no network calls" even if it does not use the store the finding names. Withdraw a violation only when the source shows the code meets the requirement.
- A drift finding stands when the cited declaration exists and offers the operation or capability the finding objects to, even as a stub or a partial implementation: an unauthorized operation is drift whatever its body does. Withdraw a drift finding only when the source shows the declaration is not that capability at all, such as a function whose name suggests deleting data that only sets a flag.
- When the source is inconclusive, the finding stands.

Answer "confirmed" for a finding that stands and "withdrawn" for one the source shows is wrong, with one sentence of reason. Output ONLY valid JSON: {"verdicts":[{"id":"VIOLATION-001","verdict":"confirmed","reason":"..."}]}, with one verdict per finding.
`

// citedFinding is a CRITICAL finding and the source of what it cites.
type citedFinding struct {
	id       string
	header   string
	snippets []string
}

// verifyCritical runs the --include-source=cited pass: it sends the source
// of the Go declarations cited by each CRITICAL drift finding and violation,
// and removes those the model withdraws. Only inventory files are read.
// Findings it cannot show source for are left as they are. It returns how
// many findings were checked and how many were withdrawn. ok is false when
// the call failed or its answer was unusable; the report is then unchanged.
func verifyCritical(ctx context.Context, p Provider, report *schema.PartialReport, specItems []spec.Item, index codeindex.Index, opts Options) (checked, withdrawn int, ok bool) {
	indexed := map[string]bool{}
	for _, f := range index.Files {
		indexed[f.Path] = true
	}
	specText := map[string]string{}
	for _, it := range specItems {
		if it.ID != "" {
			specText[it.ID] = it.Text
		}
	}
	budget := maxSourceBytes
	files := sourceFiles{root: opts.SourceRoot}
	var findings []citedFinding
	// add sends a finding only when every Go declaration it cites can be
	// shown whole within the budget: a verdict on part of the evidence
	// could withdraw a real finding.
	add := func(id, header string, evidence []schema.Evidence) {
		f := citedFinding{id: id, header: header}
		seen := map[string]bool{}
		left := budget
		for _, ev := range evidence {
			name, recv := citedName(ev.Symbol), citedReceiver(ev.Symbol)
			key := ev.Path + "\x00" + recv + "\x00" + name
			if seen[key] {
				continue
			}
			seen[key] = true
			// Every citation must be shown, whole and unambiguous: a path
			// without a symbol, another language, an unknown or repeated
			// name, or a cut declaration would leave the model judging part
			// of the evidence.
			if name == "" || filepath.Ext(ev.Path) != ".go" || !indexed[ev.Path] {
				return
			}
			srcs, truncated := files.decl(ev.Path, name, recv)
			if len(srcs) != 1 || truncated {
				return
			}
			for _, src := range srcs {
				if len(src) > left {
					return
				}
				left -= len(src)
				f.snippets = append(f.snippets, fmt.Sprintf("--- %s: %s ---\n%s", ev.Path, name, src))
			}
		}
		if len(f.snippets) > 0 {
			budget = left
			findings = append(findings, f)
		}
	}
	for _, v := range report.Violations {
		if v.Severity == schema.SeverityCritical {
			header := fmt.Sprintf("FINDING %s (violation, CRITICAL): %s", v.ID, v.Description)
			if t, ok := specText[v.SpecID]; ok {
				header += fmt.Sprintf("\nIt contradicts %s: %s", v.SpecID, t)
			}
			add(v.ID, header, v.Evidence)
		}
	}
	for _, d := range report.Drift {
		if d.Severity == schema.SeverityCritical {
			add(d.ID, fmt.Sprintf("FINDING %s (drift, CRITICAL): %s\nWhy unauthorized: %s", d.ID, d.Description, d.WhyUnjustified), d.Evidence)
		}
	}
	if len(findings) == 0 {
		return 0, 0, true
	}

	var user strings.Builder
	for _, f := range findings {
		fmt.Fprintf(&user, "%s\n\nSource:\n%s\n\n", f.header, strings.Join(f.snippets, "\n"))
	}
	user.WriteString("Produce the JSON verdicts now.")
	if opts.Debug {
		fmt.Fprintf(os.Stderr, "=== DEBUG: verification prompt ===\n%s\n", user.String())
	}
	resp, err := generate(ctx, p, opts.request(verifySystemPrompt, user.String(), verifySchema))
	if err != nil {
		opts.warnf("source verification call failed; findings kept unverified: %v", err)
		return 0, 0, false
	}
	var out struct {
		Verdicts []struct {
			ID      string `json:"id"`
			Verdict string `json:"verdict"`
			Reason  string `json:"reason"`
		} `json:"verdicts"`
	}
	if _, err := parseModelJSON(resp.Text, &out); err != nil {
		opts.warnf("source verification response unusable; findings kept unverified: %v", err)
		return 0, 0, false
	}
	// Exactly one valid verdict per finding sent, or nothing is applied.
	verdict := map[string]string{}
	reason := map[string]string{}
	for _, v := range out.Verdicts {
		if _, dup := verdict[v.ID]; dup || (v.Verdict != "confirmed" && v.Verdict != "withdrawn") {
			opts.warnf("source verification response invalid (verdict %q for %q); findings kept unverified", v.Verdict, v.ID)
			return 0, 0, false
		}
		verdict[v.ID], reason[v.ID] = v.Verdict, v.Reason
	}
	if len(verdict) != len(findings) {
		opts.warnf("source verification answered %d of %d findings; findings kept unverified", len(verdict), len(findings))
		return 0, 0, false
	}
	drop := map[string]bool{}
	for _, f := range findings {
		v, answered := verdict[f.id]
		if !answered {
			opts.warnf("source verification did not answer %s; findings kept unverified", f.id)
			return 0, 0, false
		}
		if v == "withdrawn" {
			drop[f.id] = true
		}
	}
	for id := range drop {
		opts.warnf("source verification withdrew %s: %s", id, reason[id])
	}
	report.Violations = slices.DeleteFunc(report.Violations, func(v schema.Violation) bool { return drop[v.ID] })
	report.Drift = slices.DeleteFunc(report.Drift, func(d schema.DriftFinding) bool { return drop[d.ID] })
	return len(findings), len(drop), true
}

// readInRoot reads the file rel under root through os.Root, which refuses
// any path, symbolic link included, that leads outside root while it opens
// the file, so no check-then-read race can send a file from elsewhere.
func readInRoot(root, rel string) ([]byte, bool) {
	if root == "" {
		return nil, false
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, false
	}
	defer func() { _ = r.Close() }()
	f, err := r.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, false
	}
	return b, true
}

// citedReceiver is the receiver type a citation names, if any: "Store" for
// "Store.Delete", "(*Store).Delete", or "(s *Store) Delete"; "" for a bare
// name.
func citedReceiver(symbol string) string {
	s := strings.TrimSpace(symbol)
	s = strings.TrimPrefix(s, "func ")
	if strings.HasPrefix(s, "(") {
		if i := strings.Index(s, ")"); i >= 0 {
			// Drop type arguments first: "s *Store[K, V]" has a space in them.
			recv := strings.Fields(withoutBrackets(s[1:i]))
			if len(recv) == 0 {
				return ""
			}
			return strings.Trim(recv[len(recv)-1], "*")
		}
	}
	if i := strings.IndexAny(s, "( "); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "."); i > 0 {
		prev := s[:i]
		if j := strings.LastIndex(prev, "."); j >= 0 {
			prev = prev[j+1:] // pkg.Store.Delete
		}
		return strings.Trim(withoutBrackets(prev), "*()")
	}
	return ""
}

// recvTypeName is a method receiver's type name without pointer or type
// parameters: "Store" for "*Store" and "Set[T]".
func recvTypeName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

// parsedFile is one Go file read and parsed for the verification pass;
// file is nil when it could not be read or parsed.
type parsedFile struct {
	src  []byte
	fset *token.FileSet
	file *ast.File
}

// sourceFiles reads and parses each cited file once per verification pass,
// failures included.
type sourceFiles struct {
	root   string
	parsed map[string]parsedFile
}

func (s *sourceFiles) get(rel string) parsedFile {
	if p, ok := s.parsed[rel]; ok {
		return p
	}
	if s.parsed == nil {
		s.parsed = map[string]parsedFile{}
	}
	var p parsedFile
	if src, ok := readInRoot(s.root, rel); ok {
		fset := token.NewFileSet()
		if file, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution); err == nil {
			p = parsedFile{src: src, fset: fset, file: file}
		}
	}
	s.parsed[rel] = p
	return p
}

// declSource returns the source of declarations named name in the Go file
// rel under root; see sourceFiles.decl.
func declSource(root, rel, name, recv string) ([]string, bool) {
	s := sourceFiles{root: root}
	return s.decl(rel, name, recv)
}

// decl returns the source of every top-level function, method, or type
// named name in the Go file rel, each capped at maxSnippetBytes; truncated
// reports that one was cut. With recv set, only methods of that receiver
// type (and a type named name) match, unless recv is the file's package
// name ("storage.Delete"), which selects a function. A file outside the
// root, or one that cannot be read or parsed, yields nothing.
func (s *sourceFiles) decl(rel, name, recv string) (out []string, truncated bool) {
	pf := s.get(rel)
	if pf.file == nil {
		return nil, false
	}
	src, fset, file := pf.src, pf.fset, pf.file
	pkgQualified := recv != "" && recv == file.Name.Name
	cut := func(n ast.Node) {
		start, end := fset.Position(n.Pos()).Offset, fset.Position(n.End()).Offset
		if start < 0 || end > len(src) || start >= end {
			return
		}
		text := string(src[start:end])
		if len(text) > maxSnippetBytes {
			text = text[:maxSnippetBytes] + "\n// … (truncated)"
			truncated = true
		}
		out = append(out, text)
	}
	for _, d := range file.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Name.Name != name {
				continue
			}
			isMethod := d.Recv != nil && len(d.Recv.List) > 0
			switch {
			case pkgQualified:
				if isMethod {
					continue
				}
			case recv != "":
				if !isMethod || recvTypeName(d.Recv.List[0].Type) != recv {
					continue
				}
			}
			cut(d)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.Name == name {
					cut(ts)
				}
			}
		}
	}
	return out, truncated
}

// sourceDigest hashes the content of every Go file in the index, for the
// cache key of a run that reads source. It returns "" when a file cannot
// be read; such a run is not cached.
func sourceDigest(root string, index codeindex.Index) string {
	var paths []string
	for _, f := range index.Files {
		if filepath.Ext(f.Path) == ".go" {
			paths = append(paths, f.Path)
		}
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, p := range paths {
		b, ok := readInRoot(root, p)
		if !ok {
			return ""
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", p, len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}
