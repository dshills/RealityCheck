//go:build unix

package main

import (
	"os"
	"syscall"
)

// writeInheritedFD writes through a duplicate of fd, which shares its offset
// and flags, and closes only the duplicate.
func writeInheritedFD(fd int, path string, data []byte) error {
	dup, err := syscall.Dup(fd)
	if err != nil {
		return &os.PathError{Op: "dup", Path: path, Err: err}
	}
	f := os.NewFile(uintptr(dup), path) // #nosec G115 -- dup returned a valid, non-negative descriptor
	if _, err := f.Write(data); err != nil {
		_ = f.Close() // the write error is the one to report
		return err
	}
	return f.Close()
}
