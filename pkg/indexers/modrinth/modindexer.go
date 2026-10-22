package modrinth

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/discohaus/discopanel/pkg/indexers"
)

// Implements ModIndexer
var _ indexers.ModIndexer = (*ModrinthIndexer)(nil)

// Caps search hits per page
const modSearchPageSize = 25

// SearchMods searches Modrinth for individual mods (project_type: "mod") matching the query
func (m *ModrinthIndexer) SearchMods(ctx context.Context, query, gameVersion, loader string, offset, limit int) ([]indexers.ModSearchResult, int, error) {
	if m == nil || m.client == nil {
		return nil, 0, fmt.Errorf("modrinth client not initialized")
	}
	pageSize := limit
	if pageSize <= 0 {
		pageSize = modSearchPageSize
	}
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	var loaders []string
	if loader != "" {
		loaders = []string{loader}
	}
	var gameVersions []string
	if gameVersion != "" {
		gameVersions = []string{gameVersion}
	}
	resp, err := m.client.SearchProjects(ctx, query, "mod", loaders, gameVersions, offset, pageSize)
	if err != nil {
		return nil, 0, err
	}
	results := make([]indexers.ModSearchResult, 0, len(resp.Hits))
	for i := range resp.Hits {
		results = append(results, modrinthProjectToSearchResult(&resp.Hits[i]))
	}
	return results, resp.TotalHits, nil
}

// GetMod fetches a single project by its Modrinth id or slug
func (m *ModrinthIndexer) GetMod(ctx context.Context, projectID string) (*indexers.ModSearchResult, error) {
	if m == nil || m.client == nil {
		return nil, fmt.Errorf("modrinth client not initialized")
	}
	project, err := m.client.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	res := modrinthDetailsToSearchResult(project)
	return &res, nil
}

// GetModVersions returns the published versions of a Modrinth project
func (m *ModrinthIndexer) GetModVersions(ctx context.Context, projectID, gameVersion, loader string) ([]indexers.ModVersion, error) {
	if m == nil || m.client == nil {
		return nil, fmt.Errorf("modrinth client not initialized")
	}
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	var loaders []string
	if loader != "" {
		loaders = []string{loader}
	}
	var gameVersions []string
	if gameVersion != "" {
		gameVersions = []string{gameVersion}
	}
	versions, err := m.client.GetProjectVersionsFiltered(ctx, projectID, loaders, gameVersions)
	if err != nil {
		return nil, err
	}
	out := make([]indexers.ModVersion, 0, len(versions))
	for i := range versions {
		out = append(out, modrinthVersionToModVersion(&versions[i]))
	}
	return out, nil
}

// GetModVersion returns a single published version of a Modrinth project by version ID
func (m *ModrinthIndexer) GetModVersion(ctx context.Context, projectID, versionID string) (*indexers.ModVersion, error) {
	if m == nil || m.client == nil {
		return nil, fmt.Errorf("modrinth client not initialized")
	}
	ver, err := m.client.GetVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	if ver == nil {
		return nil, fmt.Errorf("version %q not found", versionID)
	}
	mv := modrinthVersionToModVersion(ver)
	return &mv, nil
}

// LatestVersionForHash asks Modrinth for the latest version matching a single file hash.
// algo must be "sha1" or "sha512"; empty defaults to sha1.
func (m *ModrinthIndexer) LatestVersionForHash(ctx context.Context, hash, algo, gameVersion, loader string) (*indexers.ModVersion, error) {
	if hash == "" {
		return nil, nil
	}
	gameVersion = strings.Trim(strings.TrimSpace(gameVersion), "'\"")
	loader = strings.Trim(strings.TrimSpace(strings.ToLower(loader)), "'\"")
	if algo == "" {
		algo = "sha1"
	}
	body := map[string]any{
		"hashes":     []string{hash},
		"algorithm":  algo,
		"loaders":    []string{},
		"game_versions": []string{},
		"version_types": []string{"release"},
	}
	if loader != "" {
		body["loaders"] = []string{loader}
	}
	if gameVersion != "" {
		body["game_versions"] = []string{gameVersion}
	}
	var raw map[string]json.RawMessage
	if err := m.client.http.PostJSON(ctx, fmt.Sprintf("%s/version_files/update", BaseURL()), body, &raw); err != nil {
		return nil, err
	}
	rawVer, ok := raw[hash]
	if !ok {
		return nil, nil
	}
	var version Version
	if err := json.Unmarshal(rawVer, &version); err != nil {
		return nil, err
	}
	v := modrinthVersionToModVersion(&version)
	return &v, nil
}

// MatchFingerprints resolves multiple file hashes in one POST /version_files call.
// Returns one ModMatch per matched hash; unmatched hashes are simply absent from the output.
func (m *ModrinthIndexer) MatchFingerprints(ctx context.Context, hashes []string, algo string) ([]indexers.ModMatch, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	if algo == "" {
		algo = "sha1"
	}
	body := map[string]any{
		"hashes":    hashes,
		"algorithm": algo,
	}
	var raw map[string]json.RawMessage
	if err := m.client.http.PostJSON(ctx, fmt.Sprintf("%s/version_files", BaseURL()), body, &raw); err != nil {
		return nil, err
	}
	out := make([]indexers.ModMatch, 0, len(raw))
	for _, rawVer := range raw {
		var version Version
		if err := json.Unmarshal(rawVer, &version); err != nil {
			continue
		}
		primary := primaryFile(&version)
		if primary == nil {
			continue
		}
		hash, hashAlgo := primaryHash(primary)
		out = append(out, indexers.ModMatch{
			ProjectID:   version.ProjectID,
			VersionID:   version.ID,
			ProjectSlug: "", // populated by the service via GetMod
			FileName:    primary.Filename,
			Hash:        hash,
			HashAlgo:    hashAlgo,
			DownloadURL: primary.URL,
		})
	}
	return out, nil
}

// Best primary file on a Modrinth version (marked Primary; else first)
func primaryFile(v *Version) *File {
	for i := range v.Files {
		if v.Files[i].Primary {
			return &v.Files[i]
		}
	}
	if len(v.Files) > 0 {
		return &v.Files[0]
	}
	return nil
}

func primaryHash(f *File) (string, string) {
	if f == nil {
		return "", ""
	}
	if f.Hashes.SHA512 != "" {
		return f.Hashes.SHA512, "sha512"
	}
	if f.Hashes.SHA1 != "" {
		return f.Hashes.SHA1, "sha1"
	}
	return "", ""
}

func modrinthProjectToSearchResult(p *Project) indexers.ModSearchResult {
	return indexers.ModSearchResult{
		ProjectID:    p.ProjectID,
		Slug:         p.Slug,
		Title:        p.Title,
		Description:  p.Description,
		Author:       p.Author,
		IconURL:      p.IconURL,
		Downloads:    p.Downloads,
		Categories:   p.DisplayCategories,
		Loaders:      nil, // not returned in the search hits
		GameVersions: nil, // not returned in the search hits
		PageURL:      "https://modrinth.com/mod/" + p.Slug,
	}
}

func modrinthDetailsToSearchResult(p *ProjectDetails) indexers.ModSearchResult {
	cats := append([]string{}, p.Categories...)
	cats = append(cats, p.AdditionalCategories...)
	return indexers.ModSearchResult{
		ProjectID:    p.ID,
		Slug:         p.Slug,
		Title:        p.Title,
		Description:  p.Description,
		Author:       "", // ProjectDetails does not expose a single author field
		IconURL:      p.IconURL,
		Downloads:    p.Downloads,
		Categories:   cats,
		Loaders:      p.Loaders,
		GameVersions: p.GameVersions,
		PageURL:      "https://modrinth.com/mod/" + p.Slug,
	}
}

func modrinthVersionToModVersion(v *Version) indexers.ModVersion {
	deps := make([]string, 0, len(v.Dependencies))
	for _, d := range v.Dependencies {
		if d.ProjectID != nil {
			deps = append(deps, *d.ProjectID)
		}
	}
	primary := primaryFile(v)
	var (
		fileName, hash, hashAlgo, downloadURL string
	)
	if primary != nil {
		fileName = primary.Filename
		hash, hashAlgo = primaryHash(primary)
		downloadURL = primary.URL
	}
	return indexers.ModVersion{
		VersionID:    v.ID,
		DisplayName:  v.Name,
		VersionNum:   v.VersionNumber,
		ReleaseType:  v.VersionType,
		FileDate:     v.DatePublished,
		Downloads:    v.Downloads,
		DownloadURL:  downloadURL,
		FileName:     fileName,
		Hash:         hash,
		HashAlgo:     hashAlgo,
		GameVersions: v.GameVersions,
		Loaders:      v.Loaders,
		Dependencies: deps,
	}
}

// preserve imports that may be unused in some build configurations
var _ = json.Valid
