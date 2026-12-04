package codeindex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoDeclarations_Signatures(t *testing.T) {
	src := `package x

import "context"

// Store holds secrets; this comment must not appear.
type Store struct {
	secretField string
}

type Verdict string
type Alias = int
type Set[T comparable, U any] map[T]U
type Getter interface{ Get(string) string }

type (
	grouped int
)

func New() *Store { return &Store{secretField: "body-literal"} }

func (s *Store) Set(key, value string) {
	_ = "body-literal"
}

func (s *Set[T, U]) Add(v T) {}

func Load(
	ctx context.Context, // trailing comment
	path string,
) (*Store, error) {
	return nil, nil
}
`
	// Docs on: comments are parsed, so this also checks none leaks.
	got, imports, ok := goDeclarations("x.go", src, true)
	if !ok {
		t.Fatal("valid Go should parse")
	}
	if strings.Join(imports, ",") != "context" {
		t.Errorf("imports = %v", imports)
	}
	for i := range got {
		got[i].Doc = "" // compared separately in TestGoDeclarations_Docs
	}
	want := []SymbolEntry{
		{Path: "x.go", Symbol: "Store", Signature: "type Store struct"},
		{Path: "x.go", Symbol: "Verdict", Signature: "type Verdict string"},
		{Path: "x.go", Symbol: "Alias", Signature: "type Alias = int"},
		{Path: "x.go", Symbol: "Set", Signature: "type Set[T comparable, U any] map[T]U"},
		{Path: "x.go", Symbol: "Getter", Signature: "type Getter interface"},
		{Path: "x.go", Symbol: "grouped", Signature: "type grouped int"},
		{Path: "x.go", Symbol: "New", Signature: "func New() *Store"},
		{Path: "x.go", Symbol: "Set", Signature: "func (s *Store) Set(key, value string)"},
		{Path: "x.go", Symbol: "Add", Signature: "func (s *Set[T, U]) Add(v T)"},
		{Path: "x.go", Symbol: "Load", Signature: "func Load(ctx context.Context, path string) (*Store, error)"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Signatures carry declarations only: no bodies, fields, or comments.
	for _, e := range got {
		for _, leak := range []string{"body-literal", "secretField", "comment", "{"} {
			if strings.Contains(e.Signature, leak) {
				t.Errorf("signature %q leaks %q", e.Signature, leak)
			}
		}
	}
}

func TestGoDeclarations_ElidesNestedSource(t *testing.T) {
	src := "package x\n\nimport \"unsafe\"\n\n" +
		"func Configure(cfg struct{ Token string `json:\"secret-tag\"` }, r interface{ ReadSecret() }, empty interface{}, none struct{}) {}\n\n" +
		"func Pad(b [unsafe.Sizeof(func() { println(\"secret-body\") })]byte, n [4]int, m [unsafe.Sizeof]int, " +
		"c [func() struct{ N int } { println(\"secret-body\"); return struct{ N int }{} }().N]byte) {}\n\n" +
		"type Handler func(opts struct{ SecretField int }) error\n\n" +
		"type Table map[string]struct{ SecretColumn int }\n\n" +
		"type Set[T interface{ SecretMethod() }] []T\n"
	got, _, ok := goDeclarations("x.go", src, true)
	if !ok {
		t.Fatal("valid Go should parse")
	}
	want := map[string]string{
		"Configure": "func Configure(cfg struct{…}, r interface{…}, empty interface{}, none struct{})",
		"Pad":       "func Pad(b […]byte, n [4]int, m [unsafe.Sizeof]int, c […]byte)",
		"Handler":   "type Handler func(opts struct{…}) error",
		"Table":     "type Table map[string]struct{…}",
		"Set":       "type Set[T interface{…}] []T",
	}
	for _, e := range got {
		if e.Signature != want[e.Symbol] {
			t.Errorf("%s: signature %q, want %q", e.Symbol, e.Signature, want[e.Symbol])
		}
		for _, leak := range []string{"secret", "Secret", "Token", "println"} {
			if strings.Contains(e.Signature, leak) {
				t.Errorf("signature %q leaks %q", e.Signature, leak)
			}
		}
	}
}

func TestGoDeclarations_LongSignatureCapped(t *testing.T) {
	src := "package x\n\nfunc F(" + strings.Repeat("a int, ", 60) + "z int) {}\n"
	got, _, ok := goDeclarations("x.go", src, true)
	if !ok || len(got) != 1 {
		t.Fatalf("got %+v, %v", got, ok)
	}
	sig := got[0].Signature
	if !strings.HasSuffix(sig, "…") || len(sig) > maxSignatureLen+len("…") {
		t.Errorf("signature not capped: %d bytes: %q", len(sig), sig)
	}
}

func TestBuild_UnparseableGoFallsBackToNames(t *testing.T) {
	dir := t.TempDir()
	src := "package x\n\nfunc Good() {}\n\nfunc (s *Store) Broken( {\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	idx, err := BuildWithOptions(dir, Options{NoGit: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Symbols) == 0 {
		t.Fatal("unparseable Go should still yield regex-extracted names")
	}
	for _, s := range idx.Symbols {
		if s.Signature != "" {
			t.Errorf("fallback entry %+v should have no signature", s)
		}
	}
}

func TestGoDeclarations_Docs(t *testing.T) {
	src := `package x

import (
	"net/http"
	db "database/sql"
)

// Store keeps notes in memory. It is safe for concurrent use.
type Store struct{}

// helper is unexported, so its doc stays out.
func helper() {}

// Save writes a note to the database
// and returns its ID.
func (s *Store) Save(conn *db.DB, w http.ResponseWriter) {}

type (
	// Grouped has its own doc.
	Grouped int
)

func NoDoc() {}

// Long ` + strings.Repeat("words ", 60) + `
func Long() {}
`
	got, imports, ok := goDeclarations("x.go", src, true)
	if !ok {
		t.Fatal("valid Go should parse")
	}
	if strings.Join(imports, ",") != "net/http,database/sql" {
		t.Errorf("imports = %v", imports)
	}
	docs := map[string]string{}
	for _, e := range got {
		docs[e.Symbol] = e.Doc
	}
	for name, want := range map[string]string{
		"Store":   "Store keeps notes in memory.",                           // first sentence only
		"helper":  "",                                                       // unexported
		"Save":    "Save writes a note to the database and returns its ID.", // lines joined
		"Grouped": "Grouped has its own doc.",
		"NoDoc":   "",
	} {
		if docs[name] != want {
			t.Errorf("%s doc = %q, want %q", name, docs[name], want)
		}
	}
	if d := docs["Long"]; len(d) > maxSignatureLen+len("…") || !strings.HasSuffix(d, "…") {
		t.Errorf("long doc not capped: %d bytes", len(d))
	}

	// With docs off, nothing carries a doc.
	off, _, _ := goDeclarations("x.go", src, false)
	for _, e := range off {
		if e.Doc != "" {
			t.Errorf("docs off: %s has doc %q", e.Symbol, e.Doc)
		}
	}
}
