package auth_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/discohaus/discopanel/internal/auth"
	storage "github.com/discohaus/discopanel/internal/db"
	"github.com/discohaus/discopanel/internal/rbac"
	"github.com/discohaus/discopanel/pkg/config"
	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func setupTestAuth(t *testing.T) (*storage.Store, *auth.Manager, func()) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "discopanel-auth-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	cfg := &config.Config{
		Database: config.DatabaseConfig{
			Path: filepath.Join(tmpDir, "test.db"),
		},
		Storage: config.StorageConfig{
			DataDir:   tmpDir,
			BackupDir: filepath.Join(tmpDir, "backups"),
			TempDir:   filepath.Join(tmpDir, "tmp"),
		},
		Auth: config.AuthConfig{
			SessionTimeout: 3600,
			Local: config.LocalConfig{
				Enabled:           true,
				AllowRegistration: true,
			},
		},
	}

	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to create sqlite store: %v", err)
	}

	enforcer, err := rbac.NewEnforcer(store.DB())
	if err != nil {
		store.Close()
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to create enforcer: %v", err)
	}

	mgr, err := auth.NewManager(store, enforcer, &cfg.Auth)
	if err != nil {
		store.Close()
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to create auth manager: %v", err)
	}

	cleanup := func() {
		store.Close()
		os.RemoveAll(tmpDir)
	}

	return store, mgr, cleanup
}

func TestResetPassword(t *testing.T) {
	ctx := context.Background()
	store, mgr, cleanup := setupTestAuth(t)
	defer cleanup()

	// 1. Create a local user
	user, err := mgr.CreateLocalUser(ctx, "testadmin", "admin@example.com", "InitialSecret123!")
	if err != nil {
		t.Fatalf("failed to create local user: %v", err)
	}
	if err := store.AssignRole(ctx, user.Id, "admin", v1.RoleSource_ROLE_SOURCE_LOCAL); err != nil {
		t.Fatalf("failed to assign admin role: %v", err)
	}

	// 2. Login to get an active session
	_, _, token, _, err := mgr.Login(ctx, "testadmin", "InitialSecret123!")
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}

	// 3. Verify session is valid
	sessionUser, err := mgr.ValidateSession(ctx, token)
	if err != nil || sessionUser == nil {
		t.Fatalf("expected valid session, got error: %v", err)
	}

	// 4. Reset password
	newPassword := "NewResetSecret456!"
	if err := mgr.ResetPassword(ctx, user.Id, newPassword); err != nil {
		t.Fatalf("ResetPassword failed: %v", err)
	}

	// 5. Verify old session is now invalidated
	_, err = mgr.ValidateSession(ctx, token)
	if err == nil {
		t.Fatalf("expected session to be invalidated after password reset, but it was still valid")
	}

	// 6. Verify old password no longer works
	_, _, _, _, err = mgr.Login(ctx, "testadmin", "InitialSecret123!")
	if err == nil {
		t.Fatalf("expected login with old password to fail, but it succeeded")
	}

	// 7. Verify new password works
	_, _, newToken, _, err := mgr.Login(ctx, "testadmin", newPassword)
	if err != nil {
		t.Fatalf("login with new password failed: %v", err)
	}
	if newToken == "" {
		t.Fatalf("expected non-empty token")
	}

	// 8. Test resetting for non-existent user
	if err := mgr.ResetPassword(ctx, "non-existent-user-id", "SomePass"); err == nil {
		t.Fatalf("expected error resetting non-existent user, got nil")
	}
}

func TestGetUserByIdentifier(t *testing.T) {
	ctx := context.Background()
	store, mgr, cleanup := setupTestAuth(t)
	defer cleanup()

	user, err := mgr.CreateLocalUser(ctx, "john_doe", "john@example.com", "Password123")
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	// By ID
	foundByID, err := store.GetUserByIdentifier(ctx, user.Id)
	if err != nil {
		t.Fatalf("GetUserByIdentifier by ID failed: %v", err)
	}
	if foundByID.Username != "john_doe" {
		t.Fatalf("expected username john_doe, got %s", foundByID.Username)
	}

	// By username
	foundByName, err := store.GetUserByIdentifier(ctx, "john_doe")
	if err != nil {
		t.Fatalf("GetUserByIdentifier by username failed: %v", err)
	}
	if foundByName.Id != user.Id {
		t.Fatalf("expected ID %s, got %s", user.Id, foundByName.Id)
	}

	// Non existent
	_, err = store.GetUserByIdentifier(ctx, "nobody")
	if err == nil {
		t.Fatalf("expected error for non-existent user, got nil")
	}
}

func TestDeleteSessionsByUser(t *testing.T) {
	ctx := context.Background()
	store, mgr, cleanup := setupTestAuth(t)
	defer cleanup()

	user, err := mgr.CreateLocalUser(ctx, "session_user", "session@example.com", "SecretPass1")
	if err != nil {
		t.Fatalf("failed to create user: %v", err)
	}

	// Manually create two sessions
	sess1 := &v1.Session{Id: "s1", UserId: user.Id, Token: "tok1", ExpiresAt: timestamppb.Now()}
	sess2 := &v1.Session{Id: "s2", UserId: user.Id, Token: "tok2", ExpiresAt: timestamppb.Now()}
	_ = store.CreateSession(ctx, sess1)
	_ = store.CreateSession(ctx, sess2)

	count, _ := store.CountSessions(ctx)
	if count < 2 {
		t.Fatalf("expected at least 2 sessions, got %d", count)
	}

	if err := store.DeleteSessionsByUser(ctx, user.Id); err != nil {
		t.Fatalf("DeleteSessionsByUser failed: %v", err)
	}

	countAfter, _ := store.CountSessions(ctx)
	if countAfter != 0 {
		t.Fatalf("expected 0 sessions after deletion, got %d", countAfter)
	}
}
