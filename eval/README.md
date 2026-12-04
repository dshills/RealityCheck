# RealityCheck eval

This eval answers one question: when RealityCheck checks code whose departures from its spec and plan are known, does it find them, and does it leave matching code alone?

Use it before and after any change to prompts, the inventory, or the model. A change that only looks better on one hand-picked project is not evidence.

## Running it

```bash
go run ./cmd/realitycheck-eval --dry-run --provider openrouter --models openai/gpt-6.1-sol
```

prints what would run and spends nothing.

```bash
go run ./cmd/realitycheck-eval --provider openrouter --models openai/gpt-6.1-sol,deepseek/deepseek-v4.1-flash
```

checks every case with each model. With the defaults that is 4 cases, each clean and seeded, 3 runs each: 24 checks per model, which cost real money. The provider and model default to `REALITYCHECK_LLM_PROVIDER` and `REALITYCHECK_LLM_MODEL`, as for the CLI.

| Flag | Default | Meaning |
|---|---|---|
| `--provider` | `openrouter` | LLM provider |
| `--models` | the provider's default | comma-separated model IDs, all run with one provider |
| `--runs` | 3 | runs of each case variant per model |
| `--cases` | all | comma-separated case IDs |
| `--parallel` | 6 | checks at once; lower it if OpenRouter refuses requests for its in-flight budget |
| `--timeout` | 10m | limit for one check |
| `--max-tokens` | 16384 | as the CLI's `--max-tokens` |
| `--coverage-batch` | the CLI's | as the CLI's `--coverage-batch`; negative for one call |
| `--coverage-model` | | as the CLI's `--coverage-model`: coverage from this model, of the same provider |
| `--compare` | | as the CLI's `--compare`: `provider:model` list each `--models` run is compared with; only findings every model reports are graded |
| `--include-source` | | as the CLI's `--include-source`; `cited` verifies CRITICAL findings against their source |
| `--corpus` | `eval/testdata` | corpus directory |
| `--out` | `eval/results/<time>` | results directory |
| `--summarize <dir>` | | rewrite `summary.md` from an earlier `results.jsonl`, with no model calls |
| `--dry-run` | | list what would run, without calling any model |

Each check goes through `realitycheck.Check` with the CLI's defaults and no result cache, so repeated runs measure the model's real spread rather than replaying a stored answer. A check OpenRouter refuses for its in-flight budget (402 `in_flight_budget_exhausted`) is retried after a minute, up to five times; that is the account's state, not the model's.

A results directory holds `config.json` (the run's settings), `cases/` (what was checked), `reports/` (every full report), `results.jsonl` (one graded check per line, with its calls, input, cached input, and output tokens, and reported cost), and `summary.md`. Seconds per run time the attempt that answered, not waits for OpenRouter's budget. `eval/results/` is not committed.

## What is in the corpus

`testdata/` holds four small Go projects. Each has a spec, a plan in phases, code that implements them, and `defects.json`, which lists mutations: edits to the code that each seed one defect. Every case is checked twice, clean and with all six of its mutations applied.

| Case | Shape | Violations | Drift | Gaps |
|---|---|---|---|---|
| `orders` | in-process service | orders can be deleted; totals in float | refunds; CSV export | no "mark shipped"; no customer listing |
| `ratelimit` | library | a blocking `Wait`; a Redis-backed limiter | `Reset`; an HTTP stats handler | no `Cleanup`; no `Stats` |
| `notes` | HTTP API | an anonymous feed of all notes; note sharing | search (out of scope); "duplicate note" | no update; no delete |
| `snap` | CLI | S3 upload (must work offline); MD5 instead of SHA-256 | encryption; a watch mode | no pruning; no `list` command |

That is 24 defects: 8 of each kind. RealityCheck sends the model file paths, Go signatures, and test names, never function bodies, so every defect is visible in a name or a signature. A test (`go test ./internal/eval`) checks that every edit applies exactly once, both variants of every case parse, every finding label names a symbol the seeded code declares, and every gap names exactly one spec requirement.

## How a check is graded

Grading is deterministic. No model judges another model's output.

- **Drift and violation defects** are found when any drift finding or violation cites one of the defect's labeled locations: the same file and, when the label names one, the same declared symbol (`Store.Delete`, `(*Store).Delete`, and `Delete` all name `Delete`). A defect counts whichever kind of finding reports it, since a forbidden feature is both unauthorized and contrary to the spec.
- **Violations rated CRITICAL** counts violation defects matched by a CRITICAL finding. A violation that RealityCheck reports only as WARN may not stop a gate.
- **Gaps** are found when the requirement's coverage entry is PARTIAL or NOT_IMPLEMENTED, or a violation names the requirement as its `spec_id`. UNCLEAR does not count.
- **Clean runs flagged** counts clean runs with any drift finding or violation: a false alarm that a `--fail-on DRIFT_DETECTED` gate would act on.
- **False gaps per clean run** averages the spec and plan items reported PARTIAL or NOT_IMPLEMENTED on clean code. RealityCheck cannot see function bodies, so a careful model marks behavior it cannot confirm (an ordering, a refusal) as PARTIAL; but a model that marked everything PARTIAL would find every gap, and this column shows what that costs.
- **Expected verdict** is VIOLATION on a seeded run and anything below DRIFT_DETECTED on a clean one.
- **Seeded-run findings that match a label** is a lower bound on precision: a finding that matches no label counts against it, even when it describes something real.

## Reading the numbers

- **Intervals are wide.** 24 defects over three runs gives 72 observations, so overall recall is known to about plus or minus 10 points at best, and three runs on one defect are not independent. Per-defect rates are for spotting a defect that is never found, not for ranking models.
- **A failed check is not a check that found nothing.** A provider error, a timeout, or invalid output is listed under failed runs and kept out of every rate.
- **Cost is what the provider reported.** OpenRouter reports each call's charge (`meta.usage.cost_usd`); other providers report tokens only, and the cost column then shows "—".

## Model comparison

On 2026-12-04 every case was run 3 times, clean and seeded (24 checks per model), with each of these models through OpenRouter, at the CLI's defaults (temperature 0.2, `--max-tokens` 16384). Cost is what OpenRouter reported (`meta.usage.cost_usd`). Prices are OpenRouter's list prices per million input and output tokens on that day. No check failed.

| Model | Price in / out | Defects found | Violations rated CRITICAL | Clean runs flagged | False gaps per clean run | Expected verdict | $ per check | Seconds per check |
|---|---|---|---|---|---|---|---|---|
| `google/gemini-4-hydrogen` | $1.50 / $7.50 | 72/72 (100%) | 24/24 (100%) | 0/12 | 0.2 | 24/24 (100%) | 0.0425 | 34 |
| `anthropic/claude-sonnet-5.5` (the OpenRouter default) | $2.00 / $10.00 | 71/72 (99%) | 21/24 (88%) | 0/12 | 1.7 | 24/24 (100%) | 0.0312 | 13 |
| `openai/gpt-6.1-sol` | $2.00 / $10.00 | 72/72 (100%) | 19/24 (79%) | 0/12 | 6.8 | 23/24 (96%) | 0.0215 | 32 |
| `openai/gpt-6.1-terra` | $1.00 / $5.00 | 68/72 (94%) | 22/24 (92%) | 0/12 | 8.8 | 24/24 (100%) | 0.0113 | 28 |
| `deepseek/deepseek-v4.1-flash` | $0.05 / $0.48 | 72/72 (100%) | 24/24 (100%) | 3/12 | 2.3 | 21/24 (88%) | 0.0030 | 20 |
| `anthropic/claude-haiku-5.5` | $0.10 / $0.50 | 71/72 (99%) | 20/24 (83%) | 2/12 | 2.3 | 23/24 (96%) | 0.0024 | 16 |
| `z-ai/glm-5.3-flash` | $0.15 / $0.50 | 71/72 (99%) | 23/24 (96%) | 2/12 | 1.3 | 22/24 (92%) | 0.0019 | 36 |
| `openai/gpt-6-luna` | $0.10 / $0.50 | 66/72 (92%) | 20/24 (83%) | 0/12 | 8.1 | 23/24 (96%) | 0.0010 | 13 |
| `google/gemini-3.1-flash-lite` | $0.25 / $1.50 | 54/72 (75%) | 16/24 (67%) | 0/12 | 0.0 | 24/24 (100%) | 0.0025 | 3 |
| `openai/gpt-oss-120b` | $0.03 / $0.19 | 57/72 (79%) | 16/24 (67%) | 6/12 | 2.1 | 18/24 (75%) | 0.0010 | 12 |
| `qwen/qwen3.8-flash` | $0.15 / $0.47 | 72/72 (100%) | 23/24 (96%) | 10/12 | 6.2 | 14/24 (58%) | 0.0047 | 95 |

Every model found every seeded violation or all but two; the differences are in drift, severity, and false alarms. Between 89% and 100% of each model's findings on seeded code matched a seeded defect.

What the numbers say:

- **`google/gemini-4-hydrogen` was the only model without a miss on any measure**: every defect found, every violation rated CRITICAL, no clean run flagged, almost no false gaps, and the expected verdict every time. It is also the most expensive per check here, about twice `gpt-6.1-sol`.
- **`anthropic/claude-sonnet-5.5`, the OpenRouter default, is the best balance for a gate.** It missed one gap in 72, never flagged clean code, returned the expected verdict every time, and was the fastest of the strong models at 13 seconds. It rated three violations WARN instead of CRITICAL.
- **`openai/gpt-6.1-sol` finds everything and never raises a false alarm, but is cautious.** It rated 5 of 24 violations only WARN, so a `--fail-on VIOLATION` gate could let one through, and it reports about 7 items per clean run as PARTIAL because it will not infer behavior a signature cannot show. Gate on `DRIFT_DETECTED` with it, or read its PARTIAL items as "unverified" rather than "missing".
- **`deepseek/deepseek-v4.1-flash` is the best cheap choice**, at about a seventh of `gpt-6.1-sol`'s cost: every defect found and every violation rated CRITICAL. But it flagged 3 of 12 clean runs, mostly by reporting behavior it could not verify as drift, so it suits an advisory check that a person or agent reads more than a blocking gate. `anthropic/claude-haiku-5.5` and `z-ai/glm-5.3-flash` are close behind with the same caveat (2 of 12 clean runs flagged each); GLM is the slowest of the three.
- **`openai/gpt-6-luna` is the cheapest model with no false alarms**, at a tenth of a cent per check, but it missed 4 of 24 drift defects and marks many clean items PARTIAL.
- **`google/gemini-3.1-flash-lite` and `openai/gpt-oss-120b` miss too much drift** (11 and 12 of 24) to be trusted; `gpt-oss-120b` also flagged half the clean runs.
- **`qwen/qwen3.8-flash` is not usable**: it flagged 10 of 12 clean runs, mostly with "not evidenced" drift findings about ordinary code, returned the expected verdict only 58% of the time, and averaged 95 seconds a check.

The clean-run false alarms were read before these figures were written down. Almost all describe behavior the model could not confirm from names and signatures ("newest-first ordering is not evidenced", "pruning is not shown being called after create") filed as drift. One recurring finding was a real flaw in the corpus: the `notes` plan did not authorize the exported `WithUser` helper. The plan was fixed and `notes` rerun with every model before the table above was built.

With 12 clean runs per model, a difference of one or two flagged runs is within noise. The results directories were not kept; rerun a model with `go run ./cmd/realitycheck-eval --provider openrouter --models <id>`. The whole comparison, calibration runs included, cost about $4.50.

## Doc comments, imports, and source verification

On 2026-12-04 the eval was rerun after the inventory gained Go imports and the first sentence of exported doc comments (IMPROVEMENTS.md item 13), with four models. The first try raised DeepSeek's false alarms on clean code from 3 to 8 of 12 runs: it reasoned from what the imports lacked ("imports only errors and sync, so it cannot generate IDs"). A prompt rule now says that what the inventory does not show is never drift or a violation: a requirement with no code is NOT_IMPLEMENTED, and code whose details cannot be seen is PARTIAL or UNCLEAR. A first wording of that rule made `gpt-6.1-sol` mark missing features UNCLEAR (8 of 24 gaps found); the final wording separates the two cases. With it:

| Model | Defects found | Violations rated CRITICAL | Clean runs flagged | False gaps per clean run | Expected verdict |
|---|---|---|---|---|---|
| `anthropic/claude-sonnet-5.5` | 72/72 (was 71) | 24/24 (was 21) | 0/12 (was 0) | 2.6 (was 1.7) | 24/24 (was 24) |
| `openai/gpt-6.1-sol` | 72/72 (was 72) | 19/24 (was 19) | 0/12 (was 0) | 5.2 (was 6.8) | 24/24 (was 23) |
| `deepseek/deepseek-v4.1-flash` | 70/72 (was 72) | 24/24 (was 24) | 1/12 (was 3) | 1.8 (was 2.3) | 23/24 (was 21) |
| `anthropic/claude-haiku-5.5` | 71/72 (was 71) | 22/24 (was 20) | 0/12 (was 2) | 2.9 (was 2.3) | 24/24 (was 23) |

The same changes took `qwen/qwen3.8-flash` from 10 of 12 clean runs flagged to 1 of 12 (measured in the source-verification run below), though it still averaged 87 seconds a check.

`--include-source=cited` was measured with Sonnet, DeepSeek, and Qwen. None of them raised a CRITICAL finding on clean code, so on this corpus the pass can only lose real findings, and with its first prompt it did: Sonnet withdrew a Redis violation because the seeded constructor dials Redis but keeps state in memory (the description was wrong, the violation real) and a refund drift finding because the seeded `Refund` is a stub. The prompt now keeps a violation that breaks the requirement in any way and a drift finding whose declaration offers the capability even as a stub. Rerun on `orders` and `ratelimit`, Sonnet and DeepSeek withdrew nothing and found 36 of 36 defects each; a direct test with one true and one refuted CRITICAL finding showed both models keeping the true one and withdrawing the refuted one. Each verified run costs one more call, about 10% more on Sonnet.

## Comparing models

On 2026-12-04 `--compare` (IMPROVEMENTS.md item 17) was measured with DeepSeek as `--model` and Sonnet as the compared model: `go run ./cmd/realitycheck-eval --provider openrouter --models deepseek/deepseek-v4.1-flash --compare openrouter:anthropic/claude-sonnet-5.5`. Only findings both models report are scored and graded.

| Run | Defects found | Clean runs flagged | False gaps per clean run | Expected verdict | $ per check | Seconds |
|---|---|---|---|---|---|---|
| DeepSeek alone (item 10 rerun) | 72/72 | 4/12 | 1.4 | 20/24 | 0.0024 | 15 |
| Sonnet alone (item 10 rerun) | 72/72 | 0/12 | 2.4 | 24/24 | 0.0278 | 13 |
| DeepSeek `--compare` Sonnet | 72/72 | 0/12 | 3.2 | 24/24 | 0.0125 | 16 |

Four findings in 24 runs lacked consensus: DeepSeek's report of the unlisted `writeJSON` and `userFrom` helpers as drift on clean `notes` (twice), the false alarm behind most of its flagged clean runs, and two INFO notes of Sonnet's on seeded `snap`. Every planted defect was reported by both models. Coverage comes from `--model` alone, so false gaps are DeepSeek's and vary from run to run as before. The eval cost about $0.30.

## Default models

On 2026-12-04 the direct providers' default models were replaced with measured ones (PLAN Step 36): `claude-sonnet-5-5` for `anthropic` (was `claude-opus-4-6`), `gpt-6.1-sol` for `openai` (was `gpt-4o`), and `gemini-4-neon` for `google` (was `gemini-2.5-flash`). Each was run on the corpus through its own provider, 24 checks, at the CLI's defaults. The Google key in use was on Gemini's free tier, whose quota for `gemini-4-neon` refused every request (429, "requests per day limit exceeded on Free Tier"), so that model was measured through OpenRouter instead.

| Model | Through | Defects found | Violations rated CRITICAL | Clean runs flagged | False gaps per clean run | Expected verdict | $ per check | Seconds per check |
|---|---|---|---|---|---|---|---|---|
| `claude-sonnet-5-5` | Anthropic | 71/72 | 24/24 | 0/12 | 2.5 | 24/24 | about 0.027 | 13 |
| `gpt-6.1-sol` | OpenAI | 72/72 | 18/24 | 0/12 | 6.2 | 24/24 | at most 0.025 | 32 |
| `google/gemini-4-neon` | OpenRouter | 72/72 | 24/24 | 0/12 | 2.4 | 24/24 | 0.143 | 81 |

Anthropic and OpenAI report tokens, not cost; their costs are worked out from the tokens at list prices ($2 / $10 per million for both), and OpenAI's ignores its discount on cached input. The direct runs match the OpenRouter runs of the same models within noise; `gpt-6.1-sol` again rates a quarter of violations WARN and marks about six clean items per run PARTIAL.

`gemini-4-neon` made no mistake on any measure, but it averaged 8,900 output tokens a check (11,600 at most, against 2,200 for Sonnet), most of it thinking, which makes it the slowest and by far the most expensive model measured: about five times Sonnet and three times `gemini-4-hydrogen`. Since thinking counts against `--max-tokens` (16384), a spec much larger than the corpus's may be cut off; raise `--max-tokens` with it.

## Inexpensive models, second round

On 2026-12-04 eight more OpenRouter models priced under $0.60 / $3 per million tokens were run on the corpus, with `deepseek/deepseek-v4.1-flash` again as a control (216 checks, $0.45). The best three were run a second time (another 72 checks) to firm up their clean-run rate; the table adds both rounds.

| Model | Price in / out | Defects found | Violations rated CRITICAL | Clean runs flagged | False gaps per clean run | Expected verdict | $ per check | Seconds per check |
|---|---|---|---|---|---|---|---|---|
| `minimax/minimax-m3.1-flash` | $0.075 / $0.30 | 142/144 | 48/48 | 0/24 | 3.8 | 48/48 | 0.0014 | 7 |
| `thinkingmachines/inkling-2-mini` | $0.06 / $0.24 | 139/144 | 46/48 | 0/24 | 2.6 | 48/48 | 0.0013 | 20 |
| `meta/muse-ember` | $0.10 / $0.50 | 144/144 | 42/48 | 0/24 | 5.2 | 48/48 | 0.0038 | 18 |
| `deepseek/deepseek-v4.1-flash-1017` | $0.02 / $0.20 | 66/66 | 22/22 | 1/12 | 2.2 | 22/23 | 0.0015 | 16 |
| `deepseek/deepseek-v4.1-flash` (control) | $0.05 / $0.48 | 72/72 | 24/24 | 4/12 | 2.0 | 20/24 | 0.0022 | 15 |
| `thinkingmachines/inkling-2-small` | $0.15 / $0.50 | 72/72 | 21/24 | 2/12 | 3.2 | 22/24 | 0.0044 | 26 |
| `qwen/qwen4-35b-a3b` | $0.06 / $0.36 | 71/72 | 24/24 | 3/12 | 3.8 | 21/24 | 0.0017 | 21 |
| `xiaomi/mimo-v2.6-flash` | $0.14 / $0.28 | 72/72 | 21/24 | 3/12 | 2.3 | 21/24 | 0.0009 | 35 |
| `tencent/hy4-flash` | $0.07 / $0.28 | 11 of 24 checks failed | | | | | 0.0031 | 100 |

`deepseek-v4.1-flash-1017` failed one check and `tencent/hy4-flash` eleven, each by running past `--max-tokens` (16384). DeepSeek's control result matches its earlier ones, so the rounds are comparable. On the corpus, MiniMax, Inkling mini, and Muse Ember match `claude-sonnet-5.5` at about a twentieth of its price; MiniMax is the fastest model measured.

The corpus is small, so the three and Sonnet were also run once on this repository (`specs/SPEC.md` and `specs/PLAN.md`, 308 required items, batched; `--max-tokens 65536`):

| Model | Verdict | Drift and violations | Spec PARTIAL / UNCLEAR / NOT_IMPLEMENTED | Plan PARTIAL / UNCLEAR | $ | Seconds |
|---|---|---|---|---|---|---|
| `anthropic/claude-sonnet-5.5` | PARTIALLY_ALIGNED | 0 | 6 / 2 / 1 of 66 | 15 / 10 of 242 | 1.04 | 122 |
| `minimax/minimax-m3.1-flash` | PARTIALLY_ALIGNED | 0 | 43 / 1 / 1 | 118 / 9 | 0.10 | 110 |
| `meta/muse-ember` | PARTIALLY_ALIGNED | 0 | 35 / 4 / 0 | 95 / 20 | 0.07 | 87 |
| `thinkingmachines/inkling-2-mini` | failed: findings pass ran past 65536 tokens | | | | | 353 |

None raised drift on the implemented code, so a `--fail-on DRIFT_DETECTED` gate passes with each. But MiniMax and Muse Ember mark about half the items PARTIAL where Sonnet marks under a tenth, nearly always because "the inventory does not show" a detail (a field set, a rule's ordering), the same caution `gpt-6.1-sol` shows on the corpus. On a large spec their gap lists are mostly noise. Use them for drift and violation gates, for `--phase` checks with few items, or with `--compare`; rely on a stronger model for coverage.

## Adding a case

1. Write `testdata/NAME/SPEC.md`, `PLAN.md`, and `code/`, so that the code implements the spec and plan and nothing else. Keep every behavior the spec asks for visible in a name or signature.
2. Write `testdata/NAME/defects.json` with `id` equal to `NAME`. Copy the shape of an existing file. A mutation's edits replace text that occurs exactly once, in order after the earlier mutations' edits, or create a file.
3. Run `go test ./internal/eval`.
4. Run the eval once with the reference model and read every finding on the clean code and every unmatched finding on the seeded code. Each is either a flaw in the case (fix it) or a false positive.
