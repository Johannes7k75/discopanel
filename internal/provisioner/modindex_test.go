package provisioner

import (
	"os"
	"path/filepath"
	"strings"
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

// FindMetadataByFileName must locate a .pw.toml whose stored filename
// matches even when the .pw.toml is keyed by the indexer's project slug.
func TestFindMetadataByFileName_Match(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:        "entityculling",
		FileName:    "entityculling-fabric-1.11.3-mc26.3.jar",
		DisplayName: "EntityCulling",
		Source:      v1.ModSource_MOD_SOURCE_MODRINTH,
		Platform:    "modrinth",
		ProjectID:   "abc",
		VersionID:   "xyz",
		Hash:        "0123",
		HashAlgo:    "sha1",
		URL:         "https://cdn.modrinth.com/data/abc/versions/xyz/entityculling.jar",
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := FindMetadataByFileName(dataPath, "entityculling-fabric-1.11.3-mc26.3.jar")
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got == nil {
		t.Fatal("expected to find metadata, got nil")
	}
	if got.Slug != "entityculling" {
		t.Errorf("slug lost: got %q want entityculling", got.Slug)
	}
	if got.ProjectID != "abc" || got.VersionID != "xyz" {
		t.Errorf("fields lost: %+v", got)
	}
}

// FindMetadataByFileName must return (nil, nil) when the jar has no
// matching .pw.toml.
func TestFindMetadataByFileName_NoMatch(t *testing.T) {
	got, err := FindMetadataByFileName(t.TempDir(), "missing.jar")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Errorf("expected nil, got %+v", got)
	}
}

// Writing a new .pw.toml under a different slug than the existing
// file-name slug must replace the old file when the caller deletes it
// first (writeMetadata does this on the service side). The render
// output must also embed the actual on-disk file name so readers can
// match it back.
func TestRenderModMetadata_StoresFileName(t *testing.T) {
	m := ModMetadata{
		Slug:     "entityculling",
		FileName: "entityculling-fabric-1.11.3-mc26.3.jar",
		Platform: "modrinth", ProjectID: "abc", VersionID: "xyz",
		Hash: "0123", HashAlgo: "sha1",
		URL:    "https://cdn.modrinth.com/data/abc/versions/xyz/entityculling.jar",
	}
	rendered := strings.ReplaceAll(RenderModMetadata(m), "'", `"`)
	if !strings.Contains(rendered, "filename = \"entityculling-fabric-1.11.3-mc26.3.jar\"") {
		t.Errorf("expected file name in render:\n%s", rendered)
	}
}

// A cached update advertisement must round-trip through write+read so
// the "Update mod" button can find the download URL after a reload.
func TestRenderReadModMetadata_UpdateAdvertisement(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:     "entityculling",
		FileName: "entityculling-fabric-1.11.3-mc26.3.jar",
		Platform: "modrinth", ProjectID: "abc", VersionID: "current",
		Hash: "0000", HashAlgo: "sha1",
		URL: "https://cdn.modrinth.com/data/abc/versions/current/entityculling.jar",
		Update: &ModUpdate{
			LatestVersion:     "1.12.0",
			LatestVersionId:   "new",
			LatestFileName:    "entityculling-fabric-1.12.0-mc26.3.jar",
			DownloadUrl:       "https://cdn.modrinth.com/data/abc/versions/new/entityculling.jar",
			LatestHash:        "ffff",
			LatestHashAlgo:    "sha1",
			LatestDisplayName: "1.12.0",
			Ignored:           false,
		},
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "entityculling")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Update == nil {
		t.Fatal("update advertisement lost")
	}
	if out.Update.LatestVersionId != "new" || out.Update.DownloadUrl == "" || out.Update.LatestHash != "ffff" {
		t.Errorf("update fields lost: %+v", out.Update)
	}
	if out.Update.LatestFileName != "entityculling-fabric-1.12.0-mc26.3.jar" {
		t.Errorf("latest-file-name lost: %q", out.Update.LatestFileName)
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
	// Quote a value containing a quote to make sure escaping is used
	m.DisplayName = `name with "quote" and \ backslash`
	// TOML literal strings need no escaped double quotes. The read-back
	// assertion below verifies lossless encoding rather than quote style.
	// Ensure an artifact file with quote gets written + read back losslessly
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
	// os.WriteFile content exists
	if _, err := os.Stat(MetadataPath(dataPath, "sodium")); err != nil {
		t.Errorf("file should exist: %v", err)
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
