package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/coverage"
	"github.com/dshills/realitycheck/internal/drift"
	"github.com/dshills/realitycheck/internal/findings"
	"github.com/dshills/realitycheck/internal/llm"
	"github.com/dshills/realitycheck/internal/mdparse"
	"github.com/dshills/realitycheck/internal/plan"
	"github.com/dshills/realitycheck/internal/profile"
	"github.com/dshills/realitycheck/internal/render"
	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/internal/spec"
	"github.com/dshills/realitycheck/internal/verdict"
)

const version = "0.1.0"

// Process exit codes as defined in SPEC §6 and PLAN Step 12.
const (
	exitCodeGeneral   = 1 // unexpected/internal error
	exitCodeFailOn    = 2 // --fail-on threshold met
	exitCodeBadInput  = 3 // input validation error (missing flags, bad files)
	exitCodeAPIError  = 4 // LLM provider / API error
	exitCodeBadOutput = 5 // LLM produced unrecoverable invalid output
)

// exitError carries a desired process exit code alongside an error message.
// main() inspects the returned error from root.Execute() and calls os.Exit
// with the embedded code, keeping RunE free of direct os.Exit calls.
// A pointer receiver is used so errors.As(&exitError{}) matching is unambiguous.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

// newRootCmd builds the command tree.
func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "realitycheck",
		Short:         "Intent enforcement for agentic coding systems",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(newCheckCmd(), newCacheCmd(), newBaselineCmd(), newMCPCmd())
	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		var ee *exitError
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintln(os.Stderr, ee.msg)
			}
			os.Exit(ee.code)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type checkFlags struct {
	specFile          string
	planFile          string
	codeRoot          string
	format            string
	out               string
	profileName       string
	provider          string
	strict            bool
	failOn            string
	severityThreshold string
	maxTokens         int
	temperature       float64
	model             string
	offline           bool
	structuredOutput  bool
	allItems          bool
	ignore            []string
	includeTests      bool
	docComments       bool
	includeSource     string
	verbose           bool
	debug             bool
	noCache           bool
	showAligned       bool
	phase             string
	since             string
	changedOnly       bool
	timeout           time.Duration
	promptCache       bool
	coverageBatch     int
	concurrency       int
	coverageModel     string
	compare           []string
	// cacheDir is where results are cached; empty disables the cache. The
	// command sets it from --no-cache and the environment, so a checkFlags
	// built directly (as in tests) never touches the user's cache.
	cacheDir string
	// baseline is the --baseline value: empty for the default file in the
	// code root, "none" to apply no baseline, or a path.
	baseline string
	// historyDir is where each check's last run is remembered for the
	// delta; empty reports no delta. Set by the command, like cacheDir.
	historyDir string
}

// registerRunFlags registers the flags that choose the model and how a
// check runs, shared by check and mcp (where they set every tool call's
// defaults).
func registerRunFlags(cmd *cobra.Command, f *checkFlags) {
	cmd.Flags().StringVar(&f.profileName, "profile", "general", "enforcement profile name (env: REALITYCHECK_PROFILE)")
	cmd.Flags().StringVar(&f.provider, "provider", "anthropic", "LLM provider: anthropic (alias claude), openai, openrouter, google (alias gemini) (env: REALITYCHECK_LLM_PROVIDER)")
	cmd.Flags().BoolVar(&f.strict, "strict", false, "strict mode: escalate drift severities and treat unclear coverage as NOT_IMPLEMENTED (env: REALITYCHECK_STRICT)")
	cmd.Flags().IntVar(&f.maxTokens, "max-tokens", llm.DefaultMaxTokens, "maximum tokens for LLM response (env: REALITYCHECK_LLM_MAX_TOKENS)")
	cmd.Flags().Float64Var(&f.temperature, "temperature", 0.2, "LLM temperature (env: REALITYCHECK_LLM_TEMPERATURE)")
	cmd.Flags().StringVar(&f.model, "model", "", "model ID (default varies by provider: claude-sonnet-5-5 / gpt-6.1-sol / anthropic/claude-sonnet-5.5 for openrouter / gemini-4-neon) (env: REALITYCHECK_LLM_MODEL)")
	cmd.Flags().BoolVar(&f.promptCache, "prompt-cache", true, "ask providers that cache only marked prompts (Anthropic, directly or through OpenRouter) to cache the system prompt, spec, and plan, so a repair and a rerun within 5 minutes read them at a tenth of the price; a run that is not repeated pays 25% more for them (env: REALITYCHECK_PROMPT_CACHE)")
	cmd.Flags().IntVar(&f.coverageBatch, "coverage-batch", llm.DefaultCoverageBatch, "when the spec and plan have more required items than this, assess coverage in batches of this many, concurrently, apart from one call for drift and violations; 0 for one call for everything (env: REALITYCHECK_COVERAGE_BATCH)")
	cmd.Flags().IntVar(&f.concurrency, "concurrency", llm.DefaultConcurrency, "model calls in flight at once when coverage is assessed in batches (env: REALITYCHECK_CONCURRENCY)")
	cmd.Flags().StringVar(&f.coverageModel, "coverage-model", "", "model for coverage (same provider), e.g. a faster, cheaper one, while --model reports drift and violations; coverage is then always assessed apart (env: REALITYCHECK_COVERAGE_MODEL)")
	cmd.Flags().StringSliceVar(&f.compare, "compare", nil, "also ask these models, as provider:model (or provider for its default model), for drift and violations, in parallel; repeatable or comma-separated. Findings every model reports count as usual; the others are listed with consensus false and do not count toward the score or verdict. Coverage comes from --model alone (env: REALITYCHECK_COMPARE)")
	cmd.Flags().DurationVar(&f.timeout, "timeout", llm.DefaultTimeout, "limit on the run's model calls, retries included (e.g. 5m, 90s); 0 for none (env: REALITYCHECK_TIMEOUT)")
	cmd.Flags().BoolVar(&f.offline, "offline", false, "skip API key pre-flight check; use when operating with an injected mock provider or cached data")
	cmd.Flags().BoolVar(&f.structuredOutput, "structured-output", true, "constrain model output with the provider's native JSON schema support; disable for models that reject it (env: REALITYCHECK_STRUCTURED_OUTPUT)")
	cmd.Flags().StringSliceVar(&f.ignore, "ignore", nil, "glob of paths to leave out of the code inventory; repeatable or comma-separated. Without \"/\" it matches any directory or file name (\"generated\", \"*.pb.go\"); with \"/\" it matches a path from the code root (\"internal/gen\") (env: REALITYCHECK_IGNORE)")
	cmd.Flags().BoolVar(&f.includeTests, "include-tests", true, "include test files and test functions in the code inventory (env: REALITYCHECK_INCLUDE_TESTS)")
	cmd.Flags().StringVar(&f.includeSource, "include-source", "none", "none, or cited: send the source of the Go declarations that CRITICAL findings cite in one more model call, which confirms or withdraws each finding. Sends source code to the provider (env: REALITYCHECK_INCLUDE_SOURCE)")
	cmd.Flags().BoolVar(&f.docComments, "doc-comments", true, "include the first sentence of exported Go declarations' doc comments in the code inventory; false sends only names and signatures (env: REALITYCHECK_DOC_COMMENTS)")
	cmd.Flags().BoolVar(&f.allItems, "all-items", false, "require coverage for every parsed item, not only requirements and plan steps (env: REALITYCHECK_ALL_ITEMS)")
	cmd.Flags().BoolVar(&f.debug, "debug", false, "dump assembled prompt to stderr")
	cmd.Flags().BoolVar(&f.noCache, "no-cache", false, "do not read or write the result cache in $XDG_CACHE_HOME/realitycheck (env: REALITYCHECK_NO_CACHE)")
}

func newCheckCmd() *cobra.Command {
	var f checkFlags

	cmd := &cobra.Command{
		Use:          "check [path]",
		Short:        "Analyze a codebase against its spec and plan",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			applyEnvDefaults(cmd, &f)
			if len(args) > 0 && f.codeRoot == "" {
				f.codeRoot = args[0]
			}
			if !f.noCache {
				dir, err := cache.DefaultDir()
				if err != nil {
					fmt.Fprintf(os.Stderr, "warning: %v; results will not be cached\n", err)
				}
				f.cacheDir = dir
			}
			if dir, err := cache.DefaultDir(); err == nil {
				f.historyDir = filepath.Join(dir, "history")
			}
			return runCheck(cmd.Context(), f)
		},
	}

	registerRunFlags(cmd, &f)
	cmd.Flags().StringVar(&f.specFile, "spec", "", "path to SPEC.md (required)")
	cmd.Flags().StringVar(&f.planFile, "plan", "", "path to PLAN.md (required)")
	cmd.Flags().StringVar(&f.codeRoot, "code-root", "", "root of the code to analyze (default: path arg or cwd)")
	cmd.Flags().StringVar(&f.format, "format", "json", "output format: json (full report), agent (compact JSON: gaps, findings, next actions), or md (env: REALITYCHECK_FORMAT)")
	cmd.Flags().BoolVar(&f.showAligned, "show-aligned", false, "with --format md, also list IMPLEMENTED coverage rows")
	cmd.Flags().StringVar(&f.phase, "phase", "", "check one plan phase, by number or name (\"3\", \"code analysis\"): only its steps need coverage, earlier phases are context, later phases are left out (env: REALITYCHECK_PHASE)")
	cmd.Flags().StringVar(&f.since, "since", "", "report drift and violations only for files changed since this git ref (committed, staged, unstaged, or untracked); coverage still covers everything (env: REALITYCHECK_SINCE)")
	cmd.Flags().BoolVar(&f.changedOnly, "changed-only", false, "like --since HEAD: report drift and violations only for uncommitted changes (env: REALITYCHECK_CHANGED_ONLY)")
	cmd.Flags().StringVar(&f.out, "out", "", "write output to this file instead of stdout")
	cmd.Flags().StringVar(&f.failOn, "fail-on", "", "exit 2 if verdict >= this level (ALIGNED|PARTIALLY_ALIGNED|DRIFT_DETECTED|VIOLATION) (env: REALITYCHECK_FAIL_ON)")
	cmd.Flags().StringVar(&f.severityThreshold, "severity-threshold", "", "filter findings below this severity from output (INFO|WARN|CRITICAL); does not affect scoring (env: REALITYCHECK_SEVERITY_THRESHOLD)")
	cmd.Flags().BoolVar(&f.verbose, "verbose", false, "print execution trace to stderr")
	cmd.Flags().StringVar(&f.baseline, "baseline", "", "file of accepted findings to leave out of the report and score (default: "+findings.DefaultBaselineName+" in the code root, if present; \"none\" applies none). Manage it with realitycheck baseline (env: REALITYCHECK_BASELINE)")

	return cmd
}

// applyEnvDefaults applies REALITYCHECK_* environment variables to flags that
// were not explicitly set on the command line. CLI flags always take precedence.
//
// Supported env vars:
//
//	REALITYCHECK_LLM_PROVIDER        --provider
//	REALITYCHECK_LLM_MODEL           --model
//	REALITYCHECK_LLM_TEMPERATURE     --temperature
//	REALITYCHECK_LLM_MAX_TOKENS      --max-tokens
//	REALITYCHECK_FORMAT              --format
//	REALITYCHECK_PROFILE             --profile
//	REALITYCHECK_FAIL_ON             --fail-on
//	REALITYCHECK_SEVERITY_THRESHOLD  --severity-threshold
//	REALITYCHECK_STRICT              --strict (true/1/yes to enable)
//	REALITYCHECK_STRUCTURED_OUTPUT   --structured-output (false/0/no to disable)
//	REALITYCHECK_ALL_ITEMS           --all-items (true/1/yes to enable)
//	REALITYCHECK_IGNORE              --ignore (comma-separated globs)
//	REALITYCHECK_INCLUDE_TESTS       --include-tests (false/0/no to disable)
//	REALITYCHECK_DOC_COMMENTS        --doc-comments (false/0/no to disable)
//	REALITYCHECK_INCLUDE_SOURCE      --include-source (none or cited)
//	REALITYCHECK_NO_CACHE            --no-cache (true/1/yes to enable)
//	REALITYCHECK_PHASE               --phase
//	REALITYCHECK_SINCE               --since
//	REALITYCHECK_CHANGED_ONLY        --changed-only (true/1/yes to enable)
//	REALITYCHECK_BASELINE            --baseline
//	REALITYCHECK_TIMEOUT             --timeout (a Go duration such as 5m)
//	REALITYCHECK_PROMPT_CACHE        --prompt-cache (false/0/no to disable)
//	REALITYCHECK_COVERAGE_BATCH      --coverage-batch
//	REALITYCHECK_CONCURRENCY         --concurrency
//	REALITYCHECK_COVERAGE_MODEL      --coverage-model
//	REALITYCHECK_COMPARE             --compare (comma-separated)
func applyEnvDefaults(cmd *cobra.Command, f *checkFlags) {
	envStr := func(flagName string, dst *string, envKey string) {
		if !cmd.Flags().Changed(flagName) {
			if v := os.Getenv(envKey); v != "" {
				*dst = v
			}
		}
	}
	envStr("provider", &f.provider, "REALITYCHECK_LLM_PROVIDER")
	envStr("model", &f.model, "REALITYCHECK_LLM_MODEL")
	envStr("format", &f.format, "REALITYCHECK_FORMAT")
	envStr("profile", &f.profileName, "REALITYCHECK_PROFILE")
	envStr("fail-on", &f.failOn, "REALITYCHECK_FAIL_ON")
	envStr("severity-threshold", &f.severityThreshold, "REALITYCHECK_SEVERITY_THRESHOLD")
	envStr("phase", &f.phase, "REALITYCHECK_PHASE")
	envStr("since", &f.since, "REALITYCHECK_SINCE")
	envStr("include-source", &f.includeSource, "REALITYCHECK_INCLUDE_SOURCE")
	envStr("baseline", &f.baseline, "REALITYCHECK_BASELINE")
	envStr("coverage-model", &f.coverageModel, "REALITYCHECK_COVERAGE_MODEL")

	if !cmd.Flags().Changed("temperature") {
		if v := os.Getenv("REALITYCHECK_LLM_TEMPERATURE"); v != "" {
			if t, err := strconv.ParseFloat(v, 64); err == nil {
				f.temperature = t
			}
		}
	}
	if !cmd.Flags().Changed("timeout") {
		if v := os.Getenv("REALITYCHECK_TIMEOUT"); v != "" {
			if d, err := time.ParseDuration(v); err == nil {
				f.timeout = d
			}
		}
	}
	envInt := func(flagName string, dst *int, envKey string) {
		if !cmd.Flags().Changed(flagName) {
			if v := os.Getenv(envKey); v != "" {
				if n, err := strconv.Atoi(v); err == nil {
					*dst = n
				}
			}
		}
	}
	envInt("max-tokens", &f.maxTokens, "REALITYCHECK_LLM_MAX_TOKENS")
	envInt("coverage-batch", &f.coverageBatch, "REALITYCHECK_COVERAGE_BATCH")
	envInt("concurrency", &f.concurrency, "REALITYCHECK_CONCURRENCY")
	envBool := func(flagName string, dst *bool, envKey string) {
		if cmd.Flags().Changed(flagName) {
			return
		}
		switch strings.ToLower(os.Getenv(envKey)) {
		case "true", "1", "yes":
			*dst = true
		case "false", "0", "no":
			*dst = false
		}
	}
	envBool("strict", &f.strict, "REALITYCHECK_STRICT")
	envBool("structured-output", &f.structuredOutput, "REALITYCHECK_STRUCTURED_OUTPUT")
	envBool("all-items", &f.allItems, "REALITYCHECK_ALL_ITEMS")
	envBool("include-tests", &f.includeTests, "REALITYCHECK_INCLUDE_TESTS")
	envBool("doc-comments", &f.docComments, "REALITYCHECK_DOC_COMMENTS")
	envBool("no-cache", &f.noCache, "REALITYCHECK_NO_CACHE")
	envBool("changed-only", &f.changedOnly, "REALITYCHECK_CHANGED_ONLY")
	envBool("prompt-cache", &f.promptCache, "REALITYCHECK_PROMPT_CACHE")
	if !cmd.Flags().Changed("ignore") {
		if v := os.Getenv("REALITYCHECK_IGNORE"); v != "" {
			f.ignore = strings.Split(v, ",")
		}
	}
	if !cmd.Flags().Changed("compare") {
		if v := os.Getenv("REALITYCHECK_COMPARE"); v != "" {
			f.compare = strings.Split(v, ",")
		}
	}
}

func runCheck(ctx context.Context, f checkFlags) error {
	start := time.Now()

	// Step 1: Validate required flags and inputs.
	if f.specFile == "" {
		return &exitError{exitCodeBadInput, "error: --spec is required"}
	}
	if f.planFile == "" {
		return &exitError{exitCodeBadInput, "error: --plan is required"}
	}
	if _, err := os.Stat(f.specFile); err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: spec file %q not found: %v", f.specFile, err)}
	}
	if _, err := os.Stat(f.planFile); err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: plan file %q not found: %v", f.planFile, err)}
	}
	if f.codeRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return &exitError{exitCodeBadInput, fmt.Sprintf("error: cannot determine cwd: %v", err)}
		}
		f.codeRoot = cwd
	}
	if f.format != "json" && f.format != "md" && f.format != "agent" {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --format must be \"json\", \"agent\", or \"md\", got %q", f.format)}
	}
	// Normalize flag values to uppercase for case-insensitive matching.
	f.failOn = strings.ToUpper(f.failOn)
	f.severityThreshold = strings.ToUpper(f.severityThreshold)
	// Validate provider and resolve aliases (claude, gemini).
	provider, ok := llm.CanonicalProvider(f.provider)
	if !ok {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --provider value %q is not valid (%s)", f.provider, llm.ProviderNames)}
	}
	f.provider = provider
	// Apply default model for the selected provider if none was specified.
	if f.model == "" {
		f.model = llm.DefaultModel(f.provider)
	}
	compare, err := llm.ParseCompare(f.compare, f.provider, f.model)
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --%v", err)}
	}
	if f.failOn != "" {
		if verdict.VerdictOrdinal(schema.Verdict(f.failOn)) < 0 {
			return &exitError{exitCodeBadInput, fmt.Sprintf("error: --fail-on value %q is not a valid verdict", f.failOn)}
		}
	}
	switch strings.ToLower(f.includeSource) {
	case "", "none":
		f.includeSource = "none"
	case "cited":
		f.includeSource = "cited"
	default:
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --include-source value %q is not valid (none or cited)", f.includeSource)}
	}
	if f.timeout < 0 {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --timeout must not be negative, got %s", f.timeout)}
	}
	if f.coverageBatch < 0 {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --coverage-batch must not be negative, got %d", f.coverageBatch)}
	}
	if f.concurrency < 1 {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: --concurrency must be at least 1, got %d", f.concurrency)}
	}
	if f.changedOnly {
		if f.since != "" {
			return &exitError{exitCodeBadInput, "error: --changed-only and --since cannot be combined (--changed-only means --since HEAD)"}
		}
		f.since = "HEAD"
	}
	if f.severityThreshold != "" {
		switch schema.Severity(f.severityThreshold) {
		case schema.SeverityInfo, schema.SeverityWarn, schema.SeverityCritical:
			// valid
		default:
			return &exitError{exitCodeBadInput, fmt.Sprintf("error: --severity-threshold value %q is not valid (INFO|WARN|CRITICAL)", f.severityThreshold)}
		}
	}
	baseline, err := loadBaseline(f.baseline, f.codeRoot)
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: %v", err)}
	}
	// Pre-flight API key check. When --offline is set the check is skipped
	// (offline mode indicates a no-network or mock-provider environment).
	// Per PLAN §7b: exit 4 if key is absent and --offline is false.
	if !f.offline && llm.APIKey(f.provider) == "" {
		envVars := strings.Join(llm.APIKeyEnvVars(f.provider), " or ")
		return &exitError{exitCodeAPIError, fmt.Sprintf("error: %s is not set; set the environment variable or pass --offline to skip this check", envVars)}
	}
	for _, c := range compare {
		if !f.offline && llm.APIKey(c.Provider) == "" {
			envVars := strings.Join(llm.APIKeyEnvVars(c.Provider), " or ")
			return &exitError{exitCodeAPIError, fmt.Sprintf("error: --compare %s: %s is not set", c.Label(), envVars)}
		}
	}

	logVerbose := func(msg string) {
		if f.verbose {
			fmt.Fprintf(os.Stderr, "[%.3fs] %s\n", time.Since(start).Seconds(), msg)
		}
	}

	// Step 2: Parse SPEC.md.
	logVerbose("parsing SPEC.md")
	parseSpec, parsePlan := spec.Parse, plan.Parse
	if f.allItems {
		parseSpec, parsePlan = spec.ParseAllItems, plan.ParseAllItems
	}
	specItems, err := parseSpec(f.specFile)
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: parse spec: %v", err)}
	}
	logVerbose(fmt.Sprintf("parsed %d spec items (%d requirements)", len(specItems), len(mdparse.RequiredItems(specItems))))

	// Step 3: Parse PLAN.md.
	logVerbose("parsing PLAN.md")
	planItems, err := parsePlan(f.planFile)
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: parse plan: %v", err)}
	}
	logVerbose(fmt.Sprintf("parsed %d plan items (%d steps)", len(planItems), len(mdparse.RequiredItems(planItems))))
	var scope llm.Scope
	if f.phase != "" {
		var ph plan.Phase
		planItems, ph, err = plan.ScopeToPhase(planItems, f.phase)
		if err != nil {
			return &exitError{exitCodeBadInput, fmt.Sprintf("error: %v", err)}
		}
		scope.Phase = ph.String()
		logVerbose(fmt.Sprintf("checking %s: %d steps", scope.Phase, len(mdparse.RequiredItems(planItems))))
	}

	// Step 4: Build code index.
	logVerbose("building code index")
	idx, err := codeindex.BuildWithOptions(f.codeRoot, codeindex.Options{
		Ignore:             f.ignore,
		ExcludeTests:       !f.includeTests,
		ExcludeDocComments: !f.docComments,
	})
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: build code index: %v", err)}
	}
	logVerbose(fmt.Sprintf("indexed %d files, %d symbols, %d tests, %d manifests, %d config files",
		len(idx.Files), len(idx.Symbols), len(idx.Tests), len(idx.DependencyManifests), len(idx.ConfigFiles)))
	if f.since != "" {
		changed, err := codeindex.ChangedFiles(f.codeRoot, f.since)
		if err != nil {
			return &exitError{exitCodeBadInput, fmt.Sprintf("error: --since: %v", err)}
		}
		scope.Since = f.since
		scope.ChangedFiles = idx.InInventory(changed)
		logVerbose(fmt.Sprintf("%d inventory files changed since %s", len(scope.ChangedFiles), f.since))
	}

	// Step 5: Load profile.
	logVerbose("loading profile")
	prof, err := profile.Load(f.profileName)
	if err != nil {
		return &exitError{exitCodeBadInput, fmt.Sprintf("error: %v", err)}
	}

	// Step 6: Build LLM options (--debug causes prompt to be dumped to stderr inside llm.Analyze).
	opts := llm.Options{
		Provider:         f.provider,
		Strict:           f.strict,
		MaxTokens:        f.maxTokens,
		Temperature:      f.temperature,
		Model:            f.model,
		Debug:            f.debug,
		StructuredOutput: f.structuredOutput,
		Scope:            scope,
		IncludeSource:    f.includeSource == "cited",
		SourceRoot:       f.codeRoot,
		Timeout:          f.timeout,
		PromptCache:      f.promptCache,
		CoverageBatch:    f.coverageBatch,
		Concurrency:      f.concurrency,
		CoverageModel:    f.coverageModel,
		Warnf: func(format string, args ...any) {
			if f.verbose || f.debug {
				fmt.Fprintf(os.Stderr, "warning: "+format+"\n", args...)
			}
		},
	}
	if f.cacheDir != "" {
		store, err := cache.Open(f.cacheDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %v; results will not be cached\n", err)
		} else {
			opts.Cache = store
		}
	}

	// Step 7: Call LLM.
	logVerbose("calling LLM")
	partial, err := llm.AnalyzeCompare(ctx, specItems, planItems, idx, prof, opts, compare)
	if err != nil {
		if errors.Is(err, llm.ErrInvalidModelOutput) {
			return &exitError{exitCodeBadOutput, fmt.Sprintf("error: %v", err)}
		}
		if errors.Is(err, llm.ErrTimeout) {
			return &exitError{exitCodeAPIError, fmt.Sprintf("error: model calls did not finish within --timeout %s; raise it, or pass 0 for no limit", f.timeout)}
		}
		if errors.Is(err, llm.ErrResponseTruncated) {
			return &exitError{exitCodeAPIError, fmt.Sprintf("error: %v; raise --max-tokens (currently %d)", err, f.maxTokens)}
		}
		return &exitError{exitCodeAPIError, fmt.Sprintf("error: LLM: %v", err)}
	}
	if partial.Meta.Cached {
		logVerbose("result served from cache; no LLM call made")
	} else {
		logVerbose("LLM response received and validated")
		logVerbose(render.UsageLine(partial.Meta.Usage))
	}
	for _, mf := range partial.Meta.ModelsFailed {
		// Always printed: the consensus is among fewer models than asked for.
		fmt.Fprintf(os.Stderr, "warning: --compare %s failed and was left out of the consensus: %s\n", mf.Model, mf.Error)
	}
	if n := partial.Meta.FindingsUnconfirmed; n > 0 {
		logVerbose(fmt.Sprintf("%d findings reported by only some of %d models; listed with consensus false, not scored", n, len(partial.Meta.Models)))
	}
	if !partial.Meta.CoverageComplete {
		// Always printed: an agent gating on the score must know it is provisional.
		status := schema.StatusUnclear
		if f.strict {
			status = schema.StatusNotImplemented
		}
		total := len(mdparse.RequiredItems(specItems)) + len(mdparse.RequiredItems(planItems))
		fmt.Fprintf(os.Stderr,
			"warning: model did not evaluate %d of %d spec/plan items; they are marked %s (notes: %q) and the score is provisional\n",
			partial.Meta.UnevaluatedCount, total, status, coverage.NotEvaluatedNote)
	}
	if partial.Meta.ResponseTruncated {
		if partial.Meta.CoverageComplete {
			fmt.Fprintf(os.Stderr, "warning: model output hit the --max-tokens limit (%d); a follow-up call recovered the rest, raising the limit avoids it\n", f.maxTokens)
		} else {
			fmt.Fprintf(os.Stderr, "warning: model output hit the --max-tokens limit (%d); raising it should evaluate more items\n", f.maxTokens)
		}
	}

	// Step 7b: Fingerprint the findings, leave out the ones the baseline
	// accepts, and compare with the last run of the same check.
	fo := findings.Options{Baseline: baseline, Scoped: scope.Since != "", ChangedFiles: scope.ChangedFiles}
	if f.historyDir != "" {
		fo.History = findings.OpenHistory(f.historyDir)
		fo.Check = checkIdentity(f.specFile, f.planFile, f.codeRoot, scope)
	}
	if err := findings.Apply(partial, fo); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v; the next run will not show a delta against this one\n", err)
	}
	if n := partial.Meta.FindingsBaselined; n > 0 {
		logVerbose(fmt.Sprintf("%d findings accepted by the baseline left out", n))
	}

	// Step 8: Apply strict-mode severity escalation to drift findings.
	if f.strict {
		for i, d := range partial.Drift {
			partial.Drift[i] = drift.EscalateSeverity(d, true)
		}
	}

	// Steps 9–12: Count, score, and determine verdict on all findings.
	// NOTE: severity filtering (Step 13) removes findings from OUTPUT only and
	// does not affect these computed values, per PLAN Step 12 ("do not affect scoring").
	crit, warn, info := verdict.CountSeverities(partial)
	score := verdict.ComputeScore(crit, warn, info)
	verd := verdict.DetermineVerdict(partial)
	logVerbose(fmt.Sprintf("verdict=%s score=%d critical=%d warn=%d info=%d", verd, score, crit, warn, info))

	// Step 13: Filter findings by severity threshold (output only; scoring is already done).
	filteredDrift := partial.Drift
	filteredViolations := partial.Violations
	if f.severityThreshold != "" {
		thresh := schema.Severity(f.severityThreshold)
		filteredDrift = filterDrift(partial.Drift, thresh)
		filteredViolations = filterViolations(partial.Violations, thresh)
	}

	// Step 14: Assemble final Report.
	report := &schema.Report{
		Tool:    "realitycheck",
		Version: version,
		Input: schema.Input{
			SpecFile: f.specFile,
			PlanFile: f.planFile,
			CodeRoot: f.codeRoot,
			Profile:  f.profileName,
			Strict:   f.strict,
			Phase:    scope.Phase,
			Since:    scope.Since,
		},
		Summary: schema.Summary{
			Verdict:       verd,
			Score:         score,
			CriticalCount: crit,
			WarnCount:     warn,
			InfoCount:     info,
		},
		Coverage:   partial.Coverage,
		Drift:      filteredDrift,
		Violations: filteredViolations,
		Delta:      partial.Delta,
		Meta:       partial.Meta,
	}

	// Step 15: Render output.
	var output []byte
	switch f.format {
	case "md":
		output = []byte(render.RenderMarkdownWith(report, render.MarkdownOptions{HideAligned: !f.showAligned, HiddenHint: "--show-aligned lists them"}))
	case "agent":
		output, err = render.RenderAgent(report)
		if err != nil {
			return &exitError{exitCodeGeneral, fmt.Sprintf("error: render: %v", err)}
		}
	default:
		output, err = render.RenderJSON(report)
		if err != nil {
			return &exitError{exitCodeGeneral, fmt.Sprintf("error: render: %v", err)}
		}
	}
	// Ensure output ends with a newline.
	if len(output) > 0 && output[len(output)-1] != '\n' {
		output = append(output, '\n')
	}

	// Step 16: Write output.
	if f.out != "" {
		if writeErr := writeOutput(f.out, output); writeErr != nil {
			return &exitError{exitCodeGeneral, fmt.Sprintf("error: write output: %v", writeErr)}
		}
	} else {
		if _, writeErr := os.Stdout.Write(output); writeErr != nil {
			return &exitError{exitCodeGeneral, fmt.Sprintf("error: write stdout: %v", writeErr)}
		}
	}

	// Always printed, whatever the format or destination, so an agent can
	// gate on the result without reading the report.
	fmt.Fprintln(os.Stderr, render.SummaryLine(report))
	logVerbose(fmt.Sprintf("done in %.3fs", time.Since(start).Seconds()))

	// Step 17: Exit code based on --fail-on.
	if f.failOn != "" {
		threshold := schema.Verdict(f.failOn)
		if verdict.VerdictOrdinal(verd) >= verdict.VerdictOrdinal(threshold) {
			return &exitError{exitCodeFailOn, fmt.Sprintf("verdict %s meets or exceeds --fail-on threshold %s", verd, f.failOn)}
		}
	}
	return nil
}

// loadBaseline resolves --baseline: the default file in the code root if
// it exists, nothing for "none", or the named file, which must exist.
func loadBaseline(flag, codeRoot string) (*findings.Baseline, error) {
	switch flag {
	case "none":
		return nil, nil
	case "":
		return findings.LoadBaseline(filepath.Join(codeRoot, findings.DefaultBaselineName), true)
	default:
		return findings.LoadBaseline(flag, false)
	}
}

// checkIdentity names the check whose runs are compared: the same files,
// phase, and --since ref.
func checkIdentity(specFile, planFile, codeRoot string, scope llm.Scope) findings.Check {
	return findings.Check{Spec: absPath(specFile), Plan: absPath(planFile), CodeRoot: absPath(codeRoot), Phase: scope.Phase, Since: scope.Since}
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// writeOutput writes the report to --out. A regular file (new or existing)
// is replaced atomically; a symbolic link, even a dangling one, has its
// target written, so the link survives. A process's own descriptor
// (/dev/stdout, /dev/fd/N, /proc/self/fd/N) is written through, as the shell
// opened it, even when it is redirected to a regular file. Anything else,
// such as /dev/null or a named pipe, is written directly: a temp file cannot
// be created beside it, and renaming over it would replace the device or
// pipe with a file.
func writeOutput(path string, data []byte) error {
	target, err := resolveLinks(path)
	if err != nil {
		return err
	}
	if fd, ok := descriptor(target); ok {
		return writeDescriptor(fd, target, data)
	}
	info, err := os.Stat(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return atomicWrite(target, data)
	case err != nil:
		return err
	case info.IsDir():
		return fmt.Errorf("%s is a directory", path)
	case !info.Mode().IsRegular():
		return writeDirect(target, os.O_WRONLY, data)
	}
	return atomicWrite(target, data)
}

// resolveLinks follows symbolic links at the end of path, including one whose
// target does not exist yet, and stops at a descriptor path, which the OS
// resolves itself. At each step the directory part is resolved by the
// filesystem before the path is classified or a relative link target is
// applied to it, so "dir/../x" is not taken for "x" when dir is a link, and
// a link to /dev/fd is seen to hold descriptors.
func resolveLinks(path string) (string, error) {
	p := path
	for range 41 { // 40 links followed, as Linux allows, and their target checked
		dir, base := splitRaw(p)
		if base == "" || base == "." || base == ".." {
			// Joining would clean it away, along with the requirement
			// that what precedes it be a directory.
			return "", fmt.Errorf("%s names a directory, not a file", path)
		}
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		p = filepath.Join(real, base)
		if _, ok := descriptor(p); ok {
			return p, nil
		}
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && fi.Mode()&fs.ModeSymlink == 0) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		dest, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(dest) {
			dest = real + string(filepath.Separator) + dest
		}
		p = dest
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", path)
}

// splitRaw splits path at its last separator without cleaning it; the
// directory is "." when there is none.
func splitRaw(path string) (dir, base string) {
	i := strings.LastIndexFunc(path, func(r rune) bool { return r < 128 && os.IsPathSeparator(uint8(r)) })
	switch {
	case i < 0:
		return ".", path
	case i == len(filepath.VolumeName(path)): // the root, "/" or `C:\`
		return path[:i+1], path[i+1:]
	}
	return path[:i], path[i+1:]
}

// descriptor reports whether path, whose directory is already resolved,
// names one of this process's open file descriptors, and which.
func descriptor(path string) (int, bool) {
	switch p := filepath.ToSlash(path); p {
	case "/dev/stdout":
		return 1, true
	case "/dev/stderr":
		return 2, true
	default:
		// Linux resolves /dev/fd through /proc/self to /proc/<pid>/fd.
		for _, dir := range []string{"/dev/fd/", "/proc/self/fd/", "/proc/" + strconv.Itoa(os.Getpid()) + "/fd/"} {
			if n, ok := strings.CutPrefix(p, dir); ok {
				if fd, err := strconv.Atoi(n); err == nil && fd >= 0 && strconv.Itoa(fd) == n {
					return fd, true
				}
			}
		}
	}
	return 0, false
}

// writeDescriptor writes to an open descriptor through the descriptor itself
// (standard output and error through the process's own files, another
// through a duplicate where the platform allows), so the offset and append
// mode it was opened with are kept and shared with whoever opened it.
func writeDescriptor(fd int, path string, data []byte) error {
	switch fd {
	case 1:
		_, err := os.Stdout.Write(data)
		return err
	case 2:
		_, err := os.Stderr.Write(data)
		return err
	}
	return writeInheritedFD(fd, path, data)
}

// writeDirect writes data to path in place, without a temp file.
func writeDirect(path string, flag int, data []byte) error {
	f, err := os.OpenFile(path, flag, 0)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close() // the write error is the one to report
		return err
	}
	return f.Close()
}

// atomicWrite writes data to path via a temp file in the same directory, then renames.
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".realitycheck-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()        // the write error is the one to report
		_ = os.Remove(tmpName) // best-effort cleanup
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName) // best-effort cleanup
		return fmt.Errorf("close temp file: %w", err)
	}
	// chmod the temp file to the desired final permissions before rename.
	// After rename the file will have these permissions regardless of any
	// pre-existing file at path (rename replaces the destination inode).
	// NOTE: temp file and path must share the same filesystem; cross-device
	// renames (EXDEV) will fail and the caller receives an error.
	if err := os.Chmod(tmpName, 0644); err != nil {
		_ = os.Remove(tmpName) // best-effort cleanup
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName) // best-effort cleanup; ignore secondary error
		return fmt.Errorf("rename temp file: %w", err)
	}
	return nil
}

// severityOrdinal returns a numeric ordering for severity comparison.
func severityOrdinal(s schema.Severity) int {
	switch s {
	case schema.SeverityInfo:
		return 0
	case schema.SeverityWarn:
		return 1
	case schema.SeverityCritical:
		return 2
	default:
		return -1
	}
}

// filterDrift returns a new slice containing only findings at or above threshold.
func filterDrift(findings []schema.DriftFinding, threshold schema.Severity) []schema.DriftFinding {
	thresh := severityOrdinal(threshold)
	out := make([]schema.DriftFinding, 0, len(findings))
	for _, d := range findings {
		if severityOrdinal(d.Severity) >= thresh {
			out = append(out, d)
		}
	}
	return out
}

// filterViolations returns a new slice containing only violations at or above threshold.
func filterViolations(violations []schema.Violation, threshold schema.Severity) []schema.Violation {
	thresh := severityOrdinal(threshold)
	out := make([]schema.Violation, 0, len(violations))
	for _, v := range violations {
		if severityOrdinal(v.Severity) >= thresh {
			out = append(out, v)
		}
	}
	return out
}
