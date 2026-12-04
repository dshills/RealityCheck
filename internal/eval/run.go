package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dshills/realitycheck/internal/spec"
	"github.com/dshills/realitycheck/pkg/realitycheck"
)

// Config describes an eval run.
type Config struct {
	Cases     []Case
	Provider  string
	Models    []string
	Runs      int
	Parallel  int
	Timeout   time.Duration // per check attempt; 0 for none
	MaxTokens int
	// IncludeSource is passed to CheckOptions.IncludeSource ("cited" or "").
	IncludeSource string
	// CoverageBatch and CoverageModel are passed to CheckOptions; zero
	// values keep the defaults.
	CoverageBatch int
	CoverageModel string
	// Compare is passed to CheckOptions.Compare.
	Compare []string
	OutDir  string
	Log     io.Writer
	// Check runs one check; nil means realitycheck.Check. Tests replace it.
	Check func(context.Context, realitycheck.CheckOptions) (*realitycheck.CheckResult, error)
}

// Result is one check of one case variant by one model.
type Result struct {
	Model   string  `json:"model"`
	Case    string  `json:"case"`
	Seeded  bool    `json:"seeded"`
	Run     int     `json:"run"`
	Error   string  `json:"error,omitempty"`
	Grade   *Grade  `json:"grade,omitempty"`
	Seconds float64 `json:"seconds"`
	// Usage as the report gives it; CostUSD is nil when unknown.
	Calls        int      `json:"calls,omitempty"`
	InputTokens  int64    `json:"input_tokens,omitempty"`
	OutputTokens int64    `json:"output_tokens,omitempty"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	// CacheReadTokens is the part of InputTokens served from the
	// provider's prompt cache.
	CacheReadTokens  int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
}

func variantName(seeded bool) string {
	if seeded {
		return "seeded"
	}
	return "clean"
}

// safeName turns a model ID into a directory name, readable and unique:
// "openai/gpt-6.1-sol" becomes "openai_gpt-6.1-sol-<hash>", so IDs that
// read alike ("a/b", "a_b") never share a directory.
func safeName(model string) string {
	sum := sha256.Sum256([]byte(model))
	return strings.NewReplacer("/", "_", ":", "_", " ", "_").Replace(model) + "-" + hex.EncodeToString(sum[:4])
}

type job struct {
	model  string
	c      Case
	seeded bool
	run    int
	dir    string
	items  []spec.Item
}

// Run checks every case, clean and seeded, Runs times with each model, and
// writes cases/, reports/, and results.jsonl under OutDir. A failed check
// is recorded in its Result, not returned as an error.
func Run(ctx context.Context, cfg Config) ([]Result, error) {
	if cfg.Check == nil {
		cfg.Check = realitycheck.Check
	}
	if cfg.Log == nil {
		cfg.Log = io.Discard
	}
	cfg.Parallel = max(cfg.Parallel, 1)
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return nil, err
	}

	var jobs []job
	for _, c := range cfg.Cases {
		for _, seeded := range []bool{false, true} {
			dir := filepath.Join(cfg.OutDir, "cases", c.ID+"-"+variantName(seeded))
			if err := c.Materialize(dir, seeded); err != nil {
				return nil, err
			}
			items, err := requirementIDs(filepath.Join(dir, "SPEC.md"))
			if err != nil {
				return nil, fmt.Errorf("eval: %s: %w", c.ID, err)
			}
			for _, model := range cfg.Models {
				for run := 1; run <= cfg.Runs; run++ {
					jobs = append(jobs, job{model, c, seeded, run, dir, items})
				}
			}
		}
	}

	resultsFile, err := os.Create(filepath.Join(cfg.OutDir, "results.jsonl"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = resultsFile.Close() }() // closed explicitly below; this covers early returns

	var (
		mu         sync.Mutex
		results    []Result
		done       int
		persistErr error // first failure to save a result or report
		wg         sync.WaitGroup
		queue      = make(chan job)
	)
	for range cfg.Parallel {
		wg.Go(func() {
			for j := range queue {
				r, saveErr := runOne(ctx, cfg, j)
				line, err := json.Marshal(r)
				mu.Lock()
				results = append(results, r)
				if err == nil {
					_, err = resultsFile.Write(append(line, '\n'))
				}
				if persistErr == nil {
					persistErr = errors.Join(saveErr, err)
				}
				done++
				status := "ok"
				if r.Error != "" {
					status = "FAILED: " + firstLine(r.Error)
				} else if r.Grade != nil {
					status = fmt.Sprintf("%s score=%d", r.Grade.Verdict, r.Grade.Score)
				}
				_, _ = fmt.Fprintf(cfg.Log, "[%d/%d] %s %s-%s #%d %.0fs %s\n", done, len(jobs), r.Model, r.Case, variantName(r.Seeded), r.Run, r.Seconds, status)
				mu.Unlock()
			}
		})
	}
dispatch:
	for _, j := range jobs {
		if ctx.Err() != nil {
			break
		}
		select {
		case queue <- j:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(queue)
	wg.Wait()
	if err := resultsFile.Close(); err != nil && persistErr == nil {
		persistErr = err
	}
	if persistErr != nil {
		return results, fmt.Errorf("eval: saving results: %w", persistErr)
	}
	return results, ctx.Err()
}

// runOne runs and grades one check. The error reports a failure to save
// the report, not a failed check, which is recorded in the Result.
func runOne(ctx context.Context, cfg Config, j job) (Result, error) {
	r := Result{Model: j.model, Case: j.c.ID, Seeded: j.seeded, Run: j.run}
	opts := realitycheck.DefaultCheckOptions()
	opts.SpecPath = filepath.Join(j.dir, "SPEC.md")
	opts.PlanPath = filepath.Join(j.dir, "PLAN.md")
	opts.CodeRoot = filepath.Join(j.dir, "code")
	opts.Provider = cfg.Provider
	opts.Model = j.model
	if cfg.MaxTokens > 0 {
		opts.MaxTokens = cfg.MaxTokens
	}
	opts.IncludeSource = cfg.IncludeSource
	if cfg.CoverageBatch != 0 {
		opts.CoverageBatch = cfg.CoverageBatch
	}
	opts.CoverageModel = cfg.CoverageModel
	opts.Compare = cfg.Compare
	opts.Timeout = cfg.Timeout // per attempt below; 0 for none
	start := time.Now()
	res, err := cfg.Check(ctx, opts)
	// OpenRouter refuses a request whose worst-case cost would exceed the
	// account's in-flight budget; that is the account's state, not the
	// model's, so wait for other requests to settle and try again.
	// Seconds then times only the last attempt: it measures the model, and
	// the waits measure the account.
	for attempt := 1; err != nil && budgetExhausted(err) && attempt <= budgetRetries; attempt++ {
		select {
		case <-time.After(budgetWait):
		case <-ctx.Done():
			r.Seconds = time.Since(start).Seconds()
			r.Error = ctx.Err().Error()
			return r, nil
		}
		start = time.Now()
		res, err = cfg.Check(ctx, opts)
	}
	r.Seconds = time.Since(start).Seconds()
	if err != nil {
		r.Error = err.Error()
		return r, nil
	}
	report := res.Report
	if u := report.Meta.Usage; u != nil {
		r.Calls, r.InputTokens, r.OutputTokens, r.CostUSD = u.Calls, u.InputTokens, u.OutputTokens, u.CostUSD
		r.CacheReadTokens, r.CacheWriteTokens = u.CacheReadTokens, u.CacheWriteTokens
	}
	g := GradeReport(j.c, j.seeded, report, j.items)
	r.Grade = &g
	path := filepath.Join(cfg.OutDir, "reports", safeName(j.model), fmt.Sprintf("%s-%s-%d.json", j.c.ID, variantName(j.seeded), j.run))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return r, err
	}
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return r, err
	}
	return r, os.WriteFile(path, b, 0o644)
}

// budgetRetries and budgetWait bound the retries of a request OpenRouter
// refused for its in-flight budget.
var (
	budgetRetries = 5
	budgetWait    = 60 * time.Second
)

func budgetExhausted(err error) bool {
	return strings.Contains(err.Error(), "in_flight_budget_exhausted")
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// ReadResults loads a results.jsonl file.
func ReadResults(path string) ([]Result, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out []Result
	for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var r Result
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("eval: %s line %d: %w", path, i+1, err)
		}
		out = append(out, r)
	}
	return out, nil
}
