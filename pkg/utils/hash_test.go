package utils

import (
	"os"
	"path/filepath"
	"testing"
)

// Verifies SHA-1 and SHA-512 helpers against fixed-input RFC vectors.
func TestHashFileVectors(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name    string
		content string
		sha1    string
		sha512  string
	}{
		{
			"empty",
			"",
			"da39a3ee5e6b4b0d3255bfef95601890afd80709",
			"cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e",
		},
		{
			"abc",
			"abc",
			"a9993e364706816aba3e25717850c26c9cd0d89d",
			"ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, c.name)
			if err := os.WriteFile(path, []byte(c.content), 0o644); err != nil {
				t.Fatalf("write fixture: %v", err)
			}
			got1, err := SHA1File(path)
			if err != nil {
				t.Fatalf("sha1: %v", err)
			}
			if got1 != c.sha1 {
				t.Errorf("sha1 mismatch: got %s, want %s", got1, c.sha1)
			}
			got512, err := SHA512File(path)
			if err != nil {
				t.Fatalf("sha512: %v", err)
			}
			if got512 != c.sha512 {
				t.Errorf("sha512 mismatch: got %s, want %s", got512, c.sha512)
			}
		})
	}
}

// Empty path returns an empty digest with no error so callers can inline it.
func TestHashFileEmptyPath(t *testing.T) {
	got, err := SHA1File("")
	if err != nil || got != "" {
		t.Errorf("empty path: got %q err=%v", got, err)
	}
	got, err = SHA512File("")
	if err != nil || got != "" {
		t.Errorf("empty path: got %q err=%v", got, err)
	}
}

// Missing file returns an error, not a panic.
func TestHashFileMissing(t *testing.T) {
	if _, err := SHA1File("/nonexistent/" + t.Name()); err == nil {
		t.Errorf("expected error for missing file")
	}
}
