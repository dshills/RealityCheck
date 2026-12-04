package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/dshills/realitycheck/internal/llm"
	"github.com/dshills/realitycheck/internal/render"
)

// mcpMock answers every call with response, or fails with err.
type mcpMock struct {
	response string
	err      error
}

func (m mcpMock) Complete(context.Context, string, string, int, float64) (string, error) {
	return m.response, m.err
}

const mcpDriftResponse = `{
  "coverage": {
    "spec": [{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]},{"id":"SPEC-002","status":"IMPLEMENTED","evidence":[]}],
    "plan": [{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]
  },
  "drift": [
    {"id":"DRIFT-001","severity":"CRITICAL","description":"Unauthorized write endpoint","evidence":[{"path":"store.go","symbol":"Set","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"Remove Set"}
  ],
  "violations": []
}`

// connectMCP starts the server with the run flags' defaults (offline, the
// mock model) and a cache and history in a temporary directory, and
// returns a connected client session.
func connectMCP(t *testing.T, mock mcpMock, edit func(*checkFlags)) *mcp.ClientSession {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	orig := llm.NewProvider
	llm.NewProvider = func(string, string) (llm.Provider, error) { return mock, nil }
	t.Cleanup(func() { llm.NewProvider = orig })

	var f checkFlags
	registerRunFlags(&cobra.Command{}, &f)
	f.model, f.offline = "mock", true
	if edit != nil {
		edit(&f)
	}
	srv, err := newMCPServer(f)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = append(text, tc.Text)
		}
	}
	return strings.Join(text, "\n"), res.IsError
}

func TestMCP_ListTools(t *testing.T) {
	cs := connectMCP(t, mcpMock{}, nil)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Description == "" || tool.InputSchema == nil {
			t.Errorf("%s lacks a description or input schema", tool.Name)
		}
	}
	slices.Sort(names)
	if strings.Join(names, " ") != "baseline_add check" {
		t.Errorf("tools %q", names)
	}
}

func TestMCP_CheckThenAcceptTheFinding(t *testing.T) {
	cs := connectMCP(t, mcpMock{response: mcpDriftResponse}, nil)
	root := "../../testdata/drift"
	args := map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "code_root": root, "baseline": "none"}

	out, isErr := callTool(t, cs, "check", args)
	if isErr {
		t.Fatalf("check failed: %s", out)
	}
	var a render.AgentReport
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatalf("the default format is the agent report: %v\n%s", err, out)
	}
	if a.Summary.Verdict != "VIOLATION" || len(a.Drift) != 1 || a.Drift[0].Fingerprint == "" || a.Delta == nil {
		t.Fatalf("agent report: %+v", a)
	}

	// The run was remembered, so its finding can be accepted.
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	out, isErr = callTool(t, cs, "baseline_add", map[string]any{"code_root": root, "all": true, "reason": "authorized", "baseline": baseline})
	if isErr || !strings.Contains(out, "accepted drift "+a.Drift[0].Fingerprint) || !strings.Contains(out, "1 accepted findings in "+baseline) {
		t.Fatalf("baseline_add: %s", out)
	}
	args["baseline"] = baseline
	args["format"] = "json"
	out, isErr = callTool(t, cs, "check", args)
	if isErr {
		t.Fatalf("check failed: %s", out)
	}
	var full struct {
		Summary struct{ Verdict string } `json:"summary"`
		Drift   []json.RawMessage        `json:"drift"`
		Meta    struct {
			FindingsBaselined int  `json:"findings_baselined"`
			Cached            bool `json:"cached"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(out), &full); err != nil {
		t.Fatalf("json format: %v", err)
	}
	if full.Summary.Verdict != "ALIGNED" || len(full.Drift) != 0 || full.Meta.FindingsBaselined != 1 || !full.Meta.Cached {
		t.Errorf("after accepting: %+v", full)
	}
}

func TestMCP_CheckWithText(t *testing.T) {
	cs := connectMCP(t, mcpMock{response: `{"coverage":{"spec":[{"id":"SPEC-001","status":"IMPLEMENTED","evidence":[]}],"plan":[{"id":"PLAN-001","status":"IMPLEMENTED","evidence":[]}]},"drift":[],"violations":[]}`}, nil)
	out, isErr := callTool(t, cs, "check", map[string]any{
		"spec_text": "## Requirements\n\n- The store must support Get.\n",
		"plan_text": "## Phase 1\n\n1. Implement Get.\n",
		"code_root": t.TempDir(),
		"format":    "md",
	})
	if isErr || !strings.Contains(out, "**Verdict:** ALIGNED") {
		t.Errorf("check with text: %s", out)
	}
}

func TestMCP_Errors(t *testing.T) {
	cs := connectMCP(t, mcpMock{err: errors.New("boom")}, nil)
	root := "../../testdata/drift"
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"check", map[string]any{"plan": root + "/PLAN.md"}, "give spec or spec_text"},
		{"check", map[string]any{"spec": root + "/SPEC.md", "spec_text": "x", "plan": root + "/PLAN.md"}, "give spec or spec_text"},
		{"check", map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "format": "xml"}, `format "xml" is not valid`},
		{"check", map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "since": "HEAD", "changed_only": true}, "cannot be combined"},
		{"check", map[string]any{"spec": root + "/nope.md", "plan": root + "/PLAN.md", "code_root": root}, "input error"},
		{"check", map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "code_root": root, "compare": []string{"nope:x"}}, "input error"},
		{"check", map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "code_root": root, "baseline": "none"}, "provider error"},
		{"baseline_add", map[string]any{"code_root": root}, "give fingerprints or all"},
		{"baseline_add", map[string]any{"code_root": t.TempDir(), "all": true}, "no remembered check"},
	} {
		out, isErr := callTool(t, cs, tc.tool, tc.args)
		if !isErr || !strings.Contains(out, tc.want) {
			t.Errorf("%s %v: error %v, %q; want %q", tc.tool, tc.args, isErr, out, tc.want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".realitycheck-baseline.json")); err == nil {
		t.Error("a failed baseline_add wrote the default baseline into testdata")
	}
}

func TestMCP_InvalidRunFlags(t *testing.T) {
	for _, edit := range []func(*checkFlags){
		func(f *checkFlags) { f.provider = "nope" },
		func(f *checkFlags) { f.includeSource = "all" },
		func(f *checkFlags) { f.concurrency = 0 },
		func(f *checkFlags) { f.compare = []string{"anthropic:mock"} },
	} {
		var f checkFlags
		registerRunFlags(&cobra.Command{}, &f)
		f.model = "mock"
		edit(&f)
		var ee *exitError
		if _, err := newMCPServer(f); !errors.As(err, &ee) || ee.code != exitCodeBadInput {
			t.Errorf("err %v, want exit 3", err)
		}
	}
}

func TestMCP_ConcurrentBaselineAddsKeepBoth(t *testing.T) {
	two := strings.Replace(mcpDriftResponse, `"drift": [`, `"drift": [
    {"id":"DRIFT-002","severity":"WARN","description":"Unauthorized delete","evidence":[{"path":"store.go","symbol":"Delete","confidence":"HIGH"}],"why_unjustified":"x","impact":"y","recommendation":"z"},`, 1)
	cs := connectMCP(t, mcpMock{response: two}, nil)
	root := "../../testdata/drift"
	out, isErr := callTool(t, cs, "check", map[string]any{"spec": root + "/SPEC.md", "plan": root + "/PLAN.md", "code_root": root, "baseline": "none"})
	var a render.AgentReport
	if isErr || json.Unmarshal([]byte(out), &a) != nil || len(a.Drift) != 2 {
		t.Fatalf("check: %s", out)
	}
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	var wg sync.WaitGroup
	for _, d := range a.Drift {
		wg.Go(func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "baseline_add",
				Arguments: map[string]any{"code_root": root, "fingerprints": []string{d.Fingerprint}, "baseline": baseline}})
			if err != nil || res.IsError {
				t.Errorf("baseline_add %s: %v %+v", d.Fingerprint, err, res)
			}
		})
	}
	wg.Wait()
	data, err := os.ReadFile(baseline)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range a.Drift {
		if !strings.Contains(string(data), d.Fingerprint) {
			t.Errorf("baseline lacks %s:\n%s", d.Fingerprint, data)
		}
	}
}

func TestMCP_IsASubcommandWithTheRunFlags(t *testing.T) {
	cmd, _, err := newRootCmd().Find([]string{"mcp"})
	if err != nil || cmd.Name() != "mcp" {
		t.Fatalf("mcp: %v", err)
	}
	for _, name := range []string{"provider", "model", "max-tokens", "timeout", "compare", "coverage-batch", "no-cache", "offline"} {
		if cmd.Flags().Lookup(name) == nil {
			t.Errorf("mcp lacks --%s", name)
		}
	}
	if cmd.Flags().Lookup("spec") != nil {
		t.Error("the spec is given per call, not as a flag")
	}
}
