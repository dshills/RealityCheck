package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// WriteChecksum writes path's SHA-256 checksum to path + ".sha256".
func WriteChecksum(path string) error {
	sum, err := sha256File(path)
	if err != nil {
		return err
	}
	return os.WriteFile(path+".sha256", []byte(sum+"\n"), 0o644)
}

// VerifyChecksum fails when path does not match its ".sha256" file.
func VerifyChecksum(path string) error {
	want, err := os.ReadFile(path + ".sha256")
	if err != nil {
		return err
	}
	got, err := sha256File(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(want)) != got {
		return errors.New("checksum mismatch")
	}
	return nil
}
