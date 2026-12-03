package codeindex

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo makes a repository in a temp dir and returns it with a git helper.
func gitRepo(t *testing.T) (string, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	return dir, run
}

func TestChangedFiles(t *testing.T) {
	dir, git := gitRepo(t)
	writeTree(t, dir, map[string]string{
		".gitignore":    "*.log\n",
		"old.go":        "package x\n",
		"kept.go":       "package x\n",
		"gone.go":       "package x\n",
		"sub/inner.go":  "package sub\n",
		"sub/stable.go": "package sub\n",
	})
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	base := git("rev-parse", "HEAD")

	writeTree(t, dir, map[string]string{"old.go": "package x\n\nfunc Old() {}\n"})
	git("commit", "-q", "-am", "committed change")

	writeTree(t, dir, map[string]string{
		"kept.go":      "package x\n\nfunc K() {}\n", // unstaged
		"staged.go":    "package x\n",                // staged new file
		"untracked.go": "package x\n",                // untracked
		"debug.log":    "ignored\n",                  // ignored
		"sub/inner.go": "package sub\n\nfunc I() {}\n",
	})
	git("add", "staged.go")
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil { // deleted
		t.Fatal(err)
	}

	got, err := ChangedFiles(dir, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"kept.go", "staged.go", filepath.Join("sub", "inner.go"), "untracked.go"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("since HEAD = %v, want %v", got, want)
	}

	// Since an older commit, committed changes count too.
	got, err = ChangedFiles(dir, base)
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"kept.go", "old.go", "staged.go", filepath.Join("sub", "inner.go"), "untracked.go"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("since base = %v, want %v", got, want)
	}

	// A subdirectory root sees only its own changes, relative to itself.
	got, err = ChangedFiles(filepath.Join(dir, "sub"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[inner.go]" {
		t.Errorf("sub since HEAD = %v", got)
	}
}

func TestChangedFiles_Errors(t *testing.T) {
	dir, git := gitRepo(t)
	writeTree(t, dir, map[string]string{"a.go": "package a\n"})
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	for ref, want := range map[string]string{
		"no-such-ref":        "unknown git ref",
		"--output=/tmp/pwn":  "invalid git ref",
		"":                   "invalid git ref",
		"HEAD~5":             "unknown git ref",
	} {
		if _, err := ChangedFiles(dir, ref); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ref %q: err = %v, want %q", ref, err, want)
		}
	}
	if _, err := ChangedFiles(t.TempDir(), "HEAD"); err == nil || !strings.Contains(err.Error(), "not inside a git work tree") {
		t.Errorf("non-repo: err = %v", err)
	}
}

func TestInInventory(t *testing.T) {
	idx := Index{
		Files:               []FileEntry{{Path: "a.go"}},
		DependencyManifests: []ManifestEntry{{Path: "go.mod"}},
		ConfigFiles:         []string{"ci.yml"},
	}
	got := idx.InInventory([]string{"testdata/x.go", "a.go", "ci.yml", "go.mod", "ignored.bin"})
	if fmt.Sprint(got) != "[a.go ci.yml go.mod]" {
		t.Errorf("InInventory = %v", got)
	}
}
