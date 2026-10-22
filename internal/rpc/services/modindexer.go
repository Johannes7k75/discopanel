// Handlers for the mod indexer RPCs (search / versions / install from
// indexer / check updates / apply updates / ensure metadata / dismiss).

package services

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/discohaus/discopanel/internal/metrics"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// resolveModIndexer returns the ModIndexer for the requested platform or
// a Connect error when the platform is unknown or unavailable.
func (s *ModService) resolveModIndexer(ctx context.Context, idx v1.ModIndexer) (indexers.ModIndexer, error) {
	name := indexers.ModIndexerName(idx)
	if name == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errUnknownIndexer)
	}
	apiKey := ""
	if name == "fuego" {
		apiKey = s.curseForgeAPIKey(ctx)
	}
	m, ok := indexers.NewModIndexer(name, apiKey, s.config.Server.UserAgent)
	if !ok {
		return nil, connect.NewError(connect.CodeUnimplemented, errUnknownIndexer)
	}
	return m, nil
}

var errUnknownIndexer = &indexerError{msg: "unknown or unsupported mod indexer"}

// indexerError is a tiny sentinel so we can return a stable text without
// importing connect in helper code.
type indexerError struct{ msg string }

func (e *indexerError) Error() string { return e.msg }

func cleanGameVersion(v string) string {
	return strings.Trim(strings.TrimSpace(v), "'\"")
}

func cleanLoader(v string) string {
	return strings.Trim(strings.TrimSpace(strings.ToLower(v)), "'\"")
}

// SearchMods returns one page of project hits from a single indexer.
func (s *ModService) SearchMods(ctx context.Context, req *connect.Request[v1.SearchModsRequest]) (*connect.Response[v1.SearchModsResponse], error) {
	msg := req.Msg
	idx, err := s.resolveModIndexer(ctx, msg.Indexer)
	if err != nil {
		return nil, err
	}
	pageSize := int(msg.PageSize)
	if pageSize <= 0 {
		pageSize = 25
	}
	offset := (int(msg.Page) - 1) * pageSize
	if offset < 0 {
		offset = 0
	}
	gameVer := cleanGameVersion(msg.GameVersion)
	loader := cleanLoader(msg.Loader)
	results, total, err := idx.SearchMods(ctx, msg.Query, gameVer, loader, offset, pageSize)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	out := make([]*v1.ModSearchResult, 0, len(results))
	for i := range results {
		out = append(out, modSearchResultToProto(msg.Indexer, &results[i]))
	}
	return connect.NewResponse(&v1.SearchModsResponse{
		Results:  out,
		Total:    int32(total),
		Page:     msg.Page,
		PageSize: int32(pageSize),
	}), nil
}

// GetModVersions lists the available versions for one project on one indexer.
func (s *ModService) GetModVersions(ctx context.Context, req *connect.Request[v1.GetModVersionsRequest]) (*connect.Response[v1.GetModVersionsResponse], error) {
	msg := req.Msg
	idx, err := s.resolveModIndexer(ctx, msg.Indexer)
	if err != nil {
		return nil, err
	}
	if msg.ProjectId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errMissingProjectId)
	}
	gameVer := cleanGameVersion(msg.GameVersion)
	loader := cleanLoader(msg.Loader)
	versions, err := idx.GetModVersions(ctx, msg.ProjectId, gameVer, loader)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	out := make([]*v1.ModVersion, 0, len(versions))
	for i := range versions {
		out = append(out, modVersionToProto(msg.Indexer, &versions[i]))
	}
	return connect.NewResponse(&v1.GetModVersionsResponse{Versions: out}), nil
}

// GetProject resolves a single platform-native project id (CurseForge
// modId / Modrinth project id) to its display info. The dependency
// popover uses this so a raw 'eXts2L7r' becomes a name the user can
// read and search for.
func (s *ModService) GetProject(ctx context.Context, req *connect.Request[v1.GetProjectRequest]) (*connect.Response[v1.GetProjectResponse], error) {
	msg := req.Msg
	idx, err := s.resolveModIndexer(ctx, msg.Indexer)
	if err != nil {
		return nil, err
	}
	if msg.ProjectId == "" {
		return connect.NewResponse(&v1.GetProjectResponse{}), nil
	}
	project, err := idx.GetMod(ctx, msg.ProjectId)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	if project == nil {
		return connect.NewResponse(&v1.GetProjectResponse{}), nil
	}
	return connect.NewResponse(&v1.GetProjectResponse{
		Project: modSearchResultToProto(msg.Indexer, project),
	}), nil
}

var errMissingProjectId = &indexerError{msg: "project_id is required"}

// InstallModFromIndexer downloads a known project + version and installs
// it in one round trip, fully populating the source-tracking fields.
func (s *ModService) InstallModFromIndexer(ctx context.Context, req *connect.Request[v1.InstallModFromIndexerRequest]) (*connect.Response[v1.InstallModResponse], error) {
	msg := req.Msg
	if msg.ProjectId == "" || msg.VersionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "project_id and version_id are required"})
	}
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	idx, err := s.resolveModIndexer(ctx, msg.Indexer)
	if err != nil {
		return nil, err
	}
	match, err := idx.GetModVersion(ctx, msg.ProjectId, msg.VersionId)
	if err != nil {
		modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
		dialects := minecraft.ResolveDialects(server.ModLoader, server.DataPath, modsDir)
		loader := ""
		if len(dialects) > 0 {
			loader = cleanLoader(dialects[0])
		}
		versions, verr := idx.GetModVersions(ctx, msg.ProjectId, cleanGameVersion(server.McVersion), loader)
		if verr != nil {
			s.log.Warn("InstallModFromIndexer: failed to resolve version %s for project %s: %v (fallback: %v)", msg.VersionId, msg.ProjectId, err, verr)
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
		for i := range versions {
			if versions[i].VersionID == msg.VersionId {
				match = &versions[i]
				break
			}
		}
		if match == nil {
			s.log.Warn("InstallModFromIndexer: version %s not found on project %s", msg.VersionId, msg.ProjectId)
			return nil, connect.NewError(connect.CodeNotFound, &indexerError{msg: "version not found"})
		}
	}
	if msg.FileName != "" {
		match.FileName = msg.FileName
	}
	if match.DownloadURL == "" {
		s.log.Warn("InstallModFromIndexer: version %s on project %s has no download url", msg.VersionId, msg.ProjectId)
		return nil, connect.NewError(connect.CodeFailedPrecondition, &indexerError{msg: "selected version has no download url"})
	}

	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-install-")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer os.RemoveAll(stage)
	jarPath := filepath.Join(stage, match.FileName)
	if err := s.downloadModJar(ctx, match.DownloadURL, match.Hash, match.HashAlgo, jarPath, match.FileName); err != nil {
		s.log.Warn("InstallModFromIndexer: download failed for %s (%s): %v", match.FileName, match.DownloadURL, err)
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}

	platform, source := canonicalPlatform(msg.Indexer)
	origin := ModOrigin{
		Source:     source,
		Platform:   platform,
		ProjectID:  msg.ProjectId,
		VersionID:  match.VersionID,
		Hash:       match.Hash,
		HashAlgo:   match.HashAlgo,
		URL:        match.DownloadURL,
		MCVersions: match.GameVersions,
		Loaders:    match.Loaders,
	}
	mod, superseded, err := s.placeModWithOrigin(ctx, server, jarPath, match.FileName, false, origin, metrics.Attrs{
		"file":     match.FileName,
		"source":   origin.Source.String(),
		"platform": origin.Platform,
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.InstallModResponse{Mod: mod, Superseded: superseded}), nil
}

// downloadModJar streams the URL into dest, verifying with hash + algo
// when both are provided. Empty hash means trust the bytes (download
// will be re-verified on next install via the metadata file).
func (s *ModService) downloadModJar(ctx context.Context, url, hash, algo, dest, label string) error {
	return s.prov.DownloadMod(ctx, url, dest, hash, algo, label)
}

// CheckModUpdates walks every installed mod for the server and asks its
// known source for a newer version. Mods whose source we don't know are
// skipped — the user adopts them via EnsureModMetadata.
func (s *ModService) CheckModUpdates(ctx context.Context, req *connect.Request[v1.CheckModUpdatesRequest]) (*connect.Response[v1.CheckModUpdatesResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	if modsDir == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "server has no mods directory"})
	}
	// Build the indexer handles once.
	mr, mrOK := indexers.NewModIndexer("modrinth", "", s.config.Server.UserAgent)
	cf, _ := indexers.NewModIndexer("fuego", s.curseForgeAPIKey(ctx), s.config.Server.UserAgent)

	scanned := scanModDir(msg.ServerId, modsDir, server.ModLoader, true)
	listed := make(map[string]bool, len(scanned))
	for _, m := range scanned {
		listed[m.FileName] = true
		adoptFromMetadata(server, m.FileName, m)
	}
	for _, m := range scanModDir(msg.ServerId, modsDir+"_disabled", server.ModLoader, false) {
		if !listed[m.FileName] {
			adoptFromMetadata(server, m.FileName, m)
			scanned = append(scanned, m)
		}
	}

	checkedAt := timestamppb.Now()
	updates := make([]*v1.Mod, 0)
	for i := range scanned {
		m := scanned[i]
		if m.ModSource == v1.ModSource_MOD_SOURCE_UNSPECIFIED ||
			m.ModSource == v1.ModSource_MOD_SOURCE_MANUAL {
			continue
		}
		// Ignored ads stay out of the list
		if m.Update != nil && m.Update.Ignored {
			continue
		}
		update, ok, err := s.checkOneModUpdate(ctx, server, m, mr, mrOK, cf)
		if err != nil {
			s.log.Warn("Update check failed for %s: %v", m.FileName, err)
			continue
		}
		if !ok || update == nil {
			continue
		}
		m.Update = update
		if !msg.DryRun {
			s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATE_AVAILABLE,
				metrics.Attrs{"file": m.FileName, "from": m.Version, "to": update.LatestVersion},
				"update available for %s: %s -> %s", m.FileName, m.Version, update.LatestVersion)
		}
		updates = append(updates, m)
	}
	return connect.NewResponse(&v1.CheckModUpdatesResponse{Mods: updates, CheckedAtMs: checkedAt.Seconds*1000 + int64(checkedAt.Nanos)/1e6}), nil
}

// checkOneModUpdate queries the appropriate indexer for a newer mod file.
// Returns (update, true, nil) when one is found.
func (s *ModService) checkOneModUpdate(
	ctx context.Context,
	server *v1.Server,
	m *v1.Mod,
	mr indexers.ModIndexer,
	mrOK bool,
	cf indexers.ModIndexer,
) (*v1.ModUpdate, bool, error) {
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	dialects := minecraft.ResolveDialects(server.ModLoader, server.DataPath, modsDir)
	loader := ""
	if len(dialects) > 0 {
		loader = cleanLoader(dialects[0])
	}
	gameVersion := cleanGameVersion(server.McVersion)
	switch m.ModSource {
	case v1.ModSource_MOD_SOURCE_MODRINTH:
		if !mrOK {
			return nil, false, nil
		}
		return s.checkModrinthUpdate(ctx, mr, m, gameVersion, loader)
	case v1.ModSource_MOD_SOURCE_CURSEFORGE:
		if cf == nil {
			return nil, false, nil
		}
		return s.checkCurseForgeUpdate(ctx, cf, m, gameVersion, loader)
	}
	return nil, false, nil
}

func (s *ModService) checkModrinthUpdate(
	ctx context.Context,
	idx indexers.ModIndexer,
	m *v1.Mod,
	gameVersion, loader string,
) (*v1.ModUpdate, bool, error) {
	var latest *indexers.ModVersion
	if m.SourceProjectId != "" {
		versions, err := idx.GetModVersions(ctx, m.SourceProjectId, gameVersion, loader)
		if err != nil {
			return nil, false, err
		}
		latest = pickNewerVersion(versions, m.SourceVersionId)
	} else if m.SourceHash != "" {
		algo := "sha1"
		if m.SourceHashAlgo == "sha512" {
			algo = "sha512"
		}
		var err error
		latest, err = idx.LatestVersionForHash(ctx, m.SourceHash, algo, gameVersion, loader)
		if err != nil {
			return nil, false, err
		}
	}
	if latest == nil {
		return nil, false, nil
	}
	if (m.SourceVersionId != "" && latest.VersionID == m.SourceVersionId) ||
		(m.SourceHash != "" && latest.Hash == m.SourceHash) {
		return nil, false, nil
	}
	return &v1.ModUpdate{
		FileName:          m.FileName,
		LatestVersion:     latest.VersionNum,
		LatestVersionId:   latest.VersionID,
		DownloadUrl:       latest.DownloadURL,
		LatestHash:        latest.Hash,
		LatestHashAlgo:    latest.HashAlgo,
		LatestDisplayName: latest.DisplayName,
	}, true, nil
}

func (s *ModService) checkCurseForgeUpdate(
	ctx context.Context,
	idx indexers.ModIndexer,
	m *v1.Mod,
	gameVersion, loader string,
) (*v1.ModUpdate, bool, error) {
	var latest *indexers.ModVersion
	if m.SourceProjectId != "" {
		versions, err := idx.GetModVersions(ctx, m.SourceProjectId, gameVersion, loader)
		if err != nil {
			return nil, false, err
		}
		latest = pickNewerVersion(versions, m.SourceVersionId)
	} else if m.SourceHash != "" && m.SourceHashAlgo == "murmur2" {
		var err error
		latest, err = idx.LatestVersionForHash(ctx, m.SourceHash, "murmur2", gameVersion, loader)
		if err != nil {
			return nil, false, err
		}
	}
	if latest == nil {
		return nil, false, nil
	}
	if (m.SourceVersionId != "" && latest.VersionID == m.SourceVersionId) ||
		(m.SourceHash != "" && latest.Hash == m.SourceHash) {
		return nil, false, nil
	}
	return &v1.ModUpdate{
		FileName:          m.FileName,
		LatestVersion:     latest.VersionNum,
		LatestVersionId:   latest.VersionID,
		DownloadUrl:       latest.DownloadURL,
		LatestHash:        latest.Hash,
		LatestHashAlgo:    latest.HashAlgo,
		LatestDisplayName: latest.DisplayName,
	}, true, nil
}

// Picks a newer version from a newest-first list, stopping at currentVersionID
// so an older release is never offered as an "update" over a newer beta/alpha.
func pickNewerVersion(versions []indexers.ModVersion, currentVersionID string) *indexers.ModVersion {
	if len(versions) == 0 {
		return nil
	}
	limit := len(versions)
	if currentVersionID != "" {
		for i := range versions {
			if versions[i].VersionID == currentVersionID {
				limit = i
				break
			}
		}
	}
	if limit == 0 {
		return nil
	}
	for i := 0; i < limit; i++ {
		if strings.EqualFold(versions[i].ReleaseType, "release") || versions[i].ReleaseType == "1" {
			return &versions[i]
		}
	}
	return &versions[0]
}

// ApplyModUpdates downloads each requested mod's advertised newer file,
// swaps it in place, and records an activity entry.
func (s *ModService) ApplyModUpdates(ctx context.Context, req *connect.Request[v1.ApplyModUpdatesRequest]) (*connect.Response[v1.ApplyModUpdatesResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	if modsDir == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "server has no mods directory"})
	}
	scanned := scanModDir(msg.ServerId, modsDir, server.ModLoader, true)
	listed := make(map[string]bool, len(scanned))
	for _, m := range scanned {
		listed[m.FileName] = true
	}
	for _, m := range scanModDir(msg.ServerId, modsDir+"_disabled", server.ModLoader, false) {
		if !listed[m.FileName] {
			scanned = append(scanned, m)
		}
	}
	byName := make(map[string]*v1.Mod, len(scanned))
	for i := range scanned {
		byName[scanned[i].FileName] = scanned[i]
	}
	mr, mrOK := indexers.NewModIndexer("modrinth", "", s.config.Server.UserAgent)
	cf, _ := indexers.NewModIndexer("fuego", s.curseForgeAPIKey(ctx), s.config.Server.UserAgent)

	out := make([]*v1.Mod, 0, len(msg.FileNames))
	var failed []string
	for _, name := range msg.FileNames {
		m, ok := byName[name]
		if !ok {
			failed = append(failed, name)
			continue
		}
		adoptFromMetadata(server, m.FileName, m)
		if m.Update == nil {
			upd, ok, err := s.checkOneModUpdate(ctx, server, m, mr, mrOK, cf)
			if err != nil || !ok || upd == nil {
				failed = append(failed, name)
				continue
			}
			m.Update = upd
		}
		if err := s.applyOneModUpdate(ctx, server, m); err != nil {
			s.log.Warn("Failed to apply update for %s: %v", name, err)
			failed = append(failed, name)
			continue
		}
		out = append(out, m)
	}
	return connect.NewResponse(&v1.ApplyModUpdatesResponse{
		Mods:   out,
		Failed: failed,
	}), nil
}

// applyOneModUpdate downloads the new file, validates the hash, and
// replaces the existing jar in place. The .pw.toml and DB row are
// refreshed to point at the new version.
func (s *ModService) applyOneModUpdate(ctx context.Context, server *v1.Server, m *v1.Mod) error {
	upd := m.Update
	if upd.DownloadUrl == "" {
		return &indexerError{msg: "no download url in update"}
	}
	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dest := stage + "/" + m.FileName
	if err := s.prov.DownloadMod(ctx, upd.DownloadUrl, dest, upd.LatestHash, upd.LatestHashAlgo, m.FileName); err != nil {
		return err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	targetDir := modsDir
	if !m.Enabled {
		targetDir = modsDir + "_disabled"
	}
	targetPath := filepath.Join(targetDir, m.FileName)
	if err := os.Rename(dest, targetPath); err != nil {
		// Cross-device move: copy + remove
		if copyErr := copyFileReplace(targetPath, dest); copyErr != nil {
			return copyErr
		}
	}
	// Refresh origin / hash in the packwiz file (slug stays the same).
	slug := provisioner.SlugForFile(m.FileName)
	var mcVersions, loaders []string
	displayName := m.DisplayName
	if prev, err := provisioner.ReadModMetadata(server.DataPath, slug); err == nil && prev != nil {
		mcVersions = prev.MCVersions
		loaders = prev.Loaders
		if prev.DisplayName != "" {
			displayName = prev.DisplayName
		}
	}
	platform := platformForSource(m.ModSource)
	if platform == "" {
		platform = hashAlgoPlatform(upd.LatestHashAlgo)
	}
	origin := ModOrigin{
		Source:      m.ModSource,
		Platform:    platform,
		ProjectID:   m.SourceProjectId,
		VersionID:   upd.LatestVersionId,
		Hash:        upd.LatestHash,
		HashAlgo:    upd.LatestHashAlgo,
		URL:         upd.DownloadUrl,
		DisplayName: displayName,
		ModID:       m.ModId,
		MCVersions:  mcVersions,
		Loaders:     loaders,
	}
	s.writeMetadata(server, m.FileName, origin)
	// Refresh the mod row in the database so the version, hash, and source stay accurate.
	applyOriginToMod(m, origin)
	m.Version = upd.LatestVersion
	if meta, err := minecraft.ReadModJar(targetPath); err == nil {
		for i := range meta.Mods {
			if meta.Mods[i].Declared && meta.Mods[i].Version != "" {
				m.Version = meta.Mods[i].Version
				break
			}
		}
	}
	m.SourceVersionId = upd.LatestVersionId
	m.SourceHash = upd.LatestHash
	m.SourceHashAlgo = upd.LatestHashAlgo
	m.SourceUrl = upd.DownloadUrl
	m.Update = nil
	if err := s.store.SaveModChoice(ctx, m); err != nil {
		s.log.Warn("Failed to persist mod row for %s: %v", m.FileName, err)
	}
	s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATED,
		metrics.Attrs{"file": m.FileName, "to": upd.LatestVersion},
		"updated %s to %s", m.FileName, upd.LatestVersion)
	return nil
}

// copyFileReplace copies src over dest atomically; used when os.Rename
// fails across mount points.
func copyFileReplace(dest, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return os.Remove(src)
}

// EnsureModMetadata fingerprints a manually-uploaded mod and adopts the
// project on whichever indexer the user picked. When indexer is
// UNSPECIFIED, both are tried in order.
func (s *ModService) EnsureModMetadata(ctx context.Context, req *connect.Request[v1.EnsureModMetadataRequest]) (*connect.Response[v1.EnsureModMetadataResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	dir := modsDir
	if _, err := os.Stat(filepath.Join(modsDir+"_disabled", msg.FileName)); err == nil {
		dir = modsDir + "_disabled"
	}
	jarPath := filepath.Join(dir, msg.FileName)
	if _, err := os.Stat(jarPath); err != nil {
		return nil, connect.NewError(connect.CodeNotFound, err)
	}
	// Single-indexer path: try only the chosen one
	if msg.Indexer != v1.ModIndexer_MOD_INDEXER_UNSPECIFIED {
		origin, adopted := s.adoptFromSingleIndexer(ctx, server, msg.Indexer, jarPath, msg.FileName)
		return s.finalizeEnsure(ctx, server, dir, msg.FileName, origin, adopted, msg.Indexer)
	}
	// Two-indexer path: try Modrinth first, then CurseForge
	origin, adopted := s.fingerprintAndAdopt(ctx, server, jarPath, msg.FileName)
	if !adopted {
		return s.finalizeEnsure(ctx, server, dir, msg.FileName, ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false, v1.ModIndexer_MOD_INDEXER_UNSPECIFIED)
	}
	idx := v1.ModIndexer_MOD_INDEXER_MODRINTH
	if origin.Platform == "curseforge" {
		idx = v1.ModIndexer_MOD_INDEXER_CURSEFORGE
	}
	return s.finalizeEnsure(ctx, server, dir, msg.FileName, origin, true, idx)
}

// adoptFromSingleIndexer is a focused wrapper around the indexer
// hash + lookup for one platform.
func (s *ModService) adoptFromSingleIndexer(
	ctx context.Context,
	server *v1.Server,
	idx v1.ModIndexer,
	jarPath, fileName string,
) (ModOrigin, bool) {
	hashes, algos, err := modFileHashes(jarPath)
	if err != nil {
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}
	name := indexers.ModIndexerName(idx)
	if name == "" {
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}
	algo, sum, ok := pickHashForPlatform(name, hashes, algos)
	if !ok {
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}
	apiKey := ""
	if name == "fuego" {
		apiKey = s.curseForgeAPIKey(ctx)
	}
	idxer, ok := indexers.NewModIndexer(name, apiKey, s.config.Server.UserAgent)
	if !ok {
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}
	matches, err := idxer.MatchFingerprints(ctx, []string{sum}, algo)
	if err != nil || len(matches) == 0 {
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}
	switch name {
	case "modrinth":
		return modrinthOriginFromMatch(ctx, server, idxer, matches[0], sum, algo, fileName), true
	case "fuego":
		return cfOriginFromMatch(ctx, idxer, matches[0], sum, algo, fileName), true
	}
	return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
}

// pickHashForPlatform chooses the canonical hash for an indexer.
func pickHashForPlatform(platform string, hashes map[string]string, algos []string) (string, string, bool) {
	switch platform {
	case "modrinth":
		// sha1 is the most widely accepted on Modrinth today
		return pickHash(hashes, algos, "sha1")
	case "fuego":
		return pickHash(hashes, algos, "murmur2")
	}
	return "", "", false
}

// finalizeEnsure writes the metadata (if adopted) and returns the
// refreshed mod row to the caller.
func (s *ModService) finalizeEnsure(
	ctx context.Context,
	server *v1.Server,
	dir, fileName string,
	origin ModOrigin,
	adopted bool,
	matched v1.ModIndexer,
) (*connect.Response[v1.EnsureModMetadataResponse], error) {
	if adopted {
		s.writeMetadata(server, fileName, origin)
		s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_METADATA_ADOPTED,
			metrics.Attrs{"file": fileName, "source": origin.Source.String()},
			"identified %s as %s project %s", fileName, origin.Source.String(), origin.ProjectID)
	}
	info, err := os.Stat(filepath.Join(dir, fileName))
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	mod := modFromFile(server.Id, dir, fileName, dir == minecraft.GetModsPath(server.DataPath, server.ModLoader), info)
	applyOriginToMod(mod, origin)
	adoptFromMetadata(server, fileName, mod)
	return connect.NewResponse(&v1.EnsureModMetadataResponse{
		Mod:           mod,
		Adopted:       adopted,
		Message:       adoptMessage(adopted, origin),
		MatchedIndexer: matched,
	}), nil
}

func adoptMessage(adopted bool, o ModOrigin) string {
	if !adopted {
		return "no matching project found on either indexer"
	}
	return "identified as " + o.Platform + " project " + o.ProjectID
}

// DismissModUpdate toggles the per-mod update ignore flag.
func (s *ModService) DismissModUpdate(ctx context.Context, req *connect.Request[v1.DismissModUpdateRequest]) (*connect.Response[v1.DismissModUpdateResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	if modsDir == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "server has no mods directory"})
	}
	_, name, enabled, info, found := findModFile(msg.ServerId, modsDir, server.ModLoader, modEntryID(server.Id, msg.FileName))
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, &indexerError{msg: "mod not found"})
	}
	mod := modFromFile(server.Id, modsDir, name, enabled, info)
	adoptFromMetadata(server, name, mod)
	if mod.Update == nil {
		mod.Update = &v1.ModUpdate{FileName: msg.FileName, Ignored: !msg.Restore}
	} else {
		mod.Update.Ignored = !msg.Restore
	}
	slug := provisioner.SlugForFile(name)
	if meta, err := provisioner.ReadModMetadata(server.DataPath, slug); err == nil && meta != nil {
		meta.UpdateIgnored = !msg.Restore
		if err := provisioner.WriteModMetadata(server.DataPath, *meta); err != nil {
			s.log.Warn("Failed to persist update ignore state for %s: %v", name, err)
		}
	}
	return connect.NewResponse(&v1.DismissModUpdateResponse{Mod: mod}), nil
}

// ChangeModVersion swaps a mod on disk for a different version of the
// same project. The file name stays the same so the rest of the
// server (proxy, agent, dashboards) keeps working.
func (s *ModService) ChangeModVersion(ctx context.Context, req *connect.Request[v1.ChangeModVersionRequest]) (*connect.Response[v1.ChangeModVersionResponse], error) {
	msg := req.Msg
	if msg.FileName == "" || msg.ProjectId == "" || msg.VersionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "file_name, project_id and version_id are required"})
	}
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	if modsDir == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, &indexerError{msg: "server has no mods directory"})
	}
	idx, err := s.resolveModIndexer(ctx, msg.Indexer)
	if err != nil {
		return nil, err
	}
	// Look up the version on the indexer so we can download the right jar.
	match, err := idx.GetModVersion(ctx, msg.ProjectId, msg.VersionId)
	if err != nil {
		versions, verr := idx.GetModVersions(ctx, msg.ProjectId, "", "")
		if verr != nil {
			return nil, connect.NewError(connect.CodeUnavailable, err)
		}
		for i := range versions {
			if versions[i].VersionID == msg.VersionId {
				match = &versions[i]
				break
			}
		}
		if match == nil {
			return nil, connect.NewError(connect.CodeNotFound, &indexerError{msg: "version not found"})
		}
	}
	if match.DownloadURL == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, &indexerError{msg: "selected version has no download url"})
	}
	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-version-")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer os.RemoveAll(stage)
	dest := stage + "/" + msg.FileName
	if err := s.prov.DownloadMod(ctx, match.DownloadURL, dest, match.Hash, match.HashAlgo, msg.FileName); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	platform, source := canonicalPlatform(msg.Indexer)
	origin := ModOrigin{
		Source:     source,
		Platform:   platform,
		ProjectID:  msg.ProjectId,
		VersionID:  match.VersionID,
		Hash:       match.Hash,
		HashAlgo:   match.HashAlgo,
		URL:        match.DownloadURL,
		MCVersions: match.GameVersions,
		Loaders:    match.Loaders,
	}
	mod, _, err := s.placeModWithOrigin(ctx, server, dest, msg.FileName, false, origin, metrics.Attrs{
		"file":     msg.FileName,
		"from":     "version-change",
		"to":       match.VersionNum,
		"source":   origin.Source.String(),
		"platform": origin.Platform,
	})
	if err != nil {
		return nil, err
	}
	s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATED,
		metrics.Attrs{"file": msg.FileName, "to": match.VersionNum, "kind": "manual"},
		"changed %s to %s", msg.FileName, match.VersionNum)
	return connect.NewResponse(&v1.ChangeModVersionResponse{
		Mod:     mod,
		Message: "Switched to " + match.VersionNum,
	}), nil
}

// modSearchResultToProto converts the indexer shape to the wire message.
func modSearchResultToProto(idx v1.ModIndexer, r *indexers.ModSearchResult) *v1.ModSearchResult {
	if r == nil {
		return nil
	}
	return &v1.ModSearchResult{
		Indexer:      idx,
		ProjectId:    r.ProjectID,
		Slug:         r.Slug,
		Title:        r.Title,
		Description:  r.Description,
		Author:       r.Author,
		IconUrl:      r.IconURL,
		Downloads:    int32(r.Downloads),
		Categories:   r.Categories,
		Loaders:      strings.Join(r.Loaders, ", "),
		GameVersions: strings.Join(r.GameVersions, ", "),
		PageUrl:      r.PageURL,
	}
}

// modVersionToProto converts the indexer shape to the wire message.
func modVersionToProto(idx v1.ModIndexer, v *indexers.ModVersion) *v1.ModVersion {
	if v == nil {
		return nil
	}
	rel := v1.ReleaseType_RELEASE_TYPE_RELEASE
	switch strings.ToLower(v.ReleaseType) {
	case "beta", "2":
		rel = v1.ReleaseType_RELEASE_TYPE_BETA
	case "alpha", "3":
		rel = v1.ReleaseType_RELEASE_TYPE_ALPHA
	}
	var ts *timestamppb.Timestamp
	if v.FileDate != "" {
		if t, err := time.Parse(time.RFC3339, v.FileDate); err == nil {
			ts = timestamppb.New(t)
		}
	}
	return &v1.ModVersion{
		Indexer:       idx,
		VersionId:     v.VersionID,
		DisplayName:   v.DisplayName,
		VersionNumber: v.VersionNum,
		ReleaseType:   rel,
		FileDate:      ts,
		Downloads:     int32(v.Downloads),
		DownloadUrl:   v.DownloadURL,
		FileName:      v.FileName,
		Hash:          v.Hash,
		HashAlgo:      v.HashAlgo,
		GameVersions:  v.GameVersions,
		Loaders:       v.Loaders,
		Dependencies:  v.Dependencies,
	}
}
