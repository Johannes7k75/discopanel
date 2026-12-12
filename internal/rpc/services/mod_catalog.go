package services

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/hub"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/indexers/fuego"
	"github.com/discohaus/discopanel/pkg/indexers/modrinth"
	"github.com/discohaus/discopanel/pkg/minecraft"
	"github.com/discohaus/discopanel/pkg/packwiz"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/discohaus/discopanel/pkg/protometa"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type serverCatalogInfo struct {
	modsDir            string
	supportsCatalog    bool
	mcVersion          string
	loaders            []string
	projectType        string
	cfAPIKey           string
	providersAvailable map[string]bool
}

func (s *ModService) resolveServerCatalogInfo(ctx context.Context, server *v1.Server) serverCatalogInfo {
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	supportsCatalog := modsDir != "" && filepath.Base(modsDir) == "mods"

	loaders := minecraft.DialectFacets(minecraft.ResolveDialects(server.ModLoader, server.DataPath, modsDir))
	if len(loaders) == 0 && server.ModpackId != "" {
		if pack, err := s.store.GetIndexedModpack(ctx, server.ModpackId); err == nil && pack != nil {
			loaders = filterPackLoaderFacets(pack.ModLoaders)
		}
	}

	cfKey := s.resolveCurseForgeKey(ctx, server.Id)
	providers := map[string]bool{
		packwiz.ProviderModrinth:   true,
		packwiz.ProviderCurseForge: cfKey != "" || hub.IndexEnabled(),
	}

	return serverCatalogInfo{
		modsDir:            modsDir,
		supportsCatalog:    supportsCatalog,
		mcVersion:          server.McVersion,
		loaders:            loaders,
		projectType:        "mod",
		cfAPIKey:           cfKey,
		providersAvailable: providers,
	}
}

func filterPackLoaderFacets(candidates []string) []string {
	known := minecraft.PackLoaderNames()
	var out []string
	seen := make(map[string]bool)
	for _, c := range candidates {
		lower := strings.ToLower(strings.TrimSpace(c))
		for _, k := range known {
			if lower == k && !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	return out
}

func (s *ModService) resolveCurseForgeKey(ctx context.Context, serverID string) string {
	if cfg, err := s.store.GetServerProperties(ctx, serverID); err == nil && cfg != nil && cfg.CfApiKey != nil {
		if key := strings.TrimSpace(*cfg.CfApiKey); key != "" {
			return key
		}
	}
	if global, _, err := s.store.GetGlobalSettings(ctx); err == nil && global != nil && global.CfApiKey != nil {
		return strings.TrimSpace(*global.CfApiKey)
	}
	return ""
}

func (s *ModService) openModCatalog(ctx context.Context, server *v1.Server, provider v1.ModProvider) (indexers.ModCatalog, string, error) {
	switch provider {
	case v1.ModProvider_MOD_PROVIDER_UNSPECIFIED, v1.ModProvider_MOD_PROVIDER_MODRINTH:
		return modrinth.NewIndexer(s.config.Server.UserAgent), packwiz.ProviderModrinth, nil
	case v1.ModProvider_MOD_PROVIDER_CURSEFORGE:
		cfKey := s.resolveCurseForgeKey(ctx, server.Id)
		if cfKey == "" && !hub.IndexEnabled() {
			return nil, "", connect.NewError(connect.CodeFailedPrecondition, errors.New("CurseForge API key is required while the index is disabled"))
		}
		return fuego.NewIndexer(cfKey, s.config.Server.UserAgent), packwiz.ProviderCurseForge, nil
	default:
		return nil, "", connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unsupported mod provider: %v", provider))
	}
}

func providerToProto(name string) v1.ModProvider {
	switch name {
	case packwiz.ProviderModrinth:
		return v1.ModProvider_MOD_PROVIDER_MODRINTH
	case packwiz.ProviderCurseForge:
		return v1.ModProvider_MOD_PROVIDER_CURSEFORGE
	default:
		return v1.ModProvider_MOD_PROVIDER_UNSPECIFIED
	}
}

func providerNameFromProto(p v1.ModProvider) string {
	switch p {
	case v1.ModProvider_MOD_PROVIDER_MODRINTH:
		return packwiz.ProviderModrinth
	case v1.ModProvider_MOD_PROVIDER_CURSEFORGE:
		return packwiz.ProviderCurseForge
	default:
		return ""
	}
}

func releaseTypeToProto(raw string) v1.ReleaseType {
	if raw == "" {
		return v1.ReleaseType_RELEASE_TYPE_RELEASE
	}
	if rt, ok := protometa.FromName[v1.ReleaseType](strings.ToLower(raw)); ok {
		return rt
	}
	return v1.ReleaseType_RELEASE_TYPE_RELEASE
}

func sortFromProto(s v1.ModSearchSort) indexers.ModSort {
	switch s {
	case v1.ModSearchSort_MOD_SEARCH_SORT_RELEVANCE:
		return indexers.SortRelevance
	case v1.ModSearchSort_MOD_SEARCH_SORT_DOWNLOADS:
		return indexers.SortDownloads
	case v1.ModSearchSort_MOD_SEARCH_SORT_FOLLOWS:
		return indexers.SortFollows
	case v1.ModSearchSort_MOD_SEARCH_SORT_UPDATED:
		return indexers.SortUpdated
	case v1.ModSearchSort_MOD_SEARCH_SORT_NEWEST:
		return indexers.SortNewest
	default:
		return ""
	}
}

func expandLoaderFacets(loader string) []string {
	trimmed := strings.ToLower(strings.TrimSpace(loader))
	if trimmed == "" {
		return nil
	}
	if trimmed == "quilt" {
		return []string{"quilt", "fabric"}
	}
	return []string{trimmed}
}

type installedIndexRef struct {
	modID         string
	entry         *packwiz.ModIndex
	jarVersion    string
	declaredModID string
}

func loadInstalledCatalogMaps(serverID, modsDir string) (byProject map[string]installedIndexRef, byModID map[string]bool) {
	byProject = make(map[string]installedIndexRef)
	byModID = make(map[string]bool)

	entries, err := packwiz.LoadDir(modsDir)
	indexByFile := map[string]*packwiz.ModIndex{}
	if err == nil {
		indexByFile = packwiz.IndexByFilename(entries)
	}

	seenFile := make(map[string]bool)
	for _, dir := range []string{modsDir, modsDir + "_disabled"} {
		for _, meta := range minecraft.ScanModsDir(dir) {
			if seenFile[meta.FileName] {
				continue
			}
			seenFile[meta.FileName] = true
			for _, mi := range meta.Mods {
				if mi.ID != "" {
					lower := strings.ToLower(mi.ID)
					byModID[lower] = true
					byModID[strings.ReplaceAll(lower, "-", "_")] = true
				}
			}
			if entry := indexByFile[meta.FileName]; entry != nil {
				prov := entry.Provider()
				projID := entry.ProjectID()
				if prov != "" && projID != "" {
					declID := ""
					jarVer := ""
					for _, mi := range meta.Mods {
						if mi.Declared {
							declID = mi.ID
							jarVer = mi.Version
							break
						}
					}
					byProject[prov+":"+projID] = installedIndexRef{
						modID:         modEntryID(serverID, meta.FileName),
						entry:         entry,
						jarVersion:    jarVer,
						declaredModID: declID,
					}
				}
			}
		}
	}
	return byProject, byModID
}

func catalogProjectToProto(p *indexers.ModProject, installed map[string]installedIndexRef) *v1.CatalogMod {
	isClient := p.IsClientOnly || provisioner.IsKnownClientMod(p.Slug)
	out := &v1.CatalogMod{
		Provider:     providerToProto(p.Provider),
		ProjectId:    p.ID,
		Slug:         p.Slug,
		Name:         p.Name,
		Summary:      p.Summary,
		Author:       p.Author,
		IconUrl:      p.IconURL,
		WebsiteUrl:   p.WebsiteURL,
		SourceUrl:    p.SourceURL,
		IssuesUrl:    p.IssuesURL,
		WikiUrl:      p.WikiURL,
		Downloads:    p.Downloads,
		Followers:    p.Followers,
		Categories:   p.Categories,
		Loaders:      p.Loaders,
		GameVersions: p.GameVersions,
		ClientSide:   p.ClientSide,
		ServerSide:   p.ServerSide,
		IsClientOnly: isClient,
	}
	if !p.DateModified.IsZero() {
		out.DateModified = timestamppb.New(p.DateModified)
	}
	if ref, ok := installed[p.Provider+":"+p.ID]; ok {
		out.Installed = true
		out.InstalledModId = ref.modID
		out.InstalledVersionId = ref.entry.VersionID()
		verNum := ref.entry.VersionNumber
		if verNum == "" {
			verNum = ref.jarVersion
		}
		out.InstalledVersionNumber = verNum
	}
	return out
}

func catalogVersionToProto(v *indexers.ModVersion) *v1.CatalogModVersion {
	deps := make([]*v1.CatalogModDependency, 0, len(v.Dependencies))
	for _, d := range v.Dependencies {
		deps = append(deps, &v1.CatalogModDependency{
			ProjectId: d.ProjectID,
			VersionId: d.VersionID,
			Required:  d.Required,
		})
	}
	out := &v1.CatalogModVersion{
		VersionId:     v.ID,
		ProjectId:     v.ProjectID,
		Name:          v.Name,
		VersionNumber: v.VersionNumber,
		ReleaseType:   releaseTypeToProto(v.ReleaseType),
		Changelog:     v.Changelog,
		Downloads:     v.Downloads,
		FileName:      v.FileName,
		FileSize:      v.FileSize,
		GameVersions:  v.GameVersions,
		Loaders:       v.Loaders,
		IsClientOnly:  v.IsClientOnly || provisioner.IsKnownClientMod(v.FileName),
		Dependencies:  deps,
	}
	if !v.FileDate.IsZero() {
		out.FileDate = timestamppb.New(v.FileDate)
	}
	return out
}

// GetModCatalogContext returns server defaults and provider availability for mod browsing.
func (s *ModService) GetModCatalogContext(ctx context.Context, req *connect.Request[v1.GetModCatalogContextRequest]) (*connect.Response[v1.GetModCatalogContextResponse], error) {
	server, err := getServer(ctx, s.store, req.Msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	return connect.NewResponse(&v1.GetModCatalogContextResponse{
		SupportsCatalog:    info.supportsCatalog,
		McVersion:          info.mcVersion,
		Loaders:            info.loaders,
		ProjectType:        info.projectType,
		ProvidersAvailable: info.providersAvailable,
	}), nil
}

// SearchCatalogMods searches Modrinth or CurseForge for server mods.
func (s *ModService) SearchCatalogMods(ctx context.Context, req *connect.Request[v1.SearchCatalogModsRequest]) (*connect.Response[v1.SearchCatalogModsResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support catalog mods"))
	}

	catalog, _, err := s.openModCatalog(ctx, server, msg.Provider)
	if err != nil {
		return nil, err
	}

	page := int(msg.Page)
	if page < 1 {
		page = 1
	}
	pageSize := int(msg.PageSize)
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 50 {
		pageSize = 50
	}
	offset := (page - 1) * pageSize

	var gameVersions []string
	if gv := strings.TrimSpace(msg.GameVersion); gv != "" {
		gameVersions = []string{gv}
	}
	loaders := expandLoaderFacets(msg.ModLoader)

	projectType := strings.TrimSpace(msg.ProjectType)
	if projectType == "" {
		projectType = info.projectType
	}

	res, err := catalog.SearchMods(ctx, indexers.ModSearchOptions{
		Query:          strings.TrimSpace(msg.Query),
		ProjectType:    projectType,
		GameVersions:   gameVersions,
		Loaders:        loaders,
		Sort:           sortFromProto(msg.Sort),
		ServerSideOnly: msg.ServerSideOnly,
		Offset:         offset,
		Limit:          pageSize,
	})
	if err != nil {
		return nil, mapIndexerError(err, "failed to search mods")
	}

	installed, _ := loadInstalledCatalogMaps(server.Id, info.modsDir)
	mods := make([]*v1.CatalogMod, len(res.Projects))
	for i := range res.Projects {
		mods[i] = catalogProjectToProto(&res.Projects[i], installed)
	}

	// Preserve client-side filtering consistently when caller requested ServerSideOnly.
	if msg.ServerSideOnly && msg.Provider == v1.ModProvider_MOD_PROVIDER_CURSEFORGE {
		filtered := make([]*v1.CatalogMod, 0, len(mods))
		for _, m := range mods {
			if !m.IsClientOnly {
				filtered = append(filtered, m)
			}
		}
		mods = filtered
	}

	return connect.NewResponse(&v1.SearchCatalogModsResponse{
		Mods:     mods,
		Total:    int32(res.Total),
		Page:     int32(page),
		PageSize: int32(pageSize),
	}), nil
}

// GetCatalogMod retrieves detailed project metadata from Modrinth or CurseForge.
func (s *ModService) GetCatalogMod(ctx context.Context, req *connect.Request[v1.GetCatalogModRequest]) (*connect.Response[v1.GetCatalogModResponse], error) {
	msg := req.Msg
	if msg.ProjectId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("project_id is required"))
	}
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	catalog, _, err := s.openModCatalog(ctx, server, msg.Provider)
	if err != nil {
		return nil, err
	}

	proj, err := catalog.GetMod(ctx, msg.ProjectId)
	if err != nil {
		return nil, mapIndexerError(err, "failed to get mod details")
	}
	installed, _ := loadInstalledCatalogMaps(server.Id, info.modsDir)

	return connect.NewResponse(&v1.GetCatalogModResponse{
		Mod: catalogProjectToProto(proj, installed),
	}), nil
}

// GetCatalogModVersions lists versions for a catalog mod.
func (s *ModService) GetCatalogModVersions(ctx context.Context, req *connect.Request[v1.GetCatalogModVersionsRequest]) (*connect.Response[v1.GetCatalogModVersionsResponse], error) {
	msg := req.Msg
	if msg.ProjectId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("project_id is required"))
	}
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	catalog, provName, err := s.openModCatalog(ctx, server, msg.Provider)
	if err != nil {
		return nil, err
	}

	var gameVersions, loaders []string
	if !msg.IncludeAllVersions {
		if gv := strings.TrimSpace(msg.GameVersion); gv != "" {
			gameVersions = []string{gv}
		}
		loaders = expandLoaderFacets(msg.ModLoader)
	}

	versions, err := catalog.GetModVersions(ctx, msg.ProjectId, gameVersions, loaders)
	if err != nil {
		return nil, mapIndexerError(err, "failed to get mod versions")
	}

	out := make([]*v1.CatalogModVersion, len(versions))
	for i := range versions {
		out[i] = catalogVersionToProto(&versions[i])
	}

	installedByProject, installedModIDs := loadInstalledCatalogMaps(server.Id, info.modsDir)
	enrichVersionDependencies(ctx, catalog, provName, out, installedByProject, installedModIDs, s.log)

	return connect.NewResponse(&v1.GetCatalogModVersionsResponse{
		Versions: out,
	}), nil
}

// Populates dependency display metadata and installed status best-effort.
func enrichVersionDependencies(
	ctx context.Context,
	catalog indexers.ModCatalog,
	provName string,
	versions []*v1.CatalogModVersion,
	installedByProject map[string]installedIndexRef,
	installedModIDs map[string]bool,
	log interface{ Debug(string, ...any) },
) {
	depIDSet := make(map[string]bool)
	var depIDs []string
	for _, ver := range versions {
		for _, d := range ver.Dependencies {
			if d.ProjectId != "" && !depIDSet[d.ProjectId] {
				depIDSet[d.ProjectId] = true
				depIDs = append(depIDs, d.ProjectId)
			}
		}
	}
	if len(depIDs) == 0 {
		return
	}

	projByID := make(map[string]indexers.ModProject, len(depIDs))
	if projects, err := catalog.GetMods(ctx, depIDs); err == nil {
		for i := range projects {
			projByID[projects[i].ID] = projects[i]
		}
	} else if log != nil {
		log.Debug("Failed to enrich %s dependency metadata: %v", provName, err)
	}

	for _, ver := range versions {
		for _, d := range ver.Dependencies {
			if proj, ok := projByID[d.ProjectId]; ok {
				d.Name = proj.Name
				d.Slug = proj.Slug
				d.IconUrl = proj.IconURL
				d.WebsiteUrl = proj.WebsiteURL
			}
			if _, ok := installedByProject[provName+":"+d.ProjectId]; ok {
				d.Installed = true
				continue
			}
			if d.Slug != "" {
				lower := strings.ToLower(d.Slug)
				if installedModIDs[lower] || installedModIDs[strings.ReplaceAll(lower, "-", "_")] {
					d.Installed = true
				}
			}
		}
	}
}
