// Package findings identifies drift findings and violations across runs:
// fingerprints, the committed baseline of accepted findings, and the delta
// against the previous run of the same check.
//
// Models reword descriptions and vary which symbols they cite from run to
// run, so findings are matched by the code they cite, not by text or ID:
// two findings are the same issue when they share a cited location (a file
// and declared symbol). On repeated eval runs this linked every finding to
// its earlier counterpart and never linked two different defects.
//
// A method's location keeps its receiver type ("store.go:Store.Delete"),
// so same-named methods of two types in one file stay distinct; a citation
// of the bare name ("store.go:Delete") matches either, since models cite a
// method both ways.
package findings

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dshills/realitycheck/internal/schema"
)

// Kinds of finding.
const (
	KindDrift     = "drift"
	KindViolation = "violation"
)

// Locations returns the distinct code locations evidence cites, sorted:
// "path:Name" or "path:Recv.Name" with the symbol reduced to its declared
// name and receiver type, or "path" for a citation without a symbol.
func Locations(evidence []schema.Evidence) []string {
	var out []string
	for _, ev := range evidence {
		if ev.Path == "" {
			continue
		}
		loc := filepath.ToSlash(filepath.Clean(ev.Path))
		if sym := symbolKey(ev.Symbol); sym != "" {
			loc += ":" + sym
		}
		out = append(out, loc)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Fingerprint names a finding by the locations it cites: 16 hex digits,
// identical whenever the same code is cited the same way, whatever the
// wording or kind.
// A finding that cites nothing has no fingerprint.
func Fingerprint(evidence []schema.Evidence) string {
	locs := Locations(evidence)
	if len(locs) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join(locs, "\n")))
	return hex.EncodeToString(sum[:8])
}

// shares reports whether two location lists have one in common.
func shares(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if sameLocation(x, y) {
				return true
			}
		}
	}
	return false
}

// sameLocation reports whether two locations name the same code: equal, or
// the same file and name where one gives no receiver.
func sameLocation(a, b string) bool {
	if a == b {
		return true
	}
	ia, ib := strings.LastIndex(a, ":"), strings.LastIndex(b, ":")
	if ia < 0 || ib < 0 || a[:ia] != b[:ib] {
		return false
	}
	sa, sb := a[ia+1:], b[ib+1:]
	ra, na := splitSymbol(sa)
	rb, nb := splitSymbol(sb)
	return na == nb && (ra == "" || rb == "")
}

// splitSymbol splits "Recv.Name" into its receiver and name.
func splitSymbol(s string) (recv, name string) {
	if i := strings.LastIndex(s, "."); i >= 0 {
		return s[:i], s[i+1:]
	}
	return "", s
}

// symbolKey reduces a cited symbol to its declared name, qualified by its
// receiver type when the citation gives one: "Store.Delete",
// "(*Store).Delete", "Store.Delete()", and "func (s *Store) Delete(id
// string)" all become "Store.Delete"; "Delete()" becomes "Delete"; "type
// Store struct" becomes "Store". A package qualifier ("store.New") is kept
// like a receiver; it matches the bare name all the same.
func symbolKey(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "func ")
	s = strings.TrimPrefix(s, "type ")
	s = stripTypeArgs(s) // "Store[T].Delete", "(s *Store[K, V])", "Map[T any](x T)"
	var recv string
	if strings.HasPrefix(s, "(") {
		if i := strings.Index(s, ")"); i >= 0 {
			fields := strings.Fields(s[1:i])
			if len(fields) > 0 {
				recv = typeName(fields[len(fields)-1])
			}
			s = strings.TrimLeft(s[i+1:], " .")
		}
	}
	if i := strings.IndexAny(s, "( "); i >= 0 {
		s = s[:i]
	}
	s = strings.Trim(s, "*")
	if i := strings.LastIndex(s, "."); i >= 0 {
		if recv == "" {
			qual := s[:i]
			if j := strings.LastIndex(qual, "."); j >= 0 {
				qual = qual[j+1:]
			}
			recv = typeName(qual)
		}
		s = s[i+1:]
	}
	if s == "" {
		return ""
	}
	if recv == "" {
		return s
	}
	return recv + "." + s
}

// typeName strips pointer stars and a package qualifier: "*pkg.Store" ->
// "Store".
func typeName(s string) string {
	s = strings.TrimLeft(s, "*")
	if i := strings.LastIndex(s, "."); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// stripTypeArgs removes bracketed type parameter and argument lists,
// nested or not: "Store[map[K]V].Get" -> "Store.Get". An unbalanced "]" is
// kept as text; an unclosed "[" drops the rest.
func stripTypeArgs(s string) string {
	if !strings.Contains(s, "[") {
		return s
	}
	var b strings.Builder
	depth := 0
	for _, r := range s {
		switch {
		case r == '[':
			depth++
		case r == ']' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Item is one drift finding or violation, by kind.
type Item struct {
	Kind        string
	ID          string
	Description string
	Locations   []string
	Fingerprint string
}

// Items lists a report's drift findings and violations.
func Items(r *schema.PartialReport) []Item {
	var out []Item
	for _, d := range r.Drift {
		out = append(out, Item{KindDrift, d.ID, d.Description, Locations(d.Evidence), Fingerprint(d.Evidence)})
	}
	for _, v := range r.Violations {
		out = append(out, Item{KindViolation, v.ID, v.Description, Locations(v.Evidence), Fingerprint(v.Evidence)})
	}
	return out
}

// Stamp sets every finding's fingerprint.
func Stamp(r *schema.PartialReport) {
	for i := range r.Drift {
		r.Drift[i].Fingerprint = Fingerprint(r.Drift[i].Evidence)
	}
	for i := range r.Violations {
		r.Violations[i].Fingerprint = Fingerprint(r.Violations[i].Evidence)
	}
}
