package utils

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

// Scopes a dismissal to the finding's current content
func FindingHash(f *v1.PerformanceFinding) string {
	sum := sha256.Sum256([]byte(f.GetId() + "\x00" + f.GetEpoch()))
	return hex.EncodeToString(sum[:])
}

// Reads a file in 1 MiB chunks through a streaming hasher and returns the hex digest.
// Empty path returns an empty string with no error so callers can use it inline.
func hashFile(path string, newHasher func() hash.Hash) (string, error) {
	if path == "" {
		return "", nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open: %w", err)
	}
	defer f.Close()
	h := newHasher()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// SHA1File returns the lowercase hex SHA-1 of a file (Modrinth-compatible lookup)
func SHA1File(path string) (string, error) {
	return hashFile(path, sha1.New)
}

// SHA512File returns the lowercase hex SHA-512 of a file (Modrinth-compatible lookup)
func SHA512File(path string) (string, error) {
	return hashFile(path, sha512.New)
}
