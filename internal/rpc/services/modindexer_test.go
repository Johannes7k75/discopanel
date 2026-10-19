package services

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/indexers"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

type fakeModIndexer struct {
	latest                 *indexers.ModVersion
	versions               []indexers.ModVersion
	directCalls, listCalls int
	project                *indexers.ModSearchResult
}

func (f *fakeModIndexer) SearchMods(context.Context, string, string, string, int, int) ([]indexers.ModSearchResult, int, error) {
	return nil, 0, nil
}
func (f *fakeModIndexer) GetMod(_ context.Context, id string) (*indexers.ModSearchResult, error) {
	if f.project != nil {
		return f.project, nil
	}
	return &indexers.ModSearchResult{ProjectID: id, Slug: "provider-slug", Title: "Project", PageURL: "https://project.invalid"}, nil
}
func (f *fakeModIndexer) GetModVersions(context.Context, string, string, string) ([]indexers.ModVersion, error) {
	f.listCalls++
	return f.versions, nil
}
func (f *fakeModIndexer) LatestVersionForHash(context.Context, string, string, string, string) (*indexers.ModVersion, error) {
	return f.latest, nil
}
func (f *fakeModIndexer) MatchFingerprints(context.Context, []string, string) ([]indexers.ModMatch, error) {
	return nil, nil
}
func (f *fakeModIndexer) GetModVersion(_ context.Context, _, id string) (*indexers.ModVersion, error) {
	f.directCalls++
	for i := range f.versions {
		if f.versions[i].VersionID == id {
			return &f.versions[i], nil
		}
	}
	return nil, nil
}

func TestResolveModVersionUsesDirectLookupThenFallback(t *testing.T) {
	f := &fakeModIndexer{versions: []indexers.ModVersion{{VersionID: "wanted"}}}
	got, err := resolveModVersion(context.Background(), f, "project", "wanted")
	if err != nil || got == nil || got.VersionID != "wanted" || f.directCalls != 1 || f.listCalls != 0 {
		t.Fatalf("direct result=%+v err=%v calls direct/list=%d/%d", got, err, f.directCalls, f.listCalls)
	}
	legacy := legacyModIndexer{inner: f}
	got, err = resolveModVersion(context.Background(), legacy, "project", "wanted")
	if err != nil || got == nil || legacy.inner.listCalls != 1 {
		t.Fatalf("fallback result=%+v err=%v list calls=%d", got, err, legacy.inner.listCalls)
	}
}

type legacyModIndexer struct{ inner *fakeModIndexer }

func (l legacyModIndexer) SearchMods(c context.Context, q, gv, loader string, o, n int) ([]indexers.ModSearchResult, int, error) {
	return l.inner.SearchMods(c, q, gv, loader, o, n)
}
func (l legacyModIndexer) GetMod(c context.Context, id string) (*indexers.ModSearchResult, error) {
	return l.inner.GetMod(c, id)
}
func (l legacyModIndexer) GetModVersions(c context.Context, id, gv, loader string) ([]indexers.ModVersion, error) {
	return l.inner.GetModVersions(c, id, gv, loader)
}
func (l legacyModIndexer) LatestVersionForHash(c context.Context, h, a, gv, loader string) (*indexers.ModVersion, error) {
	return l.inner.LatestVersionForHash(c, h, a, gv, loader)
}
func (l legacyModIndexer) MatchFingerprints(c context.Context, h []string, a string) ([]indexers.ModMatch, error) {
	return l.inner.MatchFingerprints(c, h, a)
}

func TestCheckUpdateFunctionsUseProductionGuards(t *testing.T) {
	s := &ModService{}
	mod := &v1.Mod{FileName: "mod.jar", SourceHash: "old", SourceVersionId: "old-id"}
	t.Run("curseforge matching id", func(t *testing.T) {
		f := &fakeModIndexer{latest: &indexers.ModVersion{VersionID: "old-id", Hash: "new-sha1", ReleaseType: "release"}}
		got, ok, err := s.checkCurseForgeUpdate(context.Background(), f, mod, "1.21", "fabric")
		if err != nil || ok || got != nil {
			t.Fatalf("update=%+v ok=%v err=%v", got, ok, err)
		}
	})
	t.Run("curseforge beta normalized release is rejected", func(t *testing.T) {
		f := &fakeModIndexer{latest: &indexers.ModVersion{VersionID: "new", Hash: "new", ReleaseType: " BeTa "}}
		got, ok, err := s.checkCurseForgeUpdate(context.Background(), f, mod, "1.21", "fabric")
		if err != nil || ok || got != nil {
			t.Fatalf("update=%+v ok=%v err=%v", got, ok, err)
		}
	})
	t.Run("curseforge release advertised", func(t *testing.T) {
		f := &fakeModIndexer{latest: &indexers.ModVersion{VersionID: "new", Hash: "new", ReleaseType: "release"}}
		got, ok, err := s.checkCurseForgeUpdate(context.Background(), f, mod, "1.21", "fabric")
		if err != nil || !ok || got == nil {
			t.Fatalf("update=%+v ok=%v err=%v", got, ok, err)
		}
	})
	t.Run("modrinth same id", func(t *testing.T) {
		f := &fakeModIndexer{latest: &indexers.ModVersion{VersionID: "old-id", Hash: "new", ReleaseType: "release"}}
		got, ok, err := s.checkModrinthUpdate(context.Background(), f, mod, "1.21", "fabric")
		if err != nil || ok || got != nil {
			t.Fatalf("update=%+v ok=%v err=%v", got, ok, err)
		}
	})
}

func TestOriginAdoptionPreservesPlatformURLAndHash(t *testing.T) {
	match := indexers.ModMatch{ProjectID: "123", VersionID: "v2", Hash: "provider-hash", HashAlgo: "sha1", DownloadURL: "https://cdn.invalid/mod.jar"}
	idx := &fakeModIndexer{}
	cf := cfOriginFromMatch(context.Background(), idx, match, "original-fingerprint", "murmur2", "mod.jar")
	if cf.Source != v1.ModSource_MOD_SOURCE_CURSEFORGE || cf.Platform != "curseforge" || cf.Hash != "original-fingerprint" || cf.HashAlgo != "murmur2" || cf.URL != match.DownloadURL || cf.ModID == "provider-slug" {
		t.Fatalf("bad CF origin: %+v", cf)
	}
	mr := modrinthOriginFromMatch(context.Background(), &v1.Server{DataPath: t.TempDir()}, idx, match, "original-sha1", "sha1", "mod.jar")
	if mr.Source != v1.ModSource_MOD_SOURCE_MODRINTH || mr.Platform != "modrinth" || mr.URL != match.DownloadURL || mr.ModID == "provider-slug" {
		t.Fatalf("bad Modrinth origin: %+v", mr)
	}
}

func TestWriteModUpdateNilClearsCachedUpdate(t *testing.T) {
	root := t.TempDir()
	server := &v1.Server{DataPath: root}
	mod := &v1.Mod{FileName: "m.jar", ModSource: v1.ModSource_MOD_SOURCE_MODRINTH}
	meta := provisioner.ModMetadata{Slug: "m", FileName: "m.jar", Source: v1.ModSource_MOD_SOURCE_MODRINTH, Platform: "modrinth", Update: &provisioner.ModUpdate{LatestVersionId: "new", DownloadUrl: "https://example.invalid"}}
	if err := provisioner.WriteModMetadata(root, meta); err != nil {
		t.Fatal(err)
	}
	(&ModService{}).writeModUpdate(server, filepath.Base(mod.FileName), mod, nil)
	got, err := provisioner.ReadModMetadata(root, "m")
	if err != nil {
		t.Fatal(err)
	}
	if got.Update != nil {
		t.Fatalf("cached update not cleared: %+v", got.Update)
	}
}
