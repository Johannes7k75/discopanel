package packwiz

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRoundTripModrinthAndCurseForge(t *testing.T) {
	modsDir := t.TempDir()

	mr := &ModIndex{
		Filename:      "lithium-fabric-mc1.21.1-0.13.1.jar",
		Name:          "Lithium",
		Side:          "both",
		Pin:           true,
		Slug:          "lithium",
		Loaders:       []string{"fabric"},
		McVersions:    []string{"1.21.1"},
		ReleaseType:   "release",
		VersionNumber: "mc1.21.1-0.13.1",
		Download: DownloadInfo{
			Hash:       "abcdef1234567890",
			HashFormat: "sha512",
			Mode:       "url",
			URL:        "https://cdn.modrinth.com/data/gvQqBUqZ/versions/abc/lithium-fabric-mc1.21.1-0.13.1.jar",
		},
		Update: UpdateInfo{
			Modrinth: &ModrinthUpdate{
				ModID:   "gvQqBUqZ",
				Version: "abc123",
			},
		},
	}

	mrPath, err := Write(modsDir, mr)
	if err != nil {
		t.Fatalf("Write modrinth failed: %v", err)
	}
	if filepath.Base(mrPath) != "lithium.pw.toml" {
		t.Fatalf("unexpected modrinth file name: %s", filepath.Base(mrPath))
	}

	cf := &ModIndex{
		Filename:      "jei-1.21.1-neoforge-19.21.0.247.jar",
		Name:          "Just Enough Items (JEI)",
		Side:          "both",
		Slug:          "jei",
		Loaders:       []string{"neoforge"},
		McVersions:    []string{"1.21.1"},
		ReleaseType:   "beta",
		VersionNumber: "19.21.0.247",
		Download: DownloadInfo{
			Hash:       "deadbeef",
			HashFormat: "sha1",
			Mode:       "metadata:curseforge",
		},
		Update: UpdateInfo{
			CurseForge: &CurseForgeUpdate{
				ProjectID: 238222,
				FileID:    5846810,
			},
		},
	}

	cfPath, err := Write(modsDir, cf)
	if err != nil {
		t.Fatalf("Write curseforge failed: %v", err)
	}
	if filepath.Base(cfPath) != "jei.pw.toml" {
		t.Fatalf("unexpected curseforge file name: %s", filepath.Base(cfPath))
	}

	entries, err := LoadDir(modsDir)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	loadedMR, err := FindByFilename(modsDir, mr.Filename)
	if err != nil || loadedMR == nil {
		t.Fatalf("FindByFilename modrinth failed: %v, entry=%v", err, loadedMR)
	}
	if loadedMR.Provider() != ProviderModrinth || loadedMR.ProjectID() != "gvQqBUqZ" || loadedMR.VersionID() != "abc123" {
		t.Fatalf("unexpected modrinth metadata: provider=%s project=%s version=%s", loadedMR.Provider(), loadedMR.ProjectID(), loadedMR.VersionID())
	}
	if !loadedMR.Pin || loadedMR.VersionNumber != "mc1.21.1-0.13.1" || loadedMR.ReleaseType != "release" {
		t.Fatalf("lost prism fields on round-trip: %+v", loadedMR)
	}
	if !slices.Equal(loadedMR.Loaders, []string{"fabric"}) || !slices.Equal(loadedMR.McVersions, []string{"1.21.1"}) {
		t.Fatalf("unexpected loaders/mcVersions: %v / %v", loadedMR.Loaders, loadedMR.McVersions)
	}
	if loadedMR.WebsiteURL() != "https://modrinth.com/mod/lithium" {
		t.Fatalf("unexpected website URL: %s", loadedMR.WebsiteURL())
	}

	loadedCF, err := FindByProject(modsDir, ProviderCurseForge, "238222")
	if err != nil || loadedCF == nil {
		t.Fatalf("FindByProject curseforge failed: %v, entry=%v", err, loadedCF)
	}
	if loadedCF.Provider() != ProviderCurseForge || loadedCF.ProjectID() != "238222" || loadedCF.VersionID() != "5846810" {
		t.Fatalf("unexpected curseforge metadata: provider=%s project=%s version=%s", loadedCF.Provider(), loadedCF.ProjectID(), loadedCF.VersionID())
	}
	if loadedCF.WebsiteURL() != "https://www.curseforge.com/minecraft/mc-mods/jei" {
		t.Fatalf("unexpected curseforge URL: %s", loadedCF.WebsiteURL())
	}
}

func TestParsePrismFixtureWithUnknownFieldsAndMalformedSkip(t *testing.T) {
	modsDir := t.TempDir()
	indexDir := IndexDir(modsDir)
	if err := os.MkdirAll(indexDir, 0755); err != nil {
		t.Fatal(err)
	}

	prismTOML := `filename = 'fabric-api-0.105.0+1.21.1.jar'
name = 'Fabric API'
side = 'both'
pin = true
x-prismlauncher-loaders = ['fabric']
x-prismlauncher-mc-versions = ['1.21.1']
x-prismlauncher-release-type = 'release'
x-prismlauncher-version-number = '0.105.0+1.21.1'
x-prismlauncher-extra-future-field = 'ignored-gracefully'

[download]
hash = '0123456789abcdef'
hash-format = 'sha512'
mode = 'url'
url = 'https://cdn.modrinth.com/data/P7dR8mSH/versions/xyz/fabric-api-0.105.0+1.21.1.jar'

[update.modrinth]
mod-id = 'P7dR8mSH'
version = 'xyz999'
`
	if err := os.WriteFile(filepath.Join(indexDir, "fabric-api.pw.toml"), []byte(prismTOML), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "broken.pw.toml"), []byte("this is not valid = [ toml"), 0644); err != nil {
		t.Fatal(err)
	}

	entries, err := LoadDir(modsDir)
	if err != nil {
		t.Fatalf("LoadDir failed: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 valid entry (corrupt skipped), got %d", len(entries))
	}
	if entries[0].Slug != "fabric-api" || !entries[0].Pin || entries[0].VersionNumber != "0.105.0+1.21.1" {
		t.Fatalf("unexpected parsed prism fixture: %+v", entries[0])
	}
}

func TestSlugSanitizationCollisionsAndDelete(t *testing.T) {
	if got := SanitizeSlug("  My / Cool: Mod!  ", ""); got != "my-cool-mod" {
		t.Fatalf("SanitizeSlug = %q", got)
	}
	if got := SanitizeSlug("", "Some_Mod-1.2.3.jar"); got != "some_mod-1-2-3" {
		t.Fatalf("SanitizeSlug fallback = %q", got)
	}

	modsDir := t.TempDir()
	first := &ModIndex{
		Filename: "mod-a.jar",
		Name:     "Shared Slug A",
		Slug:     "shared-slug",
		Download: DownloadInfo{Hash: "111", HashFormat: "sha1", Mode: "url", URL: "https://example.com/a.jar"},
		Update:   UpdateInfo{Modrinth: &ModrinthUpdate{ModID: "projA", Version: "v1"}},
	}
	second := &ModIndex{
		Filename: "mod-b.jar",
		Name:     "Shared Slug B",
		Slug:     "shared-slug",
		Download: DownloadInfo{Hash: "222", HashFormat: "sha1", Mode: "url", URL: "https://example.com/b.jar"},
		Update:   UpdateInfo{Modrinth: &ModrinthUpdate{ModID: "projB", Version: "v1"}},
	}

	p1, err := Write(modsDir, first)
	if err != nil {
		t.Fatal(err)
	}
	p2, err := Write(modsDir, second)
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 {
		t.Fatalf("expected collision avoidance for distinct projects, both got %s", p1)
	}

	// Updating same project reuses existing path.
	first.Filename = "mod-a-v2.jar"
	p1Again, err := Write(modsDir, first)
	if err != nil {
		t.Fatal(err)
	}
	if p1Again != p1 {
		t.Fatalf("expected same project update to reuse %s, got %s", p1, p1Again)
	}

	if err := DeleteByFilename(modsDir, "mod-a-v2.jar"); err != nil {
		t.Fatalf("DeleteByFilename failed: %v", err)
	}
	entries, err := LoadDir(modsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Filename != "mod-b.jar" {
		t.Fatalf("expected only mod-b.jar remaining, got %+v", entries)
	}
}
