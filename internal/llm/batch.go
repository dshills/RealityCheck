package llm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/coverage"
	"github.com/dshills/realitycheck/internal/mdparse"
	"github.com/dshills/realitycheck/internal/profile"
	"github.com/dshills/realitycheck/internal/schema"
)

// Defaults for assessing coverage in batches (Options.CoverageBatch and
// Options.Concurrency).
const (
	DefaultCoverageBatch = 40
	DefaultConcurrency   = 4
)

// splitCoverage reports whether a run with this many required spec and plan
// items assesses coverage in batches, apart from drift and violations: when
// the items are more than one batch holds, or when coverage goes to a model
// of its own.
func (o Options) splitCoverage(items int) bool {
	if o.CoverageModel != "" && o.CoverageModel != o.Model {
		return true
	}
	return o.CoverageBatch > 0 && items > o.CoverageBatch
}

// coverageBatch is the items one coverage call assesses.
type coverageBatch struct {
	spec, plan []mdparse.Item
}

// coverageBatches splits the items, spec first, in document order, into
// batches of at most size items; size <= 0 means one batch.
func coverageBatches(specItems, planItems []mdparse.Item, size int) []coverageBatch {
	if size <= 0 {
		size = max(len(specItems)+len(planItems), 1)
	}
	var out []coverageBatch
	var cur coverageBatch
	add := func(it mdparse.Item, isSpec bool) {
		if len(cur.spec)+len(cur.plan) == size {
			out = append(out, cur)
			cur = coverageBatch{}
		}
		if isSpec {
			cur.spec = append(cur.spec, it)
		} else {
			cur.plan = append(cur.plan, it)
		}
	}
	for _, it := range specItems {
		add(it, true)
	}
	for _, it := range planItems {
		add(it, false)
	}
	if len(cur.spec)+len(cur.plan) > 0 {
		out = append(out, cur)
	}
	return out
}

// findingsInstruction ends the findings pass's user prompt.
const findingsInstruction = "\nCoverage of the spec and plan items is assessed in separate calls: report only drift and violations.\n" +
	"Produce the JSON report now."

// batchInstruction ends a coverage batch's user prompt with the IDs it
// assesses.
func batchInstruction(b coverageBatch) string {
	var sb strings.Builder
	sb.WriteString("\nASSESS ONLY THESE IDS in this call; the other items are assessed in separate calls:\n")
	for _, group := range []struct {
		kind  string
		items []mdparse.Item
	}{{"SPEC", b.spec}, {"PLAN", b.plan}} {
		if len(group.items) == 0 {
			continue
		}
		ids := make([]string, len(group.items))
		for i, it := range group.items {
			ids[i] = it.ID
		}
		fmt.Fprintf(&sb, "  %s: %s\n", group.kind, strings.Join(ids, ", "))
	}
	sb.WriteString("Produce the JSON coverage now.")
	return sb.String()
}

// batchCompletenessRule replaces coverageCompletenessRule in a batch.
const batchCompletenessRule = "coverage.spec and coverage.plan MUST contain exactly one entry for every ID " +
	"listed under ASSESS ONLY THESE IDS, and no entry for any other ID. " +
	"Use the IDs exactly as given. Do not skip items and do not invent IDs. " +
	"If an item is not a verifiable requirement or step, mark it UNCLEAR and say so in notes.\n\n"

// buildFindingsSystemPrompt is the system prompt of the findings pass.
func buildFindingsSystemPrompt(prof profile.Profile, strict bool) string {
	var sb strings.Builder
	writePromptRules(&sb, prof, strict)
	sb.WriteString("Every drift finding and violation MUST cite at least one path from the CODE INVENTORY.\n\n")
	sb.WriteString(absenceRule)
	sb.WriteString(findingsSchemaText)
	return sb.String()
}

// buildBatchSystemPrompt is the system prompt every coverage batch shares.
func buildBatchSystemPrompt(prof profile.Profile, strict bool) string {
	var sb strings.Builder
	writePromptRules(&sb, prof, strict)
	sb.WriteString(absenceRule)
	sb.WriteString(batchCompletenessRule)
	sb.WriteString(completionSchema)
	return sb.String()
}

// analyzeBatched runs a findings pass (drift and violations, with the full
// spec, plan, and inventory) and the coverage batches, each with the same
// documents and inventory and the IDs it assesses, at most
// opts.Concurrency calls at once. The findings pass starts first. Its
// failure fails the run and stops the batches; a failed batch only leaves
// its items to the coverage follow-up, then to placeholders. Every call
// starts with the same documents, so with PromptCache the batches share a
// cached prefix, which the first batch writes before the others start.
func analyzeBatched(
	ctx context.Context,
	m *meter,
	specItems, planItems []mdparse.Item,
	index codeindex.Index,
	prof profile.Profile,
	opts Options,
	pr prompts,
	inventory codeindex.Rendered,
) (*schema.PartialReport, error) {
	covMeter := m
	coverageModel := opts.Model
	if opts.CoverageModel != "" && opts.CoverageModel != opts.Model {
		p, err := NewProvider(opts.Provider, opts.CoverageModel)
		if err != nil {
			return nil, fmt.Errorf("llm: create coverage provider: %w", err)
		}
		covMeter = m.withProvider(p)
		coverageModel = opts.CoverageModel
	}
	batches := coverageBatches(specItems, planItems, opts.CoverageBatch)
	findingsSys := buildFindingsSystemPrompt(prof, opts.Strict)
	findingsUser := pr.prefix + pr.body + findingsInstruction
	batchSys := buildBatchSystemPrompt(prof, opts.Strict)
	if opts.Debug {
		fmt.Fprintf(os.Stderr, "=== DEBUG: findings system prompt ===\n%s\n", findingsSys)
		fmt.Fprintf(os.Stderr, "=== DEBUG: findings user prompt ===\n%s\n", findingsUser)
		fmt.Fprintf(os.Stderr, "=== DEBUG: coverage batch system prompt ===\n%s\n", batchSys)
		for i, b := range batches {
			fmt.Fprintf(os.Stderr, "=== DEBUG: coverage batch %d of %d: the findings user prompt, ending instead with ===%s\n",
				i+1, len(batches), batchInstruction(b))
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sem := make(chan struct{}, max(opts.Concurrency, 1))
	release := func() { <-sem }
	var wg sync.WaitGroup

	// The findings pass takes the first slot before any batch can.
	var report *schema.PartialReport
	var findingsErr error
	sem <- struct{}{}
	wg.Go(func() {
		defer release()
		report, findingsErr = findingsPass(ctx, m, findingsSys, findingsUser, len(pr.prefix), index, opts)
		if findingsErr != nil {
			cancel(findingsErr)
		}
	})

	// Where the cache is read back, the first batch runs alone with the
	// findings pass, and the others start once it has written the
	// documents and inventory they share, so they read them at a discount
	// instead of each writing them.
	warmUp := opts.PromptCache && marksPromptCache(opts.Provider, coverageModel)
	results := make([]batchResult, len(batches))
	firstDone := make(chan struct{})
	for i, b := range batches {
		if i == 1 && warmUp {
			select {
			case <-firstDone:
			case <-ctx.Done():
			}
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			results[i].err = context.Cause(ctx)
			continue
		}
		wg.Go(func() {
			defer release()
			results[i] = coverageCall(ctx, covMeter, batchSys, pr.prefix+pr.body+batchInstruction(b), len(pr.prefix), len(pr.prefix)+len(pr.body), b, index, opts)
			if i == 0 {
				close(firstDone)
			}
		})
	}
	wg.Wait()
	if findingsErr != nil {
		return nil, findingsErr
	}
	if err := callerCancelled(ctx); err != nil {
		return nil, err
	}

	for i, r := range results {
		report.Meta.ResponseTruncated = report.Meta.ResponseTruncated || r.truncated
		if r.err != nil {
			opts.warnf("coverage batch %d of %d failed: %v", i+1, len(batches), r.err)
			continue
		}
		for _, d := range r.dropped {
			reason := d.Reason
			if reason == coverage.ReasonUnknownID {
				reason = "not one of the batch's IDs"
			}
			opts.warnf("coverage batch %d of %d: dropped entry %q: %s", i+1, len(batches), d.ID, reason)
		}
		report.Coverage.Spec = append(report.Coverage.Spec, r.cov.Spec...)
		report.Coverage.Plan = append(report.Coverage.Plan, r.cov.Plan...)
	}
	report.Meta.CoverageBatches = len(batches)
	if coverageModel != opts.Model {
		report.Meta.CoverageModel = coverageModel
	}
	logDropped(coverage.Normalize(&report.Coverage, specItems, planItems), opts)
	missSpec, missPlan := coverage.Missing(report.Coverage, specItems, planItems)
	if len(missSpec)+len(missPlan) > 0 {
		completeCoverage(ctx, covMeter, prof, report, missSpec, missPlan, specItems, planItems, index, inventory.Text, opts)
		if err := callerCancelled(ctx); err != nil {
			return nil, err
		}
	}
	finalizeReport(report, specItems, planItems, inventory, opts)
	return report, nil
}

// callerCancelled returns why ctx ended when the caller cancelled it, which
// fails the run. --timeout running out (ErrTimeout) does not: the batches
// and follow-up it cut short leave their items to placeholders.
func callerCancelled(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, ErrTimeout) {
		return cause
	}
	return nil
}

// marksPromptCache reports whether provider caches only the prompt prefixes
// a request marks: Anthropic, directly or through OpenRouter. Their cache is
// read back by a later request once an earlier one has written it. OpenAI
// and Gemini cache on their own; measured on this repository's 44K-token
// prompts, gpt-6.1-sol read none of it back, so waiting for the first batch
// only slowed the run.
func marksPromptCache(provider, model string) bool {
	name, _ := CanonicalProvider(provider)
	return name == "anthropic" || (name == "openrouter" && strings.HasPrefix(model, "anthropic/"))
}

// findingsPass asks for drift and violations only, with one repair attempt
// on an invalid response, as the single call does for the whole report.
func findingsPass(ctx context.Context, provider Provider, system, user string, prefix int, index codeindex.Index, opts Options) (*schema.PartialReport, error) {
	resp, err := generate(ctx, provider, opts.cachedRequest(system, user, prefix, findingsOutputSchema))
	if err != nil {
		return nil, fmt.Errorf("llm: complete: %w", err)
	}
	report, errs := validateResponse(resp.Text, index, false)
	if report == nil || needsRepair(errs) {
		if resp.Truncated {
			return nil, truncatedErr(opts.MaxTokens)
		}
		repair := buildRepairPrompt(user, resp.Text, errs)
		resp, err = generate(ctx, provider, opts.cachedRequest(system, repair, prefix, findingsOutputSchema))
		if err != nil {
			return nil, fmt.Errorf("llm: repair complete: %w", err)
		}
		report, errs = validateResponse(resp.Text, index, false)
		if report == nil || needsRepair(errs) {
			if resp.Truncated {
				return nil, truncatedErr(opts.MaxTokens)
			}
			return nil, ErrInvalidModelOutput
		}
	}
	report.Meta.ResponseTruncated = resp.Truncated || hasTruncation(errs)
	return report, nil
}

// batchResult is one coverage batch's entries and those dropped as outside
// it or invalid, or why it failed; and whether its response was cut off.
type batchResult struct {
	cov       *schema.Coverage
	dropped   []coverage.Dropped
	truncated bool
	err       error
}

// coverageCall runs one coverage batch and keeps only valid entries for its
// own IDs.
//
// The batches share the documents and the inventory, so both are marked
// for caching: the documents for later runs, the inventory for the other
// batches of this one.
func coverageCall(ctx context.Context, provider Provider, system, user string, prefix, shared int, b coverageBatch, index codeindex.Index, opts Options) batchResult {
	resp, err := generate(ctx, provider, opts.sharedCacheRequest(system, user, prefix, shared, completionOutputSchema))
	if err != nil {
		return batchResult{err: err}
	}
	cov, errs := validateCompletion(resp.Text, index)
	if cov == nil {
		return batchResult{err: fmt.Errorf("unusable response: %v", errs), truncated: resp.Truncated}
	}
	dropped := coverage.Normalize(cov, b.spec, b.plan)
	return batchResult{cov: cov, dropped: dropped, truncated: resp.Truncated || hasTruncation(errs)}
}
