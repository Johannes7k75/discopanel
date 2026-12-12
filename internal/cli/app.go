package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/discohaus/discopanel/internal/auth"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/rbac"
	"github.com/discohaus/discopanel/pkg/config"
)

// App manages the direct, offline database and auth handles for CLI commands.
type App struct {
	Config   *config.Config
	Store    *storage.Store
	Auth     *auth.Manager
	Enforcer *rbac.Enforcer
}

// InitApp loads configuration and connects directly to the SQLite database.
func InitApp(configPath, dbPath string) (*App, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load configuration: %w", err)
	}

	if dbPath != "" {
		cfg.Database.Path = dbPath
	}

	// Ensure database parent directory and storage directories exist
	if dbDir := filepath.Dir(cfg.Database.Path); dbDir != "" && dbDir != "." {
		_ = os.MkdirAll(dbDir, 0755)
	}
	if cfg.Storage.DataDir != "" {
		_ = os.MkdirAll(cfg.Storage.DataDir, 0755)
	}

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to open database at %q: %w", cfg.Database.Path, err)
	}

	enforcer, err := rbac.NewEnforcer(store.DB())
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to initialize RBAC enforcer: %w", err)
	}

	authManager, err := auth.NewManager(store, enforcer, &cfg.Auth)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("failed to initialize auth manager: %w", err)
	}

	return &App{
		Config:   cfg,
		Store:    store,
		Auth:     authManager,
		Enforcer: enforcer,
	}, nil
}

// Close gracefully closes the storage handle.
func (a *App) Close() {
	if a != nil && a.Store != nil {
		_ = a.Store.Close()
	}
}
