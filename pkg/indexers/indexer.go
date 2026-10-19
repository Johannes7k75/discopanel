package indexers

import (
	"context"
	"fmt"
	"sort"
	"sync"

	optionsv1 "github.com/discohaus/discopanel/pkg/proto/discopanel/options/v1"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"

	"github.com/discohaus/discopanel/pkg/hub"
)

// Pseudo indexer name for uploaded modpack archives
const ManualIndexer = "manual"

// Interface for modpack indexing services
type ModpackIndexer interface {
	// Searches for modpacks, fills modpacks and total only
	SearchModpacks(ctx context.Context, query string, gameVersion string, modLoader string, offset, limit int) (*v1.SearchModpacksResponse, error)

	// Retrieves detailed info for one modpack
	GetModpack(ctx context.Context, modpackID string) (*v1.IndexedModpack, error)

	// Retrieves available files, empty filters mean all
	GetModpackFiles(ctx context.Context, modpackID string, gameVersion string, modLoader string) ([]*v1.IndexedModpackFile, error)

	// Name of this indexer, e.g. fuego or modrinth
	GetIndexerName() string
}

// Asks an indexer for jars providing one mod id
type ModQuery struct {
	ModID     string
	McVersion string
	Loaders   []string // Loader facets the server can load
}

// One downloadable jar, callers verify it declares the id
type ModCandidate struct {
	Origin   string // Human label naming the source project
	FileName string
	URL      string
	HashAlgo string // Hash name, empty skips verification
	HashSum  string
}

// Optional capability sourcing single mod jars by id
type ModSourcer interface {
	SourceMod(ctx context.Context, q ModQuery) ([]ModCandidate, error)
}

// ModSearchResult is a normalized project hit from a mod indexer
type ModSearchResult struct {
	ProjectID    string
	Slug         string
	Title        string
	Description  string
	Author       string
	IconURL      string
	Downloads    int64
	Categories   []string
	Loaders      []string
	GameVersions []string
	PageURL      string
}

// ModVersion is a normalized project version from a mod indexer
type ModVersion struct {
	VersionID    string
	DisplayName  string
	VersionNum   string
	ReleaseType  string
	FileDate     string
	Downloads    int64
	DownloadURL  string
	FileName     string
	Hash         string
	HashAlgo     string
	GameVersions []string
	Loaders      []string
	Dependencies []string
}

// ModMatch is one fingerprint/lookup result pointing back at a known project
type ModMatch struct {
	ProjectID   string
	VersionID   string
	ProjectSlug string
	FileName    string
	Hash        string
	HashAlgo    string
	DownloadURL string
}

// Optional capability exposing mod browse / install / update checks
type ModIndexer interface {
	SearchMods(ctx context.Context, query, gameVersion, loader string, offset, limit int) ([]ModSearchResult, int, error)
	GetMod(ctx context.Context, projectID string) (*ModSearchResult, error)
	GetModVersions(ctx context.Context, projectID, gameVersion, loader string) ([]ModVersion, error)
	// LatestVersionForHash returns the newest version whose file matches the given hash,
	// optionally filtered to one game version + loader and one release channel.
	LatestVersionForHash(ctx context.Context, hash, algo, gameVersion, loader string) (*ModVersion, error)
	// MatchFingerprints resolves a batch of file hashes against the indexer's project database
	MatchFingerprints(ctx context.Context, hashes []string, algo string) ([]ModMatch, error)
}

// ModVersionGetter optionally fetches one selected version without enumerating a project's history.
type ModVersionGetter interface {
	GetModVersion(ctx context.Context, projectID, versionID string) (*ModVersion, error)
}

// Creates a ModpackIndexer from an API key and user agent
type IndexerFactory func(apiKey string, userAgent string) ModpackIndexer

// Registration facts one indexer declares about itself
type IndexerInfo struct {
	Name                 string
	CredentialProperty   string               // Property key holding this indexer's API key
	ForceIncludeProperty string               // Property key holding protected file patterns
	PackSource           optionsv1.PackSource // Platform this indexer serves
	RequestsPerSec       float64              // Request pacing, zero uses the default
	RequestBurst         int
}

// Tunes registration metadata for one indexer
type IndexerOption func(*IndexerInfo)

// Declares the property key holding the API key
func WithCredentialProperty(key string) IndexerOption {
	return func(i *IndexerInfo) { i.CredentialProperty = key }
}

// Declares the property key holding force include patterns
func WithForceIncludeProperty(key string) IndexerOption {
	return func(i *IndexerInfo) { i.ForceIncludeProperty = key }
}

// Declares the modpack platform this indexer serves
func WithPackSource(source optionsv1.PackSource) IndexerOption {
	return func(i *IndexerInfo) { i.PackSource = source }
}

// Declares request pacing toward the upstream API
func WithRequestRate(perSec float64, burst int) IndexerOption {
	return func(i *IndexerInfo) {
		i.RequestsPerSec = perSec
		i.RequestBurst = burst
	}
}

type indexerEntry struct {
	info    IndexerInfo
	factory IndexerFactory
}

var (
	registryMu sync.RWMutex
	registry   = make(map[string]indexerEntry)
)

// Registers an IndexerFactory under a given name
func RegisterIndexer(name string, factory IndexerFactory, opts ...IndexerOption) {
	info := IndexerInfo{Name: name}
	for _, opt := range opts {
		opt(&info)
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = indexerEntry{info: info, factory: factory}
}

// Creates a ModpackIndexer by name from the registry
func NewIndexer(name string, apiKey string, userAgent string) (ModpackIndexer, error) {
	registryMu.RLock()
	entry, ok := registry[name]
	registryMu.RUnlock()
	if entry.factory == nil || !ok {
		return nil, fmt.Errorf("unknown indexer: %s", name)
	}
	return entry.factory(apiKey, userAgent), nil
}

// Creates a ModIndexer for the named platform; nil when the platform lacks a mod indexer
func NewModIndexer(name string, apiKey string, userAgent string) (ModIndexer, bool) {
	idx, err := NewIndexer(name, apiKey, userAgent)
	if err != nil {
		return nil, false
	}
	mod, ok := idx.(ModIndexer)
	return mod, ok
}

// Maps a proto ModIndexer to the registry name; empty for UNSPECIFIED
func ModIndexerName(idx v1.ModIndexer) string {
	switch idx {
	case v1.ModIndexer_MOD_INDEXER_CURSEFORGE:
		return "fuego"
	case v1.ModIndexer_MOD_INDEXER_MODRINTH:
		return "modrinth"
	}
	return ""
}

// True when the indexer cannot work without its credential: it declares one and upstreams are contacted directly
// Through the index the hub supplies its own credential, so the operator's is optional
func CredentialRequired(info IndexerInfo) bool {
	return info.CredentialProperty != "" && !hub.IndexEnabled()
}

// Looks up one registered indexer's declared facts
func LookupIndexer(name string) (IndexerInfo, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	entry, ok := registry[name]
	return entry.info, ok
}

// Pack source behind an indexed modpack row
func PackSourceFor(indexer string) optionsv1.PackSource {
	if indexer == ManualIndexer {
		return optionsv1.PackSource_PACK_SOURCE_ZIP
	}
	if info, ok := LookupIndexer(indexer); ok {
		return info.PackSource
	}
	return optionsv1.PackSource_PACK_SOURCE_UNSPECIFIED
}

// Indexers serving the pack's source go first
func OrderByPackSource(infos []IndexerInfo, source optionsv1.PackSource) []IndexerInfo {
	none := optionsv1.PackSource_PACK_SOURCE_UNSPECIFIED
	out := make([]IndexerInfo, 0, len(infos))
	for _, info := range infos {
		if source != none && info.PackSource == source {
			out = append(out, info)
		}
	}
	for _, info := range infos {
		if source == none || info.PackSource != source {
			out = append(out, info)
		}
	}
	return out
}

// Lists every registered indexer sorted by name
func Indexers() []IndexerInfo {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]IndexerInfo, 0, len(registry))
	for _, entry := range registry {
		out = append(out, entry.info)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}
