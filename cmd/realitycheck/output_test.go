//go:build unix

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWriteOutput(t *testing.T) {
	dir := t.TempDir()
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// New and existing regular files are written atomically.
	file := filepath.Join(dir, "report.json")
	for _, content := range []string{"first", "second"} {
		if err := writeOutput(file, []byte(content)); err != nil || read(file) != content {
			t.Fatalf("regular file: %v, %q", err, read(file))
		}
	}

	// A symbolic link keeps pointing at its target, which gets the report.
	link := filepath.Join(dir, "latest.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(link, []byte("via link")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 || read(file) != "via link" {
		t.Errorf("the link must survive and its target get the report: %v %v %q", fi.Mode(), err, read(file))
	}

	// A dangling link (here with a relative target) gets its target
	// created; the link is not replaced by a file.
	dangling := filepath.Join(dir, "next.json")
	if err := os.Symlink("reports/next.json", dangling); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "reports"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeOutput(dangling, []byte("created")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(dangling); err != nil || fi.Mode()&os.ModeSymlink == 0 || read(filepath.Join(dir, "reports", "next.json")) != "created" {
		t.Errorf("a dangling link must survive and its target be created: %v %v", fi.Mode(), err)
	}

	// A relative target is resolved by the filesystem, not lexically: through
	// alias -> real/sub, alias/latest -> ../report.json is real/report.json.
	if err := os.MkdirAll(filepath.Join(dir, "real", "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "sub"), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../report.json", filepath.Join(dir, "real", "sub", "latest")); err != nil {
		t.Fatal(err)
	}
	before := read(file)
	if err := writeOutput(filepath.Join(dir, "alias", "latest"), []byte("through alias")); err != nil {
		t.Fatal(err)
	}
	if read(filepath.Join(dir, "real", "report.json")) != "through alias" || read(file) != before {
		t.Errorf("wrote %s instead of real/report.json", file)
	}

	// A device is written directly, not replaced.
	if err := writeOutput(os.DevNull, []byte("discarded")); err != nil {
		t.Errorf("--out %s: %v", os.DevNull, err)
	}
	if fi, err := os.Stat(os.DevNull); err != nil || fi.Mode().IsRegular() {
		t.Fatalf("%s was replaced: %v %v", os.DevNull, fi.Mode(), err)
	}

	// So is a named pipe, as in --out >(jq ...).
	fifo := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	got := make(chan string, 1)
	go func() {
		f, err := os.Open(fifo)
		if err != nil {
			got <- err.Error()
			return
		}
		defer func() { _ = f.Close() }()
		b, _ := io.ReadAll(f)
		got <- string(b)
	}()
	if err := writeOutput(fifo, []byte("piped")); err != nil {
		t.Fatal(err)
	}
	if s := <-got; s != "piped" {
		t.Errorf("pipe read %q", s)
	}
	if fi, err := os.Lstat(fifo); err != nil || fi.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the pipe was replaced: %v", fi.Mode())
	}

	if err := writeOutput(dir, []byte("x")); err == nil {
		t.Error("a directory is an error")
	}
	for _, bad := range []string{file + "/", file + "/.", filepath.Join(dir, "real") + "/.."} {
		if err := writeOutput(bad, []byte("x")); err == nil {
			t.Errorf("%s names a directory and is an error", bad)
		}
	}
	for _, bad := range []string{"/dev/fd/+1", "/dev/fd/01", "/proc/self/fd/-0"} {
		if _, ok := descriptor(bad); ok {
			t.Errorf("%s is not a descriptor path", bad)
		}
	}
	// ".." is applied by the filesystem: through a missing directory it is
	// an error, not a shortcut to /dev/stdout.
	if err := writeOutput(filepath.Join(dir, "missing", "..", "..", "..", "dev", "stdout"), []byte("x")); err == nil {
		t.Error("a path through a missing directory is an error")
	}
}

// TestWriteOutput_Descriptor runs writeOutput in a child process whose
// standard output is a regular file the shell opened for appending, as in
// realitycheck check --out /dev/stdout >> log. The report is appended to
// that file, not written over it or put in a new file in its place.
func TestWriteOutput_Descriptor(t *testing.T) {
	if path := os.Getenv("RC_WRITE_OUTPUT_TO"); path != "" {
		if err := writeOutput(path, []byte("report\n")); err != nil {
			_, _ = os.Stderr.WriteString(err.Error())
			os.Exit(1)
		}
		os.Exit(0)
	}
	run := func(path string, stdout *os.File, extra ...*os.File) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestWriteOutput_Descriptor$") // #nosec G204 -- the test binary itself
		cmd.Env = append(os.Environ(), "RC_WRITE_OUTPUT_TO="+path)
		cmd.Stdout = stdout
		cmd.ExtraFiles = extra
		var stderr strings.Builder
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("--out %s: %v: %s", path, err, stderr.String())
		}
	}
	// A directory linked to /dev/fd holds descriptors too.
	fds := filepath.Join(t.TempDir(), "fds")
	if err := os.Symlink("/dev/fd", fds); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/dev/stdout", "/dev/fd/1", filepath.Join(fds, "1")} {
		log := filepath.Join(t.TempDir(), "log")
		if err := os.WriteFile(log, []byte("earlier\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		run(path, f)
		_ = f.Close()
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "earlier\nreport\n" {
			t.Errorf("--out %s >> log: log = %q", path, b)
		}
	}

	// Another descriptor, as in --out /dev/fd/3 3<>file, is written at its
	// own offset, which then moves past the report.
	data := filepath.Join(t.TempDir(), "data")
	const orig = "0123456789abcdef"
	if err := os.WriteFile(data, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(data, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(4, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	run("/dev/fd/3", nil, f)
	if off, _ := f.Seek(0, io.SeekCurrent); off != 4+int64(len("report\n")) {
		t.Errorf("the shared offset is %d, want it past the report", off)
	}
	if b, _ := os.ReadFile(data); string(b) != orig[:4]+"report\n"+orig[11:] {
		t.Errorf("--out /dev/fd/3: file = %q", b)
	}
}
