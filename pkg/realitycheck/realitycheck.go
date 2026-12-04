package realitycheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/codeindex"
	"github.com/dshills/realitycheck/internal/drift"
	"github.com/dshills/realitycheck/internal/findings"
	"github.com/dshills/realitycheck/internal/llm"
	"github.com/dshills/realitycheck/internal/plan"
	"github.com/dshills/realitycheck/internal/profile"
	"github.com/dshills/realitycheck/internal/render"
	"github.com/dshills/realitycheck/internal/schema"
	"github.com/dshills/realitycheck/internal/spec"
	"github.com/dshills/realitycheck/internal/verdict"
)

const Version = "0.1.0"

type Report = schema.Report
type PartialReport = schema.PartialReport
type Input = schema.Input
type Summary = schema.Summary
type Coverage = schema.Coverage
type SpecCoverageEntry = schema.SpecCoverageEntry
type PlanCoverageEntry = schema.PlanCoverageEntry
type DriftFinding = schema.DriftFinding
type Violation = schema.Violation
type Evidence = schema.Evidence
type Reference = schema.Reference
type Meta = schema.Meta
type Severity = schema.Severity
type Verdict = schema.Verdict
type CoverageStatus = schema.CoverageStatus
type Confidence = schema.Confidence
type Delta = schema.Delta
type ResolvedFinding = schema.ResolvedFinding
type ModelFailure = schema.ModelFailure

// A finding's Delta against the previous run, with CheckOptions.HistoryDir.
const (
	DeltaNew        = schema.DeltaNew
	DeltaPersisting = schema.DeltaPersisting
)

type ErrorKind string

const (
	ErrorInput       ErrorKind = "input"
	ErrorProvider    ErrorKind = "provider"
	ErrorModelOutput ErrorKind = "model_output"
	ErrorInternal    ErrorKind = "internal"
)

type Error struct {
	Kind ErrorKind
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

type CheckOptions struct {
	SpecPath          string
	SpecName          string
	SpecText          string
	PlanPath          string
	PlanName          string
	PlanText          string
	CodeRoot          string
	IgnorePatterns    []string
	ProfileName       string
	Provider          string
	Strict            bool
	SeverityThreshold string
	MaxTokens         int
	// Temperature is used as given, including 0. DefaultCheckOptions sets
	// it to 0.2; start from that to get the CLI default.
	Temperature float64
	Model       string
	// Offline only skips the API-key pre-flight check, matching the CLI's
	// --offline flag. It is meant for an injected provider (tests, mocks);
	// it does not make Check local. With a real provider configured, the
	// spec, plan, and code inventory are still sent to it.
	Offline bool
	Debug   bool
	// DisableStructuredOutput sends the report schema in the prompt only,
	// for models that reject native JSON schema output. The zero value keeps
	// native structured output on, matching the CLI default.
	DisableStructuredOutput bool
	// AllItems requires coverage for every parsed item, not only
	// requirements and plan steps, like the CLI's --all-items flag.
	AllItems bool
	// ExcludeTests leaves test files out of the code inventory, like the
	// CLI's --include-tests=false. IgnorePatterns uses the same glob rules
	// as the CLI's --ignore.
	ExcludeTests bool
	// ExcludeDocComments leaves Go doc comment summaries out of the code
	// inventory, like the CLI's --doc-comments=false, so the model sees
	// only names and signatures.
	ExcludeDocComments bool
	// IncludeSource is "cited" to run the CLI's --include-source=cited pass:
	// the source of the Go declarations cited by CRITICAL findings is sent
	// in one more model call, which confirms or withdraws each finding.
	// Empty or "none" sends no source. Any other value is an input error.
	IncludeSource string
	// CacheDir enables the result cache in that directory: a run whose
	// prompts, options, code index, and tool build match an earlier
	// complete run returns its result without an LLM call, with
	// Meta.Cached set. Empty (the default) disables caching. A directory
	// that cannot be used (not creatable, or writable by other users) fails
	// Check with ErrorInternal rather than silently running uncached. The
	// CLI uses DefaultCacheDir unless --no-cache is given, and runs uncached
	// with a warning instead.
	CacheDir string
	// Phase checks one plan phase, by number or name, like the CLI's
	// --phase: only its steps need coverage, earlier phases are context,
	// and later phases are left out. Empty checks the whole plan.
	Phase string
	// Since limits drift and violations to files changed since this git
	// ref, like the CLI's --since ("HEAD" for uncommitted changes, like
	// --changed-only). Coverage still covers everything. Empty: all code.
	Since string
	// BaselinePath applies a baseline of accepted findings, like the CLI's
	// --baseline: findings it accepts are left out of the report and the
	// score, and counted in Meta.FindingsBaselined. The file must exist and
	// parse. Empty (the default) applies none; unlike the CLI, the default
	// file in the code root is not looked for.
	BaselinePath string
	// HistoryDir remembers each check's findings in that directory and
	// reports Report.Delta against the previous run of the same check
	// (spec, plan, code root, phase, and since). Empty (the default)
	// remembers nothing and reports no delta. The CLI uses "history" under
	// DefaultCacheDir. A history that cannot be written does not fail Check.
	HistoryDir string
	// Timeout bounds the run's model calls, retries included, like the
	// CLI's --timeout; when it runs out Check fails with ErrorProvider
	// wrapping ErrTimeout. Zero means no limit beyond ctx; DefaultCheckOptions
	// sets the CLI default. Negative is an input error.
	Timeout time.Duration
	// DisablePromptCache stops asking providers that cache only marked
	// prompts (Anthropic, directly or through OpenRouter) to cache the
	// system prompt, spec, and plan, like the CLI's --prompt-cache=false.
	// The zero value keeps prompt caching on, matching the CLI default.
	DisablePromptCache bool
	// CoverageBatch is how many required spec and plan items one coverage
	// call assesses, like the CLI's --coverage-batch: with more, drift and
	// violations come from a call of their own and coverage from batches of
	// this size, run concurrently. Zero means the CLI default; negative,
	// one call for everything.
	CoverageBatch int
	// Concurrency bounds the model calls in flight at once, like
	// --concurrency. Zero means the CLI default; negative is an input error.
	Concurrency int
	// CoverageModel, like --coverage-model, assesses coverage with another
	// model of the same provider while Model reports drift and violations.
	CoverageModel string
	// Compare, like --compare, also asks these models ("provider:model", or
	// "provider" for its default model) for drift and violations, in
	// parallel, and merges the findings: those every model reports count
	// as usual; the others are kept with Consensus false and do not count
	// toward the score or verdict. Coverage comes from Model alone. A
	// compared model that fails is left out and listed in
	// Meta.ModelsFailed. An unknown provider, a duplicate, or the run's own
	// provider and model is an input error.
	Compare []string
}

// ErrTimeout is wrapped by the error Check returns when CheckOptions.Timeout
// runs out.
var ErrTimeout = llm.ErrTimeout

// DefaultCacheDir is the CLI's cache directory: $XDG_CACHE_HOME/realitycheck,
// or realitycheck under the platform's user cache directory.
func DefaultCacheDir() (string, error) { return cache.DefaultDir() }

type CheckResult struct {
	Report *Report
}

type ProviderModel struct {
	Provider     string `json:"provider"`
	DefaultModel string `json:"default_model"`
	APIKeyEnv    string `json:"api_key_env"`
}

func DefaultCheckOptions() CheckOptions {
	return CheckOptions{
		ProfileName: "general",
		Provider:    "anthropic",
		MaxTokens:   llm.DefaultMaxTokens,
		Temperature: 0.2,
		Timeout:     llm.DefaultTimeout,
	}
}

func Check(ctx context.Context, opts CheckOptions) (*CheckResult, error) {
	opts = withDefaults(opts)
	opts.Provider = normalizeProvider(opts.Provider)
	specPath, planPath, cleanup, err := materializeInputs(opts)
	if err != nil {
		return nil, appError(ErrorInput, err)
	}
	defer cleanup()

	if !IsSupportedProvider(opts.Provider) {
		return nil, appError(ErrorInput, fmt.Errorf("provider %q is not valid", opts.Provider))
	}
	if opts.Model == "" {
		opts.Model = DefaultModelForProvider(opts.Provider)
	}
	if !opts.Offline && llm.APIKey(opts.Provider) == "" {
		return nil, appError(ErrorProvider, fmt.Errorf("%s is not set", strings.Join(llm.APIKeyEnvVars(opts.Provider), " or ")))
	}
	compare, err := llm.ParseCompare(opts.Compare, opts.Provider, opts.Model)
	if err != nil {
		return nil, appError(ErrorInput, err)
	}
	for _, c := range compare {
		if !opts.Offline && llm.APIKey(c.Provider) == "" {
			return nil, appError(ErrorProvider, fmt.Errorf("compare %s: %s is not set", c.Label(), strings.Join(llm.APIKeyEnvVars(c.Provider), " or ")))
		}
	}
	codeRoot := opts.CodeRoot
	if codeRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, appError(ErrorInput, fmt.Errorf("cannot determine cwd: %w", err))
		}
		codeRoot = cwd
	}

	parseSpec, parsePlan := spec.Parse, plan.Parse
	if opts.AllItems {
		parseSpec, parsePlan = spec.ParseAllItems, plan.ParseAllItems
	}
	specItems, err := parseSpec(specPath)
	if err != nil {
		return nil, appError(ErrorInput, fmt.Errorf("parse spec: %w", err))
	}
	planItems, err := parsePlan(planPath)
	if err != nil {
		return nil, appError(ErrorInput, fmt.Errorf("parse plan: %w", err))
	}
	var scope llm.Scope
	if opts.Phase != "" {
		var ph plan.Phase
		if planItems, ph, err = plan.ScopeToPhase(planItems, opts.Phase); err != nil {
			return nil, appError(ErrorInput, err)
		}
		scope.Phase = ph.String()
	}
	index, err := codeindex.BuildWithOptions(codeRoot, codeindex.Options{
		Ignore:             opts.IgnorePatterns,
		ExcludeTests:       opts.ExcludeTests,
		ExcludeDocComments: opts.ExcludeDocComments,
	})
	if err != nil {
		return nil, appError(ErrorInput, fmt.Errorf("build code index: %w", err))
	}
	if opts.Since != "" {
		changed, err := codeindex.ChangedFiles(codeRoot, opts.Since)
		if err != nil {
			return nil, appError(ErrorInput, fmt.Errorf("since: %w", err))
		}
		scope.Since = opts.Since
		scope.ChangedFiles = index.InInventory(changed)
	}
	prof, err := profile.Load(opts.ProfileName)
	if err != nil {
		return nil, appError(ErrorInput, err)
	}
	var baseline *findings.Baseline
	if opts.BaselinePath != "" {
		if baseline, err = findings.LoadBaseline(opts.BaselinePath, false); err != nil {
			return nil, appError(ErrorInput, err)
		}
	}

	llmOpts := llm.Options{
		Provider:         opts.Provider,
		Strict:           opts.Strict,
		MaxTokens:        opts.MaxTokens,
		Temperature:      opts.Temperature,
		Model:            opts.Model,
		Debug:            opts.Debug,
		StructuredOutput: !opts.DisableStructuredOutput,
		Scope:            scope,
		SourceRoot:       codeRoot,
		Timeout:          opts.Timeout,
		PromptCache:      !opts.DisablePromptCache,
		CoverageBatch:    llm.DefaultCoverageBatch,
		Concurrency:      llm.DefaultConcurrency,
		CoverageModel:    opts.CoverageModel,
	}
	if opts.Timeout < 0 {
		return nil, appError(ErrorInput, fmt.Errorf("timeout must not be negative, got %s", opts.Timeout))
	}
	switch {
	case opts.CoverageBatch < 0:
		llmOpts.CoverageBatch = 0
	case opts.CoverageBatch > 0:
		llmOpts.CoverageBatch = opts.CoverageBatch
	}
	switch {
	case opts.Concurrency < 0:
		return nil, appError(ErrorInput, fmt.Errorf("concurrency must not be negative, got %d", opts.Concurrency))
	case opts.Concurrency > 0:
		llmOpts.Concurrency = opts.Concurrency
	}
	switch strings.ToLower(opts.IncludeSource) {
	case "", "none":
	case "cited":
		llmOpts.IncludeSource = true
	default:
		return nil, appError(ErrorInput, fmt.Errorf("include source %q is not valid (none or cited)", opts.IncludeSource))
	}
	if opts.CacheDir != "" {
		store, err := cache.Open(opts.CacheDir)
		if err != nil {
			return nil, appError(ErrorInternal, err)
		}
		llmOpts.Cache = store
	}
	partial, err := llm.AnalyzeCompare(ctx, specItems, planItems, index, prof, llmOpts, compare)
	if err != nil {
		if errors.Is(err, llm.ErrInvalidModelOutput) {
			return nil, appError(ErrorModelOutput, err)
		}
		return nil, appError(ErrorProvider, err)
	}
	fo := findings.Options{Baseline: baseline, Scoped: scope.Since != "", ChangedFiles: scope.ChangedFiles}
	if opts.HistoryDir != "" {
		fo.History = findings.OpenHistory(opts.HistoryDir)
		fo.Check = findings.Check{
			Spec:     checkInput(opts.SpecPath, opts.SpecName, "SPEC.md"),
			Plan:     checkInput(opts.PlanPath, opts.PlanName, "PLAN.md"),
			CodeRoot: absPath(codeRoot),
			Phase:    scope.Phase,
			Since:    scope.Since,
		}
	}
	_ = findings.Apply(partial, fo) // only a history write can fail; the report stands
	if opts.Strict {
		for i, finding := range partial.Drift {
			partial.Drift[i] = drift.EscalateSeverity(finding, true)
		}
	}

	// Inline text is parsed from temporary files that are deleted before
	// Check returns; report the caller's path or name instead.
	report := BuildReport(partial, BuildReportOptions{
		SpecPath:          inputName(opts.SpecPath, opts.SpecName, "SPEC.md"),
		PlanPath:          inputName(opts.PlanPath, opts.PlanName, "PLAN.md"),
		CodeRoot:          codeRoot,
		ProfileName:       opts.ProfileName,
		Strict:            opts.Strict,
		SeverityThreshold: opts.SeverityThreshold,
		Phase:             scope.Phase,
		Since:             scope.Since,
	})
	return &CheckResult{Report: report}, nil
}

type BuildReportOptions struct {
	SpecPath          string
	PlanPath          string
	CodeRoot          string
	ProfileName       string
	Strict            bool
	SeverityThreshold string
	Phase             string // the phase checked, as a report names it; empty for the whole plan
	Since             string // the git ref findings were limited to changes since
}

func BuildReport(partial *PartialReport, opts BuildReportOptions) *Report {
	if partial == nil {
		partial = &PartialReport{}
	}
	crit, warn, info := verdict.CountSeverities(partial)
	score := verdict.ComputeScore(crit, warn, info)
	verd := verdict.DetermineVerdict(partial)
	driftFindings := partial.Drift
	violations := partial.Violations
	if opts.SeverityThreshold != "" {
		threshold := Severity(strings.ToUpper(opts.SeverityThreshold))
		driftFindings = FilterDrift(driftFindings, threshold)
		violations = FilterViolations(violations, threshold)
	}
	return &Report{
		Tool:    "realitycheck",
		Version: Version,
		Input: Input{
			SpecFile: opts.SpecPath,
			PlanFile: opts.PlanPath,
			CodeRoot: opts.CodeRoot,
			Profile:  opts.ProfileName,
			Strict:   opts.Strict,
			Phase:    opts.Phase,
			Since:    opts.Since,
		},
		Summary: Summary{
			Verdict:       verd,
			Score:         score,
			CriticalCount: crit,
			WarnCount:     warn,
			InfoCount:     info,
		},
		Coverage:   partial.Coverage,
		Drift:      driftFindings,
		Violations: violations,
		Delta:      partial.Delta,
		Meta:       partial.Meta,
	}
}

// SummaryLine is the CLI's one-line stderr result, e.g.
// "realitycheck: verdict=DRIFT_DETECTED score=86 critical=0 warn=2 info=0".
func SummaryLine(report *Report) string { return render.SummaryLine(report) }

// UsageLine is the CLI's --verbose usage line for a report's
// Meta.Usage, e.g. "usage: 1 call, 5,127 input tokens (3,072 from cache),
// 3,710 output tokens, $0.0024 reported cost".
func UsageLine(report *Report) string {
	if report == nil {
		return render.UsageLine(nil)
	}
	return render.UsageLine(report.Meta.Usage)
}

// RenderReport renders report as "json" (the full report; also ""),
// "agent" (compact JSON with gaps, findings, and next actions), or "md"
// (Markdown with every coverage row).
func RenderReport(report *Report, format string) ([]byte, error) {
	switch format {
	case "", "json":
		return render.RenderJSON(report)
	case "md":
		return []byte(render.RenderMarkdown(report)), nil
	case "agent":
		return render.RenderAgent(report)
	default:
		return nil, fmt.Errorf("unsupported format: %s", format)
	}
}

func FilterReportBySeverity(report *Report, threshold string) *Report {
	if report == nil || threshold == "" {
		return report
	}
	filtered := cloneReport(report)
	severity := Severity(strings.ToUpper(threshold))
	filtered.Drift = FilterDrift(filtered.Drift, severity)
	filtered.Violations = FilterViolations(filtered.Violations, severity)
	return filtered
}

func FilterDrift(findings []DriftFinding, threshold Severity) []DriftFinding {
	minimum := severityOrdinal(threshold)
	out := make([]DriftFinding, 0, len(findings))
	for _, finding := range findings {
		if severityOrdinal(finding.Severity) >= minimum {
			out = append(out, finding)
		}
	}
	return out
}

func FilterViolations(violations []Violation, threshold Severity) []Violation {
	minimum := severityOrdinal(threshold)
	out := make([]Violation, 0, len(violations))
	for _, violation := range violations {
		if severityOrdinal(violation.Severity) >= minimum {
			out = append(out, violation)
		}
	}
	return out
}

// VerdictMeetsThreshold reports whether actual is at or above threshold. It
// returns false when either value is not a known verdict, so a misspelled
// threshold never trips a gate.
func VerdictMeetsThreshold(actual Verdict, threshold string) bool {
	a := verdict.VerdictOrdinal(actual)
	t := verdict.VerdictOrdinal(Verdict(strings.ToUpper(threshold)))
	if a < 0 || t < 0 {
		return false
	}
	return a >= t
}

func IsValidVerdict(value string) bool {
	return verdict.VerdictOrdinal(Verdict(strings.ToUpper(value))) >= 0
}

// normalizeProvider resolves a provider name or alias ("claude", "gemini")
// to its canonical name so validation and every lookup agree on it. Unknown
// names are returned trimmed and lowercased so validation can reject them.
func normalizeProvider(provider string) string {
	if canonical, ok := llm.CanonicalProvider(provider); ok {
		return canonical
	}
	return strings.ToLower(strings.TrimSpace(provider))
}

// IsSupportedProvider reports whether provider is a known provider name or
// alias.
func IsSupportedProvider(provider string) bool {
	_, ok := llm.CanonicalProvider(provider)
	return ok
}

// APIKeyEnvVar returns the primary API key environment variable for a
// provider. Google also accepts GEMINI_API_KEY as a fallback.
func APIKeyEnvVar(provider string) string {
	return llm.APIKeyEnvVars(normalizeProvider(provider))[0]
}

// DefaultModelForProvider returns the default model ID for a provider.
func DefaultModelForProvider(provider string) string {
	return llm.DefaultModel(normalizeProvider(provider))
}

func KnownProviders() []ProviderModel {
	return []ProviderModel{
		{Provider: "anthropic", DefaultModel: DefaultModelForProvider("anthropic"), APIKeyEnv: APIKeyEnvVar("anthropic")},
		{Provider: "openai", DefaultModel: DefaultModelForProvider("openai"), APIKeyEnv: APIKeyEnvVar("openai")},
		{Provider: "openrouter", DefaultModel: DefaultModelForProvider("openrouter"), APIKeyEnv: APIKeyEnvVar("openrouter")},
		{Provider: "google", DefaultModel: DefaultModelForProvider("google"), APIKeyEnv: APIKeyEnvVar("google")},
	}
}

func ProfileNames() []string {
	return []string{"general", "strict-api", "data-pipeline", "library"}
}

func withDefaults(opts CheckOptions) CheckOptions {
	defaults := DefaultCheckOptions()
	if opts.ProfileName == "" {
		opts.ProfileName = defaults.ProfileName
	}
	if opts.Provider == "" {
		opts.Provider = defaults.Provider
	}
	if opts.MaxTokens == 0 {
		opts.MaxTokens = defaults.MaxTokens
	}
	return opts
}

// checkInput names a spec or plan in a check's identity: its absolute
// path, or for inline text its name, since the temporary file differs on
// every run.
func checkInput(path, name, def string) string {
	if path != "" {
		return absPath(path)
	}
	return "inline:" + defaultString(name, def)
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func materializeInputs(opts CheckOptions) (string, string, func(), error) {
	if opts.SpecPath == "" && strings.TrimSpace(opts.SpecText) == "" {
		return "", "", func() {}, fmt.Errorf("spec_path or spec_text is required")
	}
	if opts.SpecPath != "" && opts.SpecText != "" {
		return "", "", func() {}, fmt.Errorf("spec_path and spec_text are mutually exclusive")
	}
	if opts.PlanPath == "" && strings.TrimSpace(opts.PlanText) == "" {
		return "", "", func() {}, fmt.Errorf("plan_path or plan_text is required")
	}
	if opts.PlanPath != "" && opts.PlanText != "" {
		return "", "", func() {}, fmt.Errorf("plan_path and plan_text are mutually exclusive")
	}

	var cleanupPaths []string
	cleanup := func() {
		for _, path := range cleanupPaths {
			_ = os.Remove(path)
		}
	}

	specPath := opts.SpecPath
	if opts.SpecText != "" {
		path, err := writeTempText(defaultString(opts.SpecName, "SPEC.md"), opts.SpecText)
		if err != nil {
			cleanup()
			return "", "", func() {}, err
		}
		cleanupPaths = append(cleanupPaths, path)
		specPath = path
	}
	planPath := opts.PlanPath
	if opts.PlanText != "" {
		path, err := writeTempText(defaultString(opts.PlanName, "PLAN.md"), opts.PlanText)
		if err != nil {
			cleanup()
			return "", "", func() {}, err
		}
		cleanupPaths = append(cleanupPaths, path)
		planPath = path
	}
	return specPath, planPath, cleanup, nil
}

func writeTempText(name, text string) (string, error) {
	ext := filepath.Ext(name)
	if ext == "" {
		ext = ".md"
	}
	file, err := os.CreateTemp("", "realitycheck-*"+ext)
	if err != nil {
		return "", err
	}
	if _, err := file.WriteString(text); err != nil {
		_ = file.Close()
		_ = os.Remove(file.Name())
		return "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

func severityOrdinal(severity Severity) int {
	switch severity {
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

func cloneReport(report *Report) *Report {
	clone := *report
	clone.Coverage.Spec = append([]SpecCoverageEntry(nil), report.Coverage.Spec...)
	clone.Coverage.Plan = append([]PlanCoverageEntry(nil), report.Coverage.Plan...)
	clone.Drift = append([]DriftFinding(nil), report.Drift...)
	clone.Violations = append([]Violation(nil), report.Violations...)
	return &clone
}

// inputName is what a report records for an input: the path when one was
// given, otherwise the caller-supplied name, otherwise fallback.
func inputName(path, name, fallback string) string {
	if path != "" {
		return path
	}
	return defaultString(name, fallback)
}

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func appError(kind ErrorKind, err error) error {
	return &Error{Kind: kind, Err: err}
}
