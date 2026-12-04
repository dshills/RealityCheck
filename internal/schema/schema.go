// Package schema defines all canonical data types for the RealityCheck output format.
package schema

// Verdict represents the overall alignment verdict.
type Verdict string

const (
	VerdictAligned          Verdict = "ALIGNED"
	VerdictPartiallyAligned Verdict = "PARTIALLY_ALIGNED"
	VerdictDriftDetected    Verdict = "DRIFT_DETECTED"
	VerdictViolation        Verdict = "VIOLATION"
)

// CoverageStatus represents the implementation status of a spec or plan item.
type CoverageStatus string

const (
	StatusImplemented    CoverageStatus = "IMPLEMENTED"
	StatusPartial        CoverageStatus = "PARTIAL"
	StatusNotImplemented CoverageStatus = "NOT_IMPLEMENTED"
	StatusUnclear        CoverageStatus = "UNCLEAR"
)

// Severity represents the severity level of a finding.
type Severity string

const (
	SeverityInfo     Severity = "INFO"
	SeverityWarn     Severity = "WARN"
	SeverityCritical Severity = "CRITICAL"
)

// Confidence represents the confidence level of an evidence citation.
type Confidence string

const (
	ConfidenceHigh   Confidence = "HIGH"
	ConfidenceMedium Confidence = "MEDIUM"
	ConfidenceLow    Confidence = "LOW"
)

// Report is the top-level output document.
type Report struct {
	Tool       string         `json:"tool"`
	Version    string         `json:"version"`
	Input      Input          `json:"input"`
	Summary    Summary        `json:"summary"`
	Coverage   Coverage       `json:"coverage"`
	Drift      []DriftFinding `json:"drift"`
	Violations []Violation    `json:"violations"`
	// Delta compares the findings with the previous run of the same check;
	// omitted when there is no history to compare with.
	Delta *Delta `json:"delta,omitempty"`
	Meta  Meta   `json:"meta"`
}

// Delta values for a finding.
const (
	DeltaNew        = "new"        // not in the previous run
	DeltaPersisting = "persisting" // the previous run had it too
)

// Delta compares a run's findings with the previous run of the same check.
// Findings are matched by the code they cite, not by ID or wording.
type Delta struct {
	New        int `json:"new"`
	Persisting int `json:"persisting"`
	// Resolved lists previous findings that no longer appear.
	Resolved []ResolvedFinding `json:"resolved"`
	// OutOfScope counts previous findings outside this run's --since scope,
	// which are neither persisting nor resolved.
	OutOfScope int `json:"out_of_scope,omitempty"`
}

// ResolvedFinding is a previous finding that no longer appears.
type ResolvedFinding struct {
	Fingerprint string `json:"fingerprint"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
}

// Input records the parameters used for this run.
type Input struct {
	SpecFile string `json:"spec_file"`
	PlanFile string `json:"plan_file"`
	CodeRoot string `json:"code_root"`
	Profile  string `json:"profile"`
	Strict   bool   `json:"strict"`
	// Phase is the one plan phase checked (--phase), e.g. "Phase 3 — Code
	// Analysis"; empty for the whole plan.
	Phase string `json:"phase,omitempty"`
	// Since is the git ref drift and violations were limited to changes
	// since (--since, or HEAD for --changed-only); empty for all code.
	Since string `json:"since,omitempty"`
}

// Summary holds the computed verdict and issue counts.
type Summary struct {
	Verdict       Verdict `json:"verdict"`
	Score         int     `json:"score"`
	CriticalCount int     `json:"critical_count"`
	WarnCount     int     `json:"warn_count"`
	InfoCount     int     `json:"info_count"`
}

// Coverage holds all spec and plan coverage entries.
type Coverage struct {
	Spec []SpecCoverageEntry `json:"spec"`
	Plan []PlanCoverageEntry `json:"plan"`
}

// SpecCoverageEntry describes the implementation status of one spec item.
type SpecCoverageEntry struct {
	ID            string         `json:"id"`
	Status        CoverageStatus `json:"status"`
	SpecReference Reference      `json:"spec_reference"`
	Evidence      []Evidence     `json:"evidence"`
	Notes         string         `json:"notes,omitempty"`
}

// PlanCoverageEntry describes the implementation status of one plan item.
type PlanCoverageEntry struct {
	ID            string         `json:"id"`
	Status        CoverageStatus `json:"status"`
	PlanReference Reference      `json:"plan_reference"`
	Evidence      []Evidence     `json:"evidence"`
	Notes         string         `json:"notes,omitempty"`
}

// Reference points to a location in a spec or plan file.
type Reference struct {
	LineStart int    `json:"line_start"`
	LineEnd   int    `json:"line_end"`
	Quote     string `json:"quote,omitempty"`
}

// Evidence cites a code artifact supporting a finding.
type Evidence struct {
	Path       string     `json:"path"`
	Symbol     string     `json:"symbol,omitempty"`
	Confidence Confidence `json:"confidence,omitempty"`
}

// DriftFinding represents code behavior that exists without spec/plan authorization.
type DriftFinding struct {
	ID string `json:"id"`
	// Fingerprint names the finding by the code it cites; Delta is "new" or
	// "persisting" against the previous run, when there is one.
	Fingerprint    string     `json:"fingerprint,omitempty"`
	Delta          string     `json:"delta,omitempty"`
	Severity       Severity   `json:"severity"`
	Description    string     `json:"description"`
	Evidence       []Evidence `json:"evidence"`
	WhyUnjustified string     `json:"why_unjustified"`
	Impact         string     `json:"impact"`
	Recommendation string     `json:"recommendation"`
	// Models and Consensus are set when several models were compared
	// (--compare): the models that reported the finding, and whether all
	// of them did.
	Models    []string `json:"models,omitempty"`
	Consensus *bool    `json:"consensus,omitempty"`
}

// Scored reports whether the finding counts toward the score and verdict:
// always, unless models were compared and not all of them reported it.
func (d DriftFinding) Scored() bool { return d.Consensus == nil || *d.Consensus }

// Violation represents code behavior that contradicts declared spec constraints.
type Violation struct {
	ID          string   `json:"id"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Delta       string   `json:"delta,omitempty"`
	Severity    Severity `json:"severity"`
	Description string   `json:"description"`
	// SpecID is the SPEC item the code contradicts, as cited by the model.
	// SpecReference is derived from it locally. An empty SpecID means the
	// model cited no valid spec item.
	SpecID        string     `json:"spec_id,omitempty"`
	SpecReference Reference  `json:"spec_reference"`
	Evidence      []Evidence `json:"evidence"`
	Impact        string     `json:"impact"`
	Blocking      bool       `json:"blocking"`
	// Models and Consensus: as for DriftFinding.
	Models    []string `json:"models,omitempty"`
	Consensus *bool    `json:"consensus,omitempty"`
}

// Scored reports whether the violation counts toward the score and
// verdict: always, unless models were compared and not all of them
// reported it.
func (v Violation) Scored() bool { return v.Consensus == nil || *v.Consensus }

// Meta records information about the LLM call.
type Meta struct {
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	// CoverageComplete is true when the model returned a usable coverage
	// entry for every parsed spec and plan item. When false, the score and
	// verdict are provisional: UnevaluatedCount entries were filled in by
	// the tool (UNCLEAR, or NOT_IMPLEMENTED in strict mode).
	CoverageComplete bool `json:"coverage_complete"`
	UnevaluatedCount int  `json:"unevaluated_count,omitempty"`
	// ResponseTruncated is true when a model response hit the output token
	// limit and only its complete prefix was used. Raising --max-tokens
	// usually reduces UnevaluatedCount.
	ResponseTruncated bool `json:"response_truncated,omitempty"`
	// CoverageBatches is how many calls assessed coverage, apart from the
	// findings pass, when it was split into batches; CoverageModel, the model
	// they used when it was not Model.
	CoverageBatches int    `json:"coverage_batches,omitempty"`
	CoverageModel   string `json:"coverage_model,omitempty"`
	// InventoryDocsOmitted is true when the code inventory left out Go doc
	// comment summaries to fit its size limit.
	InventoryDocsOmitted bool `json:"inventory_docs_omitted,omitempty"`
	// InventorySignaturesOmitted is true when the code inventory listed Go
	// symbols by name only, because their signatures did not fit.
	InventorySignaturesOmitted bool `json:"inventory_signatures_omitted,omitempty"`
	// InventoryTruncated is true when the code inventory exceeded its size
	// limit and part of it was left out of the prompt: the counted symbols,
	// tests, and files (file tree entries and config files), or manifest
	// lines. Items implemented only by omitted code may be reported as
	// NOT_IMPLEMENTED or UNCLEAR; narrow the inventory with --ignore.
	InventoryTruncated      bool `json:"inventory_truncated,omitempty"`
	InventorySymbolsOmitted int  `json:"inventory_symbols_omitted,omitempty"`
	InventoryTestsOmitted   int  `json:"inventory_tests_omitted,omitempty"`
	InventoryFilesOmitted   int  `json:"inventory_files_omitted,omitempty"`
	// Usage is what the run's model calls consumed; omitted on a cache hit.
	Usage *Usage `json:"usage,omitempty"`
	// FindingsVerified counts the CRITICAL findings checked against the
	// source they cite (--include-source=cited); FindingsWithdrawn, those
	// the model withdrew on seeing it, which are not in the report.
	FindingsVerified  int `json:"findings_verified,omitempty"`
	FindingsWithdrawn int `json:"findings_withdrawn,omitempty"`
	// FindingsBaselined counts findings the baseline accepted, which are not
	// in the report.
	FindingsBaselined int `json:"findings_baselined,omitempty"`
	// FindingsOutOfScope counts drift findings and violations dropped
	// because they cite no file changed since Input.Since.
	FindingsOutOfScope int `json:"findings_out_of_scope,omitempty"`
	// Models lists, as "provider:model", the models whose findings were
	// compared (--compare), --model first; ModelsFailed, the compared models
	// whose call failed, which are not in Models. FindingsUnconfirmed counts
	// the drift findings and violations that not every model in Models
	// reported; they are in the report with consensus false but do not
	// count toward the score or verdict.
	Models              []string       `json:"models,omitempty"`
	ModelsFailed        []ModelFailure `json:"models_failed,omitempty"`
	FindingsUnconfirmed int            `json:"findings_unconfirmed,omitempty"`
	// Cached is true when the result came from the local result cache: the
	// prompts, options, code index, and tool build matched an earlier
	// complete run, so no LLM call was made.
	Cached bool `json:"cached,omitempty"`
}

// ModelFailure is a compared model whose call failed, and why.
type ModelFailure struct {
	Model string `json:"model"`
	Error string `json:"error"`
}

// Usage totals a run's model calls: the first call, a repair, and a
// coverage follow-up. Input counts cached prompt tokens too; output counts
// hidden reasoning. CostUSD is the charge the provider reported (OpenRouter
// does), omitted unless every call reported one.
type Usage struct {
	Calls int `json:"calls"`
	// Retries counts calls repeated after a transient failure (a rate
	// limit, a server error, a dropped connection); Calls does not.
	Retries      int   `json:"retries,omitempty"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	// CacheReadTokens is the part of InputTokens the provider served from
	// its prompt cache; CacheWriteTokens the part it wrote to it.
	CacheReadTokens  int64    `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64    `json:"cache_write_tokens,omitempty"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
}

// PartialReport contains only the fields populated by the LLM.
// The CLI merges these with locally computed fields to produce a final Report.
type PartialReport struct {
	Coverage   Coverage       `json:"coverage"`
	Drift      []DriftFinding `json:"drift"`
	Violations []Violation    `json:"violations"`
	Meta       Meta           `json:"meta"`
	// Delta is set after the analysis, when the run is compared with the
	// previous one (see internal/findings); it is never cached.
	Delta *Delta `json:"delta,omitempty"`
}
