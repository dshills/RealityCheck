//go:build !unix

package main

import "os"

// writeInheritedFD opens the descriptor's path; descriptor paths are a unix
// feature, so this is reached only if the platform offers them anyway.
func writeInheritedFD(_ int, path string, data []byte) error {
	return writeDirect(path, os.O_WRONLY|os.O_APPEND, data)
}
