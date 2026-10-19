// Source-tracking for server mods. This file holds the small helpers
// that the install / upload / delete paths use to:
//   - persist the origin of an installed jar to a packwiz .pw.toml,
//   - fingerprint a manually-uploaded jar and try to adopt a project,
//   - hydrate a *v1.Mod from the .pw.toml next to the jar,
//   - clean up the .pw.toml when the jar is deleted.

package services

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/discohaus/discopanel/internal/provisioner"
	"github.com/discohaus/discopanel/pkg/indexers"
	"github.com/discohaus/discopanel/pkg/minecraft"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/discohaus/discopanel/pkg/utils"
)

// ModOrigin is the source-tracking info that travels with a freshly
// installed mod. Empty fields mean "we have no source for this jar".
type ModOrigin struct {
	Source      v1.ModSource
	Platform    string // "curseforge" or "modrinth"; "" when MANUAL
	ProjectID   string
	VersionID   string
	Hash        string
	HashAlgo    string
	URL         string
	DisplayName string
	ModID       string // declared mod id from the jar
	// Slug is the indexer's project slug (Modrinth / CurseForge). When
	// set, the .pw.toml lives under this name so a change-version
	// doesn't leave the old versioned name on disk. Prism does the same.
	Slug       string
	MCVersions []string
	Loaders    []string
}

// adoptedOriginFromMatch builds a ModOrigin from a fingerprint match.
func adoptedOriginFromMatch(m indexers.ModMatch, modID, displayName string) ModOrigin {
	o := ModOrigin{
		Source:      sourceForPlatform(hashAlgoPlatform(m.HashAlgo)),
		Platform:    hashAlgoPlatform(m.HashAlgo),
		ProjectID:   m.ProjectID,
		VersionID:   m.VersionID,
		Hash:        m.Hash,
		HashAlgo:    m.HashAlgo,
		URL:         m.DownloadURL,
		ModID:       modID,
		DisplayName: displayName,
	}
	return o
}

// sourceForPlatform maps a platform name onto the proto enum.
// Accepts both the indexer registry names ("fuego", "modrinth") and
// the historical fingerprint names ("curseforge", "modrinth") so
// callers using either side of the codebase land on the right enum.
func sourceForPlatform(platform string) v1.ModSource {
	switch platform {
	case "curseforge", "fuego":
		return v1.ModSource_MOD_SOURCE_CURSEFORGE
	case "modrinth":
		return v1.ModSource_MOD_SOURCE_MODRINTH
	}
	return v1.ModSource_MOD_SOURCE_MANUAL
}

// platformFromSource is the inverse of sourceForPlatform for the two
// real indexer platforms, returning the .pw.toml "platform" string.
// Used when we already know the mod's ModSource (e.g. the bulk
// apply-update path) and need the matching platform name without
// re-deriving it from a hash algo that might be the new version's.
func platformFromSource(src v1.ModSource) string {
	switch src {
	case v1.ModSource_MOD_SOURCE_CURSEFORGE:
		return "curseforge"
	case v1.ModSource_MOD_SOURCE_MODRINTH:
		return "modrinth"
	}
	return ""
}

// hashAlgoPlatform returns the platform implied by a hash algorithm
// (curseforge uses murmur2; modrinth uses sha1/sha512).
func hashAlgoPlatform(algo string) string {
	switch strings.ToLower(algo) {
	case "murmur2":
		return "curseforge"
	default:
		return "modrinth"
	}
}

// writeMetadata serializes the origin as a .pw.toml next to the jar.
// The file name lives under the indexer's project slug (e.g.
// "entityculling") when known, otherwise under the on-disk file name
// slug — the same convention Prism uses. Any pre-existing .pw.toml
// keyed by the file name slug is removed so we never end up with two
// files describing the same mod.
func (s *ModService) writeMetadata(server *v1.Server, fileName string, o ModOrigin) {
	if o.Source == v1.ModSource_MOD_SOURCE_MANUAL || o.Source == v1.ModSource_MOD_SOURCE_UNSPECIFIED {
		return
	}
	newSlug := o.Slug
	if newSlug == "" {
		newSlug = provisioner.SlugForFile(fileName)
	}
	oldSlug := provisioner.SlugForFile(fileName)
	if oldSlug != newSlug {
		if err := provisioner.DeleteModMetadata(server.DataPath, oldSlug); err != nil {
			s.log.Debug("No old mod metadata to remove for %s: %v", oldSlug, err)
		}
	}
	platform := o.Platform
	if platform == "" {
		platform = hashAlgoPlatform(o.HashAlgo)
	}
	m := provisioner.ModMetadata{
		Slug:        newSlug,
		FileName:    fileName,
		DisplayName: coalesce(o.DisplayName, modDisplayName(fileName)),
		ModID:       o.ModID,
		Source:      o.Source,
		Platform:    platform,
		ProjectID:   o.ProjectID,
		VersionID:   o.VersionID,
		Hash:        o.Hash,
		HashAlgo:    o.HashAlgo,
		URL:         o.URL,
		MCVersions:  o.MCVersions,
		Loaders:     o.Loaders,
	}
	if err := provisioner.WriteModMetadata(server.DataPath, m); err != nil {
		s.log.Warn("Failed to write mod metadata for %s: %v", fileName, err)
	}
}

func coalesce(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// removeMetadata removes the .pw.toml for a given jar file name.
// Handles both the legacy "slug from file name" layout and the new
// "slug from indexer" layout.
func (s *ModService) removeMetadata(server *v1.Server, fileName string) {
	slug := provisioner.SlugForFile(fileName)
	if err := provisioner.DeleteModMetadata(server.DataPath, slug); err != nil {
		s.log.Debug("No mod metadata to remove for %s: %v", fileName, err)
	}
	if meta, err := provisioner.FindMetadataByFileName(server.DataPath, fileName); err == nil && meta != nil && meta.Slug != slug {
		if err := provisioner.DeleteModMetadata(server.DataPath, meta.Slug); err != nil {
			s.log.Debug("No mod metadata to remove for %s: %v", fileName, err)
		}
	}
}

// writeModUpdate stamps the cached update advertisement onto the
// mod's .pw.toml so the next ApplyModUpdates call can find the URL
// and hash without a fresh indexer round trip. The .pw.toml stays
// under whatever slug it already lives at; the indexer-slug rename
// happens separately on the next install / change-version.
func (s *ModService) writeModUpdate(server *v1.Server, fileName string, m *v1.Mod, upd *v1.ModUpdate) {
	if m == nil || fileName == "" {
		return
	}
	// Skip manual / unknown source mods: no .pw.toml to update.
	if m.ModSource == v1.ModSource_MOD_SOURCE_UNSPECIFIED ||
		m.ModSource == v1.ModSource_MOD_SOURCE_MANUAL {
		return
	}
	// Locate the existing .pw.toml. Try the file name slug first
	// (legacy layout), then fall back to scanning for one that
	// records this file name.
	slug := provisioner.SlugForFile(fileName)
	meta, err := provisioner.ReadModMetadata(server.DataPath, slug)
	if err != nil || meta == nil {
		if fallback, ferr := provisioner.FindMetadataByFileName(server.DataPath, fileName); ferr == nil && fallback != nil {
			meta = fallback
			slug = fallback.Slug
		} else {
			return
		}
	}
	// Clear a stale advertisement when the mod is now up to date.
	if upd == nil || (upd.LatestVersionId == "" && upd.DownloadUrl == "" && !upd.Ignored) {
		meta.Update = nil
	} else {
		meta.Update = &provisioner.ModUpdate{
			LatestVersion:     upd.LatestVersion,
			LatestVersionId:   upd.LatestVersionId,
			LatestFileName:    upd.LatestFileName,
			DownloadUrl:       upd.DownloadUrl,
			LatestHash:        upd.LatestHash,
			LatestHashAlgo:    upd.LatestHashAlgo,
			LatestDisplayName: upd.LatestDisplayName,
			Ignored:           upd.Ignored,
		}
	}
	if err := provisioner.WriteModMetadata(server.DataPath, *meta); err != nil {
		s.log.Warn("Failed to update cached update info for %s: %v", fileName, err)
	}
}

// applyOriginToMod copies the origin fields onto a mod proto so the
// response and DB row carry the new tracking.
func applyOriginToMod(m *v1.Mod, o ModOrigin) {
	if o.Source == v1.ModSource_MOD_SOURCE_UNSPECIFIED {
		return
	}
	m.ModSource = o.Source
	if o.ProjectID != "" {
		s := o.ProjectID
		m.SourceProjectId = s
	}
	if o.VersionID != "" {
		s := o.VersionID
		m.SourceVersionId = s
	}
	if o.Slug != "" {
		m.SourceSlug = o.Slug
	} else if m.SourceSlug == "" {
		m.SourceSlug = provisioner.SlugForFile(m.FileName)
	}
	if o.URL != "" {
		m.SourceUrl = o.URL
	}
	if o.Hash != "" {
		m.SourceHash = o.Hash
	}
	if o.HashAlgo != "" {
		m.SourceHashAlgo = o.HashAlgo
	}
	if o.ModID != "" && m.ModId == "" {
		m.ModId = o.ModID
	}
}

// adoptFromMetadata hydrates origin from a .pw.toml sitting next to the jar.
// Used by the list / get paths so existing rows stay accurate even before
// the next install refreshes them.
func adoptFromMetadata(server *v1.Server, fileName string, m *v1.Mod) {
	// First try the legacy key: .pw.toml named after the on-disk file.
	// This covers every install done before the indexer-slug rename.
	slug := provisioner.SlugForFile(fileName)
	meta, err := provisioner.ReadModMetadata(server.DataPath, slug)
	if err != nil || meta == nil {
		// Fall back to scanning the index dir for a .pw.toml whose
		// stored filename matches the jar we just scanned.
		if fallback, ferr := provisioner.FindMetadataByFileName(server.DataPath, fileName); ferr == nil && fallback != nil {
			meta = fallback
			slug = fallback.Slug
		} else {
			return
		}
	}
	if m.ModSource == v1.ModSource_MOD_SOURCE_UNSPECIFIED ||
		m.ModSource == v1.ModSource_MOD_SOURCE_MANUAL {
		m.ModSource = meta.Source
	}
	if m.SourceProjectId == "" {
		m.SourceProjectId = meta.ProjectID
	}
	if m.SourceVersionId == "" {
		m.SourceVersionId = meta.VersionID
	}
	if m.SourceSlug == "" {
		m.SourceSlug = slug
	}
	if m.SourceUrl == "" {
		m.SourceUrl = meta.URL
	}
	if m.SourceHash == "" {
		m.SourceHash = meta.Hash
	}
	if m.SourceHashAlgo == "" {
		m.SourceHashAlgo = meta.HashAlgo
	}
	// Rehydrate the cached update advertisement so per-row "Update
	// mod" buttons work without re-running CheckModUpdates.
	if meta.Update != nil && m.Update == nil {
		m.Update = &v1.ModUpdate{
			FileName:          fileName,
			LatestVersion:     meta.Update.LatestVersion,
			LatestVersionId:   meta.Update.LatestVersionId,
			LatestFileName:    meta.Update.LatestFileName,
			DownloadUrl:       meta.Update.DownloadUrl,
			LatestHash:        meta.Update.LatestHash,
			LatestHashAlgo:    meta.Update.LatestHashAlgo,
			LatestDisplayName: meta.Update.LatestDisplayName,
			Ignored:           meta.Update.Ignored,
		}
	}
}

// fingerprintAndAdopt runs the cross-platform fingerprint lookup for one
// mod jar. Returns the adopted origin and true when a project was matched.
// When nothing matches the origin is left as MANUAL and adopted is false.
func (s *ModService) fingerprintAndAdopt(ctx context.Context, server *v1.Server, jarPath, fileName string) (ModOrigin, bool) {
	hashes, algos, err := modFileHashes(jarPath)
	if err != nil {
		s.log.Debug("Fingerprint skip %s: %v", fileName, err)
		return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
	}

	// Try Modrinth first (sha1 is widely supported and fast).
	if algo, sum, ok := pickHash(hashes, algos, "sha1"); ok {
		if idx, ok := indexers.NewModIndexer("modrinth", "", s.config.Server.UserAgent); ok {
			matches, err := idx.MatchFingerprints(ctx, []string{sum}, "sha1")
			if err == nil && len(matches) > 0 {
				return modrinthOriginFromMatch(ctx, server, idx, matches[0], sum, algo, fileName), true
			}
		}
	}
	// Then CurseForge by murmur2.
	if algo, sum, ok := pickHash(hashes, algos, "murmur2"); ok {
		apiKey := s.curseForgeAPIKey(ctx)
		if idx, ok := indexers.NewModIndexer("fuego", apiKey, s.config.Server.UserAgent); ok {
			matches, err := idx.MatchFingerprints(ctx, []string{sum}, "murmur2")
			if err == nil && len(matches) > 0 {
				return cfOriginFromMatch(ctx, idx, matches[0], sum, algo, fileName), true
			}
		}
	}
	return ModOrigin{Source: v1.ModSource_MOD_SOURCE_MANUAL}, false
}

// modFileHashes returns (algo -> hex) for the algorithms we care about
// (sha1, sha512, murmur2) for one jar.
func modFileHashes(jarPath string) (map[string]string, []string, error) {
	sha1, err := utils.SHA1File(jarPath)
	if err != nil {
		return nil, nil, fmt.Errorf("sha1: %w", err)
	}
	sha512, err := utils.SHA512File(jarPath)
	if err != nil {
		return nil, nil, fmt.Errorf("sha512: %w", err)
	}
	mu, err := utils.CFFingerprintFile(jarPath)
	if err != nil {
		return nil, nil, fmt.Errorf("murmur2: %w", err)
	}
	hashes := map[string]string{
		"sha1":    sha1,
		"sha512":  sha512,
		"murmur2": fmt.Sprintf("%d", mu),
	}
	algos := []string{"sha1", "sha512", "murmur2"}
	return hashes, algos, nil
}

// pickHash returns the algorithm + value for the first match. Lookup is
// case-insensitive so callers can ask for "SHA1".
func pickHash(hashes map[string]string, algos []string, want string) (string, string, bool) {
	for _, a := range algos {
		if strings.EqualFold(a, want) {
			return a, hashes[a], hashes[a] != ""
		}
	}
	return "", "", false
}

// curseForgeAPIKey returns the configured key, falling back to the hub
// when the operator did not set one globally.
func (s *ModService) curseForgeAPIKey(ctx context.Context) string {
	if global, _, err := s.store.GetGlobalSettings(ctx); err == nil && global != nil && global.CfApiKey != nil {
		return *global.CfApiKey
	}
	return ""
}

// modrinthOriginFromMatch returns a ModOrigin enriched with project + version
// details (slug, display name) pulled from the indexer after the match.
func modrinthOriginFromMatch(
	ctx context.Context,
	server *v1.Server,
	idx indexers.ModIndexer,
	match indexers.ModMatch,
	hash, algo, fileName string,
) ModOrigin {
	o := adoptedOriginFromMatch(match, "", modDisplayName(fileName))
	o.Source = v1.ModSource_MOD_SOURCE_MODRINTH
	o.Platform = "modrinth"
	o.Hash, o.HashAlgo, o.URL = hash, algo, match.DownloadURL
	o.ModID = readDeclaredModID(server, fileName)
	if project, err := idx.GetMod(ctx, match.ProjectID); err == nil && project != nil {
		o.DisplayName = project.Title
		if project.Slug != "" {
			o.Slug = project.Slug
		}
	}
	return o
}

func cfOriginFromMatch(
	ctx context.Context,
	idx indexers.ModIndexer,
	match indexers.ModMatch,
	hash, algo, fileName string,
) ModOrigin {
	o := adoptedOriginFromMatch(match, "", modDisplayName(fileName))
	o.Source = v1.ModSource_MOD_SOURCE_CURSEFORGE
	o.Platform = "curseforge"
	o.Hash, o.HashAlgo, o.URL = hash, algo, match.DownloadURL
	if project, err := idx.GetMod(ctx, match.ProjectID); err == nil && project != nil {
		o.DisplayName = project.Title
		if project.Slug != "" {
			o.Slug = project.Slug
		}
	}
	return o
}

// readDeclaredModID looks at the jar's manifest for the mod id so we can
// cross-check the fingerprint match before adopting.
func readDeclaredModID(server *v1.Server, fileName string) string {
	jarPath := filepath.Join(minecraft.GetModsPath(server.DataPath, server.ModLoader), fileName)
	meta, err := minecraft.ReadModJar(jarPath)
	if err != nil {
		return ""
	}
	for i := range meta.Mods {
		if meta.Mods[i].Declared {
			return meta.Mods[i].ID
		}
	}
	return ""
}

// bestEffortModrinthHashes returns the Modrinth-friendly hashes (sha1, sha512)
// for an already-installed jar path. Errors are non-fatal; an empty
// string for a missing algo just means "skip the lookup with this algo".
func bestEffortModrinthHashes(jarPath string) (sha1, sha512 string) {
	if h, err := utils.SHA1File(jarPath); err == nil {
		sha1 = h
	}
	if h, err := utils.SHA512File(jarPath); err == nil {
		sha512 = h
	}
	return
}

// Murmur2 hash of a jar at path, as a decimal string
func cfMurmur2Decimal(jarPath string) string {
	mu, err := utils.CFFingerprintFile(jarPath)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d", mu)
}
