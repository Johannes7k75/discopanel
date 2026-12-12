package indexers

import (
	"context"
	"time"
)

// ModSort orders catalog search results.
type ModSort string

const (
	SortRelevance ModSort = "relevance"
	SortDownloads ModSort = "downloads"
	SortFollows   ModSort = "follows"
	SortUpdated   ModSort = "updated"
	SortNewest    ModSort = "newest"
)

// ModSearchOptions filters and paginates catalog queries.
type ModSearchOptions struct {
	Query          string
	ProjectType    string // "mod" (default) or "plugin"
	GameVersions   []string
	Loaders        []string
	Sort           ModSort
	ServerSideOnly bool
	Offset         int
	Limit          int
}

// ModProject represents normalized upstream project metadata.
type ModProject struct {
	Provider     string
	ID           string
	Slug         string
	Name         string
	Summary      string
	Author       string
	IconURL      string
	WebsiteURL   string
	SourceURL    string
	IssuesURL    string
	WikiURL      string
	Downloads    int64
	Followers    int32
	Categories   []string
	Loaders      []string
	GameVersions []string
	ClientSide   string
	ServerSide   string
	IsClientOnly bool
	DateCreated  time.Time
	DateModified time.Time
}

// ModDependency describes an upstream version's dependency reference.
type ModDependency struct {
	ProjectID string
	VersionID string
	Required  bool
}

// ModVersion represents a downloadable release of a project.
type ModVersion struct {
	ID            string
	ProjectID     string
	Name          string
	VersionNumber string
	ReleaseType   string // "release", "beta", "alpha"
	Changelog     string
	FileDate      time.Time
	Downloads     int64
	GameVersions  []string
	Loaders       []string
	FileName      string
	FileSize      int64
	DownloadURL   string
	HashAlgo      string
	HashValue     string
	IsClientOnly  bool
	Dependencies  []ModDependency
}

// ModSearchResult holds one page of catalog hits.
type ModSearchResult struct {
	Projects []ModProject
	Total    int
}

// ModCatalog is implemented by upstream indexers that expose browsable mods/plugins.
type ModCatalog interface {
	SearchMods(ctx context.Context, opts ModSearchOptions) (*ModSearchResult, error)
	GetMod(ctx context.Context, projectID string) (*ModProject, error)
	GetMods(ctx context.Context, projectIDs []string) ([]ModProject, error)
	GetModVersions(ctx context.Context, projectID string, gameVersions, loaders []string) ([]ModVersion, error)
	GetModVersion(ctx context.Context, projectID, versionID string) (*ModVersion, error)
	ResolveModDownloadURL(ctx context.Context, projectID string, version *ModVersion) (string, error)
}
