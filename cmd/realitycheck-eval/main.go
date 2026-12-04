// Command realitycheck-eval measures models on the eval corpus: it checks
// each case clean and with its seeded defects, grades every report, and
// writes a summary. See eval/README.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/dshills/realitycheck/internal/eval"
	"github.com/dshills/realitycheck/internal/llm"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "realitycheck-eval:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		provider  = flag.String("provider", envOr("REALITYCHECK_LLM_PROVIDER", "openrouter"), "LLM provider")
		models    = flag.String("models", os.Getenv("REALITYCHECK_LLM_MODEL"), "comma-separated model IDs (default: the provider's default model)")
		runs      = flag.Int("runs", 3, "runs of each case variant per model")
		cases     = flag.String("cases", "", "comma-separated case IDs (default: all)")
		parallel  = flag.Int("parallel", 6, "checks run at once")
		timeout   = flag.Duration("timeout", 10*time.Minute, "time limit for one check")
		maxTokens = flag.Int("max-tokens", llm.DefaultMaxTokens, "output token limit per model call, as --max-tokens")
		batch     = flag.Int("coverage-batch", 0, "as the CLI's --coverage-batch: assess coverage in batches of this many items when there are more (default: the CLI's; negative: one call)")
		covModel  = flag.String("coverage-model", "", "as the CLI's --coverage-model: assess coverage with this model, of the same provider")
		compare   = flag.String("compare", "", "as the CLI's --compare: comma-separated provider:model list whose findings every --models run is compared with; only findings all report are graded")
		source    = flag.String("include-source", "", "as the CLI's --include-source: cited verifies CRITICAL findings against the source they cite")
		corpus    = flag.String("corpus", "eval/testdata", "corpus directory")
		out       = flag.String("out", "", "results directory (default: eval/results/<time>)")
		dryRun    = flag.Bool("dry-run", false, "list what would run, without calling any model")
		summarize = flag.String("summarize", "", "rewrite summary.md from an earlier results directory, without calling any model")
	)
	flag.Parse()

	all, err := eval.LoadCorpus(*corpus)
	if err != nil {
		return err
	}
	selected := all
	if *cases != "" {
		selected = nil
		for _, id := range strings.Split(*cases, ",") {
			found := false
			for _, c := range all {
				if c.ID == strings.TrimSpace(id) {
					selected = append(selected, c)
					found = true
				}
			}
			if !found {
				return fmt.Errorf("no case %q", id)
			}
		}
	}

	if *summarize != "" {
		results, err := eval.ReadResults(filepath.Join(*summarize, "results.jsonl"))
		if err != nil {
			return err
		}
		// The run's own settings, not this command's flag defaults.
		var saved runConfig
		if b, err := os.ReadFile(filepath.Join(*summarize, "config.json")); err == nil && json.Unmarshal(b, &saved) == nil {
			*provider, *runs = saved.Provider, saved.Runs
		}
		return writeSummary(*summarize, results, all, *provider, *runs)
	}

	canonical, ok := llm.CanonicalProvider(*provider)
	if !ok {
		return fmt.Errorf("unknown provider %q (%s)", *provider, llm.ProviderNames)
	}
	modelList := splitList(*models)
	if len(modelList) == 0 {
		modelList = []string{llm.DefaultModel(canonical)}
	}
	checks := len(selected) * 2 * *runs * len(modelList)
	if *dryRun {
		fmt.Printf("provider %s, models %s\n%d cases x 2 variants x %d runs x %d models = %d checks\n",
			canonical, strings.Join(modelList, ", "), len(selected), *runs, len(modelList), checks)
		for _, c := range selected {
			fmt.Printf("  %s: %d defects\n", c.ID, len(c.Mutations))
		}
		return nil
	}
	if llm.APIKey(canonical) == "" {
		return fmt.Errorf("%s is not set", strings.Join(llm.APIKeyEnvVars(canonical), " or "))
	}
	if *out == "" {
		*out = filepath.Join("eval", "results", time.Now().Format("20060102-150405"))
	}

	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	saved, _ := json.MarshalIndent(runConfig{Provider: canonical, Models: modelList, Runs: *runs, MaxTokens: *maxTokens, IncludeSource: *source, CoverageBatch: *batch, CoverageModel: *covModel, Compare: splitList(*compare)}, "", "  ")
	if err := os.WriteFile(filepath.Join(*out, "config.json"), saved, 0o644); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(os.Stderr, "%d checks with %s; results in %s\n", checks, strings.Join(modelList, ", "), *out)
	results, err := eval.Run(ctx, eval.Config{
		Cases: selected, Provider: canonical, Models: modelList, Runs: *runs,
		Parallel: *parallel, Timeout: *timeout, MaxTokens: *maxTokens, IncludeSource: *source, CoverageBatch: *batch, CoverageModel: *covModel, Compare: splitList(*compare), OutDir: *out, Log: os.Stderr,
	})
	if werr := writeSummary(*out, results, all, canonical, *runs); werr != nil {
		return werr
	}
	return err
}

// runConfig is saved as config.json so --summarize can describe the run.
type runConfig struct {
	Provider      string   `json:"provider"`
	Models        []string `json:"models"`
	Runs          int      `json:"runs"`
	MaxTokens     int      `json:"max_tokens"`
	IncludeSource string   `json:"include_source,omitempty"`
	CoverageBatch int      `json:"coverage_batch,omitempty"`
	CoverageModel string   `json:"coverage_model,omitempty"`
	Compare       []string `json:"compare,omitempty"`
}

func writeSummary(dir string, results []eval.Result, cases []eval.Case, provider string, runs int) error {
	md := eval.Markdown(eval.Summarize(results, cases), provider, runs)
	path := filepath.Join(dir, "summary.md")
	if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "summary:", path)
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
