package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dshills/realitycheck/internal/cache"
	"github.com/dshills/realitycheck/internal/findings"
)

// baselineFlags locate the baseline file: --baseline, or the default file
// in --code-root.
type baselineFlags struct {
	codeRoot string
	path     string
}

func (b *baselineFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&b.codeRoot, "code-root", "", "root of the checked code (default: cwd)")
	cmd.Flags().StringVar(&b.path, "baseline", "", "baseline file (default: "+findings.DefaultBaselineName+" in the code root)")
}

func (b *baselineFlags) resolve() (root, path string, err error) {
	root = b.codeRoot
	if root == "" {
		if root, err = os.Getwd(); err != nil {
			return "", "", &exitError{exitCodeBadInput, fmt.Sprintf("error: cannot determine cwd: %v", err)}
		}
	}
	path = b.path
	if path == "" {
		path = filepath.Join(root, findings.DefaultBaselineName)
	}
	return absPath(root), path, nil
}

// load reads the baseline. A missing default file is an empty baseline; a
// missing --baseline file is too when create is set (add makes it), and
// otherwise an error, so a mistyped path is not shown as empty.
func (b *baselineFlags) load(create bool) (root, path string, bl *findings.Baseline, err error) {
	if root, path, err = b.resolve(); err != nil {
		return "", "", nil, err
	}
	if bl, err = findings.LoadBaseline(path, create || b.path == ""); err != nil {
		return "", "", nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: %v", err)}
	}
	return root, path, bl, nil
}

func saveBaseline(bl *findings.Baseline, path string) error {
	if err := bl.Save(path); err != nil {
		return &exitError{exitCodeGeneral, fmt.Sprintf("error: write baseline: %v", err)}
	}
	return nil
}

// newBaselineCmd manages the baseline of accepted findings that check
// leaves out of its report and score.
func newBaselineCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "baseline",
		Short: "Accept findings so later checks leave them out",
		Long: `A baseline lists accepted drift findings and violations. check leaves out
any later finding of the same kind that cites one of an accepted finding's
code locations, so it no longer counts against the score or fails a gate.
The file (` + findings.DefaultBaselineName + ` in the code root) is meant
to be committed.

Findings are added by the fingerprint a check reports for them; the last
check of each spec and plan over the code root is remembered for this.`,
	}
	cmd.AddCommand(newBaselineAddCmd(), newBaselineRemoveCmd(), newBaselineShowCmd())
	return cmd
}

func newBaselineAddCmd() *cobra.Command {
	var bf baselineFlags
	var reason string
	var all bool
	cmd := &cobra.Command{
		Use:   "add <fingerprint>...",
		Short: "Accept findings from the last check, by fingerprint",
		RunE: func(cmd *cobra.Command, args []string) error {
			if all == (len(args) > 0) {
				return &exitError{exitCodeBadInput, "error: give fingerprints or --all, not both or neither"}
			}
			root, path, bl, err := bf.load(true)
			if err != nil {
				return err
			}
			lines, err := acceptFindings(bl, root, args, all, reason)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, l := range lines {
				_, _ = fmt.Fprintln(out, l)
			}
			if err := saveBaseline(bl, path); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "%d accepted findings in %s\n", len(bl.Accepted), path)
			return err
		},
	}
	bf.register(cmd)
	cmd.Flags().StringVar(&reason, "reason", "", "why the findings are accepted, kept in the baseline")
	cmd.Flags().BoolVar(&all, "all", false, "accept every finding of the most recent check of the code root")
	return cmd
}

// acceptFindings adds to bl the findings of the remembered checks of root
// with the given fingerprints, or with all, every finding of the most
// recent check, and returns a line for each finding.
func acceptFindings(bl *findings.Baseline, root string, fingerprints []string, all bool, reason string) ([]string, error) {
	dir, err := cache.DefaultDir()
	if err != nil {
		return nil, &exitError{exitCodeGeneral, fmt.Sprintf("error: %v", err)}
	}
	runs := findings.OpenHistory(filepath.Join(dir, "history")).ForRoot(root)
	if len(runs) == 0 {
		return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: no remembered check of %s; run realitycheck check first", root)}
	}
	var items []findings.Item
	if all {
		items = runs[0].Items()
	} else {
		runItems := make([][]findings.Item, len(runs))
		for i := range runs {
			runItems[i] = runs[i].Items()
		}
		for _, fp := range fingerprints {
			found, err := lookup(runItems, fp)
			if err != nil {
				return nil, &exitError{exitCodeBadInput, fmt.Sprintf("error: %v in the last checks of %s", err, root)}
			}
			items = append(items, found...)
		}
	}
	var lines []string
	for _, it := range items {
		if it.Fingerprint == "" {
			lines = append(lines, fmt.Sprintf("skipped %s %s: it cites no file", it.Kind, it.ID))
			continue
		}
		verb := "updated"
		if bl.Add(it, reason) {
			verb = "accepted"
		}
		lines = append(lines, fmt.Sprintf("%s %s %s: %s", verb, it.Kind, it.Fingerprint, it.Description))
	}
	return lines, nil
}

// lookup finds a fingerprint in the remembered runs, newest first, and
// returns every finding of the first run that has it: a model may report
// one issue as both drift and a violation, which then share a fingerprint.
// A prefix of at least 6 digits is enough when it is unique in that run;
// one matching several fingerprints is an error, not a reason to look in
// an older run.
func lookup(runs [][]findings.Item, fp string) ([]findings.Item, error) {
	fp = strings.ToLower(fp)
	for _, run := range runs {
		items := slices.Clone(run)
		var matched []string
		for _, it := range items {
			if it.Fingerprint == "" || slices.Contains(matched, it.Fingerprint) {
				continue
			}
			if it.Fingerprint == fp || (len(fp) >= 6 && strings.HasPrefix(it.Fingerprint, fp)) {
				matched = append(matched, it.Fingerprint)
			}
		}
		if slices.Contains(matched, fp) {
			matched = []string{fp}
		}
		switch len(matched) {
		case 0:
			continue
		case 1:
			return slices.DeleteFunc(items, func(it findings.Item) bool { return it.Fingerprint != matched[0] }), nil
		default:
			return nil, fmt.Errorf("%s matches %d findings (%s); give more digits", fp, len(matched), strings.Join(matched, ", "))
		}
	}
	return nil, fmt.Errorf("no finding with fingerprint %s", fp)
}

func newBaselineRemoveCmd() *cobra.Command {
	var bf baselineFlags
	cmd := &cobra.Command{
		Use:   "remove <fingerprint>...",
		Short: "Stop accepting findings",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, path, bl, err := bf.load(false)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, fp := range args {
				if bl.Remove(strings.ToLower(fp)) == 0 {
					return &exitError{exitCodeBadInput, fmt.Sprintf("error: %s is not in %s", fp, path)}
				}
				_, _ = fmt.Fprintf(out, "removed %s\n", fp)
			}
			if err := saveBaseline(bl, path); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "%d accepted findings in %s\n", len(bl.Accepted), path)
			return err
		},
	}
	bf.register(cmd)
	return cmd
}

func newBaselineShowCmd() *cobra.Command {
	var bf baselineFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "List accepted findings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, path, bl, err := bf.load(false)
			if err != nil {
				return err
			}
			if asJSON {
				data, err := json.MarshalIndent(bl, "", "  ")
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s\n", data)
				return err
			}
			return showBaseline(cmd.OutOrStdout(), path, bl)
		},
	}
	bf.register(cmd)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the baseline as JSON")
	return cmd
}

func showBaseline(w io.Writer, path string, bl *findings.Baseline) error {
	if _, err := fmt.Fprintf(w, "%s: %d accepted findings\n", path, len(bl.Accepted)); err != nil {
		return err
	}
	for _, a := range bl.Accepted {
		if _, err := fmt.Fprintf(w, "\n%s  %s  %s\n  at %s\n", a.Fingerprint, a.Kind, a.Description, strings.Join(a.Locations, ", ")); err != nil {
			return err
		}
		if a.Reason != "" {
			if _, err := fmt.Fprintf(w, "  reason: %s\n", a.Reason); err != nil {
				return err
			}
		}
	}
	return nil
}
