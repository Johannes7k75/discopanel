package devmode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/discohaus/discopanel/pkg/config"
)

// Confirms that viper/mapstructure unmarshal of dev_mode.user and dev_mode.server
// populates the nested pointer fields the way Bootstrap expects.
func TestConfigLoadPopulatesDevModePointers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := `dev_mode:
  enabled: true
  user:
    username: dev
    password: dev
    email: dev@localhost
    admin: true
  server:
    name: dev-fabric
    mod_loader: fabric
    mc_version: latest
    auto_start: true
`
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatalf("write config failed %v", err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load failed %v", err)
	}

	if !cfg.DevMode.Enabled {
		t.Fatal("DevMode.Enabled must round-trip to true")
	}
	if cfg.DevMode.User == nil {
		t.Fatal("DevMode.User must be populated, not nil")
	}
	if cfg.DevMode.User.Username != "dev" {
		t.Errorf("username mismatch: got %q", cfg.DevMode.User.Username)
	}
	if cfg.DevMode.User.Password != "dev" {
		t.Errorf("password mismatch: got %q", cfg.DevMode.User.Password)
	}
	if !cfg.DevMode.User.Admin {
		t.Errorf("admin must round-trip")
	}
	if cfg.DevMode.Server == nil {
		t.Fatal("DevMode.Server must be populated, not nil")
	}
	if cfg.DevMode.Server.ModLoader != "fabric" {
		t.Errorf("mod_loader mismatch: got %q", cfg.DevMode.Server.ModLoader)
	}
}

// Empty dev_mode block keeps pointers nil so Bootstrap becomes a true no-op
func TestConfigLoadLeavesPointersNilWhenAbsent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("dev_mode:\n  enabled: false\n"), 0o644); err != nil {
		t.Fatalf("write config failed %v", err)
	}

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load failed %v", err)
	}

	if cfg.DevMode.Enabled {
		t.Fatal("disabled dev_mode must stay false")
	}
	if cfg.DevMode.User != nil {
		t.Errorf("absent user block must stay nil, got %+v", cfg.DevMode.User)
	}
	if cfg.DevMode.Server != nil {
		t.Errorf("absent server block must stay nil, got %+v", cfg.DevMode.Server)
	}
}
