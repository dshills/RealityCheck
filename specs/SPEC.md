RealityCheck — CLI Specification

Intent Enforcement for Agentic Coding Systems

⸻

1. Purpose

RealityCheck is a CLI tool that verifies whether an implementation faithfully realizes the declared intent of a system as expressed in:
	•	SPEC.md (contractual obligations)
	•	PLAN.md (declared execution steps)

RealityCheck determines:
	1.	What parts of the spec and plan are implemented
	2.	What parts are missing or only partially implemented
	3.	What code exists that is not justified by the spec or plan
	4.	Where implementation contradicts declared constraints or intent

RealityCheck answers one question:

“Did the code do what we said we would do, and only that?”

The primary caller is a coding agent that runs RealityCheck at a phase boundary, reads the report, and corrects its own work. RealityCheck therefore offers a compact output format for agents (§22) and a result cache that makes repeat runs over unchanged input free of model calls (§23).

⸻

2. Core Philosophy

RealityCheck treats intent as law.
	•	The spec defines obligations
	•	The plan defines authorized actions
	•	The code must prove compliance

If behavior exists without authorization, it is drift.
If authorization exists without behavior, it is failure.
If behavior contradicts authorization, it is violation.

Correct code can still be wrong code.

⸻

3. Non-Goals (Phase 1)

RealityCheck does not:
	•	Judge code quality (that is Prism’s job)
	•	Refactor or rewrite code
	•	Invent missing intent
	•	“Interpret generously” ambiguous specs
	•	Perform deep static analysis or symbolic execution (type checking, call graphs, data flow, or cross-file analysis)

Evidence is heuristic but must be cited.
Silence is not permission.

⸻

4. Intended Position in the Pipeline

SPEC.md
  ↓
SpecCritic      (is this a valid contract?)
  ↓
PLAN.md
  ↓
PlanCritic      (is this executable intent?)
  ↓
CODE
  ↓
RealityCheck    (did reality match intent?)
  ↓
Prism           (is the code good?)

RealityCheck must run before Prism in automated pipelines.

⸻

5. CLI Interface

Commands

realitycheck check [path] [flags]
realitycheck cache show
realitycheck cache clear
realitycheck baseline add <fingerprint>... [--reason <text>] | --all
realitycheck baseline remove <fingerprint>...
realitycheck baseline show [--json]
realitycheck mcp [run flags]

check analyzes code against a spec and plan. path may be:
	•	repository root
	•	subdirectory
	•	explicit file list (future)

cache show prints the result cache directory, its entry count, and its total size in bytes. cache clear removes every cached result and prints how many were removed. Both cache commands exit 1 if the cache directory cannot be located, created, or read (§23).

The baseline commands manage the baseline of accepted findings (§29). mcp serves check and baseline add as tools of a Model Context Protocol server (§32).

⸻

6. Flags

Flag	Description
--spec <file>	Path to SPEC.md (required)
--plan <file>	Path to PLAN.md (required)
--code-root <dir>	Root directory for code analysis (default: path argument, else cwd)
--format	json (default), agent, or md (§22)
--show-aligned	With --format md, also list IMPLEMENTED coverage rows
--out	Write output to file
--profile <name>	Intent enforcement profile: general (default), strict-api, data-pipeline, or library
--provider <name>	LLM provider: anthropic (alias claude, default), openai, openrouter, google (alias gemini)
--model <id>	Model ID (default per provider, §18)
--strict	No inferred intent, no benefit of doubt
--fail-on <level>	Exit 2 if verdict ≥ level; one of ALIGNED, PARTIALLY_ALIGNED, DRIFT_DETECTED, VIOLATION. Unset: never exit 2
--severity-threshold	Minimum issue severity emitted: INFO, WARN, or CRITICAL. Unset: all findings emitted
--max-tokens	Cap LLM response (default 16384)
--temperature	Default 0.2
--structured-output	Use the provider's native JSON schema output (default true); false sends the schema in the prompt only
--all-items	Require coverage for every parsed item, not only requirements and plan steps (§8)
--ignore <glob>	Leave matching paths out of the code inventory; repeatable or comma-separated (§19)
--include-tests	Include test files and test functions in the code inventory (default true)
--no-cache	Do not read or write the result cache (§23)
--baseline <file|none>	Baseline of accepted findings (§29); default .realitycheck-baseline.json in the code root, when present
--doc-comments	Include the first sentence of exported Go doc comments in the inventory (default true; §19)
--include-source <mode>	none (default) or cited: verify CRITICAL findings against the source they cite (§28)
--phase <n|name>	Check one plan phase (§27)
--since <git-ref>	Report drift and violations only for files changed since the ref (§27)
--changed-only	Same as --since HEAD: only uncommitted changes (§27)
--prompt-cache	Mark the system prompt, spec, and plan for providers that cache only marked prompts (default true; §18)
--timeout <duration>	Limit on the run's model calls, retries included (default 10m; 0 for none; §18)
--coverage-batch <n>	Assess coverage in batches of n required items when there are more than n (default 40; 0 for one call; §30)
--concurrency <n>	Model calls in flight at once in a batched run (default 4; §30)
--coverage-model <model>	Model, of the same provider, that assesses coverage while --model reports drift and violations (§30)
--compare <provider:model,...>	Also ask these models for drift and violations; only findings every model reports are scored (§31)
--offline	Skip the API key pre-flight check (for an injected provider or cached data)
--verbose	Execution tracing
--debug	Dump redacted prompt

Provider names, --fail-on, and --severity-threshold are matched case-insensitively. An invalid --format, --provider, --profile, --fail-on, --severity-threshold, --phase, --since, or --baseline value, a negative --timeout or --coverage-batch, a --concurrency below 1, or an invalid --compare entry (§31), exits 3, as does giving both --since and --changed-only. Each of --provider, --model, --temperature, --max-tokens, --format, --profile, --fail-on, --severity-threshold, --strict, --structured-output, --all-items, --ignore, --include-tests, --no-cache, --phase, --since, --changed-only, --baseline, --timeout, --prompt-cache, --coverage-batch, --concurrency, --coverage-model, and --compare also reads an environment variable (REALITYCHECK_LLM_PROVIDER, REALITYCHECK_LLM_MODEL, REALITYCHECK_LLM_TEMPERATURE, REALITYCHECK_LLM_MAX_TOKENS, REALITYCHECK_FORMAT, REALITYCHECK_PROFILE, REALITYCHECK_FAIL_ON, REALITYCHECK_SEVERITY_THRESHOLD, REALITYCHECK_STRICT, REALITYCHECK_STRUCTURED_OUTPUT, REALITYCHECK_ALL_ITEMS, REALITYCHECK_IGNORE, REALITYCHECK_INCLUDE_TESTS, REALITYCHECK_NO_CACHE, REALITYCHECK_PHASE, REALITYCHECK_SINCE, REALITYCHECK_CHANGED_ONLY, REALITYCHECK_BASELINE, REALITYCHECK_TIMEOUT, REALITYCHECK_PROMPT_CACHE, REALITYCHECK_COVERAGE_BATCH, REALITYCHECK_CONCURRENCY, REALITYCHECK_COVERAGE_MODEL, REALITYCHECK_COMPARE, comma-separated). A flag given on the command line always wins over its environment variable. Boolean variables accept true/1/yes and false/0/no; any other value is ignored, as is a REALITYCHECK_LLM_TEMPERATURE, REALITYCHECK_LLM_MAX_TOKENS, REALITYCHECK_COVERAGE_BATCH, or REALITYCHECK_CONCURRENCY value that does not parse as a number or a REALITYCHECK_TIMEOUT value that does not parse as a Go duration (such as 5m or 90s). Other environment values are validated like the flag they set. --temperature and --max-tokens are passed to the provider without a range check; a value the provider rejects exits 4 (§18).

⸻

7. Exit Codes

Code	Meaning
0	Implementation acceptable
1	Internal error: rendering or writing the output failed, or a cache command cannot use the cache directory
2	Intent violations exceed threshold
3	Input error
4	LLM/provider error, or a response cut off at --max-tokens before it carried complete findings
5	Invalid model output

The first failure ends the run with its code: an input error (3) is detected before any model call, a model error (4 or 5) before rendering, and a rendering or output error (1) before the --fail-on comparison, so exit 2 means the report was written.


⸻

8. Inputs

Required
	•	SPEC.md
	•	PLAN.md
	•	Code directory

Optional
	•	Profile rules
	•	Prior SpecCritic / PlanCritic outputs (future enhancement)

Requirements and context

SPEC.md and PLAN.md are split into items. Each item is classified as one of:
	•	Normative — a requirement or plan step. It gets an ID (SPEC-001, PLAN-001) and must receive exactly one coverage entry. List and step items, paragraphs with bullets, tables, text with requirement language (must, shall, should, required, requires, will, may not, cannot, can't, never, always, done when), and plain paragraphs under sections named for requirements, constraints, behavior, acceptance, rules, interfaces, commands, flags, contracts, guarantees, or invariants are normative.
	•	Informational — prose, intros ending in a colon, code blocks, and data examples. It is sent to the model as context without an ID and needs no coverage.

Headings are not items. Besides # headings, two kinds of line are section headings: an isolated numbered title such as “6. Flags”, and a title-case line — at most 80 characters and 8 words, no tab, no requirement language, not ending in . : ; , ? or !, a first word that does not start lowercase, and every other word of four or more letters capitalized unless it is one of with, from, into, over, than, that, this, when, then, upon. Lone ⸻ or — lines are separators. With --all-items, every item gets an ID and requires coverage.

⸻

9. Evidence Model

RealityCheck operates on evidence, not claims.

Evidence sources:
	•	Code files
	•	Function / method names
	•	Go declaration signatures, imports, and doc comment summaries (§19)
	•	With --include-source=cited, the source of declarations cited by CRITICAL findings (§28)
	•	Types
	•	Tests
	•	Dependency manifests
	•	Migrations / config files

Every finding must cite:
	•	SPEC or PLAN reference
	•	Code file(s)
	•	Symbol names or line ranges

If evidence is weak or absent, that uncertainty must be stated explicitly.

Every evidence citation is checked against the code inventory. A path that is not indexed, or a symbol the inventory does not list for that file, downgrades that citation’s confidence to LOW. Symbols are checked for Go, JavaScript, TypeScript, Python, and Rust files; for other files only the path is checked.

⸻

10. Output: Canonical JSON Schema (v1)

{
  "tool": "realitycheck",
  "version": "1.0",
  "input": {
    "spec_file": "SPEC.md",
    "plan_file": "PLAN.md",
    "code_root": ".",
    "profile": "general",
    "strict": true,
    "phase": "Phase 3 — Code Analysis",
    "since": "HEAD"
  },
  "summary": {
    "verdict": "DRIFT_DETECTED",
    "score": 59,
    "critical_count": 0,
    "warn_count": 5,
    "info_count": 3
  },
  "coverage": {
    "spec": [],
    "plan": []
  },
  "drift": [],
  "violations": [],
  "delta": {
    "new": 1,
    "persisting": 4,
    "resolved": [
      {"fingerprint": "3f9a1c27e0b45d18", "kind": "drift", "description": "..."}
    ]
  },
  "meta": {
    "model": "provider/model",
    "temperature": 0.2,
    "coverage_complete": true
  }
}

input.phase and input.since record a scoped check (§27): the phase checked, as "Phase N — Name", and the git ref drift and violations were limited to. Both are omitted when not set.

Each drift finding and violation that cites a path carries fingerprint, derived from the code it cites. When run history is on (the CLI default, §29), each finding also carries delta, "new" or "persisting", and the top-level delta compares the run with the previous run of the same check; on the first run, or when the history cannot be read, the previous run is empty and every finding is new. Without run history, delta is omitted.

When models were compared (--compare, §31), each drift finding and violation also carries models, the "provider:model" names of the models that reported it, and consensus, true when every compared model did. A finding with consensus false is listed but not scored. Both fields are omitted otherwise.

meta fields:
	•	model, temperature — the values the run was configured with (flags or library options), never values reported by the model. temperature shows the configured value even when the provider rejected it and its default applied (§18).
	•	coverage_complete — always present. false when the tool filled any coverage entry the model did not provide (§18); the score and verdict are then provisional.
	•	unevaluated_count — number of coverage entries the tool filled; omitted when 0.
	•	response_truncated — a model response hit --max-tokens and only its complete prefix was used; omitted when false.
	•	coverage_batches — how many calls assessed coverage apart from drift and violations (§30); omitted when the run made one call for everything. coverage_model — the model those calls used, when --coverage-model named one other than model; omitted otherwise.
	•	inventory_signatures_omitted — Go symbols were listed by name only to fit the inventory cap (§19); omitted when false.
	•	inventory_truncated, inventory_symbols_omitted, inventory_tests_omitted, inventory_files_omitted — part of the inventory was left out to fit the cap, and how many entries of each kind; omitted when false or 0.
	•	cached — the result came from the result cache and no model call was made (§23); omitted when false.
	•	usage — what the run’s model calls consumed: calls, retries (calls repeated after a transient failure, §18; omitted when 0, and not counted in calls), input_tokens (cached prompt tokens included), cache_read_tokens (the part of input_tokens the provider reports serving from its prompt cache: Anthropic cache_read_input_tokens, OpenAI and OpenRouter prompt_tokens_details.cached_tokens, Gemini cachedContentTokenCount; omitted when 0), cache_write_tokens (the part written to the cache, as Anthropic cache_creation_input_tokens and OpenRouter prompt_tokens_details.cache_write_tokens report it; omitted when 0), output_tokens (hidden reasoning included), and cost_usd, the charge the provider reported, present only when every call reported one (OpenRouter does) and no retried attempt failed after the provider accepted it, since such an attempt may have been charged. Omitted on a cache hit, since no call was made. With --verbose, check prints the usage as one line to stderr (“usage: 2 calls (1 retried), 12,345 input tokens (8,192 from cache), 3,456 output tokens, $0.0123 reported cost”), or says no model call was made.
	•	findings_verified, findings_withdrawn — CRITICAL findings checked against their cited source, and those withdrawn and removed (§28); omitted when 0.
	•	inventory_docs_omitted — Go doc comments were left out to fit the inventory cap (§19); omitted when false.
	•	findings_out_of_scope — drift findings and violations dropped because they cite no file changed since input.since (§27); omitted when 0.
	•	findings_baselined — drift findings and violations the baseline accepted and left out (§29); omitted when 0.
	•	models — with --compare, the "provider:model" names of the models whose findings were merged, --model first (§31); models_failed — the compared models whose call failed, each {model, error}; findings_unconfirmed — the findings not every model in models reported, which are not scored. All omitted without --compare or when empty or 0.

⸻

11. Verdicts

Verdict	Meaning
ALIGNED	Code matches spec and plan
PARTIALLY_ALIGNED	Gaps or minor drift
DRIFT_DETECTED	Unauthorized behavior exists
VIOLATION	Contradiction of spec or plan

Verdicts are ordered ALIGNED < PARTIALLY_ALIGNED < DRIFT_DETECTED < VIOLATION; --fail-on compares against this order.

Rules, applied in order (the first that matches decides):
	•	Any CRITICAL violation → VIOLATION
	•	Any CRITICAL drift finding → VIOLATION (CRITICAL drift is unauthorized behavior of the highest severity and is treated like a CRITICAL violation)
	•	Any drift finding, of any severity → DRIFT_DETECTED
	•	Any spec or plan coverage entry that is PARTIAL, NOT_IMPLEMENTED, or UNCLEAR → PARTIALLY_ALIGNED
	•	Otherwise → ALIGNED

Only scored findings count: with --compare (§31), a finding with consensus false is left out of every rule. Non-CRITICAL violations lower the score but do not by themselves change the verdict. The verdict is computed after strict escalation (§17) and does not use the score.

⸻

12. Coverage Model

Spec Coverage Entry

{
  "id": "SPEC-004",
  "status": "PARTIAL",
  "spec_reference": {
    "line_start": 42,
    "line_end": 55,
    "quote": "The system must validate input and return errors..."
  },
  "evidence": [
    {
      "path": "api/handler.go",
      "symbol": "CreateThing",
      "confidence": "MEDIUM"
    }
  ],
  "notes": "Validation exists but error semantics are incomplete."
}

Status enum:
	•	IMPLEMENTED
	•	PARTIAL
	•	NOT_IMPLEMENTED
	•	UNCLEAR

The model supplies only id, status, evidence, and notes. The tool derives spec_reference and plan_reference line ranges from the item ID; quote is left empty because the ID and line range identify the item.

⸻

Plan Coverage Entry

{
  "id": "PLAN-007",
  "status": "NOT_IMPLEMENTED",
  "plan_reference": {
    "line_start": 88,
    "line_end": 92,
    "quote": "Add integration tests for error cases."
  },
  "evidence": [],
  "notes": "No integration tests found."
}


⸻

13. Drift Model

Drift = code without authorization

{
  "id": "DRIFT-003",
  "severity": "CRITICAL",
  "description": "Background job processes user data without spec authorization.",
  "evidence": [
    {
      "path": "jobs/processor.go",
      "symbol": "RunProcessor"
    }
  ],
  "why_unjustified": "No corresponding requirement or plan step exists.",
  "impact": "Introduces unapproved persistence and side effects.",
  "recommendation": "Either remove this behavior or update SPEC.md and PLAN.md."
}

Drift and violations concern code that exists. The prompt tells the model that what the inventory does not show is never drift or a violation but a coverage question: a requirement or step with no code for it is NOT_IMPLEMENTED, and one whose code exists but whose details the inventory cannot show (a call site, a field, an ordering, a check inside a function body) is PARTIAL or UNCLEAR, with notes.


⸻

14. Violation Model

Violation = code contradicts declared intent

{
  "id": "VIOLATION-001",
  "severity": "CRITICAL",
  "description": "Spec declares system as stateless, but code persists session data.",
  "spec_id": "SPEC-002",
  "spec_reference": {
    "line_start": 12,
    "line_end": 14
  },
  "evidence": [
    {
      "path": "store/session.go",
      "symbol": "SaveSession"
    }
  ],
  "impact": "Breaks declared system invariant.",
  "blocking": true
}

The model cites the contradicted SPEC item by spec_id; the tool derives spec_reference from it. A violation whose spec_id is missing or names no SPEC item is kept, but its spec_id is cleared and its evidence is downgraded to LOW confidence.

⸻

15. Severity Levels
	•	INFO
	•	WARN
	•	CRITICAL

CRITICAL always blocks.

⸻

16. Scoring

Deterministic scoring:
	•	Start at 100
	•	−20 per CRITICAL
	•	−7 per WARN
	•	−2 per INFO
	•	Clamp at 0

Severities are counted across the scored drift findings and violations (all of them, unless --compare left some unconfirmed, §31), after strict escalation (§17) and before --severity-threshold filtering, so the summary counts and score always describe every finding. Coverage entries carry no severity and do not affect the score; coverage gaps affect only the verdict (§11).

Score is used for gating, not persuasion: it is reported so callers can set their own thresholds. --fail-on gates on the verdict (§11), which does not use the score.

⸻

17. Strict Mode Behavior

When --strict is enabled:
	•	No inferred mappings
	•	Unclear coverage → NOT_IMPLEMENTED
	•	Missing evidence → treated as NOT_IMPLEMENTED
	•	Drift severity escalates one level: INFO → WARN, WARN → CRITICAL; CRITICAL is unchanged. Violations are not escalated.

Strict mode assumes the system is adversarial.

Without --strict, the model is told that the inventory holds names and Go signatures, not source, and that it should judge behavior from them: a Set method in a read-only service is reported as a violation, cited with MEDIUM confidence. Strict mode drops that instruction, so behavior a name only implies counts as missing evidence.

⸻

18. LLM Interaction Contract

Providers

Provider	Aliases	API key environment variable	Default model
anthropic	claude	ANTHROPIC_API_KEY	claude-sonnet-5-5
openai		OPENAI_API_KEY	gpt-6.1-sol
openrouter		OPENROUTER_API_KEY	anthropic/claude-sonnet-5.5
google	gemini	GOOGLE_API_KEY, then GEMINI_API_KEY	gemini-4-neon

Unless --offline is set, a missing API key for the selected provider exits 4 before any model call. An unknown provider name exits 3.

openrouter reaches any model OpenRouter serves, named "vendor/model" (for example openai/gpt-6.1-sol), through its OpenAI-compatible chat completions API at https://openrouter.ai/api/v1. Requests are the same as OpenAI's. OpenRouter drops parameters a model does not support (such as temperature on reasoning models) instead of rejecting them. An HTTP 200 response that carries a top-level error, or whose first choice has finish_reason error, must be treated as a provider error (exit 4), never as the model's answer.

Prompt Requirements
	•	SPEC.md with line numbers
	•	PLAN.md with line numbers
	•	Code inventory (file tree + summaries)
	•	Profile rules
	•	Anti-hallucination rules
	•	Evidence citation requirement

The system prompt holds the profile and the rules. The user prompt holds, in this order, the document legend, SPEC.md, and PLAN.md, which stay the same while the code changes, then what does change from run to run: the scope (§27), the code inventory, and the closing instruction. Keeping the stable part first lets providers reuse it from their prompt caches.

Prompt caching

With --prompt-cache (the default; REALITYCHECK_PROMPT_CACHE; CheckOptions.DisablePromptCache turns it off), the first call and the repair call ask providers that cache only marked prompts to cache the system prompt and the stable start of the user prompt:
	•	anthropic: the system block and a first user text block holding the legend, spec, and plan carry cache_control {"type": "ephemeral"} (a 5-minute cache); the rest of the user prompt follows in a second block.
	•	openrouter with an anthropic/ model: the system and user messages are sent as content parts carrying the same markers, and the request names a session_id, "realitycheck-" and a hash of the model and the cached text, so OpenRouter keeps reruns over changed code on the upstream that holds the cache. Other OpenRouter models get neither.
	•	openai caches a repeated prefix on its own; the request names a prompt_cache_key, the same hash as the OpenRouter session_id, which OpenAI uses to route requests sharing a prefix to where it is cached. (On this repository's 44K-token prompts, gpt-6.1-sol reported no cache reads with or without it.)
	•	google, and other OpenRouter models, cache a repeated prefix on their own and get no markers.
In a batched run (§30), the findings pass, its repair, and every coverage batch are marked the same way. The batches share their system prompt and everything in the user prompt up to their closing instruction, so each also carries a second marker at the end of the inventory (Anthropic allows four). The coverage follow-up and source verification have prompts of their own and are never marked, since a cache write that is never read costs more than an uncached prompt. A cache write costs Anthropic's 1.25× input price and a read 0.1×, so a run that is not repeated within 5 minutes pays a quarter more for the cached part, and a repair or rerun pays a tenth. Markers change neither the prompt text nor the result cache key (§23). Cached and written tokens are reported in meta.usage (§10).

Output Rules
	•	JSON only
	•	Must conform to schema
	•	No prose outside JSON
	•	Drift and violations are emitted before coverage, so a response cut off at --max-tokens loses coverage entries first

When --structured-output is true (the default), the output schema is also passed to the provider’s native structured output (Anthropic output_config.format, OpenAI and OpenRouter strict json_schema, Gemini responseSchema with explicit property ordering). When false, the schema is conveyed in the prompt only.

Validation
	•	JSON parse
	•	Schema validation
	•	Evidence path and symbol check (§9)
	•	Coverage completeness check
	•	At most one follow-up model call per run: either a repair attempt or a coverage follow-up, never both. --include-source=cited adds one verification call after them (§28). A batched run (§30) follows its own rules

A response that is not valid JSON, or that lacks coverage.spec or coverage.plan, triggers the repair attempt: one call that sends the validation errors back and asks for corrected JSON. If the repaired response is still invalid, the run exits 5. Invalid evidence and invalid violation spec_ids do not trigger repair; they are downgraded (§9, §14).

Coverage completeness

Every normative item receives exactly one coverage entry. Entries for IDs the model was never given, duplicate entries, and entries with an invalid status are dropped. If the first response is valid but omits items, the follow-up call asks for those items only. If the first response needed repair, no follow-up call is made. If the follow-up call fails, or its response is unusable or truncated, the run continues: a warning is printed with --verbose or --debug, and whatever it returned that validates is kept. Any item still missing is filled in as UNCLEAR (NOT_IMPLEMENTED with --strict) with the note “not evaluated by model”, meta.coverage_complete is set to false, meta.unevaluated_count records the count, and a warning is printed to stderr.

Truncation

Each provider reports whether it stopped at --max-tokens. If a truncated response holds complete drift and violations, its complete coverage entries are kept, the rest go through the completeness steps above, meta.response_truncated is set, and stderr suggests raising --max-tokens. A truncated response that does not hold complete drift and violations is never trusted: it exits 4 with a message saying to raise --max-tokens, without a repair attempt.

Request retries

A retry that re-sends the same request is not a follow-up call. Two kinds are allowed:
	•	Transient failures, under one policy for every provider (the SDKs' own retries are off, so attempts do not multiply). A call is made at most 3 times in all, waiting about 2 s and then 4 s (±25% jitter), or as long as the provider asks with Retry-After-Ms or Retry-After. On HTTP 429 without either, the wait lasts until X-RateLimit-Reset plus 1 s; it is read from the response headers or, as OpenRouter sends it, from the error body's metadata.headers. The value is a Unix timestamp in milliseconds or seconds, and a time already past is ignored. A computed wait is capped at 60 s, and when the provider asks for more than 60 s the call is not retried and its error is returned. Retried: HTTP 408, 409, 429, and 5xx (unless the response says x-should-retry: false; x-should-retry: true is retried whatever the status); OpenRouter's HTTP 402 in_flight_budget_exhausted; an error carried in a 200 response (§18 above) whose code is 408, 429, or 5xx or that gives no code; Anthropic overloaded_error, api_error, and rate_limit_error events received mid-stream; and dropped connections and network errors (connection reset or refused, a response cut short, a dial, DNS, or read failure, a network timeout). Nothing else is retried: other 4xx answers, TLS errors, invalid output (which has the repair attempt), and truncation. Each retry is reported as a warning with --verbose or --debug and counted in meta.usage.retries.
	•	No retry starts once --timeout has run out or the caller has cancelled, nor when its wait would end after the --timeout deadline: the last error is returned at once.
	•	A rejected temperature: when the provider answers HTTP 400 because the model accepts no temperature (OpenAI error code unsupported_value or unsupported_parameter on param temperature; an Anthropic invalid_request_error whose message calls temperature deprecated or not supported), the request is retried once without a temperature and later calls in the same run omit it. An out-of-range temperature is not retried and exits 4.

Timeout

--timeout <duration> (default 10m; 0 for none; CheckOptions.Timeout) bounds all of a run's model calls together, retries and waits included; the cache lookup and local work are not counted. When it runs out during the first call or its repair, the run exits 4 saying the model calls did not finish within --timeout and how to raise it. When it runs out during the coverage follow-up or source verification, those fail as described above (a provisional report; findings kept unverified). A negative value exits 3. The default is well above the longest call measured on the eval corpus (about three minutes) to leave room for large reports from reasoning models.

Anthropic requests are streamed so that --max-tokens values above the SDK’s non-streaming limit work. OpenAI and OpenRouter requests send --max-tokens as max_completion_tokens.

⸻

19. Architecture (Go)

Suggested layout:

cmd/realitycheck
internal/spec
internal/plan
internal/mdparse
internal/codeindex
internal/profile
internal/llm
internal/schema
internal/coverage
internal/drift
internal/verdict
internal/cache
internal/findings
internal/render
pkg/realitycheck

Key component:
	•	codeindex: builds a lightweight inventory of files, symbols, tests, deps

No full AST required in v1. Go files are parsed with go/parser for declarations only: each function, method, and type is listed with its signature (func (s *Store) Set(key, value string), type Store struct), without bodies, struct fields, or interface methods, and capped at 160 bytes. Each Go file with declarations also lists its import paths, and each exported declaration carries the first sentence of its doc comment, whitespace collapsed and capped at 160 bytes. No other comment is sent: comments are removed from the syntax tree before signatures are printed. --doc-comments=false leaves the doc comments out. No type checking or cross-file analysis is done. A Go file that does not parse, and files in other languages, use regex extraction and list names only.

Code inventory contents

Inside a Git work tree the inventory lists the files git ls-files reports as tracked or untracked-but-not-ignored, so .gitignore applies; elsewhere the directory is walked. Paths are matched relative to the code root, so a code root that is itself inside a testdata directory is still indexed. These are always left out:
	•	directories named .git, vendor, node_modules, __pycache__, .build, dist, build, testdata, fixtures
	•	lockfiles, license files, Git and editor dotfiles, images, fonts, archives, and compiled binaries, including extensionless binaries detected by content
	•	symbolic links

--ignore adds glob patterns: a pattern without / matches any directory or file name; a pattern with / matches a path from the code root and everything under it. --include-tests=false leaves out test files and test functions.

Inventory encoding

Symbols and tests are grouped by file (Go declarations one per line, other names comma-separated). The file tree lists only files that no other section names; it opens with a count, by language, of the files it leaves to the Tests and Symbols sections (for example "(80 files listed under Tests or Symbols, not repeated here: 80 Go)"). A directory with more than 8 Markdown or unclassified files is listed as counts by extension. go.mod is sent without its // indirect requirements.

The inventory is capped at 80,000 bytes. Past that, Go symbols are listed by name only (meta.inventory_signatures_omitted). If names still do not fit, each section keeps as many whole entries as fit its budget — a quarter of the cap each for the file tree and the tests, an eighth for manifests, a sixteenth for the config list, the rest for symbols — and the counts left out are reported in meta (§10). A file whose symbols and tests are all left out is listed in the file tree again. Each fallback prints a warning to stderr and a notice in the inventory itself.

⸻

20. Testing Requirements

Unit Tests
	•	Coverage classification logic
	•	Drift detection rules
	•	Strict vs non-strict behavior
	•	Scoring and verdict logic

Golden Tests
	•	Known aligned repo
	•	Known drift scenario
	•	Known spec violation

Integration Test
	•	Mock LLM provider
	•	End-to-end CLI run

Provider Tests
	•	Provider request parameters and response handling, without calling a real provider API; retry behavior is tested against a local HTTP test server

⸻

21. Security & Privacy
	•	No telemetry by default
	•	Redaction applied before LLM calls
	•	No raw code logged unless --debug
	•	By default, source code is never sent to a model. The prompt holds the spec, the plan, and the code inventory: file paths, symbol names, Go declaration signatures and imports, the first sentence of exported Go doc comments (unless --doc-comments=false), test names, config file names, and dependency manifest text.
	•	--include-source=cited is the only option that sends source: the declarations cited by CRITICAL findings, in one extra call (§28).
	•	The result cache stores the model’s findings (descriptions, evidence paths and symbols), never source.
	•	With prompt caching through OpenRouter (§18), the session_id sent is a hash of the model and prompt text; it names no file, path, or project.

⸻

22. Output Formats

Every format renders the same report; --severity-threshold filters findings in all of them without affecting the score or the summary counts (§16).
	•	json — the full report (§10).
	•	agent — compact single-line JSON for an agent’s self-correction loop: the summary with coverage counts by status; warnings in plain words (provisional coverage, truncated inventory, response cut at --max-tokens); gaps, holding only items that are not IMPLEMENTED, each with its line range, a note capped at 200 characters, and up to three evidence locations; the drift findings and violations; and next_actions, each {action, ref, target}. next_actions are ordered by severity (CRITICAL, WARN, INFO, then any other value), violations before drift findings within a severity, then implement actions, then complete actions, each group in report order; only the first 10 are kept and next_actions_omitted counts the rest. action is fix for a violation, remove_or_authorize for a drift finding, implement for a NOT_IMPLEMENTED item, and complete for a PARTIAL one; ref names the entry that says why; target is path:symbol when known. Items a violation already covers, and items the model never evaluated, get no action.
	•	md — Markdown. Coverage tables list only rows that need work plus a count of IMPLEMENTED rows; --show-aligned lists every row.

A scoped report (§27) says so: agent output carries scope {phase, since} and, when findings were dropped as out of scope, a warning that counts them; md adds a Scope line under the summary.

Fingerprints and the delta (§29) appear in every format: agent drift findings and violations carry fingerprint and delta, the agent report carries delta {new, persisting, resolved, out_of_scope} and summary.baselined; md marks new findings “[new]”, shows each fingerprint, adds “Since last run” and “Baseline” lines under the summary, and lists resolved findings in a final section.

With --compare (§31), agent drift findings and violations carry consensus, and models when consensus is false; those without consensus get no next action, and a spec item that only an unconfirmed violation names keeps its own; summary.unconfirmed counts them, and a compared model that failed is a warning. md lists the models compared and any that failed under the summary, marks findings without consensus “(unconfirmed)”, and says which models reported each finding.

Whatever the format, and also with --out, check prints one summary line to stderr:

realitycheck: verdict=<VERDICT> score=<n> critical=<n> warn=<n> info=<n>

with, in this order, “ new=<n> resolved=<n>” appended when the report has a delta, “ baselined=<n>” when meta.findings_baselined is positive, “ provisional” when meta.coverage_complete is false, and “ cached” when meta.cached is true.

⸻

23. Result Cache

check caches complete results on disk so that repeat runs over unchanged input make no model call.
	•	Location: $XDG_CACHE_HOME/realitycheck when XDG_CACHE_HOME is set and absolute, otherwise realitycheck under the platform’s user cache directory.
	•	Key: a SHA-256 hash over the exact prompts (which hold the spec and plan items, the code inventory, the profile, and strict mode), the full code index that evidence is checked against, provider, model, temperature, max tokens, structured output, --coverage-batch, --coverage-model, and a hash of the running realitycheck binary. Any change to these misses the cache; edits that leave the inventory unchanged (comments, function bodies, document contents) hit it. When the binary cannot be read, the run is not cached.
	•	A stored result is used only if it passes the same validation as a model response and covers exactly the run’s required items; otherwise it is a miss.
	•	A hit returns the stored findings with meta.cached set to true; strict escalation, scoring, verdict, severity filtering, and rendering still run.
	•	Results with meta.coverage_complete false are never stored.
	•	With --compare (§31), each compared model's findings are cached on their own, under a key of the same parts with that model's findings prompts and without --coverage-batch and --coverage-model; one whose response was cut off is not stored. The merge is not cached, so it is redone on every run.
	•	--no-cache (or REALITYCHECK_NO_CACHE) disables both reading and writing.
	•	On Unix the cache directory is 0700 and entries are 0600. A directory that group or others can write is refused; one they can only read is tightened to 0700.
	•	If check cannot use the cache directory it prints a warning and runs uncached; it never fails because of the cache.
	•	There is no automatic eviction; cache clear empties the cache (§5).

⸻

24. Library API

pkg/realitycheck exposes the check pipeline to Go programs that embed RealityCheck:
	•	Check(ctx, CheckOptions) runs the same steps as the check command and returns the assembled Report. CheckOptions mirrors the CLI flags; spec and plan may be given as file paths or as in-memory text with a display name.
	•	BuildReport, RenderReport (json, agent, md; md lists every coverage row), SummaryLine, severity filters, verdict threshold helpers, provider and profile listings, and DefaultCacheDir.
	•	Errors are *Error values whose Kind is input, provider, model_output, or internal; these correspond to the CLI’s exit codes 3, 4, 5, and 1.
	•	CheckOptions.Phase and CheckOptions.Since scope a check like --phase and --since (§27); Since "HEAD" is --changed-only. An invalid value is an input error.
	•	The library caches only when CheckOptions.CacheDir is set. A cache directory it cannot use fails Check with an internal error instead of running uncached.
	•	CheckOptions.BaselinePath applies a baseline file, which must exist and parse (else an input error); empty applies none, and the default file is not looked for. CheckOptions.HistoryDir remembers runs there and fills Report.Delta; empty remembers nothing. A spec or plan given as text is identified in the history by its name. A history that cannot be written does not fail Check (§29).
	•	CheckOptions.Compare compares models like --compare (§31). An unknown provider, a duplicate, or the run's own provider and model is an input error; a compared provider's missing API key, without Offline, a provider error.
	•	The schema types are re-exported as aliases so callers need no internal imports.

⸻

25. Acceptance Criteria (Phase 1)

RealityCheck is complete when:
	•	It detects missing implementations
	•	It flags unauthorized behavior
	•	It enforces spec invariants
	•	It produces evidence-backed findings
	•	It integrates cleanly with SpecCritic, PlanCritic, and Prism
	•	It prevents “beautifully wrong” code from passing

⸻

26. Naming Consistency

The suite becomes:
	•	SpecCritic — contract validity
	•	PlanCritic — intent executability
	•	RealityCheck — intent enforcement
	•	Prism — code quality

That’s a full system.

⸻

27. Scoped Checks

An agent works one plan phase at a time and edits a few files at a time. Two options narrow a check to that work.

--phase <n|name> checks one plan phase:
	•	A phase is a section whose heading reads “Phase N” with an optional title (“## Phase 3”, “Phase 3 — Code Analysis”, “Phase 3: Parsing”). An item belongs to the last phase heading before it; headings inside a phase do not end it, including a sub-heading that directly follows the phase heading. Phase numbers must increase through the document: a phase heading whose number is not higher than the current phase’s (such as an example plan quoted inside a step) does not start a new phase.
	•	The value selects a phase by number (“3” or “Phase 3”) or by name, case-insensitively: an exact match of the title or heading, else a unique part of the title.
	•	Only the selected phase’s steps need coverage. IDs are assigned before scoping, sequentially in document order over the whole plan (PLAN-001, PLAN-002, …), so the phase’s steps keep the IDs a full run gives them. Items before it (earlier phases, and anything before the first phase heading) are sent as context without IDs, so they authorize existing code without needing coverage. Items of later phases are not sent and are never reported as missing.
	•	The prompt names the phase and explains this. Spec coverage is unchanged: every requirement still needs an entry.
	•	It exits 3 when the plan has no phase headings, when no phase matches (listing the phases), or when the value matches more than one.

--since <git-ref> limits drift and violations to changed files; --changed-only is --since HEAD:
	•	The changed files are those under the code root that differ from the ref: committed since it, staged, unstaged, or untracked and not ignored. Deleted files are left out. Only files in the code inventory are listed.
	•	The prompt lists them and says to report drift and violations only for code in them, with the rest of the inventory as context. When none changed, it says so.
	•	After validation, every drift finding and violation that cites no changed file is dropped and counted in meta.findings_out_of_scope; this is deterministic, whatever the model reported. Coverage is not scoped.
	•	It exits 3 when the code root is not in a git work tree, when the ref is unknown or starts with “-”, or when both --since and --changed-only are given.

Both options are part of the prompt, so they are part of the cache key (§23).

⸻

28. Source Verification

--include-source=cited (CheckOptions.IncludeSource "cited") checks CRITICAL findings against the code they cite; the default, none, sends no source.
	•	After the analysis, and after --since scoping, each CRITICAL drift finding and violation is collected with the source of the Go declarations its evidence cites: every top-level function, method, or type of that name in that file, at most 6 KB each and 24 KB for the call. A finding with no Go source to show is left unchanged.
	•	One model call receives the findings and their source and returns, per finding, confirmed or withdrawn, with a reason. A violation stands when the code breaks the quoted requirement in any way, even differently from the finding's description, and is withdrawn only when the source shows the requirement is met. A drift finding stands when the cited declaration offers the objected-to capability, even as a stub, and is withdrawn only when the source shows it is not that capability. When the source is inconclusive the finding stands.
	•	A finding is sent only when every citation is shown whole and unambiguously: each must name a declared Go symbol in an inventory file under the code root (read through a root-confined open, so no symbolic link leads outside it), resolve to exactly one declaration (a receiver or package qualifier disambiguates methods), and fit untruncated within the limits. Otherwise the finding stands unverified.
	•	The response must hold exactly one valid verdict per finding sent; otherwise no finding is withdrawn, and the result is not cached, so the next run verifies again.
	•	Withdrawn findings are removed before scoring. meta.findings_verified counts the findings sent and meta.findings_withdrawn those removed; --verbose prints each withdrawal's reason.
	•	If the call fails or its response is unusable, every finding is kept and a warning is printed with --verbose or --debug.
	•	The call counts in meta.usage. With source verification on, the cache key also covers the content of every Go file in the inventory.
	•	An --include-source value other than none or cited exits 3.

⸻

29. Fingerprints, Baseline, and Delta

Models reword descriptions, renumber findings, and cite a few more or fewer symbols from run to run, so findings are identified by the code they cite.
	•	A location is an evidence path, cleaned and slash-separated, joined by “:” to the cited symbol reduced to its declared name, qualified by its receiver type or qualifier when the citation gives one (“Store.Delete”, “(*Store).Delete”, “Store.Delete()”, and “func (s *Store) Delete(id string)” all become “Store.Delete”; “Delete()” becomes “Delete”), or the path alone when no symbol is cited. A finding’s locations are its evidence’s distinct locations.
	•	fingerprint is the first 16 hex digits of the SHA-256 of the sorted locations joined by newlines. A finding citing no path has none.
	•	Two locations match when they are equal, or name the same file and declared name where one gives no receiver, so “Store.Delete” matches “Delete” but not “Cache.Delete”. Two findings are the same issue when they have a matching location.

Delta (CLI default; library with CheckOptions.HistoryDir):
	•	After the analysis (and source verification and --since scoping) and the baseline, the run’s drift findings and violations are saved as the last run of its check — the absolute spec, plan, and code-root paths with the selected phase and since ref — under history/ in the cache directory (§23), mode 0700, whether or not --no-cache is set. Saving replaces the previous run; a failed save prints a warning and does not fail the check.
	•	Before saving, each finding is marked delta "new" or "persisting": persisting when it has a location matching one of any finding of the previous run, whatever the kinds (a model may report one issue as drift in one run and as a violation in the next). delta.new and delta.persisting count them.
	•	delta.resolved lists each previous finding with no location matching a current one, with its fingerprint, kind, and description, unless the baseline now accepts it; in a --since run, a previous finding that cites no changed file is counted in delta.out_of_scope instead, since it was not rechecked.
	•	The first run of a check, or one whose history cannot be read, has an empty previous run: every finding is new.
	•	The delta and fingerprints are computed after the result cache (§23) and never stored in it.

Baseline:
	•	A baseline is a JSON file {"version": 1, "accepted": [{fingerprint, kind, locations, description, reason}]}, kind being drift or violation. check reads .realitycheck-baseline.json in the code root when it exists; --baseline <file> reads that file, which must exist; --baseline none applies none. A baseline that cannot be read or parsed, or has an entry without a valid kind or any location, exits 3.
	•	Before scoring, a drift finding or violation is removed when an accepted entry of the same kind has a location matching one of its own. The kind must match, so accepting drift in some code does not hide a violation found there later. meta.findings_baselined counts the removed findings, which affect neither score nor verdict.
	•	baseline add looks each fingerprint up in the remembered runs of the code root (--code-root, default cwd), newest first, and records every finding with that fingerprint in the first run that has it (one issue reported as both drift and a violation shares a fingerprint), with its locations, description, and the --reason text. A prefix of at least 6 hex digits is accepted when it matches one fingerprint in that run; a prefix matching several exits 3 rather than falling back to an older run; re-adding a finding updates it and keeps its reason unless a new one is given. --all adds every finding of the most recent run of the code root. A fingerprint not found in any remembered run, giving both or neither of fingerprints and --all, or no remembered run exits 3.
	•	baseline remove drops entries by fingerprint and exits 3 for one not in the baseline. baseline show lists the entries, or prints the file with --json.
	•	Every baseline command takes --baseline <file> (default .realitycheck-baseline.json in the code root) and writes entries sorted by fingerprint so the file diffs cleanly. A missing default file is an empty baseline; add creates a missing file, while show and remove exit 3 when a file named with --baseline does not exist.

⸻

30. Batched Coverage

One call that returns coverage for hundreds of items is slow, since output tokens dominate a call's time, and is the call most often cut off at --max-tokens. When the spec and plan have more required items (those that need coverage) than --coverage-batch (default 40; REALITYCHECK_COVERAGE_BATCH; CheckOptions.CoverageBatch), the run splits:
	•	A findings pass reports drift and violations only, with the system prompt of §18 minus the coverage rules and an output schema of drift and violations only. Its user prompt is the single call's, closing with an instruction that coverage is assessed in separate calls.
	•	Coverage batches assess the required items, spec items first and then plan steps, in document order, at most --coverage-batch per call. Every batch gets the same system prompt, holding the §18 rules and the coverage schema, and the same user prompt as the findings pass: the legend, the full spec and plan, the scope, and the full code inventory. Only the closing differs, naming the IDs this batch assesses, which must be answered with exactly one entry each and no other.
	•	At most --concurrency calls (default 4; REALITYCHECK_CONCURRENCY; CheckOptions.Concurrency) are in flight at once. The findings pass is given the first slot.
	•	With --prompt-cache, on a provider that caches marked prefixes (anthropic, or an anthropic/ model through openrouter), the first batch runs alone beside the findings pass, and the other batches start once it has finished, so they read the shared system prompt, documents, and inventory from the cache instead of each writing them. Otherwise every batch starts as soon as a slot is free.
	•	--coverage-model <model> (REALITYCHECK_COVERAGE_MODEL; CheckOptions.CoverageModel) sends the batches and the coverage follow-up to another model of the same provider, typically a faster, cheaper one, while --model makes the findings pass, its repair, and source verification. When it names a model other than --model, coverage is split off even when the items fit in one batch. meta.coverage_model records it, and meta.usage totals both models.
	•	--coverage-batch 0 makes one call for everything, as in §18, unless --coverage-model forces the split; then all items go in one batch.

Validation and failures:
	•	The findings pass is validated like the single call, minus the coverage checks, and has the same single repair attempt. When it fails (provider error, truncation before drift and violations are complete, or invalid output after the repair), the run fails with the same exit code as the single call, and the batches still running are cancelled.
	•	A batch's entries are validated as the coverage follow-up's are (§18); entries for IDs outside the batch, duplicates, and invalid statuses are dropped, with a warning under --verbose or --debug. A batch that fails or returns unusable output is reported as a warning and does not fail the run.
	•	After all batches, items still without an entry go to one coverage follow-up call, as in §18, then to placeholders, with meta.coverage_complete false.
	•	meta.response_truncated is set when the findings pass or any batch was cut off and its complete prefix used.
	•	meta.coverage_batches records the number of batches.
	•	--timeout bounds all of the run's calls together. Running out during the findings pass or its repair exits 4, as for the single call; running out during the batches or the follow-up leaves their items to placeholders and a provisional report.

In the library, CheckOptions.CoverageBatch zero means the CLI default and a negative value one call for everything; CheckOptions.Concurrency zero means the CLI default and a negative value is an input error.

With 40 or fewer required items and no --coverage-model, the run is the single call of §18, with unchanged prompts.

⸻

31. Model Comparison

Models disagree, and one model's finding is weaker evidence than two models' agreement. --compare <provider:model,...> (repeatable or comma-separated; REALITYCHECK_COMPARE; CheckOptions.Compare) asks each listed model for drift findings and violations in the same run and scores only what they all report.
	•	An entry is provider:model, or provider alone for its default model. The provider is everything before the first colon and accepts the aliases of --provider, so a model name may contain colons. An unknown provider, an entry naming the run's own --provider and --model, or one listed twice exits 3. Each compared provider's API key is checked like --provider's (exit 4) unless --offline.
	•	The run of §18 or §30 runs for --model as usual: coverage, drift, and violations. At the same time each compared model gets one findings pass of §30 (the findings system prompt and the same documents and inventory, one repair attempt) and nothing about coverage. Coverage comes from --model alone. --coverage-model, --coverage-batch, and --include-source apply to the --model run only.
	•	Findings are matched across models by the code they cite, as runs are matched in §29: two findings are the same issue when they share a location, whatever their kind or wording. A finding joins every finding of an earlier model it shares a location with; one that shares none stands alone. A finding citing no code matches nothing.
	•	Each issue is reported once: as the --model finding when that model reported it, else as the first compared model's, in report order (--model's findings first). models lists the models that reported it and consensus says whether all of them did. A finding without consensus keeps its severity, its evidence is downgraded to LOW confidence, and it does not count toward the score, the verdict, or --fail-on; meta.findings_unconfirmed counts these. IDs are renumbered DRIFT-001…, VIOLATION-001… in report order.
	•	The --model run failing fails the check, with its exit code. A compared model that fails (provider error, timeout, or invalid output after the repair) is left out: a warning is always printed to stderr, meta.models_failed records it, and the consensus is among the models that answered. When none answered, the findings are scored as in a run without --compare and carry no consensus.
	•	--timeout bounds each model's calls. meta.usage totals every model's calls; cost_usd is present only when every model that made calls reported one. meta.cached is true only when every model's result came from the cache.
	•	Strict escalation (§17), the baseline, fingerprints, and the delta (§29) apply to the merged findings, after the merge.

⸻

32. MCP Server

realitycheck mcp runs a Model Context Protocol server over stdin and stdout, so an agent harness can call a check as a tool instead of running the CLI and reading its output. It is built on the library (§24) and the official Go SDK (github.com/modelcontextprotocol/go-sdk).
	•	Flags: the run flags of check that choose the model and how it runs (--provider, --model, --temperature, --max-tokens, --timeout, --profile, --strict, --structured-output, --prompt-cache, --coverage-batch, --concurrency, --coverage-model, --compare, --ignore, --include-tests, --doc-comments, --include-source, --all-items, --no-cache, --offline, --debug), with the same environment variables and defaults. They are validated when the server starts, as check validates them (exit 3); they set the defaults of every call. The API key is checked per call.
	•	Results are cached in the directory check uses unless --no-cache (a directory that cannot be used is a warning on stderr, and calls run uncached), and every call's run is remembered for the delta and baseline_add as check does (§29).
	•	Nothing but protocol messages is written to stdout; warnings and --debug output go to stderr.

Tool check. Arguments: spec or spec_text, plan or plan_text (exactly one of each; paths are relative to the server's working directory), code_root (default: the working directory), phase, since, changed_only (since HEAD; not with since), strict (on when the flag or the argument says so), compare (replaces --compare for the call), format (agent, the default, json, or md), and baseline (a file; none for none; by default the code root's .realitycheck-baseline.json when it exists). It returns the rendered report as text. md lists every coverage row, as the library's RenderReport does. --severity-threshold, --fail-on, and --out have no equivalent: the caller reads the verdict.

Tool baseline_add. Arguments: code_root, fingerprints or all (exactly one), reason, and baseline (default: .realitycheck-baseline.json in the code root). It does what baseline add does (§29) and returns its lines.

A tool's failure is a tool error result (isError) whose text says what went wrong: for check, an invalid argument, or the library's error kind (input, provider, model_output, internal) and message; for baseline_add, the message baseline add would print. Protocol errors are left to the SDK.
