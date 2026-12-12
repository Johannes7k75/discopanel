package services

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/discohaus/discopanel/pkg/hub"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/indexers/fuego"
	"github.com/discohaus/discopanel/pkg/indexers/modrinth"
	"github.com/discohaus/discopanel/pkg/minecraft"
	"github.com/discohaus/discopanel/pkg/packwiz"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	utils "github.com/discohaus/discopanel/pkg/utils"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const updateCheckConcurrency = 6

// CheckModUpdates scans non-pinned indexed mods for newer compatible upstream versions.
func (s *ModService) CheckModUpdates(ctx context.Context, req *connect.Request[v1.CheckModUpdatesRequest]) (*connect.Response[v1.CheckModUpdatesResponse], error) {
	msg := req.Msg
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support catalog mod updates"))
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

	mods := scanModDir(server.Id, info.modsDir, server.ModLoader, true)
	listed := make(map[string]bool, len(mods))
	for _, m := range mods {
		listed[m.FileName] = true
	}
	for _, m := range scanModDir(server.Id, info.modsDir+"_disabled", server.ModLoader, false) {
		if !listed[m.FileName] {
			mods = append(mods, m)
		}
	}

	entries, err := packwiz.LoadDir(info.modsDir)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to read packwiz index: %w", err))
	}
	byFile := packwiz.IndexByFilename(entries)

	type checkTarget struct {
		mod   *v1.Mod
		entry *packwiz.ModIndex
	}
	var targets []checkTarget
	var pinnedCount, unindexedCount int32

	for _, m := range mods {
		entry := byFile[m.FileName]
		if entry == nil || entry.Provider() == "" || entry.ProjectID() == "" {
			unindexedCount++
			continue
		}
		if entry.Pin {
			pinnedCount++
			continue
		}
		targets = append(targets, checkTarget{mod: m, entry: entry})
	}

	if len(targets) == 0 {
		return connect.NewResponse(&v1.CheckModUpdatesResponse{
			PinnedCount:    pinnedCount,
			UnindexedCount: unindexedCount,
		}), nil
	}

	mrCatalog := modrinth.NewIndexer(s.config.Server.UserAgent)
	var cfCatalog *fuego.FuegoIndexer
	if info.providersAvailable[packwiz.ProviderCurseForge] {
		cfCatalog = fuego.NewIndexer(info.cfAPIKey, s.config.Server.UserAgent)
	}

	type targetOutcome struct {
		candidate *v1.ModUpdateCandidate
		errMsg    string
	}
	outcomes := make([]targetOutcome, len(targets))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(updateCheckConcurrency)
	for i, target := range targets {
		g.Go(func() error {
			entry := target.entry
			prov := entry.Provider()
			var cat indexers.ModCatalog
			switch prov {
			case packwiz.ProviderModrinth:
				cat = mrCatalog
			case packwiz.ProviderCurseForge:
				if cfCatalog == nil {
					outcomes[i] = targetOutcome{errMsg: fmt.Sprintf("%s: CurseForge API key is required to check updates", target.mod.FileName)}
					return nil
				}
				cat = cfCatalog
			default:
				return nil
			}

			versions, err := cat.GetModVersions(gctx, entry.ProjectID(), gameVersions, loaders)
			if err != nil {
				outcomes[i] = targetOutcome{errMsg: fmt.Sprintf("%s: %v", entry.Name, err)}
				return nil
			}

			pick := pickUpdateCandidate(versions, entry.VersionID(), entry.ReleaseType, msg.IncludeUnstable)
			if pick == nil {
				return nil
			}

			changelog := pick.Changelog
			if prov == packwiz.ProviderCurseForge && changelog == "" && cfCatalog != nil {
				pid, _ := strconv.Atoi(entry.ProjectID())
				fid, _ := strconv.Atoi(pick.ID)
				if pid > 0 && fid > 0 {
					if cl, clErr := cfCatalog.Client().GetFileChangelog(gctx, pid, fid); clErr == nil {
						changelog = cl
					}
				}
			}

			displayName := entry.Name
			if displayName == "" {
				displayName = target.mod.DisplayName
			}
			curVer := entry.VersionNumber
			if curVer == "" {
				curVer = target.mod.Version
			}

			cand := &v1.ModUpdateCandidate{
				ModId:                target.mod.Id,
				FileName:             target.mod.FileName,
				DisplayName:          displayName,
				Provider:             providerToProto(prov),
				ProjectId:            entry.ProjectID(),
				Slug:                 entry.Slug,
				WebsiteUrl:           entry.WebsiteURL(),
				CurrentVersionId:     entry.VersionID(),
				CurrentVersionNumber: curVer,
				CurrentReleaseType:   releaseTypeToProto(entry.ReleaseType),
				TargetVersionId:      pick.ID,
				TargetVersionNumber:  pick.VersionNumber,
				TargetVersionName:    pick.Name,
				TargetReleaseType:    releaseTypeToProto(pick.ReleaseType),
				TargetFileName:       pick.FileName,
				TargetFileSize:       pick.FileSize,
				Changelog:            changelog,
				Enabled:              target.mod.Enabled,
			}
			if !pick.FileDate.IsZero() {
				cand.TargetFileDate = timestamppb.New(pick.FileDate)
			}
			outcomes[i] = targetOutcome{candidate: cand}
			return nil
		})
	}
	_ = g.Wait()

	var updates []*v1.ModUpdateCandidate
	var errMsgs []string
	for _, out := range outcomes {
		if out.candidate != nil {
			updates = append(updates, out.candidate)
		}
		if out.errMsg != "" {
			errMsgs = append(errMsgs, out.errMsg)
		}
	}
	sort.Slice(updates, func(i, j int) bool {
		return strings.ToLower(updates[i].DisplayName) < strings.ToLower(updates[j].DisplayName)
	})

	return connect.NewResponse(&v1.CheckModUpdatesResponse{
		Updates:        updates,
		CheckedCount:   int32(len(targets)),
		PinnedCount:    pinnedCount,
		UnindexedCount: unindexedCount,
		Errors:         errMsgs,
	}), nil
}

// pickUpdateCandidate picks the newest compatible version newer than installedVersionID while
// respecting the current release channel unless includeUnstable is true.
// Assumes versions are ordered newest-first.
func pickUpdateCandidate(versions []indexers.ModVersion, installedVersionID, installedReleaseType string, includeUnstable bool) *indexers.ModVersion {
	if len(versions) == 0 {
		return nil
	}

	allowed := map[string]bool{"release": true}
	if includeUnstable {
		allowed["beta"] = true
		allowed["alpha"] = true
	} else {
		switch strings.ToLower(strings.TrimSpace(installedReleaseType)) {
		case "alpha":
			allowed["beta"] = true
			allowed["alpha"] = true
		case "beta":
			allowed["beta"] = true
		}
	}

	var installed *indexers.ModVersion
	for i := range versions {
		if versions[i].ID == installedVersionID {
			installed = &versions[i]
			break
		}
	}

	for i := range versions {
		v := &versions[i]
		if v.ID == installedVersionID {
			continue
		}
		rt := strings.ToLower(strings.TrimSpace(v.ReleaseType))
		if rt == "" {
			rt = "release"
		}
		if !allowed[rt] {
			continue
		}
		if installed != nil && !installed.FileDate.IsZero() && !v.FileDate.IsZero() {
			if !v.FileDate.After(installed.FileDate) {
				continue
			}
		}
		return v
	}
	return nil
}

// IdentifyMods hashes unindexed jars to backfill Packwiz .index/*.pw.toml metadata from Modrinth and CurseForge.
func (s *ModService) IdentifyMods(ctx context.Context, req *connect.Request[v1.IdentifyModsRequest]) (*connect.Response[v1.IdentifyModsResponse], error) {
	server, err := getServer(ctx, s.store, req.Msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support mod identification"))
	}

	mods := scanModDir(server.Id, info.modsDir, server.ModLoader, true)
	listed := make(map[string]bool, len(mods))
	for _, m := range mods {
		listed[m.FileName] = true
	}
	for _, m := range scanModDir(server.Id, info.modsDir+"_disabled", server.ModLoader, false) {
		if !listed[m.FileName] {
			mods = append(mods, m)
		}
	}

	existingEntries, err := packwiz.LoadDir(info.modsDir)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to read packwiz index: %w", err))
	}
	indexed := packwiz.IndexByFilename(existingEntries)

	type jarCandidate struct {
		mod         *v1.Mod
		path        string
		sha512      string
		fingerprint uint32
	}
	var pending []jarCandidate
	for _, m := range mods {
		if indexed[m.FileName] != nil {
			continue
		}
		dir := info.modsDir
		if !m.Enabled {
			dir = info.modsDir + "_disabled"
		}
		fullPath := filepath.Join(dir, m.FileName)
		sum, herr := computeFileHash(fullPath, "sha512")
		if herr != nil {
			continue
		}
		fp, _ := utils.CFFingerprintFile(fullPath)
		pending = append(pending, jarCandidate{
			mod:         m,
			path:        fullPath,
			sha512:      strings.ToLower(sum),
			fingerprint: fp,
		})
	}

	if len(pending) == 0 {
		return connect.NewResponse(&v1.IdentifyModsResponse{}), nil
	}

	identified := make([]*v1.Mod, 0, len(pending))
	matched := make(map[string]bool, len(pending))

	// Step 1: Bulk lookup on Modrinth by SHA-512.
	hashes := make([]string, 0, len(pending))
	for _, p := range pending {
		hashes = append(hashes, p.sha512)
	}
	mrClient := modrinth.NewClient(s.config.Server.UserAgent)
	if versionByHash, err := mrClient.GetVersionsByHashes(ctx, hashes, "sha512"); err == nil && len(versionByHash) > 0 {
		projIDSet := make(map[string]bool)
		var projIDs []string
		for _, v := range versionByHash {
			if v.ProjectID != "" && !projIDSet[v.ProjectID] {
				projIDSet[v.ProjectID] = true
				projIDs = append(projIDs, v.ProjectID)
			}
		}
		projByID := make(map[string]modrinth.ProjectDetails, len(projIDs))
		if projects, perr := mrClient.GetProjects(ctx, projIDs); perr == nil {
			for i := range projects {
				projByID[projects[i].ID] = projects[i]
			}
		}

		for _, cand := range pending {
			ver, ok := versionByHash[cand.sha512]
			if !ok {
				continue
			}
			proj, hasProj := projByID[ver.ProjectID]
			slug := proj.Slug
			name := proj.Title
			if !hasProj || name == "" {
				name = cand.mod.DisplayName
			}

			dlURL := ""
			hashFmt, hashVal := "sha512", cand.sha512
			for i := range ver.Files {
				if ver.Files[i].Primary || dlURL == "" {
					dlURL = ver.Files[i].URL
					if ver.Files[i].Hashes.SHA512 != "" {
						hashFmt = "sha512"
						hashVal = ver.Files[i].Hashes.SHA512
					}
					if ver.Files[i].Primary {
						break
					}
				}
			}

			rt := strings.ToLower(ver.VersionType)
			if rt == "" {
				rt = "release"
			}
			entry := &packwiz.ModIndex{
				Filename:      cand.mod.FileName,
				Name:          name,
				Side:          derivePackwizSide(proj.ClientSide, proj.ServerSide),
				Slug:          slug,
				Loaders:       ver.Loaders,
				McVersions:    ver.GameVersions,
				ReleaseType:   rt,
				VersionNumber: ver.VersionNumber,
				Download: packwiz.DownloadInfo{
					Hash:       hashVal,
					HashFormat: hashFmt,
					Mode:       "url",
					URL:        dlURL,
				},
				Update: packwiz.UpdateInfo{
					Modrinth: &packwiz.ModrinthUpdate{
						ModID:   ver.ProjectID,
						Version: ver.ID,
					},
				},
			}
			if _, werr := packwiz.Write(info.modsDir, entry); werr == nil {
				matched[cand.mod.FileName] = true
				cand.mod.IndexMeta = packwizToProto(entry)
				if entry.Name != "" {
					cand.mod.DisplayName = entry.Name
				}
				identified = append(identified, cand.mod)
			}
		}
	} else if err != nil {
		s.log.Debug("Modrinth hash identification failed: %v", err)
	}

	// Step 2: Bulk lookup remaining unmatched jars on CurseForge by Murmur2 fingerprint.
	if info.cfAPIKey != "" || hub.IndexEnabled() {
		var prints []uint32
		byPrint := make(map[uint32][]jarCandidate)
		for _, cand := range pending {
			if matched[cand.mod.FileName] || cand.fingerprint == 0 {
				continue
			}
			if _, seen := byPrint[cand.fingerprint]; !seen {
				prints = append(prints, cand.fingerprint)
			}
			byPrint[cand.fingerprint] = append(byPrint[cand.fingerprint], cand)
		}
		if len(prints) > 0 {
			cfClient := fuego.NewClient(info.cfAPIKey, s.config.Server.UserAgent)
			if matches, err := cfClient.GetFingerprintMatches(ctx, prints); err == nil && len(matches) > 0 {
				cfIDSet := make(map[int]bool)
				var cfIDs []int
				for _, m := range matches {
					if m.File.ModID > 0 && !cfIDSet[m.File.ModID] {
						cfIDSet[m.File.ModID] = true
						cfIDs = append(cfIDs, m.File.ModID)
					}
				}
				cfModByID := make(map[int]fuego.Modpack, len(cfIDs))
				if cfMods, merr := cfClient.GetModsByIDs(ctx, cfIDs); merr == nil {
					for i := range cfMods {
						cfModByID[cfMods[i].ID] = cfMods[i]
					}
				}

				for _, m := range matches {
					fp := uint32(m.File.FileFingerprint)
					cands := byPrint[fp]
					if len(cands) == 0 {
						continue
					}
					cfProj, hasProj := cfModByID[m.File.ModID]
					name := cfProj.Name
					slug := cfProj.Slug
					rt := "release"
					switch m.File.ReleaseType {
					case 2:
						rt = "beta"
					case 3:
						rt = "alpha"
					}
					hashFmt, hashVal := m.File.BestHash()
					if hashFmt == "" {
						hashFmt = "murmur2"
						hashVal = strconv.FormatUint(uint64(fp), 10)
					}
					verNum := m.File.DisplayName
					if verNum == "" {
						verNum = m.File.FileName
					}
					for _, cand := range cands {
						if matched[cand.mod.FileName] {
							continue
						}
						entryName := name
						if !hasProj || entryName == "" {
							entryName = cand.mod.DisplayName
						}
						var loaders, mcVersions []string
						for _, tag := range m.File.GameVersions {
							lower := strings.ToLower(strings.TrimSpace(tag))
							switch lower {
							case "forge", "fabric", "quilt", "neoforge":
								loaders = append(loaders, lower)
							default:
								if minecraft.IsReleaseVersion(tag) || (len(tag) > 0 && tag[0] >= '0' && tag[0] <= '9') {
									mcVersions = append(mcVersions, tag)
								}
							}
						}
						entry := &packwiz.ModIndex{
							Filename:      cand.mod.FileName,
							Name:          entryName,
							Side:          "both",
							Slug:          slug,
							Loaders:       utils.DeduplicateStrings(loaders),
							McVersions:    utils.DeduplicateStrings(mcVersions),
							ReleaseType:   rt,
							VersionNumber: verNum,
							Download: packwiz.DownloadInfo{
								Hash:       hashVal,
								HashFormat: hashFmt,
								Mode:       "metadata:curseforge",
							},
							Update: packwiz.UpdateInfo{
								CurseForge: &packwiz.CurseForgeUpdate{
									ProjectID: m.File.ModID,
									FileID:    m.File.ID,
								},
							},
						}
						if _, werr := packwiz.Write(info.modsDir, entry); werr == nil {
							matched[cand.mod.FileName] = true
							cand.mod.IndexMeta = packwizToProto(entry)
							if entry.Name != "" {
								cand.mod.DisplayName = entry.Name
							}
							identified = append(identified, cand.mod)
						}
					}
				}
			} else if err != nil {
				s.log.Debug("CurseForge fingerprint identification failed: %v", err)
			}
		}
	}

	return connect.NewResponse(&v1.IdentifyModsResponse{
		IdentifiedCount: int32(len(identified)),
		UnmatchedCount:  int32(len(pending) - len(identified)),
		IdentifiedMods:  identified,
	}), nil
}

// IdentifyMod performs a read-only hash lookup on Modrinth and CurseForge for a single installed mod.
func (s *ModService) IdentifyMod(ctx context.Context, req *connect.Request[v1.IdentifyModRequest]) (*connect.Response[v1.IdentifyModResponse], error) {
	msg := req.Msg
	if msg.ModId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("mod_id is required"))
	}
	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support mod identification"))
	}

	dir, fileName, _, _, found := findModFile(server.Id, info.modsDir, server.ModLoader, msg.ModId)
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("mod not found"))
	}
	fullPath := filepath.Join(dir, fileName)

	var matches []*v1.IdentifiedModMatch

	if sha512Sum, herr := computeFileHash(fullPath, "sha512"); herr == nil && sha512Sum != "" {
		lowerHash := strings.ToLower(sha512Sum)
		mrClient := modrinth.NewClient(s.config.Server.UserAgent)
		if versionByHash, err := mrClient.GetVersionsByHashes(ctx, []string{lowerHash}, "sha512"); err == nil {
			if ver, ok := versionByHash[lowerHash]; ok {
				match := &v1.IdentifiedModMatch{
					Provider:      v1.ModProvider_MOD_PROVIDER_MODRINTH,
					ProjectId:     ver.ProjectID,
					VersionId:     ver.ID,
					Name:          fileName,
					VersionNumber: ver.VersionNumber,
					VersionName:   ver.Name,
					ReleaseType:   releaseTypeToProto(ver.VersionType),
				}
				for i := range ver.Files {
					if ver.Files[i].Primary || match.FileName == "" {
						match.FileName = ver.Files[i].Filename
						if ver.Files[i].Primary {
							break
						}
					}
				}
				if proj, perr := mrClient.GetModpack(ctx, ver.ProjectID); perr == nil && proj != nil {
					match.Slug = proj.Slug
					if proj.Title != "" {
						match.Name = proj.Title
					}
					match.IconUrl = proj.IconURL
					if proj.Slug != "" {
						match.WebsiteUrl = fmt.Sprintf("https://modrinth.com/mod/%s", proj.Slug)
					}
				}
				matches = append(matches, match)
			}
		} else {
			s.log.Debug("Modrinth single-mod hash identification failed: %v", err)
		}
	}

	if info.cfAPIKey != "" || hub.IndexEnabled() {
		if fp, ferr := utils.CFFingerprintFile(fullPath); ferr == nil && fp != 0 {
			cfClient := fuego.NewClient(info.cfAPIKey, s.config.Server.UserAgent)
			if fpMatches, err := cfClient.GetFingerprintMatches(ctx, []uint32{fp}); err == nil && len(fpMatches) > 0 {
				var cfIDs []int
				cfSeen := make(map[int]bool)
				for _, m := range fpMatches {
					if m.File.ModID > 0 && !cfSeen[m.File.ModID] {
						cfSeen[m.File.ModID] = true
						cfIDs = append(cfIDs, m.File.ModID)
					}
				}
				cfModByID := make(map[int]fuego.Modpack, len(cfIDs))
				if len(cfIDs) > 0 {
					if cfMods, merr := cfClient.GetModsByIDs(ctx, cfIDs); merr == nil {
						for i := range cfMods {
							cfModByID[cfMods[i].ID] = cfMods[i]
						}
					}
				}
				for _, m := range fpMatches {
					if uint32(m.File.FileFingerprint) != fp {
						continue
					}
					rt := v1.ReleaseType_RELEASE_TYPE_RELEASE
					switch m.File.ReleaseType {
					case 2:
						rt = v1.ReleaseType_RELEASE_TYPE_BETA
					case 3:
						rt = v1.ReleaseType_RELEASE_TYPE_ALPHA
					}
					verNum := m.File.DisplayName
					if verNum == "" {
						verNum = m.File.FileName
					}
					match := &v1.IdentifiedModMatch{
						Provider:      v1.ModProvider_MOD_PROVIDER_CURSEFORGE,
						ProjectId:     strconv.Itoa(m.File.ModID),
						VersionId:     strconv.Itoa(m.File.ID),
						Name:          m.File.FileName,
						VersionNumber: verNum,
						VersionName:   m.File.DisplayName,
						ReleaseType:   rt,
						FileName:      m.File.FileName,
					}
					if proj, ok := cfModByID[m.File.ModID]; ok {
						match.Slug = proj.Slug
						if proj.Name != "" {
							match.Name = proj.Name
						}
						match.IconUrl = proj.Logo.ThumbnailURL
						if match.IconUrl == "" {
							match.IconUrl = proj.Logo.URL
						}
						if len(proj.Authors) > 0 {
							match.Author = proj.Authors[0].Name
						}
						match.WebsiteUrl = proj.Links.WebsiteURL
					}
					matches = append(matches, match)
				}
			} else if err != nil {
				s.log.Debug("CurseForge single-mod fingerprint lookup failed: %v", err)
			}
		}
	}

	return connect.NewResponse(&v1.IdentifyModResponse{
		Matches: matches,
	}), nil
}

// LinkMod binds an existing mod jar on disk to a Modrinth or CurseForge project in .index.
func (s *ModService) LinkMod(ctx context.Context, req *connect.Request[v1.LinkModRequest]) (*connect.Response[v1.LinkModResponse], error) {
	msg := req.Msg
	if msg.ModId == "" || msg.ProjectId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("mod_id and project_id are required"))
	}
	if msg.Provider == v1.ModProvider_MOD_PROVIDER_UNSPECIFIED {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("provider is required"))
	}

	server, err := getServer(ctx, s.store, msg.ServerId)
	if err != nil {
		return nil, err
	}
	info := s.resolveServerCatalogInfo(ctx, server)
	if !info.supportsCatalog {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this server type does not support linking mods"))
	}

	dir, fileName, enabled, fileInfo, found := findModFile(server.Id, info.modsDir, server.ModLoader, msg.ModId)
	if !found {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("mod not found"))
	}
	fullPath := filepath.Join(dir, fileName)

	catalog, provName, err := s.openModCatalog(ctx, server, msg.Provider)
	if err != nil {
		return nil, err
	}

	proj, err := catalog.GetMod(ctx, msg.ProjectId)
	if err != nil {
		return nil, mapIndexerError(err, "failed to fetch mod project")
	}

	var ver *indexers.ModVersion
	if msg.VersionId != "" {
		ver, err = catalog.GetModVersion(ctx, msg.ProjectId, msg.VersionId)
		if err != nil {
			return nil, mapIndexerError(err, "failed to fetch mod version")
		}
	}

	oldPin := false
	oldIndexPath := ""
	if existing, err := packwiz.FindByFilename(info.modsDir, fileName); err == nil && existing != nil {
		oldPin = existing.Pin
		oldIndexPath = existing.FilePath
	}

	hashFormat := "sha1"
	if provName == packwiz.ProviderModrinth {
		hashFormat = "sha512"
	}
	hashValue, _ := computeFileHash(fullPath, hashFormat)

	mod := modFromFile(server.Id, dir, fileName, enabled, fileInfo)

	entry := &packwiz.ModIndex{
		Filename:      fileName,
		Name:          proj.Name,
		Side:          derivePackwizSide(proj.ClientSide, proj.ServerSide),
		Pin:           oldPin,
		Slug:          proj.Slug,
		FilePath:      oldIndexPath,
		Loaders:       proj.Loaders,
		McVersions:    proj.GameVersions,
		VersionNumber: mod.Version,
		Download: packwiz.DownloadInfo{
			Hash:       hashValue,
			HashFormat: hashFormat,
		},
	}

	if ver != nil {
		if len(ver.Loaders) > 0 {
			entry.Loaders = ver.Loaders
		}
		if len(ver.GameVersions) > 0 {
			entry.McVersions = ver.GameVersions
		}
		if ver.ReleaseType != "" {
			entry.ReleaseType = strings.ToLower(ver.ReleaseType)
		}
		if ver.VersionNumber != "" {
			entry.VersionNumber = ver.VersionNumber
		}
	}

	switch provName {
	case packwiz.ProviderModrinth:
		entry.Download.Mode = "url"
		if ver != nil {
			if dlURL, uerr := catalog.ResolveModDownloadURL(ctx, proj.ID, ver); uerr == nil {
				entry.Download.URL = dlURL
			}
			entry.Update.Modrinth = &packwiz.ModrinthUpdate{
				ModID:   proj.ID,
				Version: ver.ID,
			}
		} else {
			entry.Update.Modrinth = &packwiz.ModrinthUpdate{
				ModID: proj.ID,
			}
		}
	case packwiz.ProviderCurseForge:
		entry.Download.Mode = "metadata:curseforge"
		pid, _ := strconv.Atoi(proj.ID)
		fid := 0
		if ver != nil {
			fid, _ = strconv.Atoi(ver.ID)
		} else if msg.VersionId != "" {
			fid, _ = strconv.Atoi(msg.VersionId)
		}
		entry.Update.CurseForge = &packwiz.CurseForgeUpdate{
			ProjectID: pid,
			FileID:    fid,
		}
	}

	newIndexPath, err := packwiz.Write(info.modsDir, entry)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to write packwiz metadata: %w", err))
	}
	if oldIndexPath != "" && oldIndexPath != newIndexPath {
		_ = packwiz.DeleteFile(oldIndexPath)
	}

	mod.IndexMeta = packwizToProto(entry)
	if entry.Name != "" {
		mod.DisplayName = entry.Name
	}

	return connect.NewResponse(&v1.LinkModResponse{
		Mod: mod,
	}), nil
}
