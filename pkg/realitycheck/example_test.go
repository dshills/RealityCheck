package realitycheck_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/dshills/realitycheck/pkg/realitycheck"
)

// Check a code root against its spec and plan and print the compact agent
// report. (Not run: it calls a model.)
func ExampleCheck() {
	ctx := context.Background()
	opts := realitycheck.DefaultCheckOptions()
	opts.SpecPath, opts.PlanPath, opts.CodeRoot = "specs/SPEC.md", "specs/PLAN.md", "."
	opts.Provider, opts.Model = "openrouter", "anthropic/claude-sonnet-5.5"
	res, err := realitycheck.Check(ctx, opts)
	if err != nil {
		var e *realitycheck.Error // e.Kind: input, provider, model_output, internal
		if errors.As(err, &e) {
			fmt.Println(e.Kind, e.Err)
		}
		return
	}
	out, _ := realitycheck.RenderReport(res.Report, "agent")
	fmt.Println(string(out))
}
