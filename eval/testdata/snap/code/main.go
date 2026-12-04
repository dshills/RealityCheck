package main

import (
	"errors"
	"fmt"
	"os"
	"time"
)

const (
	archiveDir = "snapshots"
	keepCount  = 10
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "snap:", err)
		os.Exit(1)
	}
}

// run dispatches to the command named by args[0].
func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: snap create <dir> | list | restore <archive> <dest>")
	}
	switch args[0] {
	case "create":
		return cmdCreate(args[1:])
	case "list":
		return cmdList(args[1:])
	case "restore":
		return cmdRestore(args[1:])
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// cmdCreate snapshots a directory, writes its checksum, and prunes old archives.
func cmdCreate(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: snap create <dir>")
	}
	path, err := Create(args[0], archiveDir, time.Now())
	if err != nil {
		return err
	}
	if err := WriteChecksum(path); err != nil {
		return err
	}
	_, err = Prune(archiveDir, keepCount)
	return err
}

// cmdList prints the archives, newest first.
func cmdList(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: snap list")
	}
	archives, err := List(archiveDir)
	if err != nil {
		return err
	}
	for _, a := range archives {
		fmt.Println(a.Path)
	}
	return nil
}

// cmdRestore verifies an archive's checksum and extracts it into an empty directory.
func cmdRestore(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: snap restore <archive> <dest>")
	}
	if err := VerifyChecksum(args[0]); err != nil {
		return err
	}
	return Restore(args[0], args[1])
}
