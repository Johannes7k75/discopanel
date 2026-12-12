// Package packwiz reads and writes Prism Launcher-compatible Packwiz mod metadata (.index/*.pw.toml).
package packwiz

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	toml "github.com/pelletier/go-toml/v2"
)

const (
	// IndexDirName is the subdirectory inside a mods directory storing Packwiz metadata files.
	IndexDirName = ".index"
	// FileExt is the file extension used for Packwiz mod index entries.
	FileExt = ".pw.toml"

	ProviderModrinth   = "modrinth"
	ProviderCurseForge = "curseforge"
)

// ModIndex represents one <slug>.pw.toml entry in mods/.index/.
type ModIndex struct {
	Filename string       `toml:"filename"`
	Name     string       `toml:"name"`
	Side     string       `toml:"side,omitempty"` // "both", "server", "client"
	Pin      bool         `toml:"pin,omitempty"`
	Download DownloadInfo `toml:"download"`
	Update   UpdateInfo   `toml:"update"`

	// Prism Launcher interoperable extension fields.
	Loaders       []string `toml:"x-prismlauncher-loaders,omitempty"`
	McVersions    []string `toml:"x-prismlauncher-mc-versions,omitempty"`
	ReleaseType   string   `toml:"x-prismlauncher-release-type,omitempty"`
	VersionNumber string   `toml:"x-prismlauncher-version-number,omitempty"`

	// Runtime metadata derived from the file path on disk, never serialized to TOML.
	Slug     string `toml:"-"`
	FilePath string `toml:"-"`
}

// DownloadInfo describes how the mod artifact is downloaded and verified.
type DownloadInfo struct {
	Hash       string `toml:"hash"`
	HashFormat string `toml:"hash-format"` // "sha512", "sha1", "murmur2", "md5"
	Mode       string `toml:"mode"`        // "url" or "metadata:curseforge"
	URL        string `toml:"url,omitempty"`
}

// UpdateInfo stores upstream provider coordinates used for update checks.
type UpdateInfo struct {
	Modrinth   *ModrinthUpdate   `toml:"modrinth,omitempty"`
	CurseForge *CurseForgeUpdate `toml:"curseforge,omitempty"`
}

// ModrinthUpdate identifies a Modrinth project and version.
type ModrinthUpdate struct {
	ModID   string `toml:"mod-id"`
	Version string `toml:"version"`
}

// CurseForgeUpdate identifies a CurseForge project and file.
type CurseForgeUpdate struct {
	FileID    int `toml:"file-id"`
	ProjectID int `toml:"project-id"`
}

// Provider returns "modrinth", "curseforge", or "" if unknown.
func (m *ModIndex) Provider() string {
	if m == nil {
		return ""
	}
	if m.Update.Modrinth != nil && m.Update.Modrinth.ModID != "" {
		return ProviderModrinth
	}
	if m.Update.CurseForge != nil && m.Update.CurseForge.ProjectID > 0 {
		return ProviderCurseForge
	}
	return ""
}

// ProjectID returns the upstream project ID as a string, or "" if unknown.
func (m *ModIndex) ProjectID() string {
	if m == nil {
		return ""
	}
	if m.Update.Modrinth != nil && m.Update.Modrinth.ModID != "" {
		return m.Update.Modrinth.ModID
	}
	if m.Update.CurseForge != nil && m.Update.CurseForge.ProjectID > 0 {
		return strconv.Itoa(m.Update.CurseForge.ProjectID)
	}
	return ""
}

// VersionID returns the upstream version/file ID as a string, or "" if unknown.
func (m *ModIndex) VersionID() string {
	if m == nil {
		return ""
	}
	if m.Update.Modrinth != nil && m.Update.Modrinth.Version != "" {
		return m.Update.Modrinth.Version
	}
	if m.Update.CurseForge != nil && m.Update.CurseForge.FileID > 0 {
		return strconv.Itoa(m.Update.CurseForge.FileID)
	}
	return ""
}

// WebsiteURL returns a best-effort upstream project page URL.
func (m *ModIndex) WebsiteURL() string {
	if m == nil {
		return ""
	}
	switch m.Provider() {
	case ProviderModrinth:
		if m.Slug != "" {
			return "https://modrinth.com/mod/" + m.Slug
		}
		if id := m.ProjectID(); id != "" {
			return "https://modrinth.com/mod/" + id
		}
	case ProviderCurseForge:
		if m.Slug != "" {
			return "https://www.curseforge.com/minecraft/mc-mods/" + m.Slug
		}
	}
	return ""
}

// IndexDir returns the .index directory path inside modsDir.
func IndexDir(modsDir string) string {
	return filepath.Join(modsDir, IndexDirName)
}

// SanitizeSlug normalizes a slug or fallback filename into a safe Packwiz file stem.
func SanitizeSlug(slug, fallbackFileName string) string {
	raw := strings.TrimSpace(slug)
	if raw == "" {
		base := filepath.Base(strings.TrimSpace(fallbackFileName))
		raw = strings.TrimSuffix(base, filepath.Ext(base))
	}
	raw = strings.ToLower(raw)

	var b strings.Builder
	prevDash := false
	for _, r := range raw {
		isSafe := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if isSafe {
			if r == '-' {
				if prevDash {
					continue
				}
				prevDash = true
			} else {
				prevDash = false
			}
			b.WriteRune(r)
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}

	cleaned := strings.Trim(b.String(), "-")
	if cleaned == "" {
		return "mod"
	}
	return cleaned
}

// LoadFile reads and parses a single .pw.toml file.
func LoadFile(path string) (*ModIndex, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var entry ModIndex
	if err := toml.Unmarshal(data, &entry); err != nil {
		return nil, err
	}
	entry.FilePath = path
	entry.Slug = strings.TrimSuffix(filepath.Base(path), FileExt)
	return &entry, nil
}

// LoadDir loads every valid *.pw.toml entry from <modsDir>/.index/.
// Missing .index directories return nil, nil. Corrupt files are skipped.
func LoadDir(modsDir string) ([]*ModIndex, error) {
	if modsDir == "" {
		return nil, nil
	}
	dir := IndexDir(modsDir)
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var out []*ModIndex
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(strings.ToLower(de.Name()), FileExt) {
			continue
		}
		entry, err := LoadFile(filepath.Join(dir, de.Name()))
		if err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

// IndexByFilename builds a lookup table keyed by the jar filename.
func IndexByFilename(entries []*ModIndex) map[string]*ModIndex {
	out := make(map[string]*ModIndex, len(entries))
	for _, entry := range entries {
		if entry != nil && entry.Filename != "" {
			out[entry.Filename] = entry
		}
	}
	return out
}

// FindByFilename looks up a ModIndex entry matching fileName.
func FindByFilename(modsDir, fileName string) (*ModIndex, error) {
	if fileName == "" {
		return nil, nil
	}
	entries, err := LoadDir(modsDir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Filename == fileName {
			return entry, nil
		}
	}
	return nil, nil
}

// FindByProject looks up a ModIndex entry matching upstream provider and projectID.
func FindByProject(modsDir, provider, projectID string) (*ModIndex, error) {
	if provider == "" || projectID == "" {
		return nil, nil
	}
	entries, err := LoadDir(modsDir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.Provider() == provider && entry.ProjectID() == projectID {
			return entry, nil
		}
	}
	return nil, nil
}

// Write atomically persists entry into <modsDir>/.index/<slug>.pw.toml and returns its path.
func Write(modsDir string, entry *ModIndex) (string, error) {
	if modsDir == "" {
		return "", errors.New("mods directory is required")
	}
	if entry == nil {
		return "", errors.New("mod index entry is nil")
	}
	indexDir := IndexDir(modsDir)
	if err := os.MkdirAll(indexDir, 0755); err != nil {
		return "", fmt.Errorf("create packwiz index dir: %w", err)
	}

	target := resolveWriteTarget(indexDir, entry)
	data, err := toml.Marshal(entry)
	if err != nil {
		return "", fmt.Errorf("marshal packwiz metadata: %w", err)
	}

	tmp, err := os.CreateTemp(indexDir, ".pw-*")
	if err != nil {
		return "", fmt.Errorf("create temp index file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp index file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp index file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		return "", fmt.Errorf("chmod temp index file: %w", err)
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return "", fmt.Errorf("rename index file: %w", err)
	}
	cleanup = false

	entry.FilePath = target
	entry.Slug = strings.TrimSuffix(filepath.Base(target), FileExt)
	return target, nil
}

func resolveWriteTarget(indexDir string, entry *ModIndex) string {
	cleanIndexDir := filepath.Clean(indexDir)
	if entry.FilePath != "" && filepath.Clean(filepath.Dir(entry.FilePath)) == cleanIndexDir &&
		strings.HasSuffix(strings.ToLower(entry.FilePath), FileExt) {
		return entry.FilePath
	}

	slug := SanitizeSlug(entry.Slug, entry.Filename)
	candidate := filepath.Join(cleanIndexDir, slug+FileExt)
	existing, err := LoadFile(candidate)
	if err != nil {
		// File does not exist or cannot be parsed; safe to take this path.
		return candidate
	}
	if sameIndexedProject(existing, entry) {
		return candidate
	}

	suffix := SanitizeSlug(entry.ProjectID(), "")
	if entry.ProjectID() == "" || suffix == "mod" {
		sum := sha1.Sum([]byte(entry.Filename + "|" + entry.Download.Hash))
		suffix = hex.EncodeToString(sum[:4])
	}
	return filepath.Join(cleanIndexDir, fmt.Sprintf("%s-%s%s", slug, suffix, FileExt))
}

func sameIndexedProject(a, b *ModIndex) bool {
	pa, pb := a.Provider(), b.Provider()
	ida, idb := a.ProjectID(), b.ProjectID()
	if pa != "" && pb != "" && ida != "" && idb != "" {
		return pa == pb && ida == idb
	}
	return a.Filename != "" && a.Filename == b.Filename
}

// DeleteByFilename removes any .pw.toml entries in <modsDir>/.index/ matching fileName.
func DeleteByFilename(modsDir, fileName string) error {
	if modsDir == "" || fileName == "" {
		return nil
	}
	entries, err := LoadDir(modsDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if entry.Filename == fileName && entry.FilePath != "" {
			if err := DeleteFile(entry.FilePath); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// DeleteFile deletes a single .pw.toml file, ignoring os.ErrNotExist.
func DeleteFile(path string) error {
	if path == "" {
		return nil
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
