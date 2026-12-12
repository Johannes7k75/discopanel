package services

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/discohaus/discopanel/internal/metrics"
	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/files"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	"github.com/discohaus/discopanel/pkg/packwiz"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	utils "github.com/discohaus/discopanel/pkg/utils"
)

const maxInstallPlanItems = 50

type catalogOpener func(provider v1.ModProvider) (indexers.ModCatalog, string, error)

// ResolveModInstallPlan resolves selected mods and transitive required dependencies before installation.
func (s *ModService) ResolveModInstallPlan(ctx context.Context, req *connect.Request[v1.ResolveModInstallPlanRequest]) (*connect.Response[v1.ResolveModInstallPlanResponse], error) {
	msg := req.Msg
	if len(msg.Selections) == 0 {
		return connect.NewResponse(&v1.ResolveModInstallPlanResponse{}), nil
	}

	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support catalog mods"))
	}

	var gameVersions []string
	if gv := strings.TrimSpace(msg.GameVersion); gv != "" {
		gameVersions = []string{gv}
	} else if info.mcVersion != "" {
		gameVersions = []string{info.mcVersion}
	}

	var loaders []string
	if l := strings.TrimSpace(msg.ModLoader); l != "" {
		loaders = expandLoaderFacets(l)
	} else {
		loaders = info.loaders
	}

	installedByProject, installedModIDs := loadInstalledCatalogMaps(server.Id, info.modsDir)
	opener := func(provider v1.ModProvider) (indexers.ModCatalog, string, error) {
		return s.openModCatalog(ctx, server, provider)
	}

	items, warnings, err := resolveInstallPlan(ctx, opener, msg.Selections, gameVersions, loaders, installedByProject, installedModIDs)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&v1.ResolveModInstallPlanResponse{
		Items:    items,
		Warnings: warnings,
	}), nil
}

func resolveInstallPlan(
	ctx context.Context,
	opener catalogOpener,
	selections []*v1.ModSelection,
	gameVersions []string,
	loaders []string,
	installedByProject map[string]installedIndexRef,
	installedModIDs map[string]bool,
) ([]*v1.ResolvedModInstall, []string, error) {
	type queueItem struct {
		provider   v1.ModProvider
		projectID  string
		versionID  string
		isDep      bool
		requiredBy string
	}

	catalogs := make(map[v1.ModProvider]indexers.ModCatalog)
	provNames := make(map[v1.ModProvider]string)
	getCatalog := func(p v1.ModProvider) (indexers.ModCatalog, string, error) {
		if p == v1.ModProvider_MOD_PROVIDER_UNSPECIFIED {
			p = v1.ModProvider_MOD_PROVIDER_MODRINTH
		}
		if c, ok := catalogs[p]; ok {
			return c, provNames[p], nil
		}
		c, name, err := opener(p)
		if err != nil {
			return nil, "", err
		}
		catalogs[p] = c
		provNames[p] = name
		return c, name, nil
	}

	// Track explicit selections up front so a dependency on an already-selected mod never duplicates it.
	explicitKeys := make(map[string]bool, len(selections))
	queue := make([]queueItem, 0, len(selections))
	for _, sel := range selections {
		if sel == nil || sel.ProjectId == "" {
			continue
		}
		p := sel.Provider
		if p == v1.ModProvider_MOD_PROVIDER_UNSPECIFIED {
			p = v1.ModProvider_MOD_PROVIDER_MODRINTH
		}
		_, provName, err := getCatalog(p)
		if err != nil {
			return nil, nil, err
		}
		key := provName + ":" + sel.ProjectId
		if explicitKeys[key] {
			continue
		}
		explicitKeys[key] = true
		queue = append(queue, queueItem{
			provider:  p,
			projectID: sel.ProjectId,
			versionID: sel.VersionId,
			isDep:     false,
		})
	}

	itemsByKey := make(map[string]*v1.ResolvedModInstall)
	order := make([]string, 0, len(queue))
	var warnings []string

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		catalog, provName, err := getCatalog(cur.provider)
		if err != nil {
			return nil, nil, err
		}
		key := provName + ":" + cur.projectID

		if existing := itemsByKey[key]; existing != nil {
			if cur.isDep && existing.IsDependency && cur.requiredBy != "" && !slices.Contains(existing.RequiredBy, cur.requiredBy) {
				existing.RequiredBy = append(existing.RequiredBy, cur.requiredBy)
			}
			continue
		}

		// Dependencies already present on disk (indexed or matching jar mod_id) are skipped.
		if cur.isDep {
			if _, ok := installedByProject[key]; ok {
				continue
			}
		}

		if len(order) >= maxInstallPlanItems {
			warnings = append(warnings, fmt.Sprintf("Dependency resolution capped at %d mods; remaining dependencies skipped.", maxInstallPlanItems))
			break
		}

		proj, err := catalog.GetMod(ctx, cur.projectID)
		if err != nil {
			if cur.isDep {
				warnings = append(warnings, fmt.Sprintf("Could not resolve dependency %s (required by %s): %v", cur.projectID, cur.requiredBy, err))
				continue
			}
			return nil, nil, mapIndexerError(err, fmt.Sprintf("failed to inspect mod %s", cur.projectID))
		}

		if cur.isDep && proj.Slug != "" {
			lowerSlug := strings.ToLower(proj.Slug)
			foldedSlug := strings.ReplaceAll(lowerSlug, "-", "_")
			if installedModIDs[lowerSlug] || installedModIDs[foldedSlug] {
				continue
			}
		}

		ver, err := resolveCompatibleVersion(ctx, catalog, cur.projectID, cur.versionID, cur.isDep, gameVersions, loaders)
		if err != nil || ver == nil {
			if cur.isDep {
				warnings = append(warnings, fmt.Sprintf("No compatible version found for dependency %s (required by %s).", proj.Name, cur.requiredBy))
				continue
			}
			if err != nil {
				return nil, nil, mapIndexerError(err, fmt.Sprintf("failed to resolve version for %s", proj.Name))
			}
			return nil, nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("no compatible version found for %s", proj.Name))
		}

		isClientOnly := proj.IsClientOnly || ver.IsClientOnly ||
			provisioner.IsKnownClientMod(proj.Slug) || provisioner.IsKnownClientMod(ver.FileName)
		if isClientOnly {
			warnings = append(warnings, fmt.Sprintf("%s is marked client-only and may crash or be unused on a dedicated server.", proj.Name))
		}

		item := &v1.ResolvedModInstall{
			Provider:      cur.provider,
			ProjectId:     proj.ID,
			Slug:          proj.Slug,
			Name:          proj.Name,
			IconUrl:       proj.IconURL,
			WebsiteUrl:    proj.WebsiteURL,
			VersionId:     ver.ID,
			VersionNumber: ver.VersionNumber,
			VersionName:   ver.Name,
			ReleaseType:   releaseTypeToProto(ver.ReleaseType),
			FileName:      ver.FileName,
			FileSize:      ver.FileSize,
			IsDependency:  cur.isDep,
			IsClientOnly:  isClientOnly,
		}
		if cur.isDep && cur.requiredBy != "" {
			item.RequiredBy = []string{cur.requiredBy}
		}
		if ref, ok := installedByProject[key]; ok {
			item.ReplacesModId = ref.modID
			item.ReplacesFileName = ref.entry.Filename
			verNum := ref.entry.VersionNumber
			if verNum == "" {
				verNum = ref.jarVersion
			}
			item.ReplacesVersion = verNum
		}

		itemsByKey[key] = item
		order = append(order, key)

		for _, dep := range ver.Dependencies {
			if !dep.Required || dep.ProjectID == "" {
				continue
			}
			depKey := provName + ":" + dep.ProjectID
			if explicitKeys[depKey] {
				continue
			}
			if existing := itemsByKey[depKey]; existing != nil {
				if existing.IsDependency && !slices.Contains(existing.RequiredBy, proj.Name) {
					existing.RequiredBy = append(existing.RequiredBy, proj.Name)
				}
				continue
			}
			queue = append(queue, queueItem{
				provider:   cur.provider,
				projectID:  dep.ProjectID,
				versionID:  dep.VersionID,
				isDep:      true,
				requiredBy: proj.Name,
			})
		}
	}

	items := make([]*v1.ResolvedModInstall, 0, len(order))
	for _, key := range order {
		items = append(items, itemsByKey[key])
	}
	return items, utils.DeduplicateStrings(warnings), nil
}

func resolveCompatibleVersion(
	ctx context.Context,
	catalog indexers.ModCatalog,
	projectID, pinnedVersionID string,
	isDep bool,
	gameVersions, loaders []string,
) (*indexers.ModVersion, error) {
	if pinnedVersionID != "" {
		// Explicit user picks always win (e.g. when user enabled "Show all MC versions & loaders").
		if !isDep {
			return catalog.GetModVersion(ctx, projectID, pinnedVersionID)
		}
		// Dependency version hints prefer a server-compatible version first.
		versions, verr := catalog.GetModVersions(ctx, projectID, gameVersions, loaders)
		if verr == nil {
			for i := range versions {
				if versions[i].ID == pinnedVersionID {
					return &versions[i], nil
				}
			}
			if len(versions) > 0 {
				return pickBestVersion(versions), nil
			}
		}
		return catalog.GetModVersion(ctx, projectID, pinnedVersionID)
	}

	versions, err := catalog.GetModVersions(ctx, projectID, gameVersions, loaders)
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, nil
	}
	return pickBestVersion(versions), nil
}

// Picks newest compatible version preferring release -> beta -> alpha.
func pickBestVersion(versions []indexers.ModVersion) *indexers.ModVersion {
	for _, channel := range []string{"release", "beta", "alpha"} {
		for i := range versions {
			rt := strings.ToLower(versions[i].ReleaseType)
			if rt == "" {
				rt = "release"
			}
			if rt == channel {
				return &versions[i]
			}
		}
	}
	if len(versions) > 0 {
		return &versions[0]
	}
	return nil
}

// InstallCatalogMod downloads and installs a specific catalog mod version and writes .index metadata.
func (s *ModService) InstallCatalogMod(ctx context.Context, req *connect.Request[v1.InstallCatalogModRequest]) (*connect.Response[v1.InstallCatalogModResponse], error) {
	msg := req.Msg
	if msg.ProjectId == "" || msg.VersionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("project_id and version_id are required"))
	}

	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support catalog mods"))
	}

	catalog, provName, err := s.openModCatalog(ctx, server, msg.Provider)
	if err != nil {
		return nil, err
	}

	return s.installCatalogVersion(ctx, server, info.modsDir, catalog, provName, msg.ProjectId, msg.VersionId, msg.ReplaceModId)
}

func (s *ModService) installCatalogVersion(
	ctx context.Context,
	server *v1.Server,
	modsDir string,
	catalog indexers.ModCatalog,
	provName string,
	projectID string,
	versionID string,
	replaceModID string,
) (*connect.Response[v1.InstallCatalogModResponse], error) {
	proj, err := catalog.GetMod(ctx, projectID)
	if err != nil {
		return nil, mapIndexerError(err, "failed to fetch mod project")
	}
	ver, err := catalog.GetModVersion(ctx, projectID, versionID)
	if err != nil {
		return nil, mapIndexerError(err, "failed to fetch mod version")
	}

	fileName := filepath.Base(strings.TrimSpace(ver.FileName))
	if fileName == "" || fileName == "." || !minecraft.IsValidModFile(fileName, server.ModLoader) {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("invalid mod file name %q for loader", ver.FileName))
	}

	dlURL, err := catalog.ResolveModDownloadURL(ctx, projectID, ver)
	if err != nil {
		return nil, mapIndexerError(err, "failed to resolve mod download URL")
	}

	// Determine whether this install replaces an existing mod (preserving enabled/disabled state and pin).
	wasEnabled := true
	oldFileName := ""
	oldIndexPath := ""
	oldPin := false

	if replaceModID != "" {
		_, fname, enabled, _, ok := findModFile(server.Id, modsDir, server.ModLoader, replaceModID)
		if !ok {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("target mod to replace was not found"))
		}
		wasEnabled = enabled
		oldFileName = fname
		if existing, err := packwiz.FindByFilename(modsDir, fname); err == nil && existing != nil {
			oldIndexPath = existing.FilePath
			oldPin = existing.Pin
		}
	} else if existing, err := packwiz.FindByProject(modsDir, provName, projectID); err == nil && existing != nil {
		oldIndexPath = existing.FilePath
		oldPin = existing.Pin
		if _, fname, enabled, _, ok := findModFile(server.Id, modsDir, server.ModLoader, modEntryID(server.Id, existing.Filename)); ok {
			wasEnabled = enabled
			oldFileName = fname
		}
	}

	stage, err := os.MkdirTemp(s.config.Storage.TempDir, "mod-catalog-")
	if err != nil {
		s.log.Error("Failed to create staging dir: %v", err)
		return nil, connect.NewError(connect.CodeInternal, errors.New("failed to stage mod download"))
	}
	defer os.RemoveAll(stage)

	stagePath := filepath.Join(stage, fileName)
	if err := s.prov.DownloadFile(ctx, dlURL, stagePath, ver.HashAlgo, ver.HashValue); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, fmt.Errorf("failed to download %s: %w", fileName, err))
	}

	targetDir := modsDir
	if !wasEnabled {
		targetDir = modsDir + "_disabled"
	}
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("failed to create mods directory"))
	}

	destPath := filepath.Join(targetDir, fileName)
	if err := os.Rename(stagePath, destPath); err != nil {
		if err := files.CopyFile(stagePath, destPath); err != nil {
			s.log.Error("Failed to place downloaded mod %s: %v", fileName, err)
			return nil, connect.NewError(connect.CodeInternal, errors.New("failed to save downloaded mod"))
		}
		_ = os.Remove(stagePath)
	}

	// Remove superseded jar if its filename differs from the newly installed version.
	if oldFileName != "" && oldFileName != fileName {
		if err := os.Remove(filepath.Join(targetDir, oldFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("Failed to remove old mod jar %s: %v", oldFileName, err)
		}
		if err := s.store.DeleteMod(ctx, modEntryID(server.Id, oldFileName)); err != nil {
			s.log.Debug("Failed to delete old mod choice row for %s: %v", oldFileName, err)
		}
	}

	var superseded []string
	if wasEnabled {
		if err := os.Remove(filepath.Join(modsDir+"_disabled", fileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("Failed to remove disabled twin of %s: %v", fileName, err)
		}
		if err := s.store.DeleteMod(ctx, modEntryID(server.Id, fileName)); err != nil {
			s.log.Debug("Failed to clear mod choice row for %s: %v", fileName, err)
		}
		superseded, err = s.disableSupersededMods(ctx, server, modsDir, fileName, true)
		if err != nil {
			s.log.Error("Failed to disable superseded mods for %s: %v", fileName, err)
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("mod installed but %v", err))
		}
	}

	statInfo, err := os.Stat(destPath)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("failed to stat installed mod file"))
	}
	mod := modFromFile(server.Id, targetDir, fileName, wasEnabled, statInfo)
	if !wasEnabled {
		if err := s.store.SaveModChoice(ctx, mod); err != nil {
			s.log.Error("Failed to persist disabled choice for %s: %v", fileName, err)
		}
	}

	// Ensure download hash metadata is populated.
	hashFormat, hashValue := ver.HashAlgo, ver.HashValue
	if hashFormat == "" || hashValue == "" {
		if provName == packwiz.ProviderModrinth {
			hashFormat = "sha512"
		} else {
			hashFormat = "sha1"
		}
		if computed, herr := computeFileHash(destPath, hashFormat); herr == nil {
			hashValue = computed
		}
	}

	releaseChannel := strings.ToLower(ver.ReleaseType)
	if releaseChannel == "" {
		releaseChannel = "release"
	}

	entry := &packwiz.ModIndex{
		Filename:      fileName,
		Name:          proj.Name,
		Side:          derivePackwizSide(proj.ClientSide, proj.ServerSide),
		Pin:           oldPin,
		Slug:          proj.Slug,
		FilePath:      oldIndexPath,
		Loaders:       ver.Loaders,
		McVersions:    ver.GameVersions,
		ReleaseType:   releaseChannel,
		VersionNumber: ver.VersionNumber,
		Download: packwiz.DownloadInfo{
			Hash:       hashValue,
			HashFormat: hashFormat,
		},
	}

	switch provName {
	case packwiz.ProviderModrinth:
		entry.Download.Mode = "url"
		entry.Download.URL = dlURL
		entry.Update.Modrinth = &packwiz.ModrinthUpdate{
			ModID:   proj.ID,
			Version: ver.ID,
		}
	case packwiz.ProviderCurseForge:
		entry.Download.Mode = "metadata:curseforge"
		pid, _ := strconv.Atoi(proj.ID)
		fid, _ := strconv.Atoi(ver.ID)
		entry.Update.CurseForge = &packwiz.CurseForgeUpdate{
			ProjectID: pid,
			FileID:    fid,
		}
	}

	newIndexPath, err := packwiz.Write(modsDir, entry)
	if err != nil {
		s.log.Warn("Failed to write packwiz metadata for %s: %v", fileName, err)
	} else if oldIndexPath != "" && oldIndexPath != newIndexPath {
		_ = packwiz.DeleteFile(oldIndexPath)
	}

	mod.IndexMeta = packwizToProto(entry)
	if entry.Name != "" {
		mod.DisplayName = entry.Name
	}

	if oldFileName != "" {
		s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_UPDATE,
			metrics.Attrs{"file": fileName, "from": oldFileName, "provider": provName, "version": ver.VersionNumber},
			"updated mod %s (%s -> %s)", proj.Name, oldFileName, fileName)
	} else {
		s.rec.Record(ctx, server.Id, v1.ServerActionKind_SERVER_ACTION_KIND_MOD_INSTALL,
			metrics.Attrs{"file": fileName, "provider": provName, "project_id": proj.ID, "version": ver.VersionNumber},
			"installed mod %s (%s)", proj.Name, fileName)
	}

	return connect.NewResponse(&v1.InstallCatalogModResponse{
		Mod:              mod,
		Superseded:       superseded,
		ReplacedFileName: oldFileName,
	}), nil
}

func derivePackwizSide(clientSide, serverSide string) string {
	if strings.EqualFold(serverSide, "unsupported") {
		return "client"
	}
	if strings.EqualFold(clientSide, "unsupported") {
		return "server"
	}
	return "both"
}

func computeFileHash(path, algo string) (string, error) {
	var h hash.Hash
	switch strings.ToLower(algo) {
	case "sha512":
		h = sha512.New()
	case "sha1":
		h = sha1.New()
	case "md5":
		h = md5.New()
	default:
		return "", fmt.Errorf("unsupported hash algo %q", algo)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
