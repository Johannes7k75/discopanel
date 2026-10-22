package provisioner

import (
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

// Verifies round-trip of a CurseForge-sourced mod metadata file.
func TestWriteReadModMetadata_CurseForge(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:        "sodium",
		DisplayName: "Sodium",
		ModID:       "sodium",
		Source:      v1.ModSource_MOD_SOURCE_CURSEFORGE,
		Platform:    "curseforge",
		ProjectID:   "385654",
		VersionID:   "54321",
		Hash:        "deadbeef",
		HashAlgo:    "murmur2",
		URL:         "https://edge.forgecdn.net/files/1234/sodium-fabric-mc1.20.1-0.5.8.jar",
		MCVersions:  []string{"1.20.1", "1.20.2"},
		Loaders:     []string{"fabric"},
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "sodium")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out == nil {
		t.Fatal("read returned nil")
	}
	if out.Platform != "curseforge" || out.ProjectID != "385654" || out.VersionID != "54321" {
		t.Errorf("curseforge fields lost: %+v", out)
	}
	if out.Hash != "deadbeef" || out.HashAlgo != "murmur2" {
		t.Errorf("hash fields lost: %+v", out)
	}
	if out.URL != m.URL {
		t.Errorf("url lost: %s", out.URL)
	}
	if len(out.MCVersions) != 2 || out.MCVersions[0] != "1.20.1" || out.MCVersions[1] != "1.20.2" {
		t.Errorf("mc versions lost: %+v", out.MCVersions)
	}
	if len(out.Loaders) != 1 || out.Loaders[0] != "fabric" {
		t.Errorf("loaders lost: %+v", out.Loaders)
	}
}

// Verifies round-trip of a Modrinth-sourced mod metadata file.
func TestWriteReadModMetadata_Modrinth(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:        "lithium",
		DisplayName: "Lithium",
		ModID:       "lithium",
		Source:      v1.ModSource_MOD_SOURCE_MODRINTH,
		Platform:    "modrinth",
		ProjectID:   "gvQKMk3m",
		VersionID:   "abc123",
		Hash:        "0123456789abcdef",
		HashAlgo:    "sha512",
		URL:         "https://cdn.modrinth.com/data/gvQKMk3m/versions/abc123/lithium-fabric-mc1.20.1-0.12.0.jar",
		MCVersions:  []string{"1.20.1"},
		Loaders:     []string{"fabric"},
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "lithium")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Platform != "modrinth" || out.ProjectID != "gvQKMk3m" || out.VersionID != "abc123" {
		t.Errorf("modrinth fields lost: %+v", out)
	}
	if out.HashAlgo != "sha512" {
		t.Errorf("hash algo lost: %s", out.HashAlgo)
	}
}

// ReadModMetadata must return (nil, nil) when the file is absent.
func TestReadModMetadata_Absent(t *testing.T) {
	dataPath := t.TempDir()
	out, err := ReadModMetadata(dataPath, "missing")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != nil {
		t.Errorf("expected nil, got %+v", out)
	}
}

// DeleteModMetadata must be a no-op when the file is absent.
func TestDeleteModMetadata_Absent(t *testing.T) {
	if err := DeleteModMetadata(t.TempDir(), "missing"); err != nil {
		t.Errorf("absent delete should not error: %v", err)
	}
}

// The on-disk file path is stable and rooted at mods/.index/.
func TestMetadataPath_Layout(t *testing.T) {
	dataPath := "/srv/data/servers/abc"
	want := filepath.Join(dataPath, "mods", ".index", "sodium.pw.toml")
	if got := MetadataPath(dataPath, "sodium"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// SlugForFile strips .jar and .disabled extensions.
func TestSlugForFile(t *testing.T) {
	cases := map[string]string{
		"sodium-fabric-mc1.20.1-0.5.8.jar":        "sodium-fabric-mc1.20.1-0.5.8",
		"sodium-fabric-mc1.20.1-0.5.8.jar.disabled": "sodium-fabric-mc1.20.1-0.5.8",
		"sodium.jar":                              "sodium",
		"plain":                                    "plain",
		"":                                         "mod",
	}
	for in, want := range cases {
		if got := SlugForFile(in); got != want {
			t.Errorf("SlugForFile(%q) = %q, want %q", in, got, want)
		}
	}
}

// Render must be stable across writes for the same input.
func TestRenderModMetadata_Stable(t *testing.T) {
	m := ModMetadata{
		Slug: "sodium", DisplayName: "Sodium",
		Platform: "curseforge", ProjectID: "385654", VersionID: "54321",
		Hash: "abc", HashAlgo: "murmur2", URL: "https://example.com",
	}
	a := RenderModMetadata(m)
	b := RenderModMetadata(m)
	if a != b {
		t.Errorf("render not stable:\n%s\nvs\n%s", a, b)
	}
	// Ensure values containing quotes, single quotes, and backslashes round-trip losslessly
	m.DisplayName = `name with "quote", 'single', and \ backslash`
	dataPath := t.TempDir()
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "sodium")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.DisplayName != m.DisplayName {
		t.Errorf("quoted display name lost: got %q want %q", out.DisplayName, m.DisplayName)
	}
	if _, err := os.Stat(MetadataPath(dataPath, "sodium")); err != nil {
		t.Errorf("file should exist: %v", err)
	}
}

// Verifies parsing of an upstream Packwiz / Prism Launcher .pw.toml where
// CurseForge IDs are integers and lines carry inline TOML comments.
func TestReadModMetadata_ExternalPackwizFormat(t *testing.T) {
	dataPath := t.TempDir()
	raw := `name = "JEI" # inline comment
filename = "jei-1.20.1.jar"
side = "both"

[download]
hash-format = "sha1"
hash = "abcdef123456"
mode = "metadata:curseforge"

[update]
[update.curseforge]
file-id = 987654
project-id = 238222
`
	if err := os.MkdirAll(filepath.Dir(MetadataPath(dataPath, "jei")), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(MetadataPath(dataPath, "jei"), []byte(raw), 0o644); err != nil {
		t.Fatalf("write raw: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "jei")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.DisplayName != "JEI" {
		t.Errorf("display name: got %q want JEI", out.DisplayName)
	}
	if out.Platform != "curseforge" || out.Source != v1.ModSource_MOD_SOURCE_CURSEFORGE {
		t.Errorf("platform/source: got %q / %v", out.Platform, out.Source)
	}
	if out.ProjectID != "238222" || out.VersionID != "987654" {
		t.Errorf("integer CurseForge IDs not parsed: project=%q version=%q", out.ProjectID, out.VersionID)
	}
}

// Round-tripping a Modrinth .pw.toml must recover Source as
// MOD_SOURCE_MODRINTH (was UNSPECIFIED before the parser learned
// about the update.<platform> section).
func TestReadModMetadata_InfersSource(t *testing.T) {
	dataPath := t.TempDir()
	mr := ModMetadata{
		Slug:        "lithium",
		DisplayName: "Lithium",
		Platform:    "modrinth",
		ProjectID:   "gvQKMk3m",
		VersionID:   "abc123",
		Hash:        "0123",
		HashAlgo:    "sha1",
		URL:         "https://cdn.modrinth.com/data/gvQKMk3m/versions/abc123/lithium.jar",
	}
	if err := WriteModMetadata(dataPath, mr); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "lithium")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Source != v1.ModSource_MOD_SOURCE_MODRINTH {
		t.Errorf("modrinth source not inferred: got %v want MODRINTH", out.Source)
	}

	cf := ModMetadata{
		Slug:        "jei",
		DisplayName: "JEI",
		Platform:    "curseforge",
		ProjectID:   "238222",
		VersionID:   "987654",
		Hash:        "1",
		HashAlgo:    "murmur2",
		URL:         "https://edge.forgecdn.net/files/1234/jei.jar",
	}
	if err := WriteModMetadata(dataPath, cf); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err = ReadModMetadata(dataPath, "jei")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Source != v1.ModSource_MOD_SOURCE_CURSEFORGE {
		t.Errorf("curseforge source not inferred: got %v want CURSEFORGE", out.Source)
	}
}

// Verifies that UpdateIgnored round-trips correctly via x-disco-update-ignored.
func TestWriteReadModMetadata_UpdateIgnored(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:          "sodium",
		DisplayName:   "Sodium",
		Platform:      "modrinth",
		ProjectID:     "AANobbMI",
		VersionID:     "123",
		Hash:          "abc",
		HashAlgo:      "sha1",
		UpdateIgnored: true,
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "sodium")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !out.UpdateIgnored {
		t.Errorf("expected UpdateIgnored to be true, got false")
	}

	// Update to false
	m.UpdateIgnored = false
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write false: %v", err)
	}
	out, err = ReadModMetadata(dataPath, "sodium")
	if err != nil {
		t.Fatalf("read false: %v", err)
	}
	if out.UpdateIgnored {
		t.Errorf("expected UpdateIgnored to be false, got true")
	}
}
