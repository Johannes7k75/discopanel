package fuego

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/discohaus/discopanel/pkg/hub"
)

// BestHash returns the strongest published hash. The platform
// publishes sha1 (algo 1) preferentially, then md5 (algo 2).
func TestFile_BestHash(t *testing.T) {
	cases := []struct {
		name      string
		hashes    []Hash
		wantAlgo  string
		wantValue string
	}{
		{
			name:      "empty hashes returns zero values",
			hashes:    nil,
			wantAlgo:  "",
			wantValue: "",
		},
		{
			name: "sha1 wins over md5 when both present",
			hashes: []Hash{
				{Algo: 2, Value: "md5value"},
				{Algo: 1, Value: "sha1value"},
			},
			wantAlgo:  "sha1",
			wantValue: "sha1value",
		},
		{
			name: "falls back to md5 when no sha1",
			hashes: []Hash{
				{Algo: 2, Value: "md5value"},
			},
			wantAlgo:  "md5",
			wantValue: "md5value",
		},
		{
			name: "only sha1",
			hashes: []Hash{
				{Algo: 1, Value: "abc"},
			},
			wantAlgo:  "sha1",
			wantValue: "abc",
		},
		{
			name: "algo order in input does not matter",
			hashes: []Hash{
				{Algo: 1, Value: "first"},
				{Algo: 1, Value: "second"},
			},
			wantAlgo:  "sha1",
			wantValue: "first",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &File{Hashes: tc.hashes}
			algo, sum := f.BestHash()
			if algo != tc.wantAlgo || sum != tc.wantValue {
				t.Errorf("BestHash() = (%q, %q), want (%q, %q)", algo, sum, tc.wantAlgo, tc.wantValue)
			}
		})
	}
}

// parseMurmur2 accepts decimal, hex with 0x prefix, and bare hex.
func TestParseMurmur2(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    uint32
		wantErr bool
	}{
		{name: "empty string fails", input: "", wantErr: true},
		{name: "invalid text fails", input: "not-a-number", wantErr: true},
		{name: "decimal 0", input: "0", want: 0},
		{name: "decimal 1", input: "1", want: 1},
		{name: "decimal 4294967295", input: "4294967295", want: 4294967295},
		{name: "hex with 0x prefix", input: "0xff", want: 255},
		{name: "hex with 0X prefix", input: "0Xff", want: 255},
		{name: "bare hex", input: "ff", want: 255},
		{name: "bare hex uppercase", input: "DEADBEEF", want: 0xDEADBEEF},
		{name: "hex exceeds uint32", input: "0x100000000", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMurmur2(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if !tc.wantErr && got != tc.want {
				t.Errorf("parseMurmur2(%q) = %d, want %d", tc.input, got, tc.want)
			}
		})
	}
}

// bestCFFileFromFiles picks the newest file that fits the filter and
// excludes alpha (release type 3) so it never advertises an alpha.
func TestBestCFFileFromFiles(t *testing.T) {
	old := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	new := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	both := []string{"1.21.1", "Fabric"}
	cur120 := []string{"1.20.4", "Fabric"}
	bothForge := []string{"1.21.1", "Forge"}
	cases := []struct {
		name        string
		files       []File
		gameVersion string
		loader      ModLoaderType
		wantID      int
	}{
		{
			name: "picks newest matching file",
			files: []File{
				{ID: 1, FileDate: old, ReleaseType: 1, GameVersions: both},
				{ID: 2, FileDate: new, ReleaseType: 1, GameVersions: both},
			},
			gameVersion: "1.21.1",
			loader:      ModLoaderFabric,
			wantID:      2,
		},
		{
			name: "skips alpha even if it is the newest",
			files: []File{
				{ID: 1, FileDate: old, ReleaseType: 1, GameVersions: both},
				{ID: 2, FileDate: new, ReleaseType: 3, GameVersions: both},
			},
			gameVersion: "1.21.1",
			loader:      ModLoaderFabric,
			wantID:      1,
		},
		{
			name: "skips beta even if it is newer than stable",
			files: []File{
				{ID: 1, FileDate: old, ReleaseType: 1, GameVersions: both},
				{ID: 2, FileDate: new, ReleaseType: 2, GameVersions: both},
			},
			gameVersion: "1.21.1", loader: ModLoaderFabric, wantID: 1,
		},
		{
			name: "skips files that miss the game version",
			files: []File{
				{ID: 1, FileDate: new, ReleaseType: 1, GameVersions: cur120},
				{ID: 2, FileDate: old, ReleaseType: 1, GameVersions: both},
			},
			gameVersion: "1.21.1",
			loader:      ModLoaderFabric,
			wantID:      2,
		},
		{
			name: "skips files that miss the loader",
			files: []File{
				{ID: 1, FileDate: new, ReleaseType: 1, GameVersions: bothForge},
				{ID: 2, FileDate: old, ReleaseType: 1, GameVersions: both},
			},
			gameVersion: "1.21.1",
			loader:      ModLoaderFabric,
			wantID:      2,
		},
		{
			name:        "no matching file returns nil",
			files:       []File{{ID: 1, FileDate: new, ReleaseType: 3, GameVersions: both}},
			gameVersion: "1.21.1",
			loader:      ModLoaderFabric,
			wantID:      0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := bestCFFileFromFiles(tc.files, tc.gameVersion, tc.loader)
			var gotID int
			if got != nil {
				gotID = got.ID
			}
			if gotID != tc.wantID {
				t.Errorf("bestCFFileFromFiles() = id %d, want %d", gotID, tc.wantID)
			}
		})
	}
}

// cfFileToModVersion produces a ModVersion shaped for the indexer
// contract, with the per-file download count populated.
func TestCfFileToModVersion(t *testing.T) {
	f := &File{
		ID:            42,
		DisplayName:   "Cool Mod 1.0.0",
		FileName:      "cool-mod-1.0.0.jar",
		ReleaseType:   1,
		DownloadURL:   "https://example.invalid/cool.jar",
		DownloadCount: 12345,
		FileLength:    1024,
		Hashes: []Hash{
			{Algo: 1, Value: "deadbeef"},
		},
		GameVersions: []string{"1.21.1", "1.21.4"},
	}
	v := cfFileToModVersion(f, 42)
	if v.VersionID != "42" {
		t.Errorf("VersionID = %q, want %q", v.VersionID, "42")
	}
	if v.DisplayName != "Cool Mod 1.0.0" {
		t.Errorf("DisplayName = %q", v.DisplayName)
	}
	if v.FileName != "cool-mod-1.0.0.jar" {
		t.Errorf("FileName = %q", v.FileName)
	}
	if v.ReleaseType != "release" {
		t.Errorf("ReleaseType = %q, want %q", v.ReleaseType, "release")
	}
	if v.Downloads != 12345 {
		t.Errorf("Downloads = %d, want 12345", v.Downloads)
	}
	if v.DownloadURL != "https://example.invalid/cool.jar" {
		t.Errorf("DownloadURL = %q", v.DownloadURL)
	}
	if v.Hash != "deadbeef" || v.HashAlgo != "sha1" {
		t.Errorf("Hash = %q (%q), want deadbeef (sha1)", v.Hash, v.HashAlgo)
	}
	if len(v.GameVersions) != 2 || v.GameVersions[0] != "1.21.1" {
		t.Errorf("GameVersions = %v", v.GameVersions)
	}
}

func TestCfGameVersionsKeepsOnlyMinecraftVersions(t *testing.T) {
	got := cfGameVersions([]string{"1.21.1", "24w14a", "Forge", "Client", "Server", "Java 21", "Fabric API"})
	if len(got) != 2 || got[0] != "1.21.1" || got[1] != "24w14a" {
		t.Fatalf("cfGameVersions() = %v, want MC release + snapshot only", got)
	}
}

// modLoaderForSearch resolves a Modrinth-style loader string to a
// CF ModLoaderType. Empty / unknown input collapses to ModLoaderAny.
func TestModLoaderForSearch(t *testing.T) {
	cases := []struct {
		in   string
		want ModLoaderType
	}{
		{"", ModLoaderAny},
		{"forge", ModLoaderForge},
		{"fabric", ModLoaderFabric},
		{"quilt", ModLoaderQuilt},
		{"neoforge", ModLoaderNeoForge},
		{"unknown", ModLoaderAny},
	}
	for _, tc := range cases {
		if got := modLoaderForSearch(tc.in); got != tc.want {
			t.Errorf("modLoaderForSearch(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

// loaderNameMatches compares a CurseForge GameVersion string to a
// ModLoaderType label (Forge / Fabric / Quilt / NeoForge).
func TestLoaderNameMatches(t *testing.T) {
	cases := []struct {
		lt   ModLoaderType
		name string
		want bool
	}{
		{ModLoaderForge, "Forge", true},
		{ModLoaderForge, "Fabric", false},
		{ModLoaderFabric, "Fabric", true},
		{ModLoaderFabric, "Forge", false},
		{ModLoaderQuilt, "Quilt", true},
		{ModLoaderNeoForge, "NeoForge", true},
		{ModLoaderForge, "Quilt", false},
		{ModLoaderAny, "Forge", false}, // ModLoaderAny short-circuits before the switch
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := loaderNameMatches(tc.lt, tc.name); got != tc.want {
				t.Errorf("loaderNameMatches(%v, %q) = %v, want %v", tc.lt, tc.name, got, tc.want)
			}
		})
	}
}

// CDNDownloadURL assembles the hub CDN URL for a file id + name. The
// prefix is the CurseForge CDN host (not the API BaseURL).
func TestCDNDownloadURL(t *testing.T) {
	got := CDNDownloadURL(1234, "cool-mod.jar")
	if !strings.Contains(got, "1/234/cool-mod.jar") {
		t.Errorf("CDNDownloadURL path = %q, expected bucket/id pattern", got)
	}
	if CDNDownloadURL(0, "x.jar") != "" || CDNDownloadURL(1, "") != "" {
		t.Error("CDNDownloadURL should return empty for missing input")
	}
}

func withCurseForgeOrigin(t *testing.T, origin string) {
	t.Helper()
	for i := range hub.Upstreams {
		if hub.Upstreams[i].Name == "curseforge" {
			previous := hub.Upstreams[i].Origin
			hub.Upstreams[i].Origin = origin
			t.Cleanup(func() { hub.Upstreams[i].Origin = previous })
			return
		}
	}
	t.Fatal("curseforge upstream is not configured")
}

func TestGetModVersionUsesOneDirectFileRequest(t *testing.T) {
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/v1/mods/123/files/456" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"data":{"id":456,"modId":123,"fileName":"mod.jar","displayName":"Mod","releaseType":1,"downloadUrl":"https://cdn.invalid/mod.jar","gameVersions":["1.21.1"]}}`)
	}))
	defer srv.Close()
	withCurseForgeOrigin(t, srv.URL)
	idx := NewIndexer("test-key", "test-agent")
	got, err := idx.GetModVersion(context.Background(), "123", "456")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.VersionID != "456" {
		t.Fatalf("GetModVersion() = %+v", got)
	}
	if requests != 1 {
		t.Fatalf("requests=%d, want exactly one direct file request", requests)
	}
}

func TestLatestVersionForHashResolvesProjectAndSelectsStableHTTP(t *testing.T) {
	var fingerprintRequests, fileListRequests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/fingerprints/432":
			fingerprintRequests++
			_, _ = fmt.Fprint(w, `{"data":{"exactMatches":[{"id":100,"file":{"id":100,"modId":77,"fileName":"old.jar","releaseType":1,"gameVersions":["1.21.1","Fabric"]}}]}}`)
		case "/v1/mods/77/files":
			fileListRequests++
			if r.URL.Query().Get("gameVersion") != "1.21.1" || r.URL.Query().Get("modLoaderType") != "4" {
				t.Errorf("missing filters: %s", r.URL.RawQuery)
			}
			_, _ = fmt.Fprint(w, `{"data":[
{"id":100,"modId":77,"fileName":"old.jar","displayName":"old","releaseType":1,"fileDate":"2024-01-01T00:00:00Z","gameVersions":["1.21.1","Fabric"]},
{"id":101,"modId":77,"fileName":"beta.jar","displayName":"beta","releaseType":2,"fileDate":"2025-01-01T00:00:00Z","gameVersions":["1.21.1","Fabric"]},
{"id":102,"modId":77,"fileName":"alpha.jar","displayName":"alpha","releaseType":3,"fileDate":"2026-01-01T00:00:00Z","gameVersions":["1.21.1","Fabric"]}],"pagination":{"resultCount":3,"totalCount":3}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withCurseForgeOrigin(t, srv.URL)
	idx := NewIndexer("test-key", "test-agent")
	got, err := idx.LatestVersionForHash(context.Background(), "12345", "murmur2", "1.21.1", "fabric")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.VersionID != "100" || got.ReleaseType != "release" {
		t.Fatalf("latest = %+v", got)
	}
	if fingerprintRequests != 1 || fileListRequests != 1 {
		t.Fatalf("fingerprint/list requests = %d/%d", fingerprintRequests, fileListRequests)
	}
}
