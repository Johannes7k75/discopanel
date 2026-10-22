// Packwiz-style mod metadata writer/reader.
//
// The format used here is the same one Prism Launcher stores per mod under
// <folder>/.index/<slug>.pw.toml. It is the standard for tracking the
// origin of a mod jar so that update checks can query the right platform.
//
// Only the fields DiscoPanel cares about are populated: name, side, the
// packwiz [download] + [update.<platform>] sections, plus our own
// x-disco-* extensions for things packwiz itself does not model.

package provisioner

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	toml "github.com/pelletier/go-toml/v2"
)

// Origin info used to build a .pw.toml file. Hash/URL come from the
// indexer response; slug is the on-disk file name without extension.
type ModMetadata struct {
	Slug          string
	DisplayName   string
	ModID         string // declared mod id from the jar (optional)
	Source        v1.ModSource
	Platform      string // "curseforge" or "modrinth"; empty when MANUAL
	ProjectID     string
	VersionID     string
	Hash          string
	HashAlgo      string // "sha1", "sha512", "murmur2"
	URL           string
	MCVersions    []string
	Loaders       []string
	UpdateIgnored bool
}

// On-disk packwiz .pw.toml schema plus DiscoPanel x-disco-* extensions.
type pwTomlFile struct {
	Name          string         `toml:"name"`
	Filename      string         `toml:"filename,omitempty"`
	Side          string         `toml:"side,omitempty"`
	MCVersions    []string       `toml:"x-disco-mc-versions,omitempty"`
	Loaders       []string       `toml:"x-disco-loaders,omitempty"`
	UpdateIgnored bool           `toml:"x-disco-update-ignored,omitempty"`
	Download      pwTomlDownload `toml:"download"`
	Update        *pwTomlUpdate  `toml:"update,omitempty"`
}

type pwTomlDownload struct {
	Mode       string `toml:"mode,omitempty"`
	URL        string `toml:"url,omitempty"`
	HashFormat string `toml:"hash-format,omitempty"`
	Hash       string `toml:"hash,omitempty"`
}

type pwTomlUpdate struct {
	CurseForge *pwTomlCurseForge `toml:"curseforge,omitempty"`
	Modrinth   *pwTomlModrinth   `toml:"modrinth,omitempty"`
}

// CurseForge IDs are integers in upstream Packwiz/Prism files and strings in older DiscoPanel files.
type pwTomlCurseForge struct {
	ProjectID any `toml:"project-id,omitempty"`
	FileID    any `toml:"file-id,omitempty"`
}

type pwTomlModrinth struct {
	ModID   string `toml:"mod-id,omitempty"`
	Version string `toml:"version,omitempty"`
}

// indexDir returns the on-disk <folder>/.index/ directory for mods.
func modsIndexDir(dataPath string) string {
	return filepath.Join(dataPath, "mods", ".index")
}

// MetadataPath returns the per-mod packwiz file path.
func MetadataPath(dataPath, slug string) string {
	return filepath.Join(modsIndexDir(dataPath), slug+".pw.toml")
}

// WriteModMetadata serializes m as a packwiz .pw.toml at
// <data>/mods/.index/<slug>.pw.toml. Replaces any existing file.
func WriteModMetadata(dataPath string, m ModMetadata) error {
	if m.Slug == "" {
		return errors.New("mod metadata requires a slug")
	}
	dir := modsIndexDir(dataPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create index dir: %w", err)
	}
	content, err := MarshalModMetadata(m)
	if err != nil {
		return err
	}
	return os.WriteFile(MetadataPath(dataPath, m.Slug), content, 0o644)
}

// DeleteModMetadata removes the .pw.toml file for the given slug.
// Missing files are not an error.
func DeleteModMetadata(dataPath, slug string) error {
	if slug == "" {
		return nil
	}
	err := os.Remove(MetadataPath(dataPath, slug))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ReadModMetadata loads a .pw.toml for the given slug. Returns (nil, nil)
// when the file is absent.
func ReadModMetadata(dataPath, slug string) (*ModMetadata, error) {
	f, err := os.Open(MetadataPath(dataPath, slug))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	return parseModMetadata(f, slug)
}

// SlugForFile strips the .jar / .disabled extension and returns a safe
// packwiz slug. Falls back to the bare name when the input is empty.
func SlugForFile(name string) string {
	name = strings.TrimSuffix(name, ".disabled")
	name = strings.TrimSuffix(name, ".jar")
	if name == "" {
		return "mod"
	}
	return name
}

// MarshalModMetadata encodes m as TOML bytes with the DiscoPanel header comment.
func MarshalModMetadata(m ModMetadata) ([]byte, error) {
	doc := pwTomlFile{
		Name:          m.DisplayName,
		Side:          "both",
		MCVersions:    m.MCVersions,
		Loaders:       m.Loaders,
		UpdateIgnored: m.UpdateIgnored,
		Download: pwTomlDownload{
			Mode:       "url",
			URL:        m.URL,
			HashFormat: m.HashAlgo,
			Hash:       m.Hash,
		},
	}
	if m.ModID != "" {
		doc.Filename = m.Slug + ".jar"
	}
	if m.Platform == "curseforge" {
		doc.Download.Mode = "metadata:curseforge"
	}

	switch m.Platform {
	case "curseforge":
		doc.Update = &pwTomlUpdate{
			CurseForge: &pwTomlCurseForge{
				ProjectID: m.ProjectID,
				FileID:    m.VersionID,
			},
		}
	case "modrinth":
		doc.Update = &pwTomlUpdate{
			Modrinth: &pwTomlModrinth{
				ModID:   m.ProjectID,
				Version: m.VersionID,
			},
		}
	}

	body, err := toml.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("marshal mod metadata: %w", err)
	}
	header := "# Generated by DiscoPanel; safe to hand-edit.\n"
	out := make([]byte, 0, len(header)+len(body))
	out = append(out, header...)
	out = append(out, body...)
	return out, nil
}

// RenderModMetadata returns the .pw.toml text for m. The output is stable
// for a given (slug, hash) pair so writes are idempotent.
func RenderModMetadata(m ModMetadata) string {
	out, err := MarshalModMetadata(m)
	if err != nil {
		return ""
	}
	return string(out)
}

func parseModMetadata(r io.Reader, slug string) (*ModMetadata, error) {
	var doc pwTomlFile
	if err := toml.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse mod metadata %s: %w", slug, err)
	}

	m := &ModMetadata{
		Slug:          slug,
		DisplayName:   doc.Name,
		URL:           doc.Download.URL,
		Hash:          doc.Download.Hash,
		HashAlgo:      doc.Download.HashFormat,
		MCVersions:    doc.MCVersions,
		Loaders:       doc.Loaders,
		UpdateIgnored: doc.UpdateIgnored,
	}

	if doc.Download.Mode != "" {
		if strings.Contains(doc.Download.Mode, "curseforge") {
			m.Platform = "curseforge"
		} else {
			m.Platform = "modrinth"
		}
	}

	if doc.Update != nil {
		switch {
		case doc.Update.CurseForge != nil:
			m.Platform = "curseforge"
			m.ProjectID = tomlIDString(doc.Update.CurseForge.ProjectID)
			m.VersionID = tomlIDString(doc.Update.CurseForge.FileID)
		case doc.Update.Modrinth != nil:
			m.Platform = "modrinth"
			m.ProjectID = doc.Update.Modrinth.ModID
			m.VersionID = doc.Update.Modrinth.Version
		}
	}

	// Map the platform the .pw.toml lives under to the proto enum so the
	// service can populate ModSource without a separate lookup.
	switch m.Platform {
	case "modrinth":
		m.Source = v1.ModSource_MOD_SOURCE_MODRINTH
	case "curseforge":
		m.Source = v1.ModSource_MOD_SOURCE_CURSEFORGE
	}
	return m, nil
}

func tomlIDString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	default:
		return fmt.Sprint(x)
	}
}
