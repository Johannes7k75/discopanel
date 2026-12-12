package modrinth

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	"github.com/discohaus/discopanel/pkg/utils"
)

// Compile-time check that ModrinthIndexer implements ModCatalog.
var _ indexers.ModCatalog = (*ModrinthIndexer)(nil)

// Client returns the underlying Modrinth API client.
func (m *ModrinthIndexer) Client() *Client {
	return m.client
}

// SearchMods searches Modrinth projects using catalog options.
func (m *ModrinthIndexer) SearchMods(ctx context.Context, opts indexers.ModSearchOptions) (*indexers.ModSearchResult, error) {
	projectType := opts.ProjectType
	if projectType == "" {
		projectType = "mod"
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	sortIndex := modrinthSortIndex(opts.Sort, opts.Query != "")
	resp, err := m.client.SearchProjectsWithOptions(
		ctx,
		opts.Query,
		projectType,
		sortIndex,
		opts.Loaders,
		opts.GameVersions,
		opts.ServerSideOnly,
		opts.Offset,
		limit,
	)
	if err != nil {
		return nil, err
	}

	projects := make([]indexers.ModProject, len(resp.Hits))
	for i := range resp.Hits {
		projects[i] = hitToCatalogProject(&resp.Hits[i], projectType)
	}
	return &indexers.ModSearchResult{
		Projects: projects,
		Total:    resp.TotalHits,
	}, nil
}

// GetMod retrieves detailed metadata for a single Modrinth project.
func (m *ModrinthIndexer) GetMod(ctx context.Context, projectID string) (*indexers.ModProject, error) {
	details, err := m.client.GetModpack(ctx, projectID)
	if err != nil {
		return nil, err
	}
	proj := detailsToCatalogProject(details)
	return &proj, nil
}

// GetMods retrieves detailed metadata for multiple Modrinth projects.
func (m *ModrinthIndexer) GetMods(ctx context.Context, projectIDs []string) ([]indexers.ModProject, error) {
	list, err := m.client.GetProjects(ctx, projectIDs)
	if err != nil {
		return nil, err
	}
	out := make([]indexers.ModProject, len(list))
	for i := range list {
		out[i] = detailsToCatalogProject(&list[i])
	}
	return out, nil
}

// GetModVersions lists compatible versions for a Modrinth project, newest first.
func (m *ModrinthIndexer) GetModVersions(ctx context.Context, projectID string, gameVersions, loaders []string) ([]indexers.ModVersion, error) {
	normLoaders := make([]string, 0, len(loaders))
	for _, l := range loaders {
		if trimmed := strings.ToLower(strings.TrimSpace(l)); trimmed != "" {
			normLoaders = append(normLoaders, trimmed)
		}
	}
	versions, err := m.client.GetProjectVersionsFiltered(ctx, projectID, normLoaders, gameVersions)
	if err != nil {
		return nil, err
	}
	out := make([]indexers.ModVersion, 0, len(versions))
	for i := range versions {
		if mv, ok := versionToCatalog(&versions[i]); ok {
			out = append(out, mv)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].FileDate.After(out[j].FileDate)
	})
	return out, nil
}

// GetModVersion fetches a single Modrinth version by ID.
func (m *ModrinthIndexer) GetModVersion(ctx context.Context, _ string, versionID string) (*indexers.ModVersion, error) {
	v, err := m.client.GetVersion(ctx, versionID)
	if err != nil {
		return nil, err
	}
	mv, ok := versionToCatalog(v)
	if !ok {
		return nil, fmt.Errorf("modrinth version %s has no downloadable files", versionID)
	}
	return &mv, nil
}

// ResolveModDownloadURL returns the direct CDN URL for a Modrinth version.
func (m *ModrinthIndexer) ResolveModDownloadURL(_ context.Context, _ string, version *indexers.ModVersion) (string, error) {
	if version == nil || version.DownloadURL == "" {
		return "", fmt.Errorf("modrinth version has no download URL")
	}
	return version.DownloadURL, nil
}

func modrinthSortIndex(sortBy indexers.ModSort, hasQuery bool) string {
	switch sortBy {
	case indexers.SortDownloads:
		return "downloads"
	case indexers.SortFollows:
		return "follows"
	case indexers.SortUpdated:
		return "updated"
	case indexers.SortNewest:
		return "newest"
	case indexers.SortRelevance:
		return "relevance"
	default:
		if hasQuery {
			return "relevance"
		}
		return "downloads"
	}
}

func isKnownModLoaderFacet(cat string) bool {
	lower := strings.ToLower(cat)
	if slices.Contains(minecraft.PackLoaderNames(), lower) {
		return true
	}
	switch lower {
	case "liteloader", "rift", "babric", "bta-babric", "java-agent", "datapack", "bukkit", "spigot", "paper", "purpur", "folia", "sponge", "velocity", "bungeecord", "waterfall":
		return true
	}
	return false
}

func hitToCatalogProject(hit *Project, fallbackType string) indexers.ModProject {
	created, _ := time.Parse(time.RFC3339, hit.DateCreated)
	modified, _ := time.Parse(time.RFC3339, hit.DateModified)
	ptype := hit.ProjectType
	if ptype == "" {
		ptype = fallbackType
	}
	if ptype == "" {
		ptype = "mod"
	}

	var loaders, categories []string
	packLoaders := minecraft.PackLoaderNames()
	for _, cat := range hit.Categories {
		lower := strings.ToLower(cat)
		if slices.Contains(packLoaders, lower) {
			loaders = append(loaders, lower)
		} else if !isKnownModLoaderFacet(lower) {
			categories = append(categories, cat)
		}
	}
	if len(hit.DisplayCategories) > 0 {
		categories = nil
		for _, cat := range hit.DisplayCategories {
			if !isKnownModLoaderFacet(cat) {
				categories = append(categories, cat)
			}
		}
	}

	return indexers.ModProject{
		Provider:     "modrinth",
		ID:           hit.ProjectID,
		Slug:         hit.Slug,
		Name:         hit.Title,
		Summary:      hit.Description,
		Author:       hit.Author,
		IconURL:      hit.IconURL,
		WebsiteURL:   fmt.Sprintf("https://modrinth.com/%s/%s", ptype, hit.Slug),
		Downloads:    hit.Downloads,
		Followers:    int32(hit.Follows),
		Categories:   utils.DeduplicateStrings(categories),
		Loaders:      utils.DeduplicateStrings(loaders),
		GameVersions: hit.Versions,
		ClientSide:   hit.ClientSide,
		ServerSide:   hit.ServerSide,
		IsClientOnly: strings.EqualFold(hit.ServerSide, "unsupported"),
		DateCreated:  created,
		DateModified: modified,
	}
}

func detailsToCatalogProject(p *ProjectDetails) indexers.ModProject {
	created, _ := time.Parse(time.RFC3339, p.Published)
	modified, _ := time.Parse(time.RFC3339, p.Updated)
	ptype := p.ProjectType
	if ptype == "" {
		ptype = "mod"
	}

	loaders := make([]string, 0, len(p.Loaders))
	for _, l := range p.Loaders {
		if lower := strings.ToLower(l); lower != "" {
			loaders = append(loaders, lower)
		}
	}

	var categories []string
	for _, cat := range p.Categories {
		if !isKnownModLoaderFacet(cat) {
			categories = append(categories, cat)
		}
	}
	for _, cat := range p.AdditionalCategories {
		if !isKnownModLoaderFacet(cat) {
			categories = append(categories, cat)
		}
	}

	return indexers.ModProject{
		Provider:     "modrinth",
		ID:           p.ID,
		Slug:         p.Slug,
		Name:         p.Title,
		Summary:      p.Description,
		IconURL:      p.IconURL,
		WebsiteURL:   fmt.Sprintf("https://modrinth.com/%s/%s", ptype, p.Slug),
		SourceURL:    p.SourceURL,
		IssuesURL:    p.IssuesURL,
		WikiURL:      p.WikiURL,
		Downloads:    p.Downloads,
		Followers:    int32(p.Followers),
		Categories:   utils.DeduplicateStrings(categories),
		Loaders:      utils.DeduplicateStrings(loaders),
		GameVersions: p.GameVersions,
		ClientSide:   p.ClientSide,
		ServerSide:   p.ServerSide,
		IsClientOnly: strings.EqualFold(p.ServerSide, "unsupported"),
		DateCreated:  created,
		DateModified: modified,
	}
}

func versionToCatalog(v *Version) (indexers.ModVersion, bool) {
	file := primaryVersionFile(v)
	if file == nil {
		return indexers.ModVersion{}, false
	}
	published, _ := time.Parse(time.RFC3339, v.DatePublished)

	algo, sum := "", ""
	switch {
	case file.Hashes.SHA512 != "":
		algo, sum = "sha512", file.Hashes.SHA512
	case file.Hashes.SHA1 != "":
		algo, sum = "sha1", file.Hashes.SHA1
	}

	loaders := make([]string, 0, len(v.Loaders))
	for _, l := range v.Loaders {
		if lower := strings.ToLower(l); lower != "" {
			loaders = append(loaders, lower)
		}
	}

	deps := make([]indexers.ModDependency, 0, len(v.Dependencies))
	for _, d := range v.Dependencies {
		if d.ProjectID == nil || *d.ProjectID == "" {
			continue
		}
		if d.DependencyType != "required" && d.DependencyType != "optional" {
			continue
		}
		verID := ""
		if d.VersionID != nil {
			verID = *d.VersionID
		}
		deps = append(deps, indexers.ModDependency{
			ProjectID: *d.ProjectID,
			VersionID: verID,
			Required:  d.DependencyType == "required",
		})
	}

	changelog := ""
	if v.Changelog != nil {
		changelog = *v.Changelog
	}

	return indexers.ModVersion{
		ID:            v.ID,
		ProjectID:     v.ProjectID,
		Name:          v.Name,
		VersionNumber: v.VersionNumber,
		ReleaseType:   strings.ToLower(v.VersionType),
		Changelog:     changelog,
		FileDate:      published,
		Downloads:     v.Downloads,
		GameVersions:  v.GameVersions,
		Loaders:       loaders,
		FileName:      file.Filename,
		FileSize:      file.Size,
		DownloadURL:   file.URL,
		HashAlgo:      algo,
		HashValue:     sum,
		Dependencies:  deps,
	}, true
}
