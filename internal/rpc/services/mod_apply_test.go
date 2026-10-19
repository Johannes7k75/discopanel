package services

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"connectrpc.com/connect"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/metrics"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/config"
	"github.com/discohaus/discopanel/pkg/logger"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/discohaus/discopanel/pkg/transfer"
	"github.com/discohaus/discopanel/pkg/utils"
)

// modTestServer creates a server row pointing at a temp data path with
// a `mods/` folder pre-populated with one fake jar + matching .pw.toml
// carrying a cached update advertisement. Returns the server so the
// caller can drive the handler against it.
func modTestServer(t *testing.T, store *storage.Store, opts ...func(*v1.Server)) *v1.Server {
	t.Helper()
	dataPath := t.TempDir()
	modsDir := filepath.Join(dataPath, "mods")
	if err := os.MkdirAll(modsDir, 0o755); err != nil {
		t.Fatalf("mkdir mods: %v", err)
	}
	server := &v1.Server{
		Id:        "test-server",
		Name:      "test",
		ModLoader: v1.ModLoader_MOD_LOADER_FABRIC,
		McVersion: "1.21.1",
		DataPath:  dataPath,
	}
	for _, o := range opts {
		o(server)
	}
	if err := store.CreateServer(context.Background(), server); err != nil {
		t.Fatalf("create server: %v", err)
	}
	return server
}

// dropMod writes a fake jar and a .pw.toml with a cached update
// advertisement. dataPath is the server's data root (the .pw.toml
// lives at <dataPath>/mods/.index/<slug>.pw.toml). slug is the
// indexer project name (e.g. "fabric-api") and storedFilename is the
// actual jar name on disk (e.g. "fabric-api-0.160.5+26.3.jar").
func dropMod(t *testing.T, dataPath, modsDir, slug, storedFilename, latestFileName string) {
	t.Helper()
	jarPath := filepath.Join(modsDir, storedFilename)
	if err := os.WriteFile(jarPath, []byte("not-a-real-jar-but-enough-for-the-scan"), 0o644); err != nil {
		t.Fatalf("write jar: %v", err)
	}
	meta := provisioner.ModMetadata{
		Slug:      slug,
		FileName:  storedFilename,
		Platform:  "modrinth",
		ProjectID: "P7dR8mSH",
		VersionID: "current",
		Hash:      "0000000000000000000000000000000000000000",
		HashAlgo:  "sha1",
		URL:       "https://example.invalid/current.jar",
		Update: &provisioner.ModUpdate{
			LatestVersion:     "0.163.0",
			LatestVersionId:   "new",
			LatestFileName:    latestFileName,
			DownloadUrl:       "https://example.invalid/new.jar",
			LatestHash:        "1111111111111111111111111111111111111111",
			LatestHashAlgo:    "sha1",
			LatestDisplayName: "0.163.0",
		},
	}
	if err := provisioner.WriteModMetadata(dataPath, meta); err != nil {
		t.Fatalf("write pw.toml: %v", err)
	}
}

func newTestModService(t *testing.T, store *storage.Store) *ModService {
	t.Helper()
	cfg := &config.Config{Server: config.ServerConfig{UserAgent: "test"}}
	return NewModService(store, nil, cfg, nil, nil, nil, nil)
}

// sourceForPlatform must accept both the indexer registry name
// ("fuego" — returned by indexers.ModIndexerName for CURSEFORGE) and
// the historical fingerprint name ("curseforge"). The indexer install
// and change-version paths pass the former; the fingerprint path
// passes the latter. If either spelling falls through to MANUAL the
// resulting .pw.toml is suppressed entirely and the mod shows up with
// no provider in the Mods tab — which is exactly the field bug where
// CurseForge installs landed without a .pw.toml.
func TestSourceForPlatform_AcceptsBothSpellings(t *testing.T) {
	cases := map[string]v1.ModSource{
		"fuego":      v1.ModSource_MOD_SOURCE_CURSEFORGE,
		"curseforge": v1.ModSource_MOD_SOURCE_CURSEFORGE,
		"modrinth":   v1.ModSource_MOD_SOURCE_MODRINTH,
		"":           v1.ModSource_MOD_SOURCE_MANUAL,
		"unknown":    v1.ModSource_MOD_SOURCE_MANUAL,
	}
	for in, want := range cases {
		if got := sourceForPlatform(in); got != want {
			t.Errorf("sourceForPlatform(%q) = %v, want %v", in, got, want)
		}
	}
}

// indexerPlatform must translate the ModIndexer to the platform
// string the .pw.toml format actually understands. The indexer
// registry name is "fuego" for CurseForge, but the render / parser
// only recognize "curseforge" / "modrinth". Without this translation
// a CurseForge install writes mode = "url" and a [update.modrinth]
// section, the parser then reads it back as Platform = "modrinth",
// and the Mods tab shows the mod as Modrinth.
func TestIndexerPlatform(t *testing.T) {
	cases := map[v1.ModIndexer]string{
		v1.ModIndexer_MOD_INDEXER_CURSEFORGE:  "curseforge",
		v1.ModIndexer_MOD_INDEXER_MODRINTH:    "modrinth",
		v1.ModIndexer_MOD_INDEXER_UNSPECIFIED: "",
	}
	for in, want := range cases {
		if got := indexerPlatform(in); got != want {
			t.Errorf("indexerPlatform(%v) = %q, want %q", in, got, want)
		}
	}
}

// loaderNameForServer maps a server-side ModLoader enum to the
// loader facet name the indexers use ("forge", "fabric", "quilt",
// "neoforge"). Anything else is empty so the indexer doesn't filter
// on it.
func TestLoaderNameForServer(t *testing.T) {
	cases := map[v1.ModLoader]string{
		v1.ModLoader_MOD_LOADER_FORGE:    "forge",
		v1.ModLoader_MOD_LOADER_FABRIC:   "fabric",
		v1.ModLoader_MOD_LOADER_QUILT:    "quilt",
		v1.ModLoader_MOD_LOADER_NEOFORGE: "neoforge",
		v1.ModLoader_MOD_LOADER_VANILLA:  "",
		v1.ModLoader_MOD_LOADER_PAPER:    "",
	}
	for in, want := range cases {
		if got := loaderNameForServer(in); got != want {
			t.Errorf("loaderNameForServer(%v) = %q, want %q", in, got, want)
		}
	}
}

// platformFromSource is the inverse of sourceForPlatform and is used
// by the bulk-apply-update path, which already knows the mod's
// ModSource but must produce a platform string for the .pw.toml
// without going through the update's hash algo (sha1 for CurseForge
// via BestHash, which would re-flip the platform to modrinth).
func TestPlatformFromSource(t *testing.T) {
	cases := map[v1.ModSource]string{
		v1.ModSource_MOD_SOURCE_CURSEFORGE:  "curseforge",
		v1.ModSource_MOD_SOURCE_MODRINTH:    "modrinth",
		v1.ModSource_MOD_SOURCE_MODPACK:     "",
		v1.ModSource_MOD_SOURCE_MANUAL:      "",
		v1.ModSource_MOD_SOURCE_UNSPECIFIED: "",
	}
	for in, want := range cases {
		if got := platformFromSource(in); got != want {
			t.Errorf("platformFromSource(%v) = %q, want %q", in, got, want)
		}
	}
}

// End-to-end render check: a CurseForge install must produce a
// .pw.toml that round-trips back to Source = MOD_SOURCE_CURSEFORGE.
// This is the exact shape geckolib was failing: mode = "url",
// [update.modrinth], parsed back as Source = Modrinth.
func TestRenderReadModMetadata_CurseForgeInstallShape(t *testing.T) {
	dataPath := t.TempDir()
	m := provisioner.ModMetadata{
		Slug:        "geckolib",
		FileName:    "geckolib-fabric-26.3-5.5.7.jar",
		DisplayName: "GeckoLib",
		Source:      v1.ModSource_MOD_SOURCE_CURSEFORGE,
		Platform:    "curseforge",
		ProjectID:   "288407",
		VersionID:   "6789012",
		Hash:        "1234567890",
		HashAlgo:    "murmur2",
		URL:         "https://edge.forgecdn.net/files/6789/12/geckolib-fabric-26.3-5.5.7.jar",
		MCVersions:  []string{"1.21.1", "1.21.4"},
		Loaders:     []string{"fabric"},
	}
	if err := provisioner.WriteModMetadata(dataPath, m); err != nil {
		t.Fatalf("write: %v", err)
	}
	out, err := provisioner.ReadModMetadata(dataPath, "geckolib")
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if out.Source != v1.ModSource_MOD_SOURCE_CURSEFORGE {
		t.Errorf("source round-trip lost: got %v, want CURSEFORGE", out.Source)
	}
	if out.Platform != "curseforge" {
		t.Errorf("platform round-trip lost: got %q", out.Platform)
	}
	if out.ProjectID != "288407" || out.VersionID != "6789012" {
		t.Errorf("curseforge ids lost: %+v", out)
	}
	if out.HashAlgo != "murmur2" {
		t.Errorf("hash algo round-trip lost: got %q", out.HashAlgo)
	}
}

// ApplyModUpdates must rehydrate the cached update advertisement from
// the .pw.toml before it decides whether a requested file can be
// updated. Without the adopt call the loop's `m.Update == nil` branch
// fires for every mod and the response lists the file in `failed` —
// which was the exact bug the field test caught. The regression guard
// runs the same scan+adopt sequence the handler does, without going
// near the real downloader.
func TestApplyModUpdates_RehydratesCachedUpdate(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "mods.db")
	cfg.Database.AutoMigrate = true
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	server := modTestServer(t, store)
	modsDir := filepath.Join(server.DataPath, "mods")
	dropMod(t, server.DataPath, modsDir, "fabric-api", "fabric-api-0.160.5+26.3.jar", "fabric-api-0.163.0+26.3.jar")

	// Same scan sequence the handler uses.
	scanned := scanModDir(server.Id, modsDir, server.ModLoader, true)
	if len(scanned) != 1 {
		t.Fatalf("want 1 scanned mod, got %d", len(scanned))
	}
	if scanned[0].Update != nil {
		t.Fatalf("scanned mod already has Update before adopt: %+v", scanned[0].Update)
	}
	// Same adopt call the handler must make per-row.
	adoptFromMetadata(server, scanned[0].FileName, scanned[0])
	if scanned[0].Update == nil {
		t.Fatal("scanned mod has no Update after adoptFromMetadata — cached advertisement not rehydrated; ApplyModUpdates will mark every requested file as failed")
	}
	if scanned[0].Update.LatestFileName != "fabric-api-0.163.0+26.3.jar" {
		t.Errorf("latest-file-name not rehydrated: %q", scanned[0].Update.LatestFileName)
	}
	if scanned[0].Update.LatestVersionId != "new" {
		t.Errorf("latest-version-id not rehydrated: %q", scanned[0].Update.LatestVersionId)
	}
	if scanned[0].Update.DownloadUrl != "https://example.invalid/new.jar" {
		t.Errorf("download-url not rehydrated: %q", scanned[0].Update.DownloadUrl)
	}
}

func TestApplyModUpdatesHandlerReplacesAndPersistsProviderHash(t *testing.T) {
	for _, tc := range []struct {
		name               string
		source             v1.ModSource
		platform, hashAlgo string
	}{
		{name: "modrinth", source: v1.ModSource_MOD_SOURCE_MODRINTH, platform: "modrinth", hashAlgo: "sha1"},
		{name: "curseforge", source: v1.ModSource_MOD_SOURCE_CURSEFORGE, platform: "curseforge", hashAlgo: "sha1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			cfg := &config.Config{}
			cfg.Database.Path = filepath.Join(t.TempDir(), "mods.db")
			cfg.Database.AutoMigrate = true
			cfg.Storage.TempDir = t.TempDir()
			cfg.Storage.DataDir = t.TempDir()
			store, err := storage.NewSQLiteStore(cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			server := modTestServer(t, store)
			modsDir := filepath.Join(server.DataPath, "mods")
			oldName, newName := "old-mod.jar", "new-mod.jar"
			dropMod(t, server.DataPath, modsDir, "test-mod", oldName, newName)
			newBytes := []byte("downloaded replacement bytes")
			sum := sha1.Sum(newBytes)
			hash := hex.EncodeToString(sum[:])
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(newBytes) }))
			defer upstream.Close()
			if err := provisioner.WriteModMetadata(server.DataPath, provisioner.ModMetadata{
				Slug: "test-mod", FileName: oldName, DisplayName: "Test Mod", Source: tc.source, Platform: tc.platform,
				ProjectID: "project-1", VersionID: "old-version", Hash: "old-hash", HashAlgo: tc.hashAlgo, URL: "https://example.invalid/old.jar",
				Update: &provisioner.ModUpdate{LatestVersion: "2.0", LatestVersionId: "new-version", LatestFileName: newName, DownloadUrl: upstream.URL, LatestHash: hash, LatestHashAlgo: "sha1"},
			}); err != nil {
				t.Fatal(err)
			}
			log := logger.New()
			rec := metrics.NewRecorder(store, log)
			prov := provisioner.New(store, nil, cfg, rec, log)
			svc := NewModService(store, nil, cfg, nil, prov, rec, log)
			resp, err := svc.ApplyModUpdates(ctx, connect.NewRequest(&v1.ApplyModUpdatesRequest{ServerId: server.Id, FileNames: []string{oldName}}))
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Msg.Failed) != 0 || len(resp.Msg.Mods) != 1 {
				t.Fatalf("response failed=%v mods=%d", resp.Msg.Failed, len(resp.Msg.Mods))
			}
			gotBytes, err := os.ReadFile(filepath.Join(modsDir, newName))
			if err != nil {
				t.Fatal(err)
			}
			if string(gotBytes) != string(newBytes) {
				t.Fatalf("new jar bytes=%q", gotBytes)
			}
			if _, err := os.Stat(filepath.Join(modsDir, oldName)); !os.IsNotExist(err) {
				t.Fatalf("old jar still exists (stat err=%v)", err)
			}
			mod := resp.Msg.Mods[0]
			if mod.FileName != newName || mod.Version != "2.0" || mod.SourceVersionId != "new-version" || mod.Update != nil || mod.DisplayName != "Test Mod" {
				t.Fatalf("response mod not refreshed: %+v", mod)
			}
			metadata, err := provisioner.ReadModMetadata(server.DataPath, "test-mod")
			if err != nil {
				t.Fatal(err)
			}
			wantHash, wantAlgo := hash, "sha1"
			if tc.source == v1.ModSource_MOD_SOURCE_CURSEFORGE {
				fp, err := utils.CFFingerprintFile(filepath.Join(modsDir, newName))
				if err != nil {
					t.Fatal(err)
				}
				wantHash, wantAlgo = strconv.FormatUint(uint64(fp), 10), "murmur2"
			}
			if metadata.Source != tc.source || metadata.Platform != tc.platform || metadata.Hash != wantHash || metadata.HashAlgo != wantAlgo || metadata.Update != nil || metadata.DisplayName != "Test Mod" {
				t.Fatalf("persisted metadata = %+v; hash/algo want %s/%s", metadata, wantHash, wantAlgo)
			}
			if mod.SourceHash != wantHash || mod.SourceHashAlgo != wantAlgo {
				t.Fatalf("response source hash/algo = %s/%s want %s/%s", mod.SourceHash, mod.SourceHashAlgo, wantHash, wantAlgo)
			}
		})
	}
}

func TestApplyModUpdatesKeepsDisabledModDisabled(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "mods.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.TempDir = t.TempDir()
	cfg.Storage.DataDir = t.TempDir()
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	server := modTestServer(t, store)
	modsDir := filepath.Join(server.DataPath, "mods")
	disabledDir := modsDir + "_disabled"
	if err := os.MkdirAll(disabledDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldName, newName := "old-mod.jar", "new-mod.jar"
	dropMod(t, server.DataPath, modsDir, "test-mod", oldName, newName)
	if err := os.Rename(filepath.Join(modsDir, oldName), filepath.Join(disabledDir, oldName)); err != nil {
		t.Fatal(err)
	}
	newBytes := []byte("downloaded replacement bytes")
	sum := sha1.Sum(newBytes)
	hash := hex.EncodeToString(sum[:])
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(newBytes) }))
	defer upstream.Close()
	if err := provisioner.WriteModMetadata(server.DataPath, provisioner.ModMetadata{
		Slug: "test-mod", FileName: oldName, DisplayName: "Test Mod", Source: v1.ModSource_MOD_SOURCE_MODRINTH, Platform: "modrinth",
		ProjectID: "project-1", VersionID: "old-version", Hash: "old-hash", HashAlgo: "sha1", URL: "https://example.invalid/old.jar",
		Update: &provisioner.ModUpdate{LatestVersion: "2.0", LatestVersionId: "new-version", LatestFileName: newName, DownloadUrl: upstream.URL, LatestHash: hash, LatestHashAlgo: "sha1"},
	}); err != nil {
		t.Fatal(err)
	}
	log := logger.New()
	rec := metrics.NewRecorder(store, log)
	prov := provisioner.New(store, nil, cfg, rec, log)
	svc := NewModService(store, nil, cfg, nil, prov, rec, log)
	resp, err := svc.ApplyModUpdates(ctx, connect.NewRequest(&v1.ApplyModUpdatesRequest{ServerId: server.Id, FileNames: []string{oldName}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Msg.Failed) != 0 || len(resp.Msg.Mods) != 1 {
		t.Fatalf("response failed=%v mods=%d", resp.Msg.Failed, len(resp.Msg.Mods))
	}
	if _, err := os.Stat(filepath.Join(modsDir, newName)); !os.IsNotExist(err) {
		t.Fatalf("new jar unexpectedly enabled (stat err=%v)", err)
	}
	gotBytes, err := os.ReadFile(filepath.Join(disabledDir, newName))
	if err != nil || string(gotBytes) != string(newBytes) {
		t.Fatalf("new disabled jar bytes=%q err=%v", gotBytes, err)
	}
	if _, err := os.Stat(filepath.Join(disabledDir, oldName)); !os.IsNotExist(err) {
		t.Fatalf("old disabled jar still exists (stat err=%v)", err)
	}
	mod := resp.Msg.Mods[0]
	if mod.FileName != newName || mod.Enabled || mod.Version != "2.0" || mod.Id != modEntryID(server.Id, newName) {
		t.Fatalf("response mod did not retain disabled state / refresh identity: %+v", mod)
	}
}

func TestApplyModUpdatesDownloadFailureLeavesOldJar(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "mods.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.TempDir = t.TempDir()
	cfg.Storage.DataDir = t.TempDir()
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := modTestServer(t, store)
	modsDir := filepath.Join(server.DataPath, "mods")
	oldName, newName := "old-mod.jar", "new-mod.jar"
	dropMod(t, server.DataPath, modsDir, "test-mod", oldName, newName)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "download failed", http.StatusBadGateway) }))
	defer upstream.Close()
	if err := provisioner.WriteModMetadata(server.DataPath, provisioner.ModMetadata{Slug: "test-mod", FileName: oldName, Source: v1.ModSource_MOD_SOURCE_MODRINTH, Platform: "modrinth", ProjectID: "p", VersionID: "old", Hash: "old", HashAlgo: "sha1", Update: &provisioner.ModUpdate{LatestVersionId: "new", LatestFileName: newName, DownloadUrl: upstream.URL, LatestHash: "deadbeef", LatestHashAlgo: "sha1"}}); err != nil {
		t.Fatal(err)
	}
	log := logger.New()
	rec := metrics.NewRecorder(store, log)
	prov := provisioner.New(store, nil, cfg, rec, log)
	svc := NewModService(store, nil, cfg, nil, prov, rec, log)
	resp, err := svc.ApplyModUpdates(context.Background(), connect.NewRequest(&v1.ApplyModUpdatesRequest{ServerId: server.Id, FileNames: []string{oldName}}))
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Msg.Failed) != 1 || resp.Msg.Failed[0] != oldName {
		t.Fatalf("failed=%v, want old filename", resp.Msg.Failed)
	}
	if got, err := os.ReadFile(filepath.Join(modsDir, oldName)); err != nil || len(got) == 0 {
		t.Fatalf("old jar lost after failed download: bytes=%d err=%v", len(got), err)
	}
	if _, err := os.Stat(filepath.Join(modsDir, newName)); !os.IsNotExist(err) {
		t.Fatalf("new jar unexpectedly exists (stat err=%v)", err)
	}
}

func TestImportUploadedModRemainsManualAndClearsStaleMetadata(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "mods.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.TempDir = t.TempDir()
	cfg.Storage.DataDir = t.TempDir()
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	server := modTestServer(t, store)

	filename := "known-mod.jar"
	if err := provisioner.WriteModMetadata(server.DataPath, provisioner.ModMetadata{
		// Legacy metadata is keyed by filename-derived slug and may omit
		// filename, so FindMetadataByFileName cannot locate it.
		Slug: "known-mod", DisplayName: "Known Mod", Source: v1.ModSource_MOD_SOURCE_MODRINTH,
		Platform: "modrinth", ProjectID: "project-id", VersionID: "version-id",
	}); err != nil {
		t.Fatal(err)
	}
	log := logger.New()
	rec := metrics.NewRecorder(store, log)
	uploads := transfer.NewUploadManager(cfg.Storage.TempDir, time.Minute, 0, log)
	t.Cleanup(uploads.Stop)
	session, err := uploads.InitSession(filename, int64(len("uploaded jar")), int32(len("uploaded jar")))
	if err != nil {
		t.Fatal(err)
	}
	if completed, err := uploads.WriteChunk(session.ID, 0, []byte("uploaded jar")); err != nil || !completed {
		t.Fatalf("complete upload: completed=%v err=%v", completed, err)
	}
	svc := NewModService(store, nil, cfg, uploads, nil, rec, log)
	resp, err := svc.ImportUploadedMod(ctx, connect.NewRequest(&v1.ImportUploadedModRequest{ServerId: server.Id, UploadSessionId: session.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Msg.Mod.ModSource != v1.ModSource_MOD_SOURCE_MANUAL {
		t.Fatalf("uploaded mod source=%v, want MANUAL", resp.Msg.Mod.ModSource)
	}
	if resp.Msg.Message != "Mod uploaded successfully" {
		t.Fatalf("unexpected upload message %q", resp.Msg.Message)
	}
	if metadata, err := provisioner.ReadModMetadata(server.DataPath, "known-mod"); err != nil || metadata != nil {
		t.Fatal("stale provider metadata remains after manual replacement")
	}
	listed, err := svc.ListMods(ctx, connect.NewRequest(&v1.ListModsRequest{ServerId: server.Id}))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.Mods) != 1 || listed.Msg.Mods[0].ModSource == v1.ModSource_MOD_SOURCE_MODRINTH || listed.Msg.Mods[0].ModSource == v1.ModSource_MOD_SOURCE_CURSEFORGE {
		t.Fatalf("ListMods restored provider assignment: %+v", listed.Msg.Mods)
	}
}
