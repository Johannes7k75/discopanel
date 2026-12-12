// Package devmode seeds a local-dev install with a user and starter server.
// Opt-in only: callers must check cfg.Enabled before calling Bootstrap.
package devmode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/docker"
	"github.com/discohaus/discopanel/pkg/config"
	"github.com/discohaus/discopanel/pkg/files"
	"github.com/discohaus/discopanel/pkg/logger"
	"github.com/discohaus/discopanel/pkg/minecraft"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/discohaus/discopanel/pkg/protometa"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// Sentinel for callers that want to surface bootstrap failures distinctly
var ErrBootstrap = errors.New("devmode bootstrap failed")

// Runs the dev mode bootstrap. Each step is idempotent and short-circuits on conflict.
// Returns nil when the config is empty or nothing was requested, also nil when every
// requested step is skipped because it already exists.
func Bootstrap(ctx context.Context, log *logger.Logger, cfg *config.DevModeConfig, store *storage.Store, dataDir string) error {
	if cfg == nil || !cfg.Enabled {
		return nil
	}

	// Loud banner so a missed config or a stale binary is obvious in the logs
	log.Info("dev_mode: enabled (user=%v server=%v)", cfg.User != nil, cfg.Server != nil)

	if cfg.User != nil {
		if err := seedUser(ctx, log, store, cfg.User); err != nil {
			return fmt.Errorf("%w: user: %v", ErrBootstrap, err)
		}
	}

	if cfg.Server != nil {
		if err := seedServer(ctx, log, store, cfg.Server, dataDir); err != nil {
			return fmt.Errorf("%w: server: %v", ErrBootstrap, err)
		}
	}

	return nil
}

// Seeds the configured user. When the username already exists, the password and admin
// role are synced from the config so dev mode stays authoritative across restarts.
func seedUser(ctx context.Context, log *logger.Logger, store *storage.Store, u *config.DevModeUser) error {
	if u.Username == "" || u.Password == "" {
		return errors.New("dev_mode.user requires both username and password")
	}

	existing, err := store.GetUserByUsernameAndProvider(ctx, u.Username, v1.AuthProvider_AUTH_PROVIDER_LOCAL)
	if err == nil && existing != nil {
		if err := syncExistingUser(ctx, log, store, existing, u); err != nil {
			return err
		}
		return nil
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	user := &v1.User{
		Id:           uuid.New().String(),
		Username:     u.Username,
		AuthProvider: v1.AuthProvider_AUTH_PROVIDER_LOCAL,
		IsActive:     true,
		PasswordHash: string(hashed),
	}
	if u.Email != "" {
		email := u.Email
		user.Email = &email
	}

	if err := store.CreateUser(ctx, user); err != nil {
		return fmt.Errorf("create user: %w", err)
	}

	if u.Admin {
		if err := store.AssignRole(ctx, user.Id, "admin", v1.RoleSource_ROLE_SOURCE_LOCAL); err != nil {
			return fmt.Errorf("assign admin role: %w", err)
		}
	}

	log.Info("dev_mode: seeded user %q (admin=%v)", u.Username, u.Admin)
	return nil
}

// Updates password and admin role to match the current dev mode config
func syncExistingUser(ctx context.Context, log *logger.Logger, store *storage.Store, existing *v1.User, u *config.DevModeUser) error {
	updated := false
	if bcrypt.CompareHashAndPassword([]byte(existing.PasswordHash), []byte(u.Password)) != nil {
		hashed, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
		existing.PasswordHash = string(hashed)
		updated = true
	}
	if !existing.IsActive {
		existing.IsActive = true
		updated = true
	}
	if updated {
		if err := store.UpdateUser(ctx, existing); err != nil {
			return fmt.Errorf("update existing user: %w", err)
		}
	}

	if u.Admin {
		roles, err := store.GetUserRoleNames(ctx, existing.Id)
		if err != nil {
			return fmt.Errorf("read roles: %w", err)
		}
		hasAdmin := false
		for _, r := range roles {
			if r == "admin" {
				hasAdmin = true
				break
			}
		}
		if !hasAdmin {
			if err := store.AssignRole(ctx, existing.Id, "admin", v1.RoleSource_ROLE_SOURCE_LOCAL); err != nil {
				return fmt.Errorf("assign admin role: %w", err)
			}
		}
	}

	log.Info("dev_mode: user %q already existed, password and admin role synced to config", u.Username)
	return nil
}

// Seeds the configured server. Skips when a server with the same name already exists.
func seedServer(ctx context.Context, log *logger.Logger, store *storage.Store, s *config.DevModeServer, dataDir string) error {
	if s.Name == "" {
		return errors.New("dev_mode.server requires a name")
	}
	if s.ModLoader == "" {
		return errors.New("dev_mode.server requires a mod_loader")
	}

	loader, ok := protometa.FromName[v1.ModLoader](strings.ToLower(s.ModLoader))
	if !ok {
		return fmt.Errorf("unknown mod_loader %q", s.ModLoader)
	}

	mcVersion := strings.TrimSpace(s.McVersion)
	if mcVersion == "" || strings.EqualFold(mcVersion, "latest") {
		resolved, err := minecraft.GetLatestVersion()
		if err != nil || resolved == "" || resolved == "0" {
			return errors.New("could not resolve latest Minecraft version from Mojang manifest")
		}
		mcVersion = resolved
		log.Info("dev_mode: resolved mc_version %q -> latest %q", s.McVersion, mcVersion)
	}

	if existing, err := findServerByName(ctx, store, s.Name); err == nil && existing != nil {
		log.Info("dev_mode: server %q already exists (id=%s), skipping", s.Name, existing.Id)
		return nil
	}

	serverID := uuid.New().String()
	port := s.Port
	if port == 0 {
		port = 25565
	}
	memory := s.Memory
	if memory == 0 {
		memory = 4096
	}

	serverDataDir := fmt.Sprintf("%s_%s", files.SanitizePathName(s.Name), serverID)
	serverDataPath := filepath.Join(dataDir, "servers", serverDataDir)
	if err := os.MkdirAll(serverDataPath, 0755); err != nil {
		return fmt.Errorf("create server data dir: %w", err)
	}

	javaVersion, err := docker.RequiredJavaMajor(mcVersion)
	if err != nil {
		return fmt.Errorf("resolve java version for %s: %w", mcVersion, err)
	}

	server := &v1.Server{
		Id:          serverID,
		Name:        s.Name,
		ModLoader:   loader,
		McVersion:   mcVersion,
		Status:      v1.ServerStatus_SERVER_STATUS_STOPPED,
		Port:        port,
		MaxPlayers:  20,
		Memory:      memory,
		MemoryMin:   memory / 2,
		MemoryMax:   memory,
		DataPath:    serverDataPath,
		JavaVersion: int32(javaVersion),
		AutoStart:   s.AutoStart,
	}

	if err := store.CreateServer(ctx, server); err != nil {
		return fmt.Errorf("create server: %w", err)
	}

	log.Info("dev_mode: seeded server %q (loader=%s mc=%s port=%d auto_start=%v)",
		server.Name, protometa.Name(server.ModLoader), server.McVersion, server.Port, server.AutoStart)
	return nil
}

// Finds a server by display name. Not part of the generated store surface yet.
func findServerByName(ctx context.Context, store *storage.Store, name string) (*v1.Server, error) {
	servers, err := store.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range servers {
		if s.Name == name {
			return s, nil
		}
	}
	return nil, fmt.Errorf("server %q not found", name)
}
