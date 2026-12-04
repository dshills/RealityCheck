package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/findings"
	"github.com/dshills/realitycheck/internal/llm"
	"github.com/dshills/realitycheck/pkg/realitycheck"
)

// newMCPCmd serves check and baseline add as MCP tools over stdio, so an
// agent harness can call RealityCheck as a tool instead of running the CLI
// and reading its output file. The run flags (and their environment
// variables) set the defaults of every call.
func newMCPCmd() *cobra.Command {
	var f checkFlags
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve check and baseline add as MCP tools over stdio",
		Long: `mcp runs a Model Context Protocol server on stdin and stdout with two tools:
check, which checks code against its spec and plan and returns the report
(the compact agent format by default), and baseline_add, which accepts
findings of the last check by fingerprint. The flags below set the model and
run options of every call, as for check; the spec, plan, code root, and scope
are given per call. Results are cached and runs remembered as by check.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			applyEnvDefaults(cmd, &f)
			s, err := newMCPServer(f)
			if err != nil {
				return err
			}
			return s.Run(cmd.Context(), &mcp.StdioTransport{})
		},
	}
	registerRunFlags(cmd, &f)
	return cmd
}

// mcpServer holds the defaults every tool call starts from.
type mcpServer struct {
	defaults   checkFlags
	cacheDir   string // empty: no result cache
	historyDir string // empty: no run history
	// baselineMu serializes baseline_add's read-modify-write, since tool
	// calls may run concurrently.
	baselineMu sync.Mutex
}

// newMCPServer validates the run flags as check does and builds the
// server. A cache directory that cannot be used is a warning, as for check.
func newMCPServer(f checkFlags) (*mcp.Server, error) {
	provider, ok := llm.CanonicalProvider(f.provider)
	if !ok {
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --provider value %q is not valid (%s)", f.provider, llm.ProviderNames)}
	}
	f.provider = provider
	if f.model == "" {
		f.model = llm.DefaultModel(f.provider)
	}
	switch strings.ToLower(f.includeSource) {
	case "", "none":
		f.includeSource = "none"
	case "cited":
		f.includeSource = "cited"
	default:
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --include-source value %q is not valid (none or cited)", f.includeSource)}
	}
	switch {
	case f.timeout < 0:
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --timeout must not be negative, got %s", f.timeout)}
	case f.coverageBatch < 0:
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --coverage-batch must not be negative, got %d", f.coverageBatch)}
	case f.concurrency < 1:
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --concurrency must be at least 1, got %d", f.concurrency)}
	}
	if _, err := llm.ParseCompare(f.compare, f.provider, f.model); err != nil {
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: --%v", err)}
	}
	ms := &mcpServer{defaults: f}
	if dir, err := cache.DefaultDir(); err == nil {
		ms.historyDir = filepath.Join(dir, "history")
		if !f.noCache {
			if _, err := cache.Open(dir); err != nil {
				fmt.Fprintf(os.Stderr, "warning: %v; results will not be cached\n", err)
			} else {
				ms.cacheDir = dir
			}
		}
	} else {
		fmt.Fprintf(os.Stderr, "warning: %v; results will not be cached or remembered\n", err)
	}

	srv := mcp.NewServer(&mcp.Implementation{Name: "realitycheck", Version: version}, nil)
	openWorld, notDestructive := true, false
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "check",
		Title: "Check code against its spec and plan",
		Description: "Check whether the code under code_root implements SPEC and PLAN, and only that: gaps " +
			"(required items not implemented), drift (code the spec and plan do not authorize), and violations " +
			"(code that contradicts the spec). Returns the report, by default the compact agent format: summary " +
			"(verdict ALIGNED, PARTIALLY_ALIGNED, DRIFT_DETECTED, or VIOLATION, score, counts), warnings, gaps, " +
			"drift, violations, and next_actions to work through. Calls an LLM; a large spec can take minutes. " +
			"Results for unchanged input are cached.",
		// Not read-only: it writes the result cache and run history, and sends
		// the code inventory to the model provider.
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &openWorld},
	}, ms.check)
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "baseline_add",
		Title: "Accept findings in the baseline",
		Description: "Accept drift findings and violations reported by the last check of code_root, by fingerprint " +
			"(or all of them), so later checks leave them out of the report and score. Writes the baseline file, " +
			findings.DefaultBaselineName + " in the code root by default, which is meant to be committed. Use it only " +
			"for findings that are intended, such as authorized maintenance code, and give the reason.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &notDestructive, IdempotentHint: true},
	}, ms.baselineAdd)
	return srv, nil
}

// mcpCheckArgs are the check tool's arguments.
type mcpCheckArgs struct {
	Spec        string   `json:"spec,omitempty" jsonschema:"path to the spec (SPEC.md), absolute or relative to the server's working directory; give this or spec_text"`
	SpecText    string   `json:"spec_text,omitempty" jsonschema:"the spec's Markdown text, instead of spec"`
	Plan        string   `json:"plan,omitempty" jsonschema:"path to the plan (PLAN.md), absolute or relative to the server's working directory; give this or plan_text"`
	PlanText    string   `json:"plan_text,omitempty" jsonschema:"the plan's Markdown text, instead of plan"`
	CodeRoot    string   `json:"code_root,omitempty" jsonschema:"root of the code to check (default: the server's working directory)"`
	Phase       string   `json:"phase,omitempty" jsonschema:"check one plan phase, by number or name: only its steps need coverage"`
	Since       string   `json:"since,omitempty" jsonschema:"report drift and violations only for files changed since this git ref"`
	ChangedOnly bool     `json:"changed_only,omitempty" jsonschema:"like since HEAD: only uncommitted changes"`
	Strict      bool     `json:"strict,omitempty" jsonschema:"strict mode: escalate drift and treat unclear coverage as NOT_IMPLEMENTED"`
	Compare     []string `json:"compare,omitempty" jsonschema:"also ask these models (provider:model) for drift and violations; only findings every model reports are scored"`
	Format      string   `json:"format,omitempty" jsonschema:"agent (default, compact), json (the full report), or md"`
	Baseline    string   `json:"baseline,omitempty" jsonschema:"file of accepted findings (default: the code root's .realitycheck-baseline.json when present); none for none"`
}

func (s *mcpServer) check(ctx context.Context, _ *mcp.CallToolRequest, in mcpCheckArgs) (*mcp.CallToolResult, any, error) {
	opts, format, err := s.checkOptions(in)
	if err != nil {
		return nil, nil, err
	}
	res, err := realitycheck.Check(ctx, opts)
	if err != nil {
		var ae *realitycheck.Error
		if errors.As(err, &ae) {
			return nil, nil, fmt.Errorf("%s error: %w", ae.Kind, ae.Err)
		}
		return nil, nil, err
	}
	out, err := realitycheck.RenderReport(res.Report, format)
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(out)}}}, nil, nil
}

// checkOptions builds a call's CheckOptions: the server's defaults, then
// the call's arguments. Like check, it reads the code root's default
// baseline when there is one, caches results, and remembers the run.
func (s *mcpServer) checkOptions(in mcpCheckArgs) (realitycheck.CheckOptions, string, error) {
	d := s.defaults
	opts := realitycheck.DefaultCheckOptions()
	format := strings.ToLower(in.Format)
	switch format {
	case "":
		format = "agent"
	case "agent", "json", "md":
	default:
		return opts, "", fmt.Errorf("format %q is not valid (agent, json, or md)", in.Format)
	}
	if (in.Spec == "") == (in.SpecText == "") {
		return opts, "", errors.New("give spec or spec_text, not both or neither")
	}
	if (in.Plan == "") == (in.PlanText == "") {
		return opts, "", errors.New("give plan or plan_text, not both or neither")
	}
	opts.SpecPath, opts.SpecText = in.Spec, in.SpecText
	opts.PlanPath, opts.PlanText = in.Plan, in.PlanText
	opts.CodeRoot = in.CodeRoot
	if opts.CodeRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return opts, "", fmt.Errorf("cannot determine the working directory: %w", err)
		}
		opts.CodeRoot = cwd
	}
	opts.Phase, opts.Since = in.Phase, in.Since
	if in.ChangedOnly {
		if in.Since != "" {
			return opts, "", errors.New("changed_only and since cannot be combined (changed_only means since HEAD)")
		}
		opts.Since = "HEAD"
	}
	switch in.Baseline {
	case "none":
	case "":
		path := filepath.Join(opts.CodeRoot, findings.DefaultBaselineName)
		if _, err := os.Stat(path); err == nil {
			opts.BaselinePath = path
		}
	default:
		opts.BaselinePath = in.Baseline
	}
	opts.Compare = d.compare
	if in.Compare != nil {
		opts.Compare = in.Compare
	}
	opts.Strict = d.strict || in.Strict

	opts.Provider, opts.Model = d.provider, d.model
	opts.ProfileName = d.profileName
	opts.Temperature, opts.MaxTokens, opts.Timeout = d.temperature, d.maxTokens, d.timeout
	opts.DisableStructuredOutput = !d.structuredOutput
	opts.DisablePromptCache = !d.promptCache
	opts.AllItems = d.allItems
	opts.IgnorePatterns = d.ignore
	opts.ExcludeTests, opts.ExcludeDocComments = !d.includeTests, !d.docComments
	opts.IncludeSource = d.includeSource
	opts.CoverageBatch = d.coverageBatch
	if opts.CoverageBatch == 0 {
		opts.CoverageBatch = -1 // the flag's 0 is one call; the library's is the default
	}
	opts.Concurrency, opts.CoverageModel = d.concurrency, d.coverageModel
	opts.Offline, opts.Debug = d.offline, d.debug
	opts.CacheDir, opts.HistoryDir = s.cacheDir, s.historyDir
	return opts, format, nil
}

// mcpBaselineArgs are the baseline_add tool's arguments.
type mcpBaselineArgs struct {
	CodeRoot     string   `json:"code_root,omitempty" jsonschema:"root of the checked code (default: the server's working directory)"`
	Fingerprints []string `json:"fingerprints,omitempty" jsonschema:"fingerprints of findings from the last check (6 or more leading hex digits are enough); give these or all"`
	All          bool     `json:"all,omitempty" jsonschema:"accept every finding of the most recent check of the code root"`
	Reason       string   `json:"reason,omitempty" jsonschema:"why the findings are accepted, kept in the baseline"`
	Baseline     string   `json:"baseline,omitempty" jsonschema:"baseline file (default: .realitycheck-baseline.json in the code root)"`
}

func (s *mcpServer) baselineAdd(_ context.Context, _ *mcp.CallToolRequest, in mcpBaselineArgs) (*mcp.CallToolResult, any, error) {
	if in.All == (len(in.Fingerprints) > 0) {
		return nil, nil, errors.New("give fingerprints or all, not both or neither")
	}
	s.baselineMu.Lock()
	defer s.baselineMu.Unlock()
	bf := baselineFlags{codeRoot: in.CodeRoot, path: in.Baseline}
	root, path, bl, err := bf.load(true)
	if err != nil {
		return nil, nil, toolError(err)
	}
	lines, err := acceptFindings(bl, root, in.Fingerprints, in.All, in.Reason)
	if err != nil {
		return nil, nil, toolError(err)
	}
	if err := saveBaseline(bl, path); err != nil {
		return nil, nil, toolError(err)
	}
	lines = append(lines, fmt.Sprintf("%d accepted findings in %s", len(bl.Accepted), path))
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Join(lines, "\n")}}}, nil, nil
}

// toolError drops the CLI's "error: " prefix from an exitError message.
func toolError(err error) error {
	var ee *exitError
	if errors.As(err, &ee) {
		return errors.New(strings.TrimPrefix(ee.msg, "error: "))
	}
	return err
}
