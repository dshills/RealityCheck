package plan

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Phase is a "Phase N" section of a plan.
type Phase struct {
	Number  int    // the N in "Phase N"
	Name    string // the title after the number, e.g. "Code Analysis"; may be empty
	Heading string // the heading as written, e.g. "Phase 3 — Code Analysis"
}

// String names the phase for reports and prompts: "Phase 3 — Code Analysis".
func (p Phase) String() string {
	if p.Name == "" {
		return fmt.Sprintf("Phase %d", p.Number)
	}
	return fmt.Sprintf("Phase %d — %s", p.Number, p.Name)
}

// phaseHeadingRe matches a phase heading: "Phase 3", "Phase 3: Parsing",
// "Phase 3 — Code Analysis". Item sections hold heading text without the
// Markdown hashes.
var phaseHeadingRe = regexp.MustCompile(`(?i)^phase\s+(\d+)\b[\s:.\-–—]*(.*)$`)

// phaseNumberRe matches a --phase value that selects by number: "3", "Phase 3".
var phaseNumberRe = regexp.MustCompile(`(?i)^(?:phase\s+)?(\d+)$`)

func parsePhaseHeading(section string) (Phase, bool) {
	m := phaseHeadingRe.FindStringSubmatch(strings.TrimSpace(section))
	if m == nil {
		return Phase{}, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return Phase{}, false
	}
	return Phase{Number: n, Name: strings.TrimSpace(m[2]), Heading: strings.TrimSpace(section)}, true
}

// phaseOf returns, for each item, the index into phases of the phase it
// belongs to, or -1 for items before the first phase heading. An item
// belongs to the last phase heading before it: headings inside a phase
// ("### Details", "Step 5: ...") do not end it, only the next phase heading
// does, even when a sub-heading follows that heading at once. Phases must
// be numbered in increasing order; a phase heading that does not move
// forward (such as an example plan quoted inside a step: "## Phase 1" in
// the middle of phase 2) is not a boundary.
func phaseOf(items []Item) (phases []Phase, index []int) {
	current := -1
	prevSection := ""
	index = make([]int, len(items))
	for i, it := range items {
		headings := it.Headings
		if len(headings) == 0 && it.Section != prevSection {
			// Items built by hand carry only Section; a change is a heading.
			headings = []string{it.Section}
		}
		prevSection = it.Section
		for _, h := range headings {
			if p, ok := parsePhaseHeading(h); ok && (current < 0 || p.Number > phases[current].Number) {
				phases = append(phases, p)
				current = len(phases) - 1
			}
		}
		index[i] = current
	}
	return phases, index
}

// Phases lists the plan's phases in document order.
func Phases(items []Item) []Phase {
	phases, _ := phaseOf(items)
	return phases
}

// ScopeToPhase prepares plan items for checking one phase, selected by its
// number ("3", "Phase 3") or name ("code analysis", case-insensitive; a
// unique part of the name also works). The phase's items are returned
// unchanged, IDs included, so they match a full run. Items before it, from
// earlier phases or before the first phase heading, become context: their
// IDs are cleared, so they need no coverage but still show the model what
// existing code is for. Items of later phases are dropped.
func ScopeToPhase(items []Item, selector string) ([]Item, Phase, error) {
	phases, index := phaseOf(items)
	if len(phases) == 0 {
		return nil, Phase{}, fmt.Errorf("plan: --phase %q: the plan has no \"Phase N\" headings", selector)
	}
	target, err := selectPhase(phases, selector)
	if err != nil {
		return nil, Phase{}, err
	}
	var out []Item
	for i, it := range items {
		switch {
		case index[i] == target:
			out = append(out, it)
		case index[i] < target: // earlier phase, or before the first one
			it.ID = ""
			it.Normative = false
			out = append(out, it)
		}
	}
	return out, phases[target], nil
}

func selectPhase(phases []Phase, selector string) (int, error) {
	sel := strings.TrimSpace(selector)
	if m := phaseNumberRe.FindStringSubmatch(sel); m != nil {
		n, _ := strconv.Atoi(m[1])
		var found []int
		for i, p := range phases {
			if p.Number == n {
				found = append(found, i)
			}
		}
		return pick(phases, selector, found)
	}
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	want := norm(sel)
	if want == "" {
		return 0, fmt.Errorf("plan: --phase is empty; %s", available(phases))
	}
	var exact, partial []int
	for i, p := range phases {
		switch {
		case norm(p.Name) == want || norm(p.Heading) == want:
			exact = append(exact, i)
		case strings.Contains(norm(p.Name), want):
			partial = append(partial, i)
		}
	}
	if len(exact) > 0 {
		return pick(phases, selector, exact)
	}
	return pick(phases, selector, partial)
}

func pick(phases []Phase, selector string, found []int) (int, error) {
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return 0, fmt.Errorf("plan: no phase matches --phase %q; %s", selector, available(phases))
	default:
		var names []string
		for _, i := range found {
			names = append(names, phases[i].String())
		}
		return 0, fmt.Errorf("plan: --phase %q matches %s; be more specific", selector, strings.Join(names, ", "))
	}
}

func available(phases []Phase) string {
	names := make([]string, len(phases))
	for i, p := range phases {
		names[i] = p.String()
	}
	return "the plan's phases are: " + strings.Join(names, "; ")
}
