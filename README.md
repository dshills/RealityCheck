# RealityCheck

**Intent enforcement for agentic coding systems.**

RealityCheck verifies whether an implementation faithfully realizes the declared intent of a system as expressed in a `SPEC.md` (contractual obligations) and a `PLAN.md` (declared execution steps). It answers one question:

> *Did the code do what we said we would do, and only that?*

---

## Core Concepts

| Term | Definition |
|---|---|
| **Drift** | Code behavior that exists without spec or plan authorization |
| **Violation** | Code behavior that contradicts a declared constraint |
| **Coverage** | Whether each spec/plan item is implemented in the code |

If behavior exists without authorization, it is drift.
If authorization exists without behavior, it is failure.
If behavior contradicts authorization, it is violation.

---

## Pipeline Position

```
SPEC.md → SpecCritic → PLAN.md → PlanCritic → CODE → RealityCheck → Prism
```

RealityCheck runs after planning and before code quality review.

---

## Installation

```bash
go install github.com/dshills/realitycheck/cmd/realitycheck@latest
```

Or build from source:

```bash
git clone https://github.com/dshills/realitycheck
cd realitycheck
go build ./cmd/realitycheck
```

Requires `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `OPENROUTER_API_KEY`, or `GOOGLE_API_KEY` (or `GEMINI_API_KEY`) to be set, depending on the provider used.

---

## Usage

```bash
realitycheck check [path] [flags]   # check code against its spec and plan
realitycheck baseline add|remove|show   # accept findings so later checks leave them out
realitycheck cache show|clear       # inspect or empty the result cache
realitycheck mcp [run flags]        # serve check and baseline_add as MCP tools
```

Every flag of `check` that sets a run option also reads an environment
variable (`--provider` → `REALITYCHECK_LLM_PROVIDER`, `--model` →
`REALITYCHECK_LLM_MODEL`, `--max-tokens` → `REALITYCHECK_LLM_MAX_TOKENS`,
and `REALITYCHECK_<FLAG>` for most others; `realitycheck check --help` names
each). A flag given on the command line wins.

### Required flags

```
--spec <file>   Path to SPEC.md
--plan <file>   Path to PLAN.md
```

### Common flags

```
--code-root <dir>          Root directory to analyze (default: cwd)
--format json|agent|md     Output format (default: json); see "Output formats"
--show-aligned             With --format md, also list IMPLEMENTED coverage rows
--out <file>               Write output to file instead of stdout
--profile <name>           Enforcement profile: general, strict-api, data-pipeline, library
--provider <name>          LLM provider: anthropic (alias claude), openai, openrouter, google (alias gemini) (default: anthropic)
--strict                   No inferred intent; escalate drift severities
--fail-on <verdict>        Exit 2 if verdict >= level (ALIGNED|PARTIALLY_ALIGNED|DRIFT_DETECTED|VIOLATION)
--severity-threshold <s>   Filter output to findings at or above INFO|WARN|CRITICAL
--model <id>               Model ID (default: claude-sonnet-5-5 / gpt-6.1-sol / anthropic/claude-sonnet-5.5 / gemini-4-neon per provider)
--max-tokens <n>           Output token limit (default: 16384)
--structured-output=false  Send the schema in the prompt only, for models that reject native JSON schema
--all-items                Require coverage for every parsed item, not only requirements and plan steps
--ignore <glob>            Leave paths out of the code inventory (repeatable, comma-separated)
--include-tests=false      Leave test files and test functions out of the code inventory
--doc-comments=false       Leave Go doc comments out of the code inventory (names and signatures only)
--include-source=cited     Verify CRITICAL findings against the source they cite (sends source; see below)
--prompt-cache=false       Do not mark the prompt for Anthropic's prompt cache (see "Prompt caching")
--timeout <duration>       Limit on the run's model calls, retries included (default: 10m; 0 for none)
--coverage-batch <n>       Assess coverage in batches of n items when there are more (default: 40; 0 for one call)
--concurrency <n>          Model calls in flight at once in a batched run (default: 4)
--coverage-model <id>      Model for coverage while --model reports drift and violations; see "Batched coverage"
--compare <p:m,...>        Also ask these models for drift and violations; only findings all report are scored; see "Comparing models"
--offline                  Skip API key pre-flight check
--no-cache                 Do not read or write the result cache
--baseline <file|none>     Accepted findings to leave out (default: .realitycheck-baseline.json in the code root)
--phase <n|name>           Check one plan phase; see "Scoped checks"
--since <git-ref>          Report drift and violations only for files changed since the ref
--changed-only             Same as --since HEAD: only uncommitted changes
--verbose                  Print execution trace to stderr
--debug                    Dump assembled prompt to stderr
```

### Example

```bash
realitycheck check \
  --spec specs/SPEC.md \
  --plan specs/PLAN.md \
  --code-root . \
  --format md \
  --fail-on DRIFT_DETECTED

# Use OpenAI or Google for a second opinion
realitycheck check --spec SPEC.md --plan PLAN.md --code-root . --provider openai --format md

# Any model OpenRouter serves, named vendor/model (default anthropic/claude-sonnet-5.5)
realitycheck check --spec SPEC.md --plan PLAN.md --code-root . --provider openrouter --model openai/gpt-6.1-sol
realitycheck check --spec SPEC.md --plan PLAN.md --code-root . --provider google --format md
```

### Scoped checks

An agent works one plan phase at a time, a few files at a time. Two options
narrow a check to that work:

```bash
# Only phase 3's steps need coverage; later phases are not reported as missing
realitycheck check --spec specs/SPEC.md --plan specs/PLAN.md --phase 3 --format agent

# Drift and violations only in what you have not committed yet
realitycheck check --spec specs/SPEC.md --plan specs/PLAN.md --changed-only --format agent
```

- `--phase <n|name>` selects a plan section headed "Phase N" (`## Phase 3`,
  `Phase 3 — Code Analysis`) by number or by name (`--phase "code analysis"`,
  or any unique part of the title). Its steps keep the IDs a full run gives
  them. Earlier phases are sent as context: they authorize the code they
  produced, so it is not reported as drift, but need no coverage. Later
  phases are left out. Spec coverage is not scoped, because spec items do not
  belong to phases.
- `--since <git-ref>` lists the files changed since the ref (committed,
  staged, unstaged, or untracked) and tells the model to report drift and
  violations only for them. Findings that cite none of them are then dropped,
  whatever the model said, and counted in `meta.findings_out_of_scope`.
  Coverage still covers the whole code base. `--changed-only` is
  `--since HEAD`.

The report records the scope in `input.phase` and `input.since`, the agent
format in `scope`, and Markdown in a Scope line. Each option also reads
`REALITYCHECK_PHASE`, `REALITYCHECK_SINCE`, or `REALITYCHECK_CHANGED_ONLY`.

### Result cache

A complete result is cached in `$XDG_CACHE_HOME/realitycheck/` (or
`realitycheck` under the platform's user cache directory, e.g.
`~/Library/Caches` on macOS). A later run whose prompts, options, code index,
and tool build all match is answered from the cache in milliseconds, with no
LLM call and `meta.cached: true`; strict escalation, scoring, severity
filtering, and rendering still run. The key covers the spec and plan items, the
inventory (paths, symbols, signatures, tests, manifests), the profile, strict
mode, scope, provider, model, temperature, max tokens, structured output,
`--coverage-batch`, `--coverage-model`, `--include-source` (with the content
of every Go file when it is on), and the tool build (a hash of the
`realitycheck` binary, so upgrading or rebuilding starts fresh). With
`--compare`, each compared model's findings are cached on their own. Edits that leave the inventory unchanged, such as comments, function
bodies, or doc contents, therefore hit the cache; changing a signature,
adding a file, or editing the spec misses it.

Provisional results (`meta.coverage_complete: false`) are never cached, so the
next run retries them. Because the model is not deterministic, a repeat run
returns the cached judgment rather than a fresh sample; pass `--no-cache` (or
set `REALITYCHECK_NO_CACHE=1`) to ask again.

```bash
realitycheck cache show    # directory, entry count, size
realitycheck cache clear   # remove all cached results
```

The library caches only when `CheckOptions.CacheDir` is set
(`realitycheck.DefaultCacheDir()` returns the CLI's directory).

### Fingerprints, baseline, and the delta

Every drift finding and violation carries a `fingerprint`: 16 hex digits
derived from the code it cites (each file and declared symbol, with its
receiver type when cited), not from its wording or ID, which change from run
to run. A model may also cite a few more or fewer symbols in each run, so two
findings count as the same issue when they share a cited location
(`Store.Delete` matches a bare `Delete` in the same file, not
`Cache.Delete`).

**Delta.** The CLI remembers the findings of the last run of each check (the
same spec, plan, code root, `--phase`, and `--since`) under
`history/` in the cache directory, whether or not `--no-cache` is set. The
next run marks each finding `"delta": "new"` or `"persisting"`, and the report
gains a `delta` object: counts of new and persisting findings, and the
previous findings now `resolved`. In a `--since` run a previous finding that
cites no changed file was not rechecked, so it is counted in `out_of_scope`
rather than resolved. The agent format carries the same fields; Markdown
marks new findings `[new]` and lists resolved ones; the stderr summary line
gains `new=N resolved=N`. An agent can work through the new findings and
confirm its fixes landed without diffing reports itself.

**Baseline.** Findings you decide to keep (planned work, a known exception)
can be accepted so they stop counting against the score and the `--fail-on`
gate:

```bash
realitycheck baseline add 3f9a1c27e0b45d18 --reason "export ships in phase 5"
realitycheck baseline add --all            # every finding of the last check
realitycheck baseline show                 # --json for the file itself
realitycheck baseline remove 3f9a1c27e0b45d18
```

`add` takes fingerprints (or a unique prefix of at least 6 digits) from the
most recent checks of the code root, and accepts every finding with that
fingerprint: a model may report one issue as both drift and a violation. The baseline is
`.realitycheck-baseline.json` in the code root, meant to be committed; check
reads it when present, `--baseline <file>` names another (which must exist),
and `--baseline none` ignores it. A later finding is left out when it is of
the same kind and cites one of an accepted finding's locations, so a
violation found in code whose drift was accepted is still reported. Left-out
findings are counted in `meta.findings_baselined` and the summary line's
`baselined=N`. A baseline that does not parse is an input error (exit 3),
never silently ignored.

The library does neither unless asked: `CheckOptions.BaselinePath` applies a
baseline file, and `CheckOptions.HistoryDir` remembers runs and fills
`Report.Delta`.

### MCP server

`realitycheck mcp` serves RealityCheck as a Model Context Protocol server over
stdio, so an agent can call a check as a tool instead of running the CLI and
reading its output. In Claude Code:

```bash
claude mcp add realitycheck -- realitycheck mcp --provider openrouter --model anthropic/claude-sonnet-5.5
```

It takes the run flags of `check` (`--provider`, `--model`, `--max-tokens`,
`--timeout`, `--compare`, `--coverage-batch`, `--strict`, `--ignore`, …) and
their environment variables; they set the defaults of every call. Two tools:

- `check`: `spec` or `spec_text`, `plan` or `plan_text`, and optionally
  `code_root`, `phase`, `since`, `changed_only`, `strict`, `compare`,
  `baseline`, and `format` (`agent`, the default, `json`, or `md`). Returns
  the report. Paths are relative to the server's working directory.
- `baseline_add`: `fingerprints` or `all`, with `reason`, `code_root`, and
  `baseline`, as `realitycheck baseline add`.

Results are cached and runs remembered as by `check`, so a repeated call over
unchanged input returns at once and `baseline_add` can accept the last
check's findings. Errors come back as tool errors with the reason. A check of
a large spec can take minutes; raise the client's tool timeout if it gives up
first.

### Library

`pkg/realitycheck` runs the same check from Go, with no files to write or
read back:

```go
opts := realitycheck.DefaultCheckOptions()
opts.SpecPath, opts.PlanPath, opts.CodeRoot = "specs/SPEC.md", "specs/PLAN.md", "."
opts.Provider, opts.Model = "openrouter", "anthropic/claude-sonnet-5.5"
res, err := realitycheck.Check(ctx, opts)
if err != nil {
	var e *realitycheck.Error // e.Kind: input, provider, model_output, internal
	...
}
out, _ := realitycheck.RenderReport(res.Report, "agent")
```

`CheckOptions` mirrors the CLI's flags; the spec and plan may also be given as
text (`SpecText`, `PlanText`). Unlike the CLI, the library caches, remembers
runs, and reads a baseline only when asked (`CacheDir`, `HistoryDir`,
`BaselinePath`).

---

## Output

### Verdicts

| Verdict | Meaning |
|---|---|
| `ALIGNED` | Code matches spec and plan |
| `PARTIALLY_ALIGNED` | Gaps or incomplete implementation |
| `DRIFT_DETECTED` | Unauthorized behavior present |
| `VIOLATION` | Code contradicts a declared constraint |

### Scoring

Score starts at 100 and decreases deterministically:

- **−20** per CRITICAL finding
- **−7** per WARN finding
- **−2** per INFO finding
- Clamped to `[0, 100]`

Scoring is always computed locally — never by the LLM.

### Requirements vs. context

SPEC.md and PLAN.md are split into items, and each item is classified:

- **Requirements and plan steps** get an ID (`SPEC-001`, `PLAN-001`) and need a
  coverage entry. These are list and step items, paragraphs with bullets,
  tables, text with requirement language (*must*, *shall*, *required*, *never*,
  *done when*, …), and paragraphs under sections such as Requirements,
  Constraints, Behavior, Interface, or Flags.
- **Context** — prose, intros ending in a colon, code blocks, and data
  examples — is sent to the model without an ID, so it informs the analysis
  but needs no coverage.

Headings are not items. Besides `#` headings, short title-case lines and
isolated numbered titles such as `6. Flags`, common in documents exported from
word processors, are treated as section headings. Lone `⸻` or `—` lines are
separators. Use `--all-items` to require coverage for every item instead.

### What the model produces vs. what the tool fills in

The model is asked only for judgments: coverage status, evidence, notes, and
drift and violation findings. Each violation cites the `spec_id` of the SPEC
item it contradicts. The tool fills in the rest:

- every `spec_reference` / `plan_reference` line range, derived from the item
  ID (quotes are left empty; the ID and lines identify the item);
- `meta` (`model` and `temperature` come from the CLI flags);
- the score and verdict.

A violation whose `spec_id` is missing or does not name a SPEC item is kept,
but its `spec_id` is cleared and its evidence is downgraded to `LOW`.

Every evidence citation is checked against the code index. A path that is not
indexed, or a symbol the index does not list for that file, downgrades the
citation's confidence to `LOW`. Symbols are checked for Go, JavaScript,
TypeScript, Python, and Rust files; elsewhere only the path is checked.

### Structured output

By default the report schema is passed to the provider's native structured
output: Anthropic `output_config.format`, OpenAI and OpenRouter strict
`json_schema`, and Gemini `responseSchema` with explicit property ordering. Each provider also
reports when it stopped at `--max-tokens`, and the tool uses that instead of
guessing from broken JSON. Anthropic requests are streamed, so raising
`--max-tokens` past the SDK's non-streaming limit works.

OpenAI requests send `--max-tokens` as `max_completion_tokens`. Some models
accept no `--temperature`: OpenAI reasoning models take only their default,
and newer Anthropic models (e.g. `claude-sonnet-5-5`) reject it as deprecated.
When the API rejects it, the request is retried once without it, and the
model's default applies (the report's `meta.temperature` still shows the flag
value). An out-of-range value still fails.

OpenRouter requests are OpenAI requests sent to `https://openrouter.ai/api/v1`,
so the same applies, with two differences. OpenRouter drops parameters a model
does not support (such as `--temperature` on reasoning models) instead of
rejecting them. And it can report a failure inside an HTTP 200 response; that
is treated as a provider error (exit 4), never as the model's answer. Not every
OpenRouter model supports structured outputs; if one rejects it, pass
`--structured-output=false`.

### Coverage completeness

Every parsed spec and plan item gets exactly one coverage entry in the report.
Entries the model returns for IDs it was never given, duplicate entries, and
entries with an invalid status are dropped. If the model skips items, one
follow-up call asks for those items only. Anything still missing is filled in
as `UNCLEAR` (`NOT_IMPLEMENTED` with `--strict`) with the note
`"not evaluated by model"`.

When that happens, `meta.coverage_complete` is `false`, `meta.unevaluated_count`
says how many entries were filled, and a warning is printed to stderr. Treat the
score as provisional in that case.

The follow-up call shares the single extra-call budget with JSON repair: if the
first response had to be repaired, missing items are filled without another call.

The model is asked to emit drift and violations before coverage. If a response
hits `--max-tokens`, the complete coverage entries are kept and the rest go
through the follow-up and fill steps above; `meta.response_truncated` is set and
stderr suggests raising `--max-tokens`. A response cut off before drift and
violations are complete is never trusted and goes through JSON repair instead.

### Usage and cost

`meta.usage` reports what the run's model calls consumed: `calls`, `retries`,
`input_tokens` (cached prompt tokens included), `cache_read_tokens` (the part
of the input the provider served from its prompt cache, billed at a
discount), `cache_write_tokens` (the part written to it, billed at a
premium), `output_tokens` (hidden reasoning included), and `cost_usd` when
the provider reports a charge. OpenRouter does, so with `--provider
openrouter` the cost is the actual charge; other providers report tokens
only. A cached result has no `usage`, since no call was made. `--verbose`
prints the same as one line:

```
[30.339s] usage: 1 call, 2,384 input tokens (2,381 from cache), 1,796 output tokens
```

### Prompt caching

The prompt starts with what stays the same while the code changes (the
system prompt, spec, and plan) and ends with what does not (the scope and
the code inventory), so providers can reuse the start from their prompt
caches. OpenAI and Gemini do so on their own. Anthropic models, directly or
through OpenRouter, cache only a marked prefix, so RealityCheck marks it
(`--prompt-cache`, on by default) for the first call and a repair; in a
batched run (see "Batched coverage") every batch also marks the end of the
inventory, so the batches after the first read it from the cache. Through
OpenRouter it also names a session from a hash of the cached text, which
keeps reruns over changed code on the upstream that holds the cache; direct
OpenAI requests name a `prompt_cache_key` the same way.

Measured with claude-haiku-5.5 through OpenRouter on a small eval case,
rerunning with a changed inventory each time:

```
usage: 1 call, 5,127 input tokens (4,477 written to cache), ... $0.0025 reported cost
usage: 1 call, 4,918 input tokens (4,477 from cache), ...       $0.0018 reported cost
usage: 1 call, 4,837 input tokens (4,477 from cache), ...       $0.0016 reported cost
```

A cache write costs 1.25× the input price and a read 0.1×; the cache lives
five minutes. A run that is not repeated within that time pays a quarter more
for the cached part; `--prompt-cache=false` (or
`REALITYCHECK_PROMPT_CACHE=0`) turns the markers off, for example in CI.

### Choosing a model

`eval/` holds a corpus of small projects with seeded drift, violations, and
gaps, and `cmd/realitycheck-eval` measures how well a model finds them and how
often it raises false alarms on the matching code. See
[eval/README.md](eval/README.md) for how to run it and for a comparison of
OpenRouter models.

### Retries and timeout

A provider call that fails transiently is made again, up to 3 times in all,
after about 2 s and then 4 s, or as long as the provider's `Retry-After`
asks (on a 429 without it, until the `X-RateLimit-Reset` time that
OpenRouter sends in its error body), up to a minute (a longer one fails the call at once):
HTTP 408/409/429/5xx, OpenRouter's in-flight budget refusal and errors it
returns inside a 200 response, Anthropic overload errors that arrive
mid-stream, and dropped connections. Other errors fail at once. One policy
covers every provider; the SDKs' own retries are off so attempts do not
multiply. `--verbose` prints each retry, and `meta.usage.retries` counts them.

`--timeout` (default `10m`, `REALITYCHECK_TIMEOUT`) bounds all of a run's
model calls together, retries included, so an agent is never left waiting on
a hung connection. When it runs out the run exits 4; no retry wait is
started that would end after it. The library's `CheckOptions.Timeout` is the
same (`DefaultCheckOptions` sets 10m; zero means no limit).

### Batched coverage

One call that returns coverage for hundreds of items is slow: output tokens
dominate a call's time. When the spec and plan have more required items than
`--coverage-batch` (default 40, `REALITYCHECK_COVERAGE_BATCH`), drift and
violations come from one call and coverage from batches of 40 items, all with
the full spec, plan, and inventory, at most `--concurrency` (default 4) at a
time. A batch that fails leaves its items to the coverage follow-up call; a
failed drift and violation call fails the run as before. With 40 items or
fewer nothing changes. `meta.coverage_batches` says how many batches ran.

Measured on this repository (281 required items, 8 batches):

| Model | One call | Batched |
|---|---|---|
| `gpt-6.1-sol` (OpenAI) | 457 s | 192 s |
| `anthropic/claude-sonnet-5.5` (OpenRouter) | 274 s, $0.56 | 117–143 s, $1.01 |

Verdicts and findings matched. Batches cost more: each repeats the prompt,
and together they write about half again as many output tokens. On Anthropic
(directly or through OpenRouter) the batches read the shared documents and
inventory from the prompt cache, so the first batch runs before the others
start; without that, the sonnet run cost $1.31. OpenAI reported no cache
reads on these 44K-token prompts, so there every batch pays full input price.
`--coverage-batch 0` keeps one call. Batching also sends more requests per
minute: on an account with a per-minute limit (OpenRouter limits new accounts
to 20 a minute per model), lower `--concurrency`.

`--coverage-model <id>` sends the batches to another model of the same
provider, such as a faster, cheaper one, while `--model` reports drift and
violations; coverage is then always split off. `meta.coverage_model` records
it.

### Comparing models

```bash
realitycheck check --provider openrouter --model deepseek/deepseek-v4.1-flash \
  --compare openrouter:anthropic/claude-sonnet-5.5 --spec SPEC.md --plan PLAN.md
```

`--compare provider:model[,…]` (`REALITYCHECK_COMPARE`) asks each listed
model for drift and violations in the same run, in parallel with `--model`,
and merges the findings by the code they cite. A finding every model reports
counts as usual; one that only some report stays in the report with
`"consensus": false`, the models that reported it, and LOW-confidence
evidence, but it does not count toward the score, the verdict, or
`--fail-on`. An agent can act on the agreed findings and look at the rest.
Coverage comes from `--model` alone, so each compared model costs one
drift-and-violations call, not a second full run. A compared model that
fails is left out with a warning (`meta.models_failed`); `meta.models` lists
the models that were compared.

Measured on the eval corpus (4 cases, clean and seeded, 3 runs each; see
`eval/README.md`), all through OpenRouter:

| Run | Defects found | Clean runs flagged | Expected verdict | $ per check | Seconds |
|---|---|---|---|---|---|
| `deepseek-v4.1-flash` alone | 72/72 | 4/12 | 20/24 | 0.0024 | 15 |
| `claude-sonnet-5.5` alone | 72/72 | 0/12 | 24/24 | 0.0278 | 13 |
| `deepseek-v4.1-flash --compare` sonnet | 72/72 | 0/12 | 24/24 | 0.0125 | 16 |

Sonnet did not confirm DeepSeek's habit of reporting unlisted helper
functions as drift, so those findings were set aside and the clean runs
passed, at under half of sonnet's price. Coverage still comes from
`--model`, so its false gaps are DeepSeek's (3.2 per clean run in this
run). Two models agreeing is a stricter test than one: a real defect that
only one of them reports does not fail the gate, so compare models that
each catch the defects on their own.

### Exit codes

| Code | Meaning |
|---|---|
| `0` | Success |
| `2` | `--fail-on` threshold met |
| `3` | Input error (missing flags, file not found) |
| `4` | LLM / provider error after retries, model calls that outran `--timeout`, or a response cut off at `--max-tokens` before it carried complete findings (each message says what to raise) |
| `5` | LLM produced unrecoverable invalid output |

### JSON output (excerpt)

```json
{
  "tool": "realitycheck",
  "version": "0.1.0",
  "summary": {
    "verdict": "DRIFT_DETECTED",
    "score": 80,
    "critical_count": 0,
    "warn_count": 1,
    "info_count": 0
  },
  "drift": [
    {
      "id": "DRIFT-001",
      "severity": "WARN",
      "description": "Undocumented retry loop in HTTP client",
      "evidence": [{ "path": "internal/client/client.go", "symbol": "retryRequest" }],
      "why_unjustified": "No spec or plan item authorizes automatic retries.",
      "recommendation": "Add to spec or remove."
    }
  ]
}
```

### Output formats

- `json` (default): the full report above.
- `agent`: compact single-line JSON for an agent's self-correction loop. It
  holds the summary (with coverage counts by status), `warnings` in plain words
  (provisional result, truncated inventory, output cut at `--max-tokens`),
  `gaps` (only the items that are not IMPLEMENTED, with their line range, a note
  capped at 200 characters, and up to three evidence locations), the drift
  findings and violations, and `next_actions`: at most 10 steps, most severe
  first, each `{action, ref, target}`. `fix` resolves a violation,
  `remove_or_authorize` a drift finding (remove the code, or add it to the spec
  or plan), `implement` a NOT_IMPLEMENTED item, `complete` a PARTIAL one; `ref`
  names the entry that says why, and `target` is `path:symbol` when known. Items
  a violation already covers, and placeholders the model never evaluated, get no
  action. Each finding carries its `fingerprint` and `delta`, and with
  `--compare` its `consensus`; a finding without consensus gets no action. On
  this repository's self-check the report shrinks from 108 KB to 27 KB.
- `md`: Markdown with the coverage tables reduced to the rows that need work
  and a count of the IMPLEMENTED ones; `--show-aligned` lists them all.

```json
{"tool":"realitycheck","version":"0.1.0","summary":{"verdict":"VIOLATION","score":73,"critical":1,"warn":1,"info":0,"spec":{"implemented":1,"partial":0,"not_implemented":1,"unclear":0},"plan":{"implemented":1,"partial":0,"not_implemented":0,"unclear":0}},"gaps":[{"id":"SPEC-002","status":"NOT_IMPLEMENTED","lines":"6","note":"Set implies prohibited write support…","evidence":["store.go:Set"]}],"drift":[…],"violations":[…],"next_actions":[{"action":"fix","ref":"VIOLATION-001","target":"store.go:Set"},{"action":"remove_or_authorize","ref":"DRIFT-001","target":"store.go:Set"}]}
```

Whatever the format, and also with `--out`, a one-line result goes to stderr so
an agent can gate without reading the report:

```
realitycheck: verdict=VIOLATION score=73 critical=1 warn=1 info=0
```

The line gains `new=N resolved=N` when there is a previous run to compare
with, `baselined=N` and `unconfirmed=N` when the baseline or `--compare` set
findings aside, ` provisional` when coverage is incomplete, and ` cached` when
the result came from the cache. The library renders the same formats through
`RenderReport` (whose `md` keeps every row) and the line through `SummaryLine`.

---

## Profiles

Profiles modulate how the LLM interprets the spec and plan.

| Profile | Description |
|---|---|
| `general` | Default balanced analysis |
| `strict-api` | Any undeclared HTTP handler or outbound call is CRITICAL drift |
| `data-pipeline` | Any undeclared write to an external store is CRITICAL drift |
| `library` | Drift evaluated only on exported symbols |

---

## Strict Mode

`--strict` enables adversarial analysis:

- Unclear coverage → `NOT_IMPLEMENTED`
- Missing evidence → absent
- WARN drift → CRITICAL, INFO drift → WARN

Without `--strict`, the model is told that the inventory holds names, Go
signatures, imports, and doc comment summaries, not source, and to judge behavior from them: a `Set` method in a read-only service
is reported as a violation, cited with `MEDIUM` confidence. Strict mode drops
that rule, so behavior a name only implies counts as missing evidence.

---

## Architecture

```
cmd/realitycheck/       CLI entry point (cobra) and the MCP server
cmd/realitycheck-eval/  Model eval runner (see eval/README.md)
pkg/realitycheck/       Library API: Check, rendering, schema types
internal/schema/        Canonical data types
internal/mdparse/       Markdown item splitting and classification
internal/spec/          SPEC.md parser
internal/plan/          PLAN.md parser and phase scoping
internal/codeindex/     Code inventory (symbols, tests, manifests) and changed files
internal/cache/         On-disk result cache
internal/findings/      Fingerprints, baseline, run history, the delta, and the --compare merge
internal/profile/       Enforcement profiles
internal/llm/           Providers, prompts, batching, retries, response validation
internal/coverage/      Coverage normalization and placeholders
internal/drift/         Drift severity helpers
internal/verdict/       Scoring and verdict logic
internal/render/        JSON, agent, and Markdown renderers
internal/eval/          Eval corpus, grading, and summaries
```

Supported languages: Go, JavaScript/TypeScript, Python, Rust. Go files are
parsed with `go/parser`. Each Go file is listed with its imports, and each
function, method, and type with its declaration signature
(`func (s *Store) Set(key, value string)`, `type Store struct`) and, for an
exported declaration, the first sentence of its doc comment, capped at 160
characters:

```
  store.go:
    imports: database/sql, net/http
    func (s *Store) Save(conn *sql.DB, w http.ResponseWriter)  // Save writes a note to the database and returns its ID.
```

No function bodies, struct fields, interface methods, or other comments are
sent. `--doc-comments=false` leaves the doc comments out too. Imports are what
the `strict-api` and `data-pipeline` profiles need to see an HTTP client or a
database. A Go file that does not parse, and the other languages, use regex
extraction and list names only.

### Verifying findings against source

RealityCheck never sends source by default, so a CRITICAL finding rests on
names, signatures, and doc comments. `--include-source=cited` adds one model
call after the analysis: it sends the source of the Go declarations that each
CRITICAL drift finding and violation cites (at most 6 KB a declaration and
24 KB in all). A violation stands if the code breaks the requirement in any way,
even differently from the finding's description, and a drift finding stands if
the cited declaration offers the objected-to capability, even as a stub; the
model withdraws a finding only when the source shows it is wrong. Withdrawn
findings are dropped; `meta.findings_verified` and
`meta.findings_withdrawn` count them, and `--verbose` prints each withdrawal's
reason. A finding whose cited code cannot be shown (another language, or a
symbol that is not declared) stays as it is, and if the call fails every
finding stays. A finding is verified only when every declaration it cites can
be shown whole, unambiguously, and from inside the code root; otherwise it
stays unverified. This sends function bodies to the provider, which is why it is
off unless asked for. With it on, the result cache also keys on the content of
every Go file, since a changed body can change the outcome.

### Code inventory

Inside a Git work tree the inventory lists the files `git ls-files` reports as
tracked or untracked-but-not-ignored, so `.gitignore` applies; elsewhere the
directory is walked. These are always left out:

- directories named `.git`, `vendor`, `node_modules`, `__pycache__`, `.build`,
  `dist`, `build`, `testdata`, `fixtures` (fixture trees often hold fake specs,
  plans, and code that look exactly like drift);
- lockfiles (`go.sum`, `package-lock.json`, `Cargo.lock`, …), license files,
  Git and editor dotfiles, images, fonts, archives, and compiled binaries,
  including extensionless binaries detected by content;
- symbolic links.

`--ignore` adds glob patterns. A pattern without `/` matches any directory or
file name (`generated`, `*.pb.go`); a pattern with `/` matches a path from the
code root and everything under it (`internal/gen`, `docs/*.md`).

The inventory is encoded compactly. Symbols and tests are grouped by file (Go
declarations one per line under the file, other names comma-separated). The
file tree lists only the files no other section names, after a line counting
the rest by language (`(80 files listed under Tests or Symbols, not repeated
here: 80 Go)`). A directory with more than 8 Markdown or unclassified files
lists them as counts by extension (`docs/ (14 .md, 2 .txt)`), and `go.mod` is
sent without its `// indirect` requirements. On this repository, with
signatures, imports, and doc comments, that is about 59 KB.

The inventory is capped at 80 KB. Past that, Go doc comments are dropped first
(`meta.inventory_docs_omitted`), then Go symbols are listed by name only
(`meta.inventory_signatures_omitted`). If names still do not fit, each section
keeps as many whole entries as fit its budget: a quarter of the cap each for
the file tree and the tests, an eighth for manifests, a sixteenth for the
config list, and the rest for symbols. A file whose symbols and tests are all
left out is listed in the file tree again. Then `meta.inventory_truncated` is set,
and `meta.inventory_symbols_omitted`, `meta.inventory_tests_omitted`, and
`meta.inventory_files_omitted` say how much was left out. Items implemented
only by omitted code may be reported `NOT_IMPLEMENTED` or `UNCLEAR`; use
`--ignore` to narrow the inventory. Each fallback prints a warning to stderr
and a notice in the inventory itself.

---

## Development

```bash
# Run all tests
go test ./...

# Run with race detector
go test -race ./...

# Run integration tests (uses mock LLM, no API key required)
go test -race -tags=integration ./...

# Build binary
go build ./cmd/realitycheck

# Lint
go vet ./...
golangci-lint run ./...
```

Changes to prompts, the inventory, or model handling should be measured with
the eval (`eval/README.md`) on several models before and after: such changes
have improved one model while regressing another.

---

## Security & Privacy

- No telemetry emitted by default
- Raw code is **never** sent to the LLM by default — only file paths, symbol names, Go declaration signatures and imports, the first sentence of exported Go doc comments (`--doc-comments=false` drops these), and dependency manifest text. `--include-source=cited` is the one exception: it sends the bodies of the Go declarations that CRITICAL findings cite, and only when asked for
- `--compare` sends the same prompt (spec, plan, and inventory) to every compared provider as well
- `--debug` prints the assembled prompt to stderr (no redaction needed since code content is absent)
- `realitycheck mcp` writes only protocol messages to stdout; warnings and `--debug` output go to stderr
- Cached results hold the model's findings (descriptions, evidence paths and symbols), never source; the cache directory is kept `0700` (an existing permissive one is tightened, or caching is disabled) and entries are `0600`
