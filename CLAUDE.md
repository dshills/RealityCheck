# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project State

RealityCheck is implemented and in use. `specs/SPEC.md` is the contract and `specs/PLAN.md` the step-by-step plan (Steps 1–35); every behavior change updates both. `IMPROVEMENTS.md` records the improvement items, each with a "Status: done." note and its measurements. `README.md` documents users' view, `WORKFLOW.md` agent integration, and `eval/README.md` the model eval.

## What RealityCheck Does

A Go CLI tool (plus library and MCP server) that verifies whether a code implementation faithfully realizes the declared intent of a system as expressed in `SPEC.md` (contractual obligations) and `PLAN.md` (declared execution steps). It answers: *"Did the code do what we said we would do, and only that?"*

**Three failure modes:**
- **Drift** — code exists without authorization in spec/plan
- **Violation** — code contradicts declared constraints
- **Gaps** — required behavior is missing

RealityCheck sits in a pipeline: `SpecCritic → PlanCritic → CODE → RealityCheck → Prism`

## Architecture

```
cmd/realitycheck/       # CLI (check, baseline, cache) and `realitycheck mcp`, the MCP server
cmd/realitycheck-eval/  # Model eval runner
pkg/realitycheck/       # Library API: Check(ctx, CheckOptions), rendering, schema aliases
internal/mdparse/       # Markdown item splitting and requirement classification
internal/spec/, plan/   # SPEC.md / PLAN.md parsing (line-numbered); plan phase scoping
internal/codeindex/     # Code inventory: files, Go signatures/imports/doc summaries, tests, manifests; no bodies
internal/llm/           # Providers (anthropic, openai, openrouter, google), prompts, batching, retries, validation, --compare
internal/findings/      # Fingerprints, baseline, run history/delta, cross-model merge
internal/cache/         # On-disk result cache
internal/coverage/      # Coverage normalization and placeholders
internal/verdict/       # Scoring and verdict (local, deterministic)
internal/render/        # json, agent, and md output
internal/schema/        # Report types
internal/profile/       # Enforcement profiles
internal/eval/          # Eval corpus, grading, summaries (corpus in eval/testdata)
```

The CLI's `runCheck` (cmd/realitycheck/main.go) and the library's `Check` (pkg/realitycheck) are separate pipelines over the same internal packages; `realitycheck mcp` uses the library. A new check option goes into both, plus the MCP tool if callers should set it per call.

## CLI Interface

```
realitycheck check [path] --spec <file> --plan <file> [flags]
realitycheck baseline add|remove|show
realitycheck cache show|clear
realitycheck mcp [run flags]
```

Key flags: `--format json|agent|md`, `--fail-on <verdict>`, `--strict`, `--profile`, `--provider`/`--model`, `--phase`, `--since`/`--changed-only`, `--compare provider:model,...`, `--coverage-batch`, `--include-source=cited`, `--baseline`, `--no-cache`, `--timeout`, `--debug`. Run flags also read `REALITYCHECK_*` environment variables.

**Exit codes:** `0` = acceptable, `2` = `--fail-on` threshold met, `3` = input error, `4` = LLM/provider error or timeout, `5` = invalid model output

## Code Quality

After writing or modifying code, run `prism review staged` before committing.
If findings are severity high, fix them before proceeding.
For security-sensitive changes, use compare mode:
  prism review staged --compare openai:gpt-5.2,gemini:gemini-3-flash-preview

Exclude the eval corpus from reviews: `--exclude 'eval/testdata/**'`.

## Build, Test, Lint

```bash
go build ./cmd/realitycheck
go test -race ./...
go test -race -tags=integration ./...   # end-to-end CLI runs against a mock provider
go test ./internal/coverage/...         # one package
golangci-lint run ./...
```

Tests never call a real provider: they replace `llm.NewProvider` or serve scripted HTTP responses. Changes to prompts, the inventory, or model handling are measured with the eval (`go run ./cmd/realitycheck-eval`, see eval/README.md) on three or four models; such changes have helped one model and regressed another.

## Key Design Contracts

**Scoring** (deterministic, no LLM involvement):
- Start at 100; subtract 20 per CRITICAL, 7 per WARN, 2 per INFO; clamp at 0
- Only scored findings count: with `--compare`, findings not every model reports are listed but not scored

**Verdicts:** `ALIGNED` → `PARTIALLY_ALIGNED` → `DRIFT_DETECTED` → `VIOLATION`
- Any CRITICAL → verdict ≥ `VIOLATION`

**LLM interaction:**
- Prompt: system rules and profile, SPEC.md and PLAN.md items with IDs and line numbers, scope, then the code inventory (stable prefix first, for prompt caching)
- Output: JSON conforming to the schema (native structured output where supported); one repair attempt on invalid output; coverage the model skipped gets one follow-up call, then placeholders and `meta.coverage_complete: false`
- More than 40 required items: one findings call plus concurrent coverage batches (SPEC §30)
- References, meta, score, and verdict are computed locally; evidence paths and symbols are checked against the code index and downgraded to LOW when they do not hold
- Transient failures are retried under one policy (3 attempts, Retry-After / X-RateLimit-Reset honored); `--timeout` bounds the run

**Strict mode** (`--strict`): no inferred mappings, unclear coverage → `NOT_IMPLEMENTED`, drift severity escalates

**Security:** no telemetry; no source code in prompts (only paths, symbols, Go signatures, imports, doc summaries, manifests) unless `--include-source=cited`; no raw code logged unless `--debug`; the cache holds findings, never source

## Testing Requirements (from spec)

- **Unit tests:** coverage classification, drift detection rules, strict vs non-strict behavior, scoring and verdict logic
- **Golden tests:** known-aligned repo, known-drift scenario, known spec violation
- **Integration test:** mock LLM provider, end-to-end CLI run
