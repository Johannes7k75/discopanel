package fuego

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/discohaus/discopanel/pkg/hub"
	"github.com/discohaus/discopanel/pkg/indexers"
)

func setupMockHub(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	if err := hub.Configure(hub.Settings{
		SupportBase:  hub.DefaultSupportBase,
		IndexBase:    srv.URL,
		IndexEnabled: true,
		InstallID:    "0123456789abcdef0123456789abcdef",
	}); err != nil {
		t.Fatalf("hub configure: %v", err)
	}
	t.Cleanup(func() {
		_ = hub.Configure(hub.Settings{
			SupportBase: hub.DefaultSupportBase,
			IndexBase:   hub.DefaultIndexBase,
		})
	})
}

func TestFuegoSearchModsSortAndClientDetection(t *testing.T) {
	var seenQuery string
	setupMockHub(t, func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(SearchModsResponse{
			Data: []Modpack{
				{
					ID:            238222,
					Name:          "Just Enough Items (JEI)",
					Slug:          "jei",
					Summary:       "View Items and Recipes",
					DownloadCount: 300000000,
					Authors:       []Author{{Name: "mezz"}},
					Logo:          Logo{ThumbnailURL: "https://example.com/jei.png"},
					Links:         Links{WebsiteURL: "https://www.curseforge.com/minecraft/mc-mods/jei"},
					LatestFiles: []File{
						{
							ID:           100,
							GameVersions: []string{"1.21.1", "NeoForge", "Client", "Server"},
						},
					},
				},
				{
					ID:            999999,
					Name:          "ClientHud",
					Slug:          "clienthud",
					Summary:       "Client HUD",
					DownloadCount: 500,
					LatestFiles: []File{
						{
							ID:           101,
							GameVersions: []string{"1.21.1", "Fabric", "Client"},
						},
					},
				},
			},
			Pagination: Pagination{TotalCount: 2},
		})
	})

	ix := NewIndexer("", "discopanel-test")
	res, err := ix.SearchMods(t.Context(), indexers.ModSearchOptions{
		Query:        "jei",
		ProjectType:  "mod",
		GameVersions: []string{"1.21.1"},
		Loaders:      []string{"neoforge"},
		Sort:         indexers.SortDownloads,
		Offset:       0,
		Limit:        20,
	})
	if err != nil {
		t.Fatalf("SearchMods failed: %v", err)
	}
	if res.Total != 2 || len(res.Projects) != 2 {
		t.Fatalf("unexpected result count: %+v", res)
	}
	if !strings.Contains(seenQuery, "sortField=6") || !strings.Contains(seenQuery, "classId=6") || !strings.Contains(seenQuery, "modLoaderType=6") {
		t.Fatalf("unexpected query params: %s", seenQuery)
	}
	if res.Projects[0].IsClientOnly || res.Projects[0].Author != "mezz" {
		t.Fatalf("unexpected first project: %+v", res.Projects[0])
	}
	if !res.Projects[1].IsClientOnly {
		t.Fatalf("expected second project to be marked IsClientOnly")
	}
	if !slices.Equal(res.Projects[0].Loaders, []string{"neoforge"}) {
		t.Fatalf("unexpected loaders: %v", res.Projects[0].Loaders)
	}
}

func TestFuegoVersionsBoundedAndChangelogStrip(t *testing.T) {
	var fileCalls atomic.Int32
	setupMockHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/curseforge/v1/mods/42/files":
			page := fileCalls.Add(1)
			var batch []File
			for i := range filesPageSize {
				id := int(page)*100 + i
				batch = append(batch, File{
					ID:           id,
					ModID:        42,
					DisplayName:  "v1.0",
					FileName:     "mod.jar",
					ReleaseType:  2,
					FileDate:     time.Date(2025, 1, 1, 0, int(page), i, 0, time.UTC),
					GameVersions: []string{"1.21.1", "Fabric", "Server"},
					Hashes:       []Hash{{Algo: 1, Value: "sha1hash"}},
					Dependencies: []Dependency{
						{ModID: 10, RelationType: RelationRequiredDependency},
						{ModID: 20, RelationType: RelationOptionalDependency},
						{ModID: 30, RelationType: 5}, // Incompatible - ignored
					},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data":       batch,
				"pagination": Pagination{TotalCount: 5000},
			})
		case r.URL.Path == "/curseforge/v1/mods/42/files/100/changelog":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"data": "<p>First line<br/>Second &amp; third</p><ul><li>Bullet item</li></ul>",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	ix := NewIndexer("", "discopanel-test")
	// Unfiltered call should stop at cfUnfilteredMaxPage (4 pages)
	versions, err := ix.GetModVersions(t.Context(), "42", nil, nil)
	if err != nil {
		t.Fatalf("GetModVersions failed: %v", err)
	}
	if fileCalls.Load() != cfUnfilteredMaxPage {
		t.Fatalf("expected bounded %d pages, got %d", cfUnfilteredMaxPage, fileCalls.Load())
	}
	if len(versions) != cfUnfilteredMaxPage*filesPageSize {
		t.Fatalf("expected %d versions, got %d", cfUnfilteredMaxPage*filesPageSize, len(versions))
	}
	if versions[0].ReleaseType != "beta" || versions[0].HashAlgo != "sha1" || len(versions[0].Dependencies) != 2 {
		t.Fatalf("unexpected parsed version: %+v", versions[0])
	}

	cl, err := ix.Client().GetFileChangelog(t.Context(), 42, 100)
	if err != nil {
		t.Fatalf("GetFileChangelog failed: %v", err)
	}
	if !strings.Contains(cl, "First line\nSecond & third") || !strings.Contains(cl, "• Bullet item") {
		t.Fatalf("unexpected stripped changelog: %q", cl)
	}
}
