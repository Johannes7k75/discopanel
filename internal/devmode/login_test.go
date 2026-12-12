package devmode

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/discohaus/discopanel/internal/auth"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/rbac"
	"github.com/discohaus/discopanel/pkg/config"
	"github.com/discohaus/discopanel/pkg/logger"
)

// End-to-end check that the dev_mode seeded user actually authenticates
func TestSeededUserCanLogIn(t *testing.T) {
	cfg := &config.Config{}
	cfg.Database.Path = filepath.Join(t.TempDir(), "login.db")
	cfg.Database.AutoMigrate = true
	cfg.Storage.DataDir = t.TempDir()
	cfg.Auth.Local.Enabled = true

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("store open failed %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	enforcer, err := rbac.NewEnforcer(store.DB())
	if err != nil {
		t.Fatalf("enforcer open failed %v", err)
	}
	if err := enforcer.SeedDefaultPolicies(false); err != nil {
		t.Fatalf("policy seed failed %v", err)
	}

	mgr, err := auth.NewManager(store, enforcer, &cfg.Auth)
	if err != nil {
		t.Fatalf("auth manager failed %v", err)
	}

	ctx := context.Background()
	devCfg := &config.DevModeConfig{
		Enabled: true,
		User: &config.DevModeUser{
			Username: "dev",
			Password: "dev",
			Admin:    true,
		},
	}
	if err := Bootstrap(ctx, logger.New(), devCfg, store, cfg.Storage.DataDir); err != nil {
		t.Fatalf("bootstrap failed %v", err)
	}

	user, roleNames, _, _, err := mgr.Login(ctx, "dev", "dev")
	if err != nil {
		t.Fatalf("login must succeed, got %v", err)
	}
	if user.Username != "dev" {
		t.Fatalf("username round-trip wrong, got %q", user.Username)
	}
	if len(roleNames) != 1 || roleNames[0] != "admin" {
		t.Fatalf("admin role must round-trip, got %v", roleNames)
	}
}
