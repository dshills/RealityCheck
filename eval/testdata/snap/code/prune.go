package main

import "os"

// Prune deletes the oldest archives in archiveDir beyond the newest keep,
// with their checksum files, and returns how many it deleted.
func Prune(archiveDir string, keep int) (int, error) {
	archives, err := List(archiveDir)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for i := keep; i < len(archives); i++ {
		if err := os.Remove(archives[i].Path); err != nil {
			return deleted, err
		}
		_ = os.Remove(archives[i].Path + ".sha256")
		deleted++
	}
	return deleted, nil
}
