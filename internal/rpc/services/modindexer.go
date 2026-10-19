// Handlers for the mod indexer RPCs (search / versions / install from
// indexer / check updates / apply updates / ensure metadata / dismiss).

package services

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/discohaus/discopanel/internal/metrics"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/discohaus/discopanel/pkg/utils"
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

// loaderNameForServer maps a ModLoader enum onto the indexer's loader
// facet name. Empty string means "no preference" for the indexer.
func loaderNameForServer(loader v1.ModLoader) string {
	switch loader {
	case v1.ModLoader_MOD_LOADER_FORGE:
		return "forge"
	case v1.ModLoader_MOD_LOADER_FABRIC:
		return "fabric"
	case v1.ModLoader_MOD_LOADER_QUILT:
		return "quilt"
	case v1.ModLoader_MOD_LOADER_NEOFORGE:
		return "neoforge"
	}
	return ""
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
	results, total, err := idx.SearchMods(ctx, msg.Query, msg.GameVersion, msg.Loader, offset, pageSize)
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
	versions, err := idx.GetModVersions(ctx, msg.ProjectId, msg.GameVersion, msg.Loader)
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

// resolveModVersion prefers a provider's single-version capability and falls back to listing history.
func resolveModVersion(ctx context.Context, idx indexers.ModIndexer, projectID, versionID string) (*indexers.ModVersion, error) {
	if direct, ok := idx.(indexers.ModVersionGetter); ok {
		return direct.GetModVersion(ctx, projectID, versionID)
	}
	versions, err := idx.GetModVersions(ctx, projectID, "", "")
	if err != nil {
		return nil, err
	}
	for i := range versions {
		if versions[i].VersionID == versionID {
			return &versions[i], nil
		}
	}
	return nil, nil
}

func isStableRelease(release string) bool {
	switch strings.ToLower(strings.TrimSpace(release)) {
	case "release":
		return true
	default:
		return false
	}
}

// indexerPlatform maps a ModIndexer onto the platform name used in
// the .pw.toml format ("curseforge" / "modrinth"). indexers.ModIndexerName
// returns "fuego" for CurseForge, but the packwiz-style renderer and
// parser only understand "curseforge" — so we translate at the
// boundary that feeds the metadata file.
func indexerPlatform(idx v1.ModIndexer) string {
	switch idx {
	case v1.ModIndexer_MOD_INDEXER_CURSEFORGE:
		return "curseforge"
	case v1.ModIndexer_MOD_INDEXER_MODRINTH:
		return "modrinth"
	}
	return ""
}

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
	match, err := resolveModVersion(ctx, idx, msg.ProjectId, msg.VersionId)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	if match == nil {
		return nil, connect.NewError(connect.CodeNotFound, &indexerError{msg: "version not found"})
	}
	if msg.FileName != "" {
		match.FileName = msg.FileName
	}
	if match.DownloadURL == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, &indexerError{msg: "selected version has no download url"})
	}

	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-install-")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer os.RemoveAll(stage)
	jarPath := stage + "/" + match.FileName

	// Run the jar download and the project lookup in parallel. The
	// project lookup is needed only to derive the .pw.toml slug +
	// display name; failing it just falls back to the file name
	// slug. Doing the two concurrently keeps the install latency at
	// max(download, lookup) instead of download + lookup, which
	// matters for CurseForge where the project endpoint can be slow.
	type projectResult struct {
		slug        string
		displayName string
	}
	projectCh := make(chan projectResult, 1)
	go func() {
		project, perr := idx.GetMod(ctx, msg.ProjectId)
		if perr != nil || project == nil {
			projectCh <- projectResult{}
			return
		}
		projectCh <- projectResult{slug: project.Slug, displayName: project.Title}
	}()

	if err := s.downloadModJar(ctx, match.DownloadURL, match.Hash, match.HashAlgo, jarPath, match.FileName); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	project := <-projectCh

	origin := ModOrigin{
		Source:      sourceForPlatform(indexers.ModIndexerName(msg.Indexer)),
		Platform:    indexerPlatform(msg.Indexer),
		ProjectID:   msg.ProjectId,
		Slug:        project.slug,
		DisplayName: project.displayName,
		VersionID:   match.VersionID,
		Hash:        match.Hash,
		HashAlgo:    match.HashAlgo,
		URL:         match.DownloadURL,
		MCVersions:  match.GameVersions,
		Loaders:     match.Loaders,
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
			// Stale cache from a previous check no longer reflects a
			// real update: clear the cached advertisement so the
			// row stops showing the up arrow.
			if m.Update != nil && !msg.DryRun {
				s.writeModUpdate(server, m.FileName, m, nil)
			}
			continue
		}
		m.Update = update
		if !msg.DryRun {
			s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATE_AVAILABLE,
				metrics.Attrs{"file": m.FileName, "from": m.Version, "to": update.LatestVersion},
				"update available for %s: %s -> %s", m.FileName, m.Version, update.LatestVersion)
			// Stamp the advertisement onto the .pw.toml so the
			// "Update mod" button can download the new jar without
			// a second indexer round trip.
			s.writeModUpdate(server, m.FileName, m, update)
		}
		updates = append(updates, m)
	}
	return connect.NewResponse(&v1.CheckModUpdatesResponse{Mods: updates, CheckedAtMs: checkedAt.Seconds*1000 + int64(checkedAt.Nanos)/1e6}), nil
}

// checkOneModUpdate queries the appropriate indexer for a newer mod file.
// Returns (update, true, nil) when one is found. The server's MC version
// and loader are forwarded so the indexer only counts updates that
// actually target this server.
func (s *ModService) checkOneModUpdate(
	ctx context.Context,
	server *v1.Server,
	m *v1.Mod,
	mr indexers.ModIndexer,
	mrOK bool,
	cf indexers.ModIndexer,
) (*v1.ModUpdate, bool, error) {
	mc := server.GetMcVersion()
	loader := loaderNameForServer(server.GetModLoader())
	switch m.ModSource {
	case v1.ModSource_MOD_SOURCE_MODRINTH:
		if !mrOK {
			return nil, false, nil
		}
		return s.checkModrinthUpdate(ctx, mr, m, mc, loader)
	case v1.ModSource_MOD_SOURCE_CURSEFORGE:
		if cf == nil {
			return nil, false, nil
		}
		return s.checkCurseForgeUpdate(ctx, cf, m, mc, loader)
	}
	return nil, false, nil
}

func (s *ModService) checkModrinthUpdate(
	ctx context.Context,
	idx indexers.ModIndexer,
	m *v1.Mod,
	mcVersion, loader string,
) (*v1.ModUpdate, bool, error) {
	algo := "sha1"
	if m.SourceHashAlgo == "sha512" {
		algo = "sha512"
	}
	if m.SourceHash == "" {
		return nil, false, nil
	}
	latest, err := idx.LatestVersionForHash(ctx, m.SourceHash, algo, mcVersion, loader)
	if err != nil {
		return nil, false, err
	}
	if latest == nil {
		return nil, false, nil
	}
	// Authoritative "already up to date" check: the version id is
	// unique per release on both platforms, so an id match is
	// enough. The hash comparison below stays as a fast path /
	// guard for the rare case where the same file is re-uploaded
	// under a new version id.
	if m.SourceVersionId != "" && latest.VersionID == m.SourceVersionId {
		return nil, false, nil
	}
	if latest.Hash == m.SourceHash {
		return nil, false, nil
	}
	// Modrinth already filters to version_types=release on the wire, but
	// a stray beta/alpha slip-through must not be advertised.
	if latest.ReleaseType != "" && latest.ReleaseType != "release" {
		return nil, false, nil
	}
	return &v1.ModUpdate{
		FileName:          m.FileName,
		LatestVersion:     latest.VersionNum,
		LatestVersionId:   latest.VersionID,
		LatestFileName:    latest.FileName,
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
	mcVersion, loader string,
) (*v1.ModUpdate, bool, error) {
	if m.SourceHash == "" {
		return nil, false, nil
	}
	latest, err := idx.LatestVersionForHash(ctx, m.SourceHash, "murmur2", mcVersion, loader)
	if err != nil {
		return nil, false, err
	}
	if latest == nil {
		return nil, false, nil
	}
	// Authoritative "already up to date" check: the CurseForge
	// version id is the file id, unique per upload. The hash
	// comparison is intentionally NOT used here — the latest entry
	// reports the file's sha1 (via BestHash) while m.SourceHash is
	// the murmur2 fingerprint we store, and they are never
	// equal-by-value even when the user is already on that build.
	if m.SourceVersionId != "" && latest.VersionID == m.SourceVersionId {
		return nil, false, nil
	}
	// CurseForge returns release type as a stringified int (1 release,
	// 2 beta, 3 alpha). We never advertise a beta or alpha as an
	// available update.
	if !isStableRelease(latest.ReleaseType) {
		return nil, false, nil
	}
	return &v1.ModUpdate{
		FileName:          m.FileName,
		LatestVersion:     latest.VersionNum,
		LatestVersionId:   latest.VersionID,
		LatestFileName:    latest.FileName,
		DownloadUrl:       latest.DownloadURL,
		LatestHash:        latest.Hash,
		LatestHashAlgo:    latest.HashAlgo,
		LatestDisplayName: latest.DisplayName,
	}, true, nil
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
		// Re-hydrate the cached update advertisement from the
		// .pw.toml. Without this every scanned mod has Update == nil
		// and the loop below immediately fails every requested file.
		adoptFromMetadata(server, m.FileName, m)
	}
	for _, m := range scanModDir(msg.ServerId, modsDir+"_disabled", server.ModLoader, false) {
		if !listed[m.FileName] {
			adoptFromMetadata(server, m.FileName, m)
			scanned = append(scanned, m)
		}
	}
	byName := make(map[string]*v1.Mod, len(scanned))
	for i := range scanned {
		byName[scanned[i].FileName] = scanned[i]
	}
	out := make([]*v1.Mod, 0, len(msg.FileNames))
	var failed []string
	for _, name := range msg.FileNames {
		m, ok := byName[name]
		if !ok {
			failed = append(failed, name)
			continue
		}
		if m.Update == nil {
			failed = append(failed, name)
			continue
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
// places it at the new version's file name. The previous jar (under
// the old file name) is removed so the mods folder holds exactly one
// copy. The .pw.toml is refreshed to point at the new version.
func (s *ModService) applyOneModUpdate(ctx context.Context, server *v1.Server, m *v1.Mod) error {
	upd := m.Update
	displayName := m.DisplayName
	if m.SourceSlug != "" {
		if metadata, err := provisioner.ReadModMetadata(server.DataPath, m.SourceSlug); err == nil && metadata != nil && metadata.DisplayName != "" {
			displayName = metadata.DisplayName
		}
	}
	if upd.DownloadUrl == "" {
		return &indexerError{msg: "no download url in update"}
	}
	newFileName := upd.LatestFileName
	if newFileName == "" {
		// Older .pw.toml files written before latest-file-name
		// landed in the schema don't carry the new jar's file name.
		// Fall back to the current file name so the upgrade still
		// applies, just without a rename.
		newFileName = m.FileName
	}
	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dest := stage + "/" + newFileName
	if err := s.prov.DownloadMod(ctx, upd.DownloadUrl, dest, upd.LatestHash, upd.LatestHashAlgo, newFileName); err != nil {
		return err
	}
	storedHash, storedHashAlgo := upd.LatestHash, upd.LatestHashAlgo
	if m.ModSource == v1.ModSource_MOD_SOURCE_CURSEFORGE {
		fp, err := utils.CFFingerprintFile(dest)
		if err != nil {
			return fmt.Errorf("compute CurseForge fingerprint for downloaded update: %w", err)
		}
		storedHash, storedHashAlgo = strconv.FormatUint(uint64(fp), 10), "murmur2"
	}
	modsDir := minecraft.GetModsPath(server.DataPath, server.ModLoader)
	targetDir := modsDir
	if !m.Enabled {
		targetDir += "_disabled"
	}
	modPath := filepath.Join(targetDir, newFileName)
	if err := os.Rename(dest, modPath); err != nil {
		// Cross-device move: copy + remove
		if copyErr := copyFileReplace(modPath, dest); copyErr != nil {
			return copyErr
		}
	}
	oldFileName := m.FileName
	oldID := m.Id
	if newFileName != oldFileName {
		for _, dir := range []string{modsDir, modsDir + "_disabled"} {
			oldPath := filepath.Join(dir, oldFileName)
			if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove replaced mod %s: %w", oldPath, err)
			}
		}
	}
	// Refresh origin / hash in the packwiz file. The project slug is
	// carried over from the mod row so the .pw.toml migrates to the
	// indexer's project name the first time an update is applied
	// through the bulk-update flow. The platform follows the mod's
	// existing source — not the update's hash algo, which is the
	// new version's hash (sha1 for CurseForge via BestHash) and
	// would otherwise re-flip a CurseForge mod to the modrinth
	// [update.modrinth] shape on every apply.
	origin := ModOrigin{
		Source:      m.ModSource,
		Platform:    platformFromSource(m.ModSource),
		Slug:        m.SourceSlug,
		DisplayName: displayName,
		ProjectID:   m.SourceProjectId,
		VersionID:   upd.LatestVersionId,
		Hash:        storedHash,
		HashAlgo:    storedHashAlgo,
		URL:         upd.DownloadUrl,
	}
	s.writeMetadata(server, newFileName, origin)
	info, err := os.Stat(modPath)
	if err != nil {
		return err
	}
	fresh := modFromFile(server.Id, targetDir, newFileName, m.Enabled, info)
	applyOriginToMod(fresh, origin)
	if fresh.Version == "" {
		fresh.Version = upd.LatestVersion
	}
	m.FileSize = fresh.FileSize
	m.UploadedAt = fresh.UploadedAt
	// Keep the project title from the existing metadata/mod row. The new
	// jar's filename is not a replacement for the project's friendly name.
	m.DisplayName = displayName
	m.ModId = fresh.ModId
	m.Enabled = fresh.Enabled
	// Drop the cached update advertisement: we just consumed it.
	m.FileName = newFileName
	m.Id = modEntryID(server.Id, newFileName)
	m.Version = upd.LatestVersion
	m.SourceVersionId = upd.LatestVersionId
	m.SourceHash = storedHash
	m.SourceHashAlgo = storedHashAlgo
	m.SourceUrl = upd.DownloadUrl
	m.Update = nil
	s.writeModUpdate(server, newFileName, m, nil)
	// The mod id is derived from the file name, so reset the row
	// keyed by the old id; a fresh row will appear on the next
	// ListMods when the new jar is scanned.
	if err := s.store.DeleteMod(ctx, oldID); err != nil {
		s.log.Debug("Could not clear old mod row %s: %v", oldID, err)
	}
	s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATED,
		metrics.Attrs{"file": newFileName, "from": oldFileName, "to": upd.LatestVersion},
		"updated %s to %s", oldFileName, upd.LatestVersion)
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
		Mod:            mod,
		Adopted:        adopted,
		Message:        adoptMessage(adopted, origin),
		MatchedIndexer: matched,
	}), nil
}

func adoptMessage(adopted bool, o ModOrigin) string {
	if !adopted {
		return "no matching project found on either indexer"
	}
	return "identified as " + o.Platform + " project " + o.ProjectID
}

// DismissModUpdate toggles the per-mod update ignore flag and stamps
// the new value onto the .pw.toml so the choice survives a reload.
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
	s.writeModUpdate(server, name, mod, mod.Update)
	return connect.NewResponse(&v1.DismissModUpdateResponse{Mod: mod}), nil
}

// ChangeModVersion swaps a mod on disk for a different version of the
// same project. The jar moves to the new version's file name, the
// old jar is parked in <mods>_disabled, and the .pw.toml is rewritten
// under the indexer's project slug.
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
	match, err := resolveModVersion(ctx, idx, msg.ProjectId, msg.VersionId)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	if match == nil {
		return nil, connect.NewError(connect.CodeNotFound, &indexerError{msg: "version not found"})
	}
	if match.FileName == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, &indexerError{msg: "selected version has no file name"})
	}
	if match.DownloadURL == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, &indexerError{msg: "selected version has no download url"})
	}
	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-version-")
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer os.RemoveAll(stage)
	// The new jar lives under the new version's file name so the
	// .pw.toml's `name` / `filename` fields and the file on disk
	// agree on the same version.
	dest := stage + "/" + match.FileName
	if err := s.prov.DownloadMod(ctx, match.DownloadURL, dest, match.Hash, match.HashAlgo, match.FileName); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, err)
	}
	// Resolve the project so the .pw.toml is keyed by the indexer's
	// project slug and the display name comes from the project title
	// (not the file name).
	var (
		projectSlug  string
		projectTitle string
	)
	if project, perr := idx.GetMod(ctx, msg.ProjectId); perr == nil && project != nil {
		projectSlug = project.Slug
		projectTitle = project.Title
	}
	origin := ModOrigin{
		Source:      sourceForPlatform(indexers.ModIndexerName(msg.Indexer)),
		Platform:    indexerPlatform(msg.Indexer),
		ProjectID:   msg.ProjectId,
		Slug:        projectSlug,
		DisplayName: projectTitle,
		VersionID:   match.VersionID,
		Hash:        match.Hash,
		HashAlgo:    match.HashAlgo,
		URL:         match.DownloadURL,
		MCVersions:  match.GameVersions,
		Loaders:     match.Loaders,
	}
	mod, _, err := s.placeModWithOrigin(ctx, server, dest, match.FileName, true, origin, metrics.Attrs{
		"file":   match.FileName,
		"from":   "version-change",
		"to":     match.VersionNum,
		"source": origin.Source.String(),
	})
	if err != nil {
		return nil, err
	}
	// Keep the old file until placement succeeds; then remove both enabled
	// and disabled copies so a version change cannot leave a stale duplicate.
	if msg.FileName != match.FileName {
		for _, dir := range []string{modsDir, modsDir + "_disabled"} {
			oldPath := filepath.Join(dir, msg.FileName)
			if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
				return nil, connect.NewError(connect.CodeInternal, err)
			}
		}
	}
	// The previous "X is available" advertisement is now stale: the
	// source version matches the latest we just installed.
	s.writeModUpdate(server, match.FileName, mod, nil)
	s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATED,
		metrics.Attrs{"file": match.FileName, "from": msg.FileName, "to": match.VersionNum, "kind": "manual"},
		"changed %s to %s", match.FileName, match.VersionNum)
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
	switch v.ReleaseType {
	case "beta":
		rel = v1.ReleaseType_RELEASE_TYPE_BETA
	case "alpha":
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
