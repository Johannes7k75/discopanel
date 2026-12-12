package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/metrics"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/config"
	"github.com/discohaus/discopanel/pkg/hub"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/indexers/modrinth"
	"github.com/discohaus/discopanel/pkg/logger"
	"github.com/discohaus/discopanel/pkg/packwiz"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

type stubModCatalog struct {
	projects map[string]indexers.ModProject
	versions map[string][]indexers.ModVersion
}

func (s *stubModCatalog) SearchMods(context.Context, indexers.ModSearchOptions) (*indexers.ModSearchResult, error) {
	return &indexers.ModSearchResult{}, nil
}

func (s *stubModCatalog) GetMod(_ context.Context, projectID string) (*indexers.ModProject, error) {
	p, ok := s.projects[projectID]
	if !ok {
		return nil, fmt.Errorf("missing project %s", projectID)
	}
	return &p, nil
}

func (s *stubModCatalog) GetMods(_ context.Context, projectIDs []string) ([]indexers.ModProject, error) {
	var out []indexers.ModProject
	for _, id := range projectIDs {
		if p, ok := s.projects[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *stubModCatalog) GetModVersions(_ context.Context, projectID string, _, _ []string) ([]indexers.ModVersion, error) {
	return s.versions[projectID], nil
}

func (s *stubModCatalog) GetModVersion(_ context.Context, projectID, versionID string) (*indexers.ModVersion, error) {
	for i := range s.versions[projectID] {
		if s.versions[projectID][i].ID == versionID {
			v := s.versions[projectID][i]
			return &v, nil
		}
	}
	return nil, fmt.Errorf("missing version %s/%s", projectID, versionID)
}

func (s *stubModCatalog) ResolveModDownloadURL(_ context.Context, _ string, version *indexers.ModVersion) (string, error) {
	return version.DownloadURL, nil
}

func TestPickUpdateCandidateChannels(t *testing.T) {
	t1 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	t4 := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)

	versions := []indexers.ModVersion{
		{ID: "v-alpha", VersionNumber: "4.0-alpha", ReleaseType: "alpha", FileDate: t4},
		{ID: "v-beta", VersionNumber: "3.0-beta", ReleaseType: "beta", FileDate: t3},
		{ID: "v-rel2", VersionNumber: "2.0", ReleaseType: "release", FileDate: t2},
		{ID: "v-rel1", VersionNumber: "1.0", ReleaseType: "release", FileDate: t1},
	}

	// Release channel skips newer alpha & beta, picks v-rel2.
	if got := pickUpdateCandidate(versions, "v-rel1", "release", false); got == nil || got.ID != "v-rel2" {
		t.Fatalf("release channel got %+v, want v-rel2", got)
	}
	// Already on newest release: nil unless unstable included.
	if got := pickUpdateCandidate(versions, "v-rel2", "release", false); got != nil {
		t.Fatalf("expected nil when already at newest release, got %+v", got)
	}
	if got := pickUpdateCandidate(versions, "v-rel2", "release", true); got == nil || got.ID != "v-alpha" {
		t.Fatalf("includeUnstable expected v-alpha, got %+v", got)
	}
	// Beta channel accepts release or beta, skips alpha.
	if got := pickUpdateCandidate(versions, "v-rel2", "beta", false); got == nil || got.ID != "v-beta" {
		t.Fatalf("beta channel got %+v, want v-beta", got)
	}
	// Alpha channel accepts any newer release.
	if got := pickUpdateCandidate(versions, "v-beta", "alpha", false); got == nil || got.ID != "v-alpha" {
		t.Fatalf("alpha channel got %+v, want v-alpha", got)
	}
	// Yanked / missing installed version (e.g. after MC upgrade) picks newest compatible release.
	if got := pickUpdateCandidate(versions, "v-old-mc", "release", false); got == nil || got.ID != "v-rel2" {
		t.Fatalf("missing installed version got %+v, want v-rel2", got)
	}
}

func TestResolveInstallPlanTransitiveDepsCyclesAndSkips(t *testing.T) {
	stub := &stubModCatalog{
		projects: map[string]indexers.ModProject{
			"modA":     {Provider: "modrinth", ID: "modA", Slug: "mod-a", Name: "Mod A"},
			"modB":     {Provider: "modrinth", ID: "modB", Slug: "mod-b", Name: "Mod B"},
			"depC":     {Provider: "modrinth", ID: "depC", Slug: "dep-c", Name: "Dep C"},
			"depD":     {Provider: "modrinth", ID: "depD", Slug: "dep-d", Name: "Dep D"},
			"depIdx":   {Provider: "modrinth", ID: "depIdx", Slug: "dep-idx", Name: "Indexed Installed"},
			"depJar":   {Provider: "modrinth", ID: "depJar", Slug: "dep-jar", Name: "Manual Jar Installed"},
			"clientX":  {Provider: "modrinth", ID: "clientX", Slug: "client-x", Name: "Client X", IsClientOnly: true},
			"replaced": {Provider: "modrinth", ID: "replaced", Slug: "replaced-mod", Name: "Replaced Mod"},
		},
		versions: map[string][]indexers.ModVersion{
			"modA": {{
				ID: "a1", ProjectID: "modA", VersionNumber: "1.0", ReleaseType: "release", FileName: "modA.jar",
				Dependencies: []indexers.ModDependency{
					{ProjectID: "depC", Required: true},
					{ProjectID: "depIdx", Required: true},
					{ProjectID: "depJar", Required: true},
					{ProjectID: "modB", Required: true}, // already explicitly selected
				},
			}},
			"modB": {{
				ID: "b1", ProjectID: "modB", VersionNumber: "1.0", ReleaseType: "release", FileName: "modB.jar",
				Dependencies: []indexers.ModDependency{{ProjectID: "depC", Required: true}},
			}},
			"depC": {{
				ID: "c1", ProjectID: "depC", VersionNumber: "1.0", ReleaseType: "release", FileName: "depC.jar",
				// Cyclic edge back to modA + transitive edge to depD.
				Dependencies: []indexers.ModDependency{
					{ProjectID: "modA", Required: true},
					{ProjectID: "depD", Required: true},
				},
			}},
			"depD": {{
				ID: "d1", ProjectID: "depD", VersionNumber: "1.0", ReleaseType: "release", FileName: "depD.jar",
				Dependencies: []indexers.ModDependency{{ProjectID: "depC", Required: true}},
			}},
			"depIdx":   {{ID: "i1", ProjectID: "depIdx", VersionNumber: "1.0", ReleaseType: "release", FileName: "depIdx.jar"}},
			"depJar":   {{ID: "j1", ProjectID: "depJar", VersionNumber: "1.0", ReleaseType: "release", FileName: "depJar.jar"}},
			"clientX":  {{ID: "x1", ProjectID: "clientX", VersionNumber: "1.0", ReleaseType: "release", FileName: "clientX.jar", IsClientOnly: true}},
			"replaced": {{ID: "r2", ProjectID: "replaced", VersionNumber: "2.0", ReleaseType: "release", FileName: "replaced-2.0.jar"}},
		},
	}

	opener := func(p v1.ModProvider) (indexers.ModCatalog, string, error) {
		return stub, "modrinth", nil
	}

	installedByProject := map[string]installedIndexRef{
		"modrinth:depIdx": {
			modID: "id-idx",
			entry: &packwiz.ModIndex{Filename: "depIdx.jar", VersionNumber: "1.0"},
		},
		"modrinth:replaced": {
			modID: "id-rep",
			entry: &packwiz.ModIndex{Filename: "replaced-1.0.jar", VersionNumber: "1.0"},
		},
	}
	installedModIDs := map[string]bool{
		"dep_jar": true, // matches slug "dep-jar" folded
	}

	items, warnings, err := resolveInstallPlan(
		t.Context(),
		opener,
		[]*v1.ModSelection{
			{Provider: v1.ModProvider_MOD_PROVIDER_MODRINTH, ProjectId: "modA", VersionId: "a1"},
			{Provider: v1.ModProvider_MOD_PROVIDER_MODRINTH, ProjectId: "modB", VersionId: "b1"},
			{Provider: v1.ModProvider_MOD_PROVIDER_MODRINTH, ProjectId: "clientX", VersionId: "x1"},
			{Provider: v1.ModProvider_MOD_PROVIDER_MODRINTH, ProjectId: "replaced", VersionId: "r2"},
		},
		[]string{"1.21.1"},
		[]string{"fabric"},
		installedByProject,
		installedModIDs,
	)
	if err != nil {
		t.Fatalf("resolveInstallPlan failed: %v", err)
	}

	gotIDs := make([]string, len(items))
	byID := make(map[string]*v1.ResolvedModInstall, len(items))
	for i, it := range items {
		gotIDs[i] = it.ProjectId
		byID[it.ProjectId] = it
	}

	// depIdx and depJar must be skipped; modA, modB, clientX, replaced, depC, depD present once each.
	if len(items) != 6 {
		t.Fatalf("expected 6 items, got %d (%v)", len(items), gotIDs)
	}
	if byID["modB"].IsDependency {
		t.Fatalf("modB was explicitly selected, should not be marked IsDependency")
	}
	if !byID["depC"].IsDependency || !slices.Equal(byID["depC"].RequiredBy, []string{"Mod A", "Mod B", "Dep D"}) {
		t.Fatalf("unexpected depC metadata: %+v", byID["depC"])
	}
	if !byID["depD"].IsDependency || !slices.Equal(byID["depD"].RequiredBy, []string{"Dep C"}) {
		t.Fatalf("unexpected depD metadata: %+v", byID["depD"])
	}
	if rep := byID["replaced"]; rep.ReplacesModId != "id-rep" || rep.ReplacesFileName != "replaced-1.0.jar" || rep.ReplacesVersion != "1.0" {
		t.Fatalf("unexpected replacement fields: %+v", rep)
	}
	if len(warnings) == 0 {
		t.Fatalf("expected client-only warning")
	}
}

func makeTestModJarBytes(t *testing.T, modID, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("fabric.mod.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fmt.Fprintf(fw, `{"schemaVersion":1,"id":%q,"version":%q}`, modID, version)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha512Hex(data []byte) string {
	sum := sha512.Sum512(data)
	return hex.EncodeToString(sum[:])
}

func TestInstallReplacePinToggleAndDeleteLifecycle(t *testing.T) {
	jarV1 := makeTestModJarBytes(t, "lithium", "0.13.0")
	jarV2 := makeTestModJarBytes(t, "lithium", "0.13.1")
	jarV3 := makeTestModJarBytes(t, "lithium", "0.14.0")
	hashV1 := sha512Hex(jarV1)
	hashV2 := sha512Hex(jarV2)
	hashV3 := sha512Hex(jarV3)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/modrinth/v2/project/lithium":
			_ = json.NewEncoder(w).Encode(modrinth.ProjectDetails{
				ID:          "gvQqBUqZ",
				Slug:        "lithium",
				Title:       "Lithium",
				Description: "General-purpose optimization mod",
				ProjectType: "mod",
				ClientSide:  "optional",
				ServerSide:  "optional",
			})
		case "/modrinth/v2/version/v1":
			_ = json.NewEncoder(w).Encode(modrinth.Version{
				ID: "v1", ProjectID: "gvQqBUqZ", Name: "0.13.0", VersionNumber: "0.13.0",
				VersionType: "release", GameVersions: []string{"1.21.1"}, Loaders: []string{"fabric"},
				Files: []modrinth.File{{Filename: "lithium-0.13.0.jar", Primary: true, Size: int64(len(jarV1)), URL: srv.URL + "/dl/v1.jar", Hashes: modrinth.Hashes{SHA512: hashV1}}},
			})
		case "/modrinth/v2/version/v2":
			_ = json.NewEncoder(w).Encode(modrinth.Version{
				ID: "v2", ProjectID: "gvQqBUqZ", Name: "0.13.1", VersionNumber: "0.13.1",
				VersionType: "beta", GameVersions: []string{"1.21.1"}, Loaders: []string{"fabric"},
				Files: []modrinth.File{{Filename: "lithium-0.13.1.jar", Primary: true, Size: int64(len(jarV2)), URL: srv.URL + "/dl/v2.jar", Hashes: modrinth.Hashes{SHA512: hashV2}}},
			})
		case "/modrinth/v2/version/v3":
			_ = json.NewEncoder(w).Encode(modrinth.Version{
				ID: "v3", ProjectID: "gvQqBUqZ", Name: "0.14.0", VersionNumber: "0.14.0",
				VersionType: "release", GameVersions: []string{"1.21.1"}, Loaders: []string{"fabric"},
				Files: []modrinth.File{{Filename: "lithium-0.14.0.jar", Primary: true, Size: int64(len(jarV3)), URL: srv.URL + "/dl/v3.jar", Hashes: modrinth.Hashes{SHA512: hashV3}}},
			})
		case "/dl/v1.jar":
			_, _ = w.Write(jarV1)
		case "/dl/v2.jar":
			_, _ = w.Write(jarV2)
		case "/dl/v3.jar":
			_, _ = w.Write(jarV3)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := hub.Configure(hub.Settings{
		SupportBase:  hub.DefaultSupportBase,
		IndexBase:    srv.URL,
		IndexEnabled: true,
		InstallID:    "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("hub configure: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Configure(hub.Settings{SupportBase: hub.DefaultSupportBase, IndexBase: hub.DefaultIndexBase})
	})

	root := t.TempDir()
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(root, "test.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.DataDir = filepath.Join(root, "data")
	cfg.Storage.TempDir = filepath.Join(root, "tmp")
	cfg.Server.UserAgent = "discopanel-test"
	_ = os.MkdirAll(cfg.Storage.TempDir, 0755)

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("store open failed: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	log := logger.New()
	rec := metrics.NewRecorder(store, log)
	prov := provisioner.New(store, nil, cfg, rec, log)
	svc := NewModService(store, nil, cfg, nil, prov, rec, log)

	serverDataPath := filepath.Join(root, "srv")
	server := &v1.Server{
		Id:        "srv-1",
		Name:      "Fabric Test",
		ModLoader: v1.ModLoader_MOD_LOADER_FABRIC,
		McVersion: "1.21.1",
		Status:    v1.ServerStatus_SERVER_STATUS_STOPPED,
		DataPath:  serverDataPath,
	}
	if err := store.CreateServer(t.Context(), server); err != nil {
		t.Fatalf("CreateServer failed: %v", err)
	}
	modsDir := filepath.Join(serverDataPath, "mods")

	// 1. Fresh install v1
	res1, err := svc.InstallCatalogMod(t.Context(), connect.NewRequest(&v1.InstallCatalogModRequest{
		ServerId:  "srv-1",
		Provider:  v1.ModProvider_MOD_PROVIDER_MODRINTH,
		ProjectId: "lithium",
		VersionId: "v1",
	}))
	if err != nil {
		t.Fatalf("InstallCatalogMod v1 failed: %v", err)
	}
	if res1.Msg.Mod.IndexMeta == nil || res1.Msg.Mod.IndexMeta.VersionId != "v1" || !res1.Msg.Mod.Enabled {
		t.Fatalf("unexpected installed mod: %+v", res1.Msg.Mod)
	}
	if _, err := os.Stat(filepath.Join(modsDir, ".index", "lithium.pw.toml")); err != nil {
		t.Fatalf("expected lithium.pw.toml on disk: %v", err)
	}

	// 2. Pin v1 via UpdateMod
	pinned := true
	updPin, err := svc.UpdateMod(t.Context(), connect.NewRequest(&v1.UpdateModRequest{
		ServerId: "srv-1",
		ModId:    res1.Msg.Mod.Id,
		Pinned:   &pinned,
	}))
	if err != nil {
		t.Fatalf("UpdateMod pin failed: %v", err)
	}
	if updPin.Msg.Mod.IndexMeta == nil || !updPin.Msg.Mod.IndexMeta.Pinned {
		t.Fatalf("expected pinned metadata, got %+v", updPin.Msg.Mod.IndexMeta)
	}

	// 3. Replace enabled v1 with v2 -> old jar removed, pin preserved, version updated.
	res2, err := svc.InstallCatalogMod(t.Context(), connect.NewRequest(&v1.InstallCatalogModRequest{
		ServerId:     "srv-1",
		Provider:     v1.ModProvider_MOD_PROVIDER_MODRINTH,
		ProjectId:    "lithium",
		VersionId:    "v2",
		ReplaceModId: res1.Msg.Mod.Id,
	}))
	if err != nil {
		t.Fatalf("InstallCatalogMod replace v2 failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modsDir, "lithium-0.13.0.jar")); !os.IsNotExist(err) {
		t.Fatalf("expected old v1 jar deleted")
	}
	if !res2.Msg.Mod.IndexMeta.Pinned || res2.Msg.Mod.IndexMeta.VersionId != "v2" {
		t.Fatalf("expected pin preserved and version v2, got %+v", res2.Msg.Mod.IndexMeta)
	}

	// 4. Disable mod -> jar moves to mods_disabled/, .pw.toml stays in mods/.index/, ListMods retains IndexMeta.
	disabled := false
	updDis, err := svc.UpdateMod(t.Context(), connect.NewRequest(&v1.UpdateModRequest{
		ServerId: "srv-1",
		ModId:    res2.Msg.Mod.Id,
		Enabled:  &disabled,
	}))
	if err != nil {
		t.Fatalf("UpdateMod disable failed: %v", err)
	}
	if updDis.Msg.Mod.Enabled || updDis.Msg.Mod.IndexMeta == nil {
		t.Fatalf("expected disabled mod with IndexMeta, got %+v", updDis.Msg.Mod)
	}
	listResp, err := svc.ListMods(t.Context(), connect.NewRequest(&v1.ListModsRequest{ServerId: "srv-1"}))
	if err != nil || len(listResp.Msg.Mods) != 1 || listResp.Msg.Mods[0].IndexMeta == nil || listResp.Msg.Mods[0].Enabled {
		t.Fatalf("unexpected ListMods after disable: %+v, err=%v", listResp.Msg.Mods, err)
	}

	// 5. Replace disabled v2 with v3 -> lands in mods_disabled/, v2 deleted, remains disabled.
	res3, err := svc.InstallCatalogMod(t.Context(), connect.NewRequest(&v1.InstallCatalogModRequest{
		ServerId:     "srv-1",
		Provider:     v1.ModProvider_MOD_PROVIDER_MODRINTH,
		ProjectId:    "lithium",
		VersionId:    "v3",
		ReplaceModId: updDis.Msg.Mod.Id,
	}))
	if err != nil {
		t.Fatalf("InstallCatalogMod replace disabled v3 failed: %v", err)
	}
	if res3.Msg.Mod.Enabled {
		t.Fatalf("expected replaced disabled mod to stay disabled")
	}
	if _, err := os.Stat(filepath.Join(modsDir+"_disabled", "lithium-0.14.0.jar")); err != nil {
		t.Fatalf("expected v3 jar in mods_disabled: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modsDir+"_disabled", "lithium-0.13.1.jar")); !os.IsNotExist(err) {
		t.Fatalf("expected old disabled v2 jar deleted")
	}

	// 6. Delete mod -> removes both disabled jar and .pw.toml.
	if _, err := svc.DeleteMod(t.Context(), connect.NewRequest(&v1.DeleteModRequest{
		ServerId: "srv-1",
		ModId:    res3.Msg.Mod.Id,
	})); err != nil {
		t.Fatalf("DeleteMod failed: %v", err)
	}
	if entries, err := packwiz.LoadDir(modsDir); err != nil || len(entries) != 0 {
		t.Fatalf("expected .index empty after DeleteMod, got %d (err=%v)", len(entries), err)
	}
}

func TestEnrichVersionDependencies(t *testing.T) {
	stub := &stubModCatalog{
		projects: map[string]indexers.ModProject{
			"dep1": {Provider: "modrinth", ID: "dep1", Slug: "fabric-api", Name: "Fabric API", IconURL: "https://ex/fapi.png", WebsiteURL: "https://modrinth.com/mod/fabric-api"},
			"dep2": {Provider: "modrinth", ID: "dep2", Slug: "cloth-config", Name: "Cloth Config", IconURL: "https://ex/cloth.png", WebsiteURL: "https://modrinth.com/mod/cloth-config"},
		},
	}

	versions := []*v1.CatalogModVersion{
		{
			VersionId: "v1",
			Dependencies: []*v1.CatalogModDependency{
				{ProjectId: "dep1", Required: true},
				{ProjectId: "dep2", Required: false},
			},
		},
	}
	installedByProject := map[string]installedIndexRef{
		"modrinth:dep1": {modID: "m1"},
	}
	installedModIDs := map[string]bool{
		"cloth_config": true,
	}

	enrichVersionDependencies(t.Context(), stub, "modrinth", versions, installedByProject, installedModIDs, nil)

	d1 := versions[0].Dependencies[0]
	if d1.Name != "Fabric API" || d1.Slug != "fabric-api" || !d1.Installed || d1.WebsiteUrl == "" {
		t.Fatalf("unexpected enriched dep1: %+v", d1)
	}
	d2 := versions[0].Dependencies[1]
	if d2.Name != "Cloth Config" || !d2.Installed {
		t.Fatalf("unexpected enriched dep2: %+v", d2)
	}
}

func TestIdentifyModAndLinkMod(t *testing.T) {
	jarBytes := makeTestModJarBytes(t, "sodium", "0.6.0")
	jarHash := sha512Hex(jarBytes)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/modrinth/v2/version_files":
			_ = json.NewEncoder(w).Encode(map[string]modrinth.Version{
				jarHash: {
					ID:            "ver-sod-1",
					ProjectID:     "AANobbMI",
					Name:          "mc1.21.1-0.6.0",
					VersionNumber: "0.6.0",
					VersionType:   "release",
					Files: []modrinth.File{
						{Filename: "sodium-fabric-0.6.0.jar", Primary: true, URL: srv.URL + "/dl/sodium.jar"},
					},
				},
			})
		case "/modrinth/v2/project/AANobbMI":
			_ = json.NewEncoder(w).Encode(modrinth.ProjectDetails{
				ID:          "AANobbMI",
				Slug:        "sodium",
				Title:       "Sodium",
				ProjectType: "mod",
				IconURL:     "https://ex/sodium.png",
				ClientSide:  "required",
				ServerSide:  "unsupported",
			})
		case "/modrinth/v2/version/ver-sod-1":
			_ = json.NewEncoder(w).Encode(modrinth.Version{
				ID:            "ver-sod-1",
				ProjectID:     "AANobbMI",
				Name:          "mc1.21.1-0.6.0",
				VersionNumber: "0.6.0",
				VersionType:   "release",
				GameVersions:  []string{"1.21.1"},
				Loaders:       []string{"fabric"},
				Files: []modrinth.File{
					{Filename: "sodium-fabric-0.6.0.jar", Primary: true, URL: srv.URL + "/dl/sodium.jar"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := hub.Configure(hub.Settings{
		SupportBase:  hub.DefaultSupportBase,
		IndexBase:    srv.URL,
		IndexEnabled: true,
		InstallID:    "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("hub configure: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Configure(hub.Settings{SupportBase: hub.DefaultSupportBase, IndexBase: hub.DefaultIndexBase})
	})

	root := t.TempDir()
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(root, "test.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.DataDir = filepath.Join(root, "data")
	cfg.Storage.TempDir = filepath.Join(root, "tmp")
	cfg.Server.UserAgent = "discopanel-test"
	_ = os.MkdirAll(cfg.Storage.TempDir, 0755)

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("store open failed: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	log := logger.New()
	rec := metrics.NewRecorder(store, log)
	prov := provisioner.New(store, nil, cfg, rec, log)
	svc := NewModService(store, nil, cfg, nil, prov, rec, log)

	serverDataPath := filepath.Join(root, "srv")
	modsDir := filepath.Join(serverDataPath, "mods")
	_ = os.MkdirAll(modsDir, 0755)
	_ = os.WriteFile(filepath.Join(modsDir, "custom-sodium-file.jar"), jarBytes, 0644)

	if err := store.CreateServer(t.Context(), &v1.Server{
		Id:        "srv-id",
		Name:      "Test",
		ModLoader: v1.ModLoader_MOD_LOADER_FABRIC,
		McVersion: "1.21.1",
		Status:    v1.ServerStatus_SERVER_STATUS_STOPPED,
		DataPath:  serverDataPath,
	}); err != nil {
		t.Fatal(err)
	}

	modID := modEntryID("srv-id", "custom-sodium-file.jar")

	// 1. IdentifyMod is read-only and returns match without creating .pw.toml.
	idRes, err := svc.IdentifyMod(t.Context(), connect.NewRequest(&v1.IdentifyModRequest{
		ServerId: "srv-id",
		ModId:    modID,
	}))
	if err != nil {
		t.Fatalf("IdentifyMod failed: %v", err)
	}
	if len(idRes.Msg.Matches) != 1 || idRes.Msg.Matches[0].ProjectId != "AANobbMI" || idRes.Msg.Matches[0].Name != "Sodium" {
		t.Fatalf("unexpected IdentifyMod matches: %+v", idRes.Msg.Matches)
	}
	if entries, _ := packwiz.LoadDir(modsDir); len(entries) != 0 {
		t.Fatalf("IdentifyMod must be read-only, found %d .pw.toml entries", len(entries))
	}

	// 2. LinkMod writes .pw.toml preserving existing jar filename on disk.
	linkRes, err := svc.LinkMod(t.Context(), connect.NewRequest(&v1.LinkModRequest{
		ServerId:  "srv-id",
		ModId:     modID,
		Provider:  v1.ModProvider_MOD_PROVIDER_MODRINTH,
		ProjectId: "AANobbMI",
		VersionId: "ver-sod-1",
	}))
	if err != nil {
		t.Fatalf("LinkMod failed: %v", err)
	}
	if linkRes.Msg.Mod.IndexMeta == nil || linkRes.Msg.Mod.IndexMeta.ProjectId != "AANobbMI" || linkRes.Msg.Mod.FileName != "custom-sodium-file.jar" {
		t.Fatalf("unexpected LinkMod result: %+v", linkRes.Msg.Mod)
	}
	entry, err := packwiz.FindByFilename(modsDir, "custom-sodium-file.jar")
	if err != nil || entry == nil || entry.Update.Modrinth == nil || entry.Update.Modrinth.Version != "ver-sod-1" {
		t.Fatalf("expected persisted .pw.toml for custom-sodium-file.jar, got %+v (err=%v)", entry, err)
	}
}
