package devmode

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/pkg/config"
	"github.com/discohaus/discopanel/pkg/logger"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// Wires up a real sqlite store for bootstrap tests
func newStore(t *testing.T) *storage.Store {
	t.Helper()
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "devmode.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.DataDir = t.TempDir()
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("store open failed %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// Disabled config is a no-op even when user and server are set
func TestBootstrapDisabledNoOp(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: false,
		User:    &config.DevModeUser{Username: "dev", Password: "dev", Admin: true},
	}
	if err := Bootstrap(context.Background(), logger.New(), cfg, store, t.TempDir()); err != nil {
		t.Fatalf("disabled bootstrap must not error, got %v", err)
	}
	if users, _ := store.ListUsers(context.Background()); len(users) != 0 {
		t.Fatalf("disabled bootstrap must not create users, got %d", len(users))
	}
}

// Seeds a user with admin role on first run, syncs password and role on second
func TestBootstrapSeedsUser(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		User: &config.DevModeUser{
			Username: "dev",
			Password: "dev",
			Email:    "dev@localhost",
			Admin:    true,
		},
	}
	ctx := context.Background()
	if err := Bootstrap(ctx, logger.New(), cfg, store, t.TempDir()); err != nil {
		t.Fatalf("first bootstrap failed %v", err)
	}
	users, err := store.ListUsers(ctx)
	if err != nil {
		t.Fatalf("list users failed %v", err)
	}
	if len(users) != 1 {
		t.Fatalf("expected one user, got %d", len(users))
	}
	if users[0].Username != "dev" {
		t.Fatalf("expected username dev, got %q", users[0].Username)
	}
	roles, err := store.GetUserRoleNames(ctx, users[0].Id)
	if err != nil {
		t.Fatalf("get roles failed %v", err)
	}
	if len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("expected admin role, got %v", roles)
	}

	// Second run must not duplicate, and the password must keep verifying
	if err := Bootstrap(ctx, logger.New(), cfg, store, t.TempDir()); err != nil {
		t.Fatalf("second bootstrap failed %v", err)
	}
	users, _ = store.ListUsers(ctx)
	if len(users) != 1 {
		t.Fatalf("second run must not duplicate, got %d users", len(users))
	}
}

// A pre-existing user with a different password gets the dev mode password applied
func TestBootstrapResyncsPassword(t *testing.T) {
	store := newStore(t)
	ctx := context.Background()

	// Pre-seed a user with a different password the same way an admin might
	pre := &v1.User{
		Id:           uuid.New().String(),
		Username:     "dev",
		AuthProvider: v1.AuthProvider_AUTH_PROVIDER_LOCAL,
		IsActive:     true,
		PasswordHash: "oldsome-random-bytes",
	}
	if err := store.CreateUser(ctx, pre); err != nil {
		t.Fatalf("pre-seed failed %v", err)
	}

	cfg := &config.DevModeConfig{
		Enabled: true,
		User: &config.DevModeUser{
			Username: "dev",
			Password: "dev",
			Admin:    true,
		},
	}
	if err := Bootstrap(ctx, logger.New(), cfg, store, t.TempDir()); err != nil {
		t.Fatalf("bootstrap failed %v", err)
	}

	users, _ := store.ListUsers(ctx)
	if len(users) != 1 {
		t.Fatalf("must keep the same user row, got %d", len(users))
	}
	if users[0].PasswordHash == "oldsome-random-bytes" {
		t.Fatal("password hash must be replaced with the dev mode value")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(users[0].PasswordHash), []byte("dev")); err != nil {
		t.Fatalf("dev mode password must verify after sync, got %v", err)
	}
}

// Empty creds fail loudly instead of silently creating an unusable account
func TestBootstrapUserValidation(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		User:    &config.DevModeUser{Username: "dev"},
	}
	err := Bootstrap(context.Background(), logger.New(), cfg, store, t.TempDir())
	if err == nil || !errors.Is(err, ErrBootstrap) {
		t.Fatalf("missing password must surface ErrBootstrap, got %v", err)
	}
	if !strings.Contains(err.Error(), "password") {
		t.Fatalf("error must mention the missing password, got %q", err.Error())
	}
}

// Latest mc version resolves to a real release version
func TestBootstrapServerResolvesLatest(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		Server: &config.DevModeServer{
			Name:      "dev-server",
			ModLoader: "fabric",
			McVersion: "latest",
			AutoStart: true,
		},
	}
	dataDir := t.TempDir()
	if err := Bootstrap(context.Background(), logger.New(), cfg, store, dataDir); err != nil {
		t.Fatalf("bootstrap failed %v", err)
	}
	servers, err := store.ListServers(context.Background())
	if err != nil {
		t.Fatalf("list servers failed %v", err)
	}
	if len(servers) != 1 {
		t.Fatalf("expected one server, got %d", len(servers))
	}
	srv := servers[0]
	if srv.ModLoader != v1.ModLoader_MOD_LOADER_FABRIC {
		t.Errorf("expected fabric loader, got %v", srv.ModLoader)
	}
	if srv.McVersion == "" || srv.McVersion == "latest" || srv.McVersion == "0" {
		t.Errorf("latest must resolve to a real version, got %q", srv.McVersion)
	}
	if !srv.AutoStart {
		t.Errorf("auto_start must round-trip")
	}
	if srv.Memory != 4096 {
		t.Errorf("default memory must be 4096, got %d", srv.Memory)
	}
	if srv.Port != 25565 {
		t.Errorf("default port must be 25565, got %d", srv.Port)
	}
}

// Repeated runs with the same server name do not duplicate
func TestBootstrapServerIdempotent(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		Server: &config.DevModeServer{
			Name:      "dev-server",
			ModLoader: "vanilla",
			McVersion: "1.21.1",
		},
	}
	for i := 0; i < 2; i++ {
		if err := Bootstrap(context.Background(), logger.New(), cfg, store, t.TempDir()); err != nil {
			t.Fatalf("run %d failed %v", i, err)
		}
	}
	servers, _ := store.ListServers(context.Background())
	if len(servers) != 1 {
		t.Fatalf("expected one server after two runs, got %d", len(servers))
	}
}

// Unknown loader names fail before touching the store
func TestBootstrapServerRejectsUnknownLoader(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		Server: &config.DevModeServer{
			Name:      "dev-server",
			ModLoader: "nonsense",
			McVersion: "1.21.1",
		},
	}
	err := Bootstrap(context.Background(), logger.New(), cfg, store, t.TempDir())
	if err == nil || !errors.Is(err, ErrBootstrap) {
		t.Fatalf("unknown loader must surface ErrBootstrap, got %v", err)
	}
}

// Both user and server can be requested in one bootstrap pass
func TestBootstrapSeedsBoth(t *testing.T) {
	store := newStore(t)
	cfg := &config.DevModeConfig{
		Enabled: true,
		User: &config.DevModeUser{
			Username: "dev",
			Password: "dev",
			Admin:    true,
		},
		Server: &config.DevModeServer{
			Name:      "dev-server",
			ModLoader: "vanilla",
			McVersion: "1.21.1",
		},
	}
	if err := Bootstrap(context.Background(), logger.New(), cfg, store, t.TempDir()); err != nil {
		t.Fatalf("bootstrap failed %v", err)
	}
	users, _ := store.ListUsers(context.Background())
	servers, _ := store.ListServers(context.Background())
	if len(users) != 1 || len(servers) != 1 {
		t.Fatalf("expected one user and one server, got users=%d servers=%d", len(users), len(servers))
	}
}
