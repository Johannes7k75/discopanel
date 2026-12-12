package modrinth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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

func TestModrinthSearchModsFacetsAndSort(t *testing.T) {
	var seenQuery string
	setupMockHub(t, func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		if r.URL.Path != "/modrinth/v2/search" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(SearchResponse{
			Hits: []Project{
				{
					ProjectID:   "gvQqBUqZ",
					Slug:        "lithium",
					Title:       "Lithium",
					Description: "Optimization mod",
					Author:      "jellysquid3",
					ProjectType: "mod",
					Categories:  []string{"fabric", "optimization"},
					Versions:    []string{"1.21.1"},
					ClientSide:  "optional",
					ServerSide:  "optional",
					Downloads:   123456,
				},
				{
					ProjectID:   "AANobbMI",
					Slug:        "sodium",
					Title:       "Sodium",
					Description: "Rendering optimization",
					Author:      "jellysquid3",
					ProjectType: "mod",
					Categories:  []string{"fabric", "optimization"},
					Versions:    []string{"1.21.1"},
					ClientSide:  "required",
					ServerSide:  "unsupported",
					Downloads:   999999,
				},
			},
			TotalHits: 2,
		})
	})

	ix := NewIndexer("discopanel-test")
	res, err := ix.SearchMods(t.Context(), indexers.ModSearchOptions{
		Query:          "optimization",
		ProjectType:    "mod",
		GameVersions:   []string{"1.21.1"},
		Loaders:        []string{"fabric"},
		Sort:           indexers.SortUpdated,
		ServerSideOnly: true,
		Offset:         0,
		Limit:          20,
	})
	if err != nil {
		t.Fatalf("SearchMods failed: %v", err)
	}
	if res.Total != 2 || len(res.Projects) != 2 {
		t.Fatalf("unexpected result counts: total=%d len=%d", res.Total, len(res.Projects))
	}
	if !strings.Contains(seenQuery, "index=updated") {
		t.Fatalf("expected index=updated in query %q", seenQuery)
	}
	if !strings.Contains(seenQuery, "server_side%3Arequired") || !strings.Contains(seenQuery, "versions%3A1.21.1") {
		t.Fatalf("expected server_side and versions facets in query %q", seenQuery)
	}
	if res.Projects[0].IsClientOnly {
		t.Fatalf("lithium should not be client-only")
	}
	if !res.Projects[1].IsClientOnly {
		t.Fatalf("sodium with server_side=unsupported must be marked IsClientOnly")
	}
	if !slices.Equal(res.Projects[0].Loaders, []string{"fabric"}) {
		t.Fatalf("expected [fabric] loaders, got %v", res.Projects[0].Loaders)
	}
}

func TestModrinthVersionsDependenciesAndHashes(t *testing.T) {
	setupMockHub(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/modrinth/v2/project/P1/version":
			reqDep := "DEP1"
			optDep := "DEP2"
			incompatDep := "DEP3"
			changelog := "Fixed crash"
			_ = json.NewEncoder(w).Encode([]Version{
				{
					ID:            "v1",
					ProjectID:     "P1",
					Name:          "v1.0.0",
					VersionNumber: "1.0.0",
					VersionType:   "release",
					DatePublished: "2025-01-01T00:00:00Z",
					GameVersions:  []string{"1.21.1"},
					Loaders:       []string{"fabric"},
					Changelog:     &changelog,
					Files: []File{
						{
							Filename: "mod-1.0.0.jar",
							Primary:  true,
							Size:     1024,
							URL:      "https://cdn.modrinth.com/mod-1.0.0.jar",
							Hashes:   Hashes{SHA512: "sha512val", SHA1: "sha1val"},
						},
					},
					Dependencies: []Dependency{
						{ProjectID: &reqDep, DependencyType: "required"},
						{ProjectID: &optDep, DependencyType: "optional"},
						{ProjectID: &incompatDep, DependencyType: "incompatible"},
					},
				},
				{
					ID:            "v2",
					ProjectID:     "P1",
					Name:          "v2.0.0",
					VersionNumber: "2.0.0",
					VersionType:   "beta",
					DatePublished: "2025-02-01T00:00:00Z",
					GameVersions:  []string{"1.21.1"},
					Loaders:       []string{"fabric"},
					Files: []File{
						{
							Filename: "mod-2.0.0.jar",
							Primary:  true,
							Size:     2048,
							URL:      "https://cdn.modrinth.com/mod-2.0.0.jar",
							Hashes:   Hashes{SHA1: "onlysha1"},
						},
					},
				},
			})
		case "/modrinth/v2/version_files":
			_ = json.NewEncoder(w).Encode(map[string]Version{
				"ABCDEF": {
					ID:            "v1",
					ProjectID:     "P1",
					VersionNumber: "1.0.0",
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	ix := NewIndexer("discopanel-test")
	versions, err := ix.GetModVersions(t.Context(), "P1", []string{"1.21.1"}, []string{"fabric"})
	if err != nil {
		t.Fatalf("GetModVersions failed: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("expected 2 versions, got %d", len(versions))
	}
	// Sorted newest first
	if versions[0].ID != "v2" || versions[0].HashAlgo != "sha1" || versions[0].HashValue != "onlysha1" {
		t.Fatalf("unexpected newest version: %+v", versions[0])
	}
	if versions[1].ID != "v1" || versions[1].HashAlgo != "sha512" || versions[1].Changelog != "Fixed crash" {
		t.Fatalf("unexpected older version: %+v", versions[1])
	}
	if len(versions[1].Dependencies) != 2 || !versions[1].Dependencies[0].Required || versions[1].Dependencies[1].Required {
		t.Fatalf("unexpected dependencies parsed: %+v", versions[1].Dependencies)
	}

	byHash, err := ix.Client().GetVersionsByHashes(t.Context(), []string{"abcdef"}, "sha512")
	if err != nil {
		t.Fatalf("GetVersionsByHashes failed: %v", err)
	}
	if byHash["abcdef"].ID != "v1" {
		t.Fatalf("expected version v1 for hash, got %+v", byHash)
	}
}
