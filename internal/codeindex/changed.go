package codeindex

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// ChangedFiles lists the files under root that differ from the git ref:
// committed since it, staged, unstaged, or untracked (but not ignored).
// Deleted files are left out, since no code in them can be cited. Paths
// are relative to root, like the inventory's. ref "HEAD" gives the
// uncommitted changes only.
func ChangedFiles(root, ref string) ([]string, error) {
	if strings.HasPrefix(ref, "-") || strings.TrimSpace(ref) == "" {
		return nil, fmt.Errorf("codeindex: invalid git ref %q", ref)
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("codeindex: resolve %s: %w", root, err)
	}
	if err := exec.Command("git", "-C", root, "rev-parse", "--is-inside-work-tree").Run(); err != nil {
		return nil, fmt.Errorf("codeindex: %s is not inside a git work tree", root)
	}
	if _, err := gitOutput(root, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return nil, fmt.Errorf("codeindex: unknown git ref %q", ref)
	}
	// Against the working tree: commits since ref plus staged and unstaged
	// changes. --relative limits the diff to root and makes paths relative
	// to it.
	diff, err := gitOutput(root, "diff", "-z", "--name-only", "--relative", "--diff-filter=d", ref, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := gitOutput(root, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var paths []string
	for p := range strings.SplitSeq(diff+untracked, "\x00") {
		if p != "" {
			paths = append(paths, filepath.FromSlash(p))
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), nil
}

// gitOutput runs git in root and returns its stdout, or an error carrying
// git's stderr.
func gitOutput(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && stderr.Len() > 0 {
			return "", fmt.Errorf("codeindex: git %s: %s", args[0], strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("codeindex: git %s: %w", args[0], err)
	}
	return string(out), nil
}

// InInventory returns the paths that the index lists as a file, manifest,
// or config file, in their original order.
func (idx Index) InInventory(paths []string) []string {
	known := make(map[string]bool, len(idx.Files)+len(idx.DependencyManifests)+len(idx.ConfigFiles))
	for _, f := range idx.Files {
		known[f.Path] = true
	}
	for _, m := range idx.DependencyManifests {
		known[m.Path] = true
	}
	for _, c := range idx.ConfigFiles {
		known[c] = true
	}
	var out []string
	for _, p := range paths {
		if known[p] {
			out = append(out, p)
		}
	}
	return out
}
