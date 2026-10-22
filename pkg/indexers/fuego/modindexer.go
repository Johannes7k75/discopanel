package fuego

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/discohaus/discopanel/pkg/indexers"
)

// Implements ModIndexer
var _ indexers.ModIndexer = (*FuegoIndexer)(nil)

// Caps search hits per page
const modSearchPageSize = 25

// modLoaderForSearch resolves a Modrinth-style loader string to a CF modLoaderType.
// Empty input or a name CF does not know about returns ModLoaderAny.
func modLoaderForSearch(loader string) ModLoaderType {
	if loader == "" {
		return ModLoaderAny
	}
	return loaderType(loader)
}

// SearchMods searches CurseForge for individual mods (class 6) matching the query
func (f *FuegoIndexer) SearchMods(ctx context.Context, query, gameVersion, loader string, offset, limit int) ([]indexers.ModSearchResult, int, error) {
	if f == nil || f.client == nil {
		return nil, 0, fmt.Errorf("fuego client not initialized")
	}
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	pageSize := limit
	if pageSize <= 0 {
		pageSize = modSearchPageSize
	}
	lt := modLoaderForSearch(loader)
	resp, err := f.client.SearchProjects(ctx, query, ModsClassID, gameVersion, lt, offset, pageSize)
	if err != nil {
		return nil, 0, err
	}
	results := make([]indexers.ModSearchResult, 0, len(resp.Data))
	for i := range resp.Data {
		results = append(results, cfModToSearchResult(&resp.Data[i]))
	}
	total := resp.Pagination.TotalCount
	if total == 0 {
		total = resp.Pagination.ResultCount
	}
	return results, total, nil
}

// GetMod fetches a single mod project by its numeric id
func (f *FuegoIndexer) GetMod(ctx context.Context, projectID string) (*indexers.ModSearchResult, error) {
	if f == nil || f.client == nil {
		return nil, fmt.Errorf("fuego client not initialized")
	}
	id, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project id %q: %w", projectID, err)
	}
	mod, err := f.client.GetModpack(ctx, id)
	if err != nil {
		return nil, err
	}
	res := cfModToSearchResult(mod)
	return &res, nil
}

// GetModVersions returns the newest page of files of a CurseForge mod project
func (f *FuegoIndexer) GetModVersions(ctx context.Context, projectID, gameVersion, loader string) ([]indexers.ModVersion, error) {
	if f == nil || f.client == nil {
		return nil, fmt.Errorf("fuego client not initialized")
	}
	id, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project id %q: %w", projectID, err)
	}
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	lt := modLoaderForSearch(loader)
	files, err := f.client.GetModFilesPage(ctx, id, gameVersion, lt)
	if err != nil {
		return nil, err
	}
	out := make([]indexers.ModVersion, 0, len(files))
	for i := range files {
		out = append(out, cfFileToModVersion(&files[i], id))
	}
	return out, nil
}

// GetModVersion returns a single file/version of a CurseForge mod project by file ID
func (f *FuegoIndexer) GetModVersion(ctx context.Context, projectID, versionID string) (*indexers.ModVersion, error) {
	if f == nil || f.client == nil {
		return nil, fmt.Errorf("fuego client not initialized")
	}
	modID, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project id %q: %w", projectID, err)
	}
	fileID, err := strconv.Atoi(versionID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge version id %q: %w", versionID, err)
	}
	file, err := f.client.GetFile(ctx, modID, fileID)
	if err != nil {
		return nil, err
	}
	if file == nil {
		return nil, fmt.Errorf("file %d not found on project %d", fileID, modID)
	}
	if dlURL, err := f.client.ResolveDownloadURL(ctx, modID, file); err == nil && dlURL != "" {
		file.DownloadURL = dlURL
	}
	mv := cfFileToModVersion(file, modID)
	return &mv, nil
}

// LatestVersionForHash resolves a single hash via the fingerprint API, then queries the project's
// files to find the latest version matching the server's gameVersion and loader.
func (f *FuegoIndexer) LatestVersionForHash(ctx context.Context, hash, algo, gameVersion, loader string) (*indexers.ModVersion, error) {
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	if algo != "murmur2" {
		return nil, fmt.Errorf("curseforge only supports murmur2 fingerprint lookup, got %q", algo)
	}
	fp, err := parseMurmur2(hash)
	if err != nil {
		return nil, err
	}
	matches, err := f.client.GetFingerprintMatches(ctx, []uint32{fp})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, nil
	}
	modID := matches[0].File.ModID
	lt := modLoaderForSearch(loader)
	files, err := f.client.GetModFilesPage(ctx, modID, gameVersion, lt)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		best := bestCFFile(matches, gameVersion, lt)
		if best == nil {
			return nil, nil
		}
		v := cfFileToModVersion(best, modID)
		return &v, nil
	}
	// Files are returned newest first. Pick the newest file.
	best := &files[0]
	for i := 1; i < len(files); i++ {
		if files[i].FileDate.After(best.FileDate) {
			best = &files[i]
		}
	}
	if dlURL, err := f.client.ResolveDownloadURL(ctx, modID, best); err == nil && dlURL != "" {
		best.DownloadURL = dlURL
	}
	v := cfFileToModVersion(best, modID)
	return &v, nil
}

// MatchFingerprints returns one ModMatch per file hash that hit a known CurseForge project
func (f *FuegoIndexer) MatchFingerprints(ctx context.Context, hashes []string, algo string) ([]indexers.ModMatch, error) {
	if algo != "murmur2" {
		return nil, fmt.Errorf("curseforge only supports murmur2 fingerprint lookup, got %q", algo)
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	fps := make([]uint32, 0, len(hashes))
	for _, h := range hashes {
		fp, err := parseMurmur2(h)
		if err != nil {
			continue
		}
		fps = append(fps, fp)
	}
	matches, err := f.client.GetFingerprintMatches(ctx, fps)
	if err != nil {
		return nil, err
	}
	out := make([]indexers.ModMatch, 0, len(matches))
	for i := range matches {
		m := matches[i]
		algo, sum := m.File.BestHash()
		out = append(out, indexers.ModMatch{
			ProjectID:   strconv.Itoa(m.File.ModID),
			VersionID:   strconv.Itoa(m.File.ID),
			ProjectSlug: "", // populated later by the service via GetMod
			FileName:    m.File.FileName,
			Hash:        sum,
			HashAlgo:    algo,
			DownloadURL: m.File.DownloadURL,
		})
	}
	return out, nil
}

// Picks the newest file among matches that fits the game version + loader filter
func bestCFFile(matches []FingerprintMatch, gameVersion string, lt ModLoaderType) *File {
	var best *File
	for i := range matches {
		f := &matches[i].File
		if gameVersion != "" && !fileHasGameVersion(f, gameVersion) {
			continue
		}
		if lt != ModLoaderAny && !fileHasLoaderType(f, lt) {
			continue
		}
		if best == nil || f.FileDate.After(best.FileDate) {
			best = f
		}
	}
	return best
}

func fileHasGameVersion(f *File, v string) bool {
	for _, gv := range f.GameVersions {
		if gv == v {
			return true
		}
	}
	return false
}

func fileHasLoaderType(f *File, lt ModLoaderType) bool {
	for _, l := range f.GameVersions {
		if loaderNameMatches(lt, l) {
			return true
		}
	}
	return false
}

func loaderNameMatches(lt ModLoaderType, name string) bool {
	switch lt {
	case ModLoaderForge:
		return name == "Forge"
	case ModLoaderNeoForge:
		return name == "NeoForge"
	case ModLoaderFabric:
		return name == "Fabric"
	case ModLoaderQuilt:
		return name == "Quilt"
	}
	return false
}

func cfModToSearchResult(m *Modpack) indexers.ModSearchResult {
	cats := make([]string, 0, len(m.Categories))
	for _, c := range m.Categories {
		cats = append(cats, c.Name)
	}
	authors := make([]string, 0, len(m.Authors))
	for _, a := range m.Authors {
		authors = append(authors, a.Name)
	}
	return indexers.ModSearchResult{
		ProjectID:   strconv.Itoa(m.ID),
		Slug:        m.Slug,
		Title:       m.Name,
		Description: m.Summary,
		Author:      strings.Join(authors, ", "),
		IconURL:     m.Logo.ThumbnailURL,
		Downloads:   int64(m.DownloadCount),
		Categories:  cats,
		PageURL:     m.Links.WebsiteURL,
	}
}

func cfFileToModVersion(f *File, modID int) indexers.ModVersion {
	algo, sum := f.BestHash()
	rel := "release"
	switch f.ReleaseType {
	case 2:
		rel = "beta"
	case 3:
		rel = "alpha"
	}
	var gameVersions []string
	var loaders []string
	for _, gv := range f.GameVersions {
		lower := strings.ToLower(gv)
		switch lower {
		case "forge", "fabric", "quilt", "neoforge":
			loaders = append(loaders, lower)
		default:
			gameVersions = append(gameVersions, gv)
		}
	}
	deps := make([]string, 0, len(f.Dependencies))
	for _, d := range f.Dependencies {
		if d.RelationType == RelationRequiredDependency && d.ModID > 0 {
			deps = append(deps, strconv.Itoa(d.ModID))
		}
	}
	dlURL := f.DownloadURL
	if dlURL == "" {
		dlURL = CDNDownloadURL(f.ID, f.FileName)
	}
	return indexers.ModVersion{
		VersionID:    strconv.Itoa(f.ID),
		DisplayName:  f.DisplayName,
		VersionNum:   f.DisplayName,
		ReleaseType:  rel,
		FileDate:     f.FileDate.UTC().Format(time.RFC3339),
		Downloads:    f.DownloadCount,
		DownloadURL:  dlURL,
		FileName:     f.FileName,
		Hash:         sum,
		HashAlgo:     algo,
		Dependencies: deps,
		GameVersions: gameVersions,
		Loaders:      loaders,
	}
}

// Murmur2 is a uint32. Accept hex (with or without 0x) or decimal.
func parseMurmur2(s string) (uint32, error) {
	if s == "" {
		return 0, fmt.Errorf("empty murmur2 fingerprint")
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		v, err := strconv.ParseUint(s[2:], 16, 32)
		if err != nil {
			return 0, err
		}
		return uint32(v), nil
	}
	if v, err := strconv.ParseUint(s, 10, 32); err == nil {
		return uint32(v), nil
	}
	if v, err := strconv.ParseUint(s, 16, 32); err == nil {
		return uint32(v), nil
	}
	return 0, fmt.Errorf("invalid murmur2 fingerprint %q", s)
}
