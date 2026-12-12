package fuego

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	"github.com/discohaus/discopanel/pkg/utils"
)

// Compile-time check that FuegoIndexer implements ModCatalog.
var _ indexers.ModCatalog = (*FuegoIndexer)(nil)

const (
	cfBatchLimit        = 100
	cfUnfilteredMaxPage = 4
	cfFilteredMaxPage   = 10
)

// Client returns the underlying CurseForge API client.
func (f *FuegoIndexer) Client() *Client {
	return f.client
}

// SearchMods searches CurseForge mods/plugins using catalog options.
func (f *FuegoIndexer) SearchMods(ctx context.Context, opts indexers.ModSearchOptions) (*indexers.ModSearchResult, error) {
	classID := ModsClassID
	if strings.EqualFold(opts.ProjectType, "plugin") {
		classID = PluginsClassID
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 20
	}
	var gameVersion string
	if len(opts.GameVersions) > 0 {
		gameVersion = opts.GameVersions[0]
	}
	lt := queryLoaderType(opts.Loaders)
	sortField := cfSortField(opts.Sort, opts.Query != "")

	resp, err := f.client.SearchProjectsWithSort(ctx, opts.Query, classID, gameVersion, lt, sortField, opts.Offset, limit)
	if err != nil {
		return nil, err
	}

	projects := make([]indexers.ModProject, len(resp.Data))
	for i := range resp.Data {
		projects[i] = modpackToCatalogProject(&resp.Data[i])
	}
	return &indexers.ModSearchResult{
		Projects: projects,
		Total:    resp.Pagination.TotalCount,
	}, nil
}

// GetMod retrieves detailed metadata for a single CurseForge project.
func (f *FuegoIndexer) GetMod(ctx context.Context, projectID string) (*indexers.ModProject, error) {
	id, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project ID %q: %w", projectID, err)
	}
	mod, err := f.client.GetModpack(ctx, id)
	if err != nil {
		return nil, err
	}
	proj := modpackToCatalogProject(mod)
	return &proj, nil
}

// GetMods retrieves detailed metadata for multiple CurseForge projects.
func (f *FuegoIndexer) GetMods(ctx context.Context, projectIDs []string) ([]indexers.ModProject, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	ids := make([]int, 0, len(projectIDs))
	for _, raw := range projectIDs {
		id, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid curseforge project ID %q: %w", raw, err)
		}
		ids = append(ids, id)
	}
	var out []indexers.ModProject
	for i := 0; i < len(ids); i += cfBatchLimit {
		end := min(i+cfBatchLimit, len(ids))
		mods, err := f.client.GetModsByIDs(ctx, ids[i:end])
		if err != nil {
			return nil, err
		}
		for j := range mods {
			out = append(out, modpackToCatalogProject(&mods[j]))
		}
	}
	return out, nil
}

// GetModVersions lists compatible files for a CurseForge project, newest first.
func (f *FuegoIndexer) GetModVersions(ctx context.Context, projectID string, gameVersions, loaders []string) ([]indexers.ModVersion, error) {
	id, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project ID %q: %w", projectID, err)
	}

	var gameVersion string
	if len(gameVersions) > 0 {
		gameVersion = gameVersions[0]
	}

	var loaderTypes []ModLoaderType
	seenLoaders := make(map[ModLoaderType]bool)
	for _, l := range loaders {
		if lt := loaderType(l); lt != ModLoaderAny && !seenLoaders[lt] {
			seenLoaders[lt] = true
			loaderTypes = append(loaderTypes, lt)
		}
	}
	if len(loaderTypes) == 0 {
		loaderTypes = []ModLoaderType{ModLoaderAny}
	}

	maxPages := cfFilteredMaxPage
	if gameVersion == "" && len(seenLoaders) == 0 {
		maxPages = cfUnfilteredMaxPage
	}

	seenFiles := make(map[int]bool)
	var files []File
	for _, lt := range loaderTypes {
		batch, err := f.client.GetModFilesBounded(ctx, id, gameVersion, lt, maxPages)
		if err != nil {
			return nil, err
		}
		for _, file := range batch {
			if !seenFiles[file.ID] {
				seenFiles[file.ID] = true
				files = append(files, file)
			}
		}
	}

	out := make([]indexers.ModVersion, 0, len(files))
	for i := range files {
		out = append(out, fileToCatalogVersion(projectID, &files[i]))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].FileDate.After(out[j].FileDate)
	})
	return out, nil
}

// GetModVersion fetches a single CurseForge file by ID.
func (f *FuegoIndexer) GetModVersion(ctx context.Context, projectID, versionID string) (*indexers.ModVersion, error) {
	modID, err := strconv.Atoi(projectID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge project ID %q: %w", projectID, err)
	}
	fileID, err := strconv.Atoi(versionID)
	if err != nil {
		return nil, fmt.Errorf("invalid curseforge file ID %q: %w", versionID, err)
	}
	file, err := f.client.GetFile(ctx, modID, fileID)
	if err != nil {
		return nil, err
	}
	mv := fileToCatalogVersion(projectID, file)
	return &mv, nil
}

// ResolveModDownloadURL resolves the download URL for a CurseForge file, falling back to Forge CDN if withheld.
func (f *FuegoIndexer) ResolveModDownloadURL(ctx context.Context, projectID string, version *indexers.ModVersion) (string, error) {
	if version == nil {
		return "", fmt.Errorf("curseforge version is nil")
	}
	modID, err := strconv.Atoi(projectID)
	if err != nil {
		return "", fmt.Errorf("invalid curseforge project ID %q: %w", projectID, err)
	}
	fileID, err := strconv.Atoi(version.ID)
	if err != nil {
		return "", fmt.Errorf("invalid curseforge file ID %q: %w", version.ID, err)
	}
	return f.client.ResolveDownloadURL(ctx, modID, &File{
		ID:          fileID,
		ModID:       modID,
		FileName:    version.FileName,
		DownloadURL: version.DownloadURL,
	})
}

func cfSortField(sortBy indexers.ModSort, hasQuery bool) int {
	switch sortBy {
	case indexers.SortDownloads:
		return 6 // TotalDownloads
	case indexers.SortFollows:
		return 2 // Popularity
	case indexers.SortUpdated:
		return 3 // LastUpdated
	case indexers.SortNewest:
		return 11 // CreationDate / ReleaseDate
	case indexers.SortRelevance:
		if hasQuery {
			return 1 // Featured / Relevance
		}
		return 2
	default:
		if hasQuery {
			return 1
		}
		return 2
	}
}

func cfReleaseTypeName(code int) string {
	switch code {
	case 2:
		return "beta"
	case 3:
		return "alpha"
	default:
		return "release"
	}
}

func splitCFGameVersions(tags []string) (mcVersions, loaders []string, hasClient, hasServer bool) {
	for _, raw := range tags {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		switch strings.ToLower(t) {
		case "client":
			hasClient = true
		case "server":
			hasServer = true
		case "forge", "fabric", "quilt", "neoforge":
			loaders = append(loaders, strings.ToLower(t))
		default:
			if minecraft.IsReleaseVersion(t) || (len(t) > 0 && t[0] >= '0' && t[0] <= '9') {
				mcVersions = append(mcVersions, t)
			}
		}
	}
	return utils.DeduplicateStrings(mcVersions), utils.DeduplicateStrings(loaders), hasClient, hasServer
}

func modpackToCatalogProject(fm *Modpack) indexers.ModProject {
	categories := make([]string, len(fm.Categories))
	for i, cat := range fm.Categories {
		categories[i] = cat.Name
	}

	var allMCVersions, allLoaders []string
	anyClientOnly := false
	anyServer := false
	for _, file := range fm.LatestFiles {
		mc, ld, hc, hs := splitCFGameVersions(file.GameVersions)
		allMCVersions = append(allMCVersions, mc...)
		allLoaders = append(allLoaders, ld...)
		if hs {
			anyServer = true
		}
		if hc && !hs {
			anyClientOnly = true
		}
	}
	for _, fi := range fm.LatestFilesIndexes {
		if fi.GameVersion != "" {
			allMCVersions = append(allMCVersions, fi.GameVersion)
		}
		if fi.ModLoader != nil {
			if facet, ok := loaderNames[ModLoaderType(*fi.ModLoader)]; ok {
				allLoaders = append(allLoaders, facet)
			}
		}
	}

	isClientOnly := anyClientOnly && !anyServer
	clientSide, serverSide := "", ""
	if isClientOnly {
		clientSide = "required"
		serverSide = "unsupported"
	} else if anyServer {
		serverSide = "optional"
	}

	author := ""
	if len(fm.Authors) > 0 {
		author = fm.Authors[0].Name
	}
	iconURL := fm.Logo.ThumbnailURL
	if iconURL == "" {
		iconURL = fm.Logo.URL
	}

	return indexers.ModProject{
		Provider:     "curseforge",
		ID:           strconv.Itoa(fm.ID),
		Slug:         fm.Slug,
		Name:         fm.Name,
		Summary:      fm.Summary,
		Author:       author,
		IconURL:      iconURL,
		WebsiteURL:   fm.Links.WebsiteURL,
		SourceURL:    fm.Links.SourceURL,
		IssuesURL:    fm.Links.IssuesURL,
		WikiURL:      fm.Links.WikiURL,
		Downloads:    int64(fm.DownloadCount),
		Categories:   utils.DeduplicateStrings(categories),
		Loaders:      utils.DeduplicateStrings(allLoaders),
		GameVersions: utils.DeduplicateStrings(allMCVersions),
		ClientSide:   clientSide,
		ServerSide:   serverSide,
		IsClientOnly: isClientOnly,
		DateCreated:  fm.DateCreated,
		DateModified: fm.DateModified,
	}
}

func fileToCatalogVersion(projectID string, f *File) indexers.ModVersion {
	mcVersions, loaders, hasClient, hasServer := splitCFGameVersions(f.GameVersions)
	algo, sum := f.BestHash()
	if algo == "" && f.FileFingerprint != 0 {
		algo = "murmur2"
		sum = strconv.FormatUint(uint64(uint32(f.FileFingerprint)), 10)
	}

	deps := make([]indexers.ModDependency, 0, len(f.Dependencies))
	for _, d := range f.Dependencies {
		if d.ModID <= 0 {
			continue
		}
		if d.RelationType != RelationRequiredDependency && d.RelationType != RelationOptionalDependency {
			continue
		}
		deps = append(deps, indexers.ModDependency{
			ProjectID: strconv.Itoa(d.ModID),
			Required:  d.RelationType == RelationRequiredDependency,
		})
	}

	versionNumber := f.DisplayName
	if versionNumber == "" {
		versionNumber = f.FileName
	}

	return indexers.ModVersion{
		ID:            strconv.Itoa(f.ID),
		ProjectID:     projectID,
		Name:          f.DisplayName,
		VersionNumber: versionNumber,
		ReleaseType:   cfReleaseTypeName(f.ReleaseType),
		FileDate:      f.FileDate,
		Downloads:     f.DownloadCount,
		GameVersions:  mcVersions,
		Loaders:       loaders,
		FileName:      f.FileName,
		FileSize:      f.FileLength,
		DownloadURL:   f.DownloadURL,
		HashAlgo:      algo,
		HashValue:     sum,
		IsClientOnly:  hasClient && !hasServer,
		Dependencies:  deps,
	}
}
