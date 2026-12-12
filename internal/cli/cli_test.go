package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/discohaus/discopanel/internal/cli"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/pkg/config"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
)

func setupTestDB(t *testing.T) (string, func()) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "discopanel-cli-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")
	cfg := &config.Config{
		Database: config.DatabaseConfig{
			Path: dbPath,
		},
		Storage: config.StorageConfig{
			DataDir: tmpDir,
		},
	}

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to init db: %v", err)
	}

	// Create an initial server for testing server list
	_ = store.CreateServer(context.Background(), &v1.Server{
		Id:        "srv-1",
		Name:      "Survival-Server",
		Port:      25565,
		AutoStart: true,
	})

	_ = store.Close()

	return dbPath, func() {
		os.RemoveAll(tmpDir)
	}
}

func executeCommand(args ...string) (string, error) {
	cmd := cli.NewRootCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestCLIUserFlow(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	// 1. Create first user (should automatically become admin)
	out, err := executeCommand("--db", dbPath, "user", "create", "admin", "--password", "AdminPass123!")
	if err != nil {
		t.Fatalf("user create admin failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "created successfully") {
		t.Fatalf("unexpected output creating admin: %s", out)
	}

	// 2. Create second user
	out, err = executeCommand("--db", dbPath, "user", "create", "bob", "--password", "BobPass123!", "--email", "bob@example.com")
	if err != nil {
		t.Fatalf("user create bob failed: %v, out: %s", err, out)
	}

	// 3. List users
	out, err = executeCommand("--db", dbPath, "user", "list")
	if err != nil {
		t.Fatalf("user list failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "admin") || !strings.Contains(out, "bob") {
		t.Fatalf("expected admin and bob in user list, got: %s", out)
	}

	// 4. List users in JSON
	out, err = executeCommand("--db", dbPath, "--json", "user", "list")
	if err != nil {
		t.Fatalf("user list json failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, `"username": "admin"`) {
		t.Fatalf("expected json with admin, got: %s", out)
	}

	// 5. Get user details
	out, err = executeCommand("--db", dbPath, "user", "get", "bob")
	if err != nil {
		t.Fatalf("user get failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "bob@example.com") {
		t.Fatalf("expected email in user get output, got: %s", out)
	}

	// 6. Reset password for bob
	out, err = executeCommand("--db", dbPath, "user", "reset-password", "bob", "--password", "NewBobSecret789!")
	if err != nil {
		t.Fatalf("user reset-password failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "Successfully reset password") {
		t.Fatalf("unexpected reset-password output: %s", out)
	}

	// 7. Verify login with new password works directly via App
	app, err := cli.InitApp("", dbPath)
	if err != nil {
		t.Fatalf("failed to init app: %v", err)
	}
	_, _, _, _, err = app.Auth.Login(context.Background(), "bob", "NewBobSecret789!")
	if err != nil {
		app.Close()
		t.Fatalf("login with reset password failed: %v", err)
	}
	// Old password should fail
	_, _, _, _, err = app.Auth.Login(context.Background(), "bob", "BobPass123!")
	if err == nil {
		app.Close()
		t.Fatalf("expected old password to fail, but it succeeded")
	}
	app.Close()

	// 8. Update user
	out, err = executeCommand("--db", dbPath, "user", "update", "bob", "--email", "newbob@example.com", "--inactive")
	if err != nil {
		t.Fatalf("user update failed: %v, out: %s", err, out)
	}
	out, _ = executeCommand("--db", dbPath, "user", "get", "bob")
	if !strings.Contains(out, "newbob@example.com") || !strings.Contains(out, "Active:        false") {
		t.Fatalf("expected updated fields in user get, got: %s", out)
	}

	// 9. Assign role to user
	out, err = executeCommand("--db", dbPath, "user", "role", "add", "bob", "admin")
	if err != nil {
		t.Fatalf("user role add failed: %v, out: %s", err, out)
	}

	// 10. Remove role from user
	out, err = executeCommand("--db", dbPath, "user", "role", "remove", "bob", "admin")
	if err != nil {
		t.Fatalf("user role remove failed: %v, out: %s", err, out)
	}

	// 11. Delete user
	out, err = executeCommand("--db", dbPath, "user", "delete", "bob", "--force")
	if err != nil {
		t.Fatalf("user delete failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "deleted successfully") {
		t.Fatalf("expected user deleted output, got: %s", out)
	}

	// 12. Deleting last admin should fail
	out, err = executeCommand("--db", dbPath, "user", "delete", "admin", "--force")
	if err == nil {
		t.Fatalf("expected error deleting last admin, got nil; out: %s", out)
	}
}

func TestCLIRoleAndServerAndAuth(t *testing.T) {
	dbPath, cleanup := setupTestDB(t)
	defer cleanup()

	// 1. Role list
	out, err := executeCommand("--db", dbPath, "role", "list")
	if err != nil {
		t.Fatalf("role list failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "admin") {
		t.Fatalf("expected admin in role list, got: %s", out)
	}

	// 2. Role create & get & delete
	out, err = executeCommand("--db", dbPath, "role", "create", "moderator", "-d", "Server moderator")
	if err != nil {
		t.Fatalf("role create failed: %v, out: %s", err, out)
	}
	out, err = executeCommand("--db", dbPath, "role", "get", "moderator")
	if err != nil || !strings.Contains(out, "Server moderator") {
		t.Fatalf("role get failed: %v, out: %s", err, out)
	}
	out, err = executeCommand("--db", dbPath, "role", "delete", "moderator")
	if err != nil {
		t.Fatalf("role delete failed: %v, out: %s", err, out)
	}

	// 3. Server list & get
	out, err = executeCommand("--db", dbPath, "server", "list")
	if err != nil {
		t.Fatalf("server list failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "Survival-Server") {
		t.Fatalf("expected Survival-Server in server list, got: %s", out)
	}
	out, err = executeCommand("--db", dbPath, "server", "get", "Survival-Server")
	if err != nil || !strings.Contains(out, "Port:         25565") {
		t.Fatalf("server get failed: %v, out: %s", err, out)
	}

	// 4. Auth status & set
	out, err = executeCommand("--db", dbPath, "auth", "status")
	if err != nil {
		t.Fatalf("auth status failed: %v, out: %s", err, out)
	}
	if !strings.Contains(out, "Local Authentication:") {
		t.Fatalf("expected Local Authentication in status, got: %s", out)
	}

	out, err = executeCommand("--db", dbPath, "auth", "set", "--allow-registration=false", "--session-timeout=600")
	if err != nil {
		t.Fatalf("auth set failed: %v, out: %s", err, out)
	}

	out, _ = executeCommand("--db", dbPath, "auth", "status")
	if !strings.Contains(out, "Allow Registration:    false") || !strings.Contains(out, "600 seconds") {
		t.Fatalf("expected updated auth settings in status, got: %s", out)
	}
}

func TestIsSubcommand(t *testing.T) {
	if !cli.IsSubcommand("user") {
		t.Errorf("expected 'user' to be a subcommand")
	}
	if !cli.IsSubcommand("role") {
		t.Errorf("expected 'role' to be a subcommand")
	}
	if !cli.IsSubcommand("server") {
		t.Errorf("expected 'server' to be a subcommand")
	}
	if !cli.IsSubcommand("auth") {
		t.Errorf("expected 'auth' to be a subcommand")
	}
	if !cli.IsSubcommand("version") {
		t.Errorf("expected 'version' to be a subcommand")
	}
	if !cli.IsSubcommand("help") {
		t.Errorf("expected 'help' to be a subcommand")
	}
	if cli.IsSubcommand("--config") {
		t.Errorf("did not expect '--config' to be a subcommand")
	}
	if cli.IsSubcommand("unknowncmd") {
		t.Errorf("did not expect 'unknowncmd' to be a subcommand")
	}
}
