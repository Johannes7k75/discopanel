package provisioner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

// RenderModMetadata must:
//   - use mode = "metadata:curseforge" + a [update.curseforge] section for
//     CurseForge-sourced mods (so Prism's resolver can find the project),
//   - use mode = "url" + a [update.modrinth] section for Modrinth,
//   - embed the actual file name in the `filename` field so readers can
//     recover the jar-to-metadata mapping when the slug differs from
//     the file name.
func TestRenderModMetadata_Modes(t *testing.T) {
	dataPath := t.TempDir()

	cf := ModMetadata{
		Slug:     "geckolib",
		FileName: "geckolib-fabric-26.3-5.5.7.jar",
		Platform: "curseforge",
		Source:   v1.ModSource_MOD_SOURCE_CURSEFORGE,
		ProjectID: "388172",
		VersionID: "8893163",
		Hash:      "2453118916",
		HashAlgo:  "murmur2",
		URL:       "https://edge.forgecdn.net/files/8893/163/geckolib.jar",
	}
	if err := WriteModMetadata(dataPath, cf); err != nil {
		t.Fatalf("write cf: %v", err)
	}
	cfRaw, _ := os.ReadFile(filepath.Join(dataPath, "mods", ".index", "geckolib.pw.toml"))
	cfText := strings.ReplaceAll(string(cfRaw), "'", `"`)
	for _, want := range []string{
		`mode = "metadata:curseforge"`,
		`[update.curseforge]`,
		`project-id = "388172"`,
		`file-id = "8893163"`,
		`filename = "geckolib-fabric-26.3-5.5.7.jar"`,
		`hash-format = "murmur2"`,
		`hash = "2453118916"`,
	} {
		if !strings.Contains(cfText, want) {
			t.Errorf("CurseForge render missing %q\n---\n%s", want, cfText)
		}
	}
	// And it must NOT contain a Modrinth section
	if strings.Contains(cfText, "[update.modrinth]") {
		t.Errorf("CurseForge render leaked a [update.modrinth] section:\n%s", cfText)
	}

	mr := ModMetadata{
		Slug:     "lithium",
		FileName: "lithium-fabric-mc1.21.4-0.12.0.jar",
		Platform: "modrinth",
		Source:   v1.ModSource_MOD_SOURCE_MODRINTH,
		ProjectID: "gvQKMk3m",
		VersionID: "abc123",
		Hash:      "0123",
		HashAlgo:  "sha1",
		URL:       "https://cdn.modrinth.com/data/gvQKMk3m/versions/abc123/lithium.jar",
	}
	if err := WriteModMetadata(dataPath, mr); err != nil {
		t.Fatalf("write mr: %v", err)
	}
	mrRaw, _ := os.ReadFile(filepath.Join(dataPath, "mods", ".index", "lithium.pw.toml"))
	mrText := strings.ReplaceAll(string(mrRaw), "'", `"`)
	for _, want := range []string{
		`mode = "url"`,
		`[update.modrinth]`,
		`mod-id = "gvQKMk3m"`,
		`version = "abc123"`,
		`filename = "lithium-fabric-mc1.21.4-0.12.0.jar"`,
	} {
		if !strings.Contains(mrText, want) {
			t.Errorf("Modrinth render missing %q\n---\n%s", want, mrText)
		}
	}
	if strings.Contains(mrText, "[update.curseforge]") {
		t.Errorf("Modrinth render leaked a [update.curseforge] section:\n%s", mrText)
	}
}

// parseModMetadata must round-trip the Mode field back into a
// Source enum so a reload of an old .pw.toml doesn't lose the
// provider label.
func TestParseModMetadata_SourceInference(t *testing.T) {
	dataPath := t.TempDir()
	cases := []struct {
		slug     string
		body     string
		wantSrc  v1.ModSource
		wantPlat string
	}{
		{
			slug: "cf",
			body: `[download]
mode = "metadata:curseforge"

[update.curseforge]
project-id = "1234"
file-id = "5678"
`,
			wantSrc:  v1.ModSource_MOD_SOURCE_CURSEFORGE,
			wantPlat: "curseforge",
		},
		{
			slug: "mr",
			body: `[download]
mode = "url"

[update.modrinth]
mod-id = "abcd"
version = "efgh"
`,
			wantSrc:  v1.ModSource_MOD_SOURCE_MODRINTH,
			wantPlat: "modrinth",
		},
	}
	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			dir := filepath.Join(dataPath, "mods", ".index")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.slug+".pw.toml"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			meta, err := ReadModMetadata(dataPath, tc.slug)
			if err != nil {
				t.Fatal(err)
			}
			if meta.Source != tc.wantSrc {
				t.Errorf("Source = %v, want %v", meta.Source, tc.wantSrc)
			}
			if meta.Platform != tc.wantPlat {
				t.Errorf("Platform = %q, want %q", meta.Platform, tc.wantPlat)
			}
			if meta.ProjectID == "" || meta.VersionID == "" {
				t.Errorf("ids not parsed: %+v", meta)
			}
		})
	}
}

// The full write+read round-trip preserves the [x-disco-update]
// section so "Update mod" can rehydrate the cached advertisement
// across reloads.
func TestRenderReadModMetadata_UpdateAdvertisement_FullRoundTrip(t *testing.T) {
	dataPath := t.TempDir()
	m := ModMetadata{
		Slug:        "fabric-api",
		FileName:    "fabric-api-0.115.0+1.21.4.jar",
		DisplayName: "Fabric API",
		Source:      v1.ModSource_MOD_SOURCE_MODRINTH,
		Platform:    "modrinth",
		ProjectID:   "P7dR8mSH",
		VersionID:   "current",
		Hash:        "0000",
		HashAlgo:    "sha1",
		URL:         "https://cdn.modrinth.com/.../current.jar",
		Update: &ModUpdate{
			LatestVersion:     "0.116.0",
			LatestVersionId:   "new",
			LatestFileName:    "fabric-api-0.116.0+1.21.4.jar",
			DownloadUrl:       "https://cdn.modrinth.com/.../new.jar",
			LatestHash:        "ffff",
			LatestHashAlgo:    "sha1",
			LatestDisplayName: "0.116.0",
			Ignored:           false,
		},
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := ReadModMetadata(dataPath, "fabric-api")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Update == nil {
		t.Fatal("Update section lost on round-trip")
	}
	if out.Update.LatestVersionId != "new" {
		t.Errorf("LatestVersionId = %q", out.Update.LatestVersionId)
	}
	if out.Update.LatestFileName != "fabric-api-0.116.0+1.21.4.jar" {
		t.Errorf("LatestFileName = %q", out.Update.LatestFileName)
	}
	if out.Update.LatestHash != "ffff" {
		t.Errorf("LatestHash = %q", out.Update.LatestHash)
	}
	if out.FileName != "fabric-api-0.115.0+1.21.4.jar" {
		t.Errorf("FileName not preserved: %q", out.FileName)
	}
}

// FindMetadataByFileName scans the .index dir for a .pw.toml whose
// stored `filename` field matches. It must find the metadata even
// when the .pw.toml is keyed by the indexer slug rather than the
// file name slug.
func TestFindMetadataByFileName(t *testing.T) {
	dataPath := t.TempDir()
	// Write a .pw.toml with indexer slug "geckolib" but file name
	// "geckolib-fabric-26.3-5.5.6.jar" (a downgrade from 5.5.7 → 5.5.6).
	m := ModMetadata{
		Slug:     "geckolib",
		FileName: "geckolib-fabric-26.3-5.5.6.jar",
		Source:   v1.ModSource_MOD_SOURCE_CURSEFORGE,
		Platform: "curseforge",
	}
	if err := WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Reading by the OLD file name slug must NOT find it (slug mismatch
	// on the legacy key).
	if got, _ := ReadModMetadata(dataPath, "geckolib-fabric-26.3-5.5.6"); got != nil {
		t.Errorf("ReadModMetadata(file-slug) should be nil for indexer-slug key, got %+v", got)
	}
	// Reading by the indexer slug must find it.
	if got, _ := ReadModMetadata(dataPath, "geckolib"); got == nil {
		t.Error("ReadModMetadata(slug) should find the indexer-slug key")
	}
	// FindMetadataByFileName finds it regardless of which slug the
	// .pw.toml is keyed by.
	if got, err := FindMetadataByFileName(dataPath, "geckolib-fabric-26.3-5.5.6.jar"); err != nil || got == nil {
		t.Errorf("FindMetadataByFileName: err = %v, got = %+v", err, got)
	}
	// No match for an unknown file.
	if got, _ := FindMetadataByFileName(dataPath, "does-not-exist.jar"); got != nil {
		t.Errorf("FindMetadataByFileName should be nil for unknown file, got %+v", got)
	}
	// Empty data path / missing dir must not error.
	if got, err := FindMetadataByFileName(t.TempDir(), "anything.jar"); err != nil || got != nil {
		t.Errorf("missing dir: err = %v, got = %+v", err, got)
	}
}
