package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/findings"
	"github.com/dshills/realitycheck/internal/mdparse"
	"github.com/dshills/realitycheck/internal/plan"
	"github.com/dshills/realitycheck/internal/profile"
	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/internal/spec"
)

// CompareModel is a model whose drift findings and violations are compared
// with those of Options.Model (--compare).
type CompareModel struct {
	Provider string // canonical
	Model    string
}

// Label names the model as reports do: "provider:model".
func (c CompareModel) Label() string { return c.Provider + ":" + c.Model }

// ParseCompare parses --compare entries, "provider:model" or "provider"
// for the provider's default model. The provider is everything before the
// first colon, so model names may contain colons. It rejects an unknown
// provider, an entry naming the --model run itself, and duplicates.
func ParseCompare(entries []string, provider, model string) ([]CompareModel, error) {
	primary := CompareModel{Provider: provider, Model: model}
	seen := map[CompareModel]bool{primary: true}
	var out []CompareModel
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		name, m, _ := strings.Cut(e, ":")
		p, ok := CanonicalProvider(strings.TrimSpace(name))
		if !ok {
			return nil, fmt.Errorf("compare %q: provider %q is not valid (%s)", e, name, ProviderNames)
		}
		c := CompareModel{Provider: p, Model: strings.TrimSpace(m)}
		if c.Model == "" {
			c.Model = DefaultModel(p)
		}
		if c == primary {
			return nil, fmt.Errorf("compare %q is the --provider and --model of the run itself", e)
		}
		if seen[c] {
			return nil, fmt.Errorf("compare %q is listed twice", e)
		}
		seen[c] = true
		out = append(out, c)
	}
	return out, nil
}

// AnalyzeCompare runs Analyze with opts and, at the same time, asks each
// compared model for drift findings and violations only (AnalyzeFindings),
// then merges the findings (findings.Merge): those every model reported
// count as usual; the others stay in the report with consensus false and
// do not count toward the score or verdict. Coverage comes from opts.Model
// alone.
//
// The run fails when Analyze does. A compared model that fails is left
// out and listed in Meta.ModelsFailed; the consensus is then among the
// models that answered.
func AnalyzeCompare(
	ctx context.Context,
	specItems []spec.Item,
	planItems []plan.Item,
	index codeindex.Index,
	prof profile.Profile,
	opts Options,
	compare []CompareModel,
) (*schema.PartialReport, error) {
	if len(compare) == 0 {
		return Analyze(ctx, specItems, planItems, index, prof, opts)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([]*schema.PartialReport, len(compare))
	used := make([]*schema.Usage, len(compare))
	errs := make([]error, len(compare))
	var wg sync.WaitGroup
	for i, c := range compare {
		co := opts
		co.Provider, co.Model = c.Provider, c.Model
		// Batching and verification apply to the --model run only; leaving
		// them out also keeps the cache key of a compared model's findings
		// the same whatever the batch size.
		co.CoverageModel, co.CoverageBatch = "", 0
		co.IncludeSource = false
		wg.Go(func() {
			results[i], used[i], errs[i] = analyzeFindings(ctx, specItems, planItems, index, prof, co)
		})
	}
	report, err := Analyze(ctx, specItems, planItems, index, prof, opts)
	if err != nil {
		cancel()
		wg.Wait()
		return nil, err
	}
	wg.Wait()

	runs := []findings.ModelFindings{{Model: CompareModel{opts.Provider, opts.Model}.Label(), Drift: report.Drift, Violations: report.Violations}}
	usages := []*schema.Usage{report.Meta.Usage}
	cached := report.Meta.Cached
	for i, c := range compare {
		// A failed model's calls were still made, and may have been charged.
		usages = append(usages, used[i])
		if errs[i] != nil {
			opts.warnf("compare %s failed: %v", c.Label(), errs[i])
			report.Meta.ModelsFailed = append(report.Meta.ModelsFailed, schema.ModelFailure{Model: c.Label(), Error: errs[i].Error()})
			cached = false
			continue
		}
		r := results[i]
		runs = append(runs, findings.ModelFindings{Model: c.Label(), Drift: r.Drift, Violations: r.Violations})
		cached = cached && r.Meta.Cached
		report.Meta.ResponseTruncated = report.Meta.ResponseTruncated || r.Meta.ResponseTruncated
	}
	for _, r := range runs {
		report.Meta.Models = append(report.Meta.Models, r.Model)
	}
	report.Drift, report.Violations, report.Meta.FindingsUnconfirmed = findings.Merge(runs)
	report.Meta.Usage = sumUsage(usages)
	report.Meta.Cached = cached
	return report, nil
}

// sumUsage adds up the usage of several runs; a cached run (nil) made no
// call, and neither did a run with no calls counted. The cost is known only when every run that made calls reported
// one. All runs cached: nil.
func sumUsage(us []*schema.Usage) *schema.Usage {
	var total *schema.Usage
	costKnown := true
	var cost float64
	for _, u := range us {
		if u == nil || u.Calls == 0 {
			continue
		}
		if total == nil {
			total = &schema.Usage{}
		}
		total.Calls += u.Calls
		total.Retries += u.Retries
		total.InputTokens += u.InputTokens
		total.OutputTokens += u.OutputTokens
		total.CacheReadTokens += u.CacheReadTokens
		total.CacheWriteTokens += u.CacheWriteTokens
		if u.CostUSD == nil {
			costKnown = false
		} else {
			cost += *u.CostUSD
		}
	}
	if total != nil && costKnown {
		total.CostUSD = &cost
	}
	return total
}

// AnalyzeFindings asks opts.Model for drift findings and violations only,
// with the findings pass of a batched run (§30): the same documents and
// inventory, one call, one repair. The report has no coverage. Out-of-scope
// findings are dropped and violation references resolved as in Analyze.
// With opts.Cache set, a stored result is returned without a call.
func AnalyzeFindings(
	ctx context.Context,
	specItems []spec.Item,
	planItems []plan.Item,
	index codeindex.Index,
	prof profile.Profile,
	opts Options,
) (*schema.PartialReport, error) {
	report, _, err := analyzeFindings(ctx, specItems, planItems, index, prof, opts)
	return report, err
}

// analyzeFindings is AnalyzeFindings, also returning the usage of the calls
// made, failed or not (nil when none was made).
func analyzeFindings(
	ctx context.Context,
	specItems []spec.Item,
	planItems []plan.Item,
	index codeindex.Index,
	prof profile.Profile,
	opts Options,
) (*schema.PartialReport, *schema.Usage, error) {
	inventory := index.Render()
	prefix, _ := buildUserPromptParts(specItems, planItems, inventory.Text, opts.Scope)
	system := buildFindingsSystemPrompt(prof, opts.Strict)
	user := prefix + promptBody(inventory.Text, opts.Scope) + findingsInstruction

	key := ""
	if opts.Cache != nil {
		key = cacheKey(system, user, index, opts)
	}
	if key != "" {
		if report, ok := loadCachedFindings(opts.Cache, key, index); ok {
			if opts.Debug {
				fmt.Fprintf(os.Stderr, "=== DEBUG: cache hit %s (%s) ===\n", key, opts.Model)
			}
			return report, nil, nil
		}
	}
	if opts.Debug {
		fmt.Fprintf(os.Stderr, "=== DEBUG: compare %s:%s: the findings system and user prompts ===\n", opts.Provider, opts.Model)
		fmt.Fprintf(os.Stderr, "=== DEBUG: findings system prompt ===\n%s\n", system)
		fmt.Fprintf(os.Stderr, "=== DEBUG: findings user prompt ===\n%s\n", user)
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, opts.Timeout, ErrTimeout)
		defer cancel()
	}
	p, err := NewProvider(opts.Provider, opts.Model)
	if err != nil {
		return nil, nil, fmt.Errorf("llm: create provider: %w", err)
	}
	m := &meter{p: p, warnf: opts.warnf}
	report, err := findingsPass(ctx, m, system, user, len(prefix), index, opts)
	if err != nil {
		if errors.Is(context.Cause(ctx), ErrTimeout) {
			err = fmt.Errorf("%w (%s): %w", ErrTimeout, opts.Timeout, err)
		}
		return nil, m.usage(), err
	}
	report.Meta.Model = opts.Model
	report.Meta.Temperature = opts.Temperature
	if opts.Scope.Since != "" {
		report.Meta.FindingsOutOfScope = dropOutOfScope(report, opts.Scope.ChangedFiles)
	}
	resolveViolationRefs(report, mdparse.RequiredItems(specItems), opts)
	report.Meta.Usage = m.usage()
	// A cut-off response may have lost findings; it is not stored.
	if key != "" && !report.Meta.ResponseTruncated {
		if err := storeCached(opts.Cache, key, report); err != nil {
			opts.warnf("%v", err)
		}
	}
	return report, report.Meta.Usage, nil
}

// loadCachedFindings returns the findings-only report stored under key,
// validated like a model response, as loadCached does for a full report.
func loadCachedFindings(store *cache.Store, key string, index codeindex.Index) (*schema.PartialReport, bool) {
	data, ok := store.Get(key)
	if !ok {
		return nil, false
	}
	var stored schema.PartialReport
	if err := json.Unmarshal(data, &stored); err != nil || stored.Meta.ResponseTruncated {
		return nil, false
	}
	report, errs := validateResponse(string(data), index, false)
	if report == nil {
		return nil, false
	}
	for _, e := range errs {
		if !strings.HasSuffix(e.Field, ".path") && !strings.HasSuffix(e.Field, ".symbol") {
			return nil, false
		}
	}
	report.Meta = stored.Meta
	report.Meta.Cached = true
	report.Meta.Usage = nil
	return report, true
}
