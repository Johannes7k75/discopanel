package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func newAuthCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Inspect and update authentication settings",
	}

	cmd.AddCommand(
		newAuthStatusCmd(),
		newAuthSetCmd(),
		newAuthRecoveryKeyCmd(),
	)

	return cmd
}

func newAuthStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Display authentication status and configuration",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			cfg := app.Auth.GetConfig()
			userCount, _ := app.Store.CountUsers(ctx)
			adminCount, _ := app.Store.CountUsersWithRole(ctx, "admin")

			status := map[string]any{
				"local_auth_enabled":       cfg.Local.Enabled,
				"allow_registration":       cfg.Local.AllowRegistration,
				"anonymous_access_enabled": cfg.AnonymousAccess,
				"session_timeout_seconds":  cfg.SessionTimeout,
				"oidc_enabled":             cfg.OIDC.Enabled,
				"user_count":               userCount,
				"admin_count":              adminCount,
			}

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), status)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Local Authentication:  %v\n", cfg.Local.Enabled)
			fmt.Fprintf(out, "Allow Registration:    %v\n", cfg.Local.AllowRegistration)
			fmt.Fprintf(out, "Anonymous Access:      %v\n", cfg.AnonymousAccess)
			fmt.Fprintf(out, "Session Timeout:       %d seconds\n", cfg.SessionTimeout)
			fmt.Fprintf(out, "OIDC Authentication:   %v\n", cfg.OIDC.Enabled)
			fmt.Fprintf(out, "Total Users:           %d\n", userCount)
			fmt.Fprintf(out, "Admin Users:           %d\n", adminCount)
			return nil
		},
	}
}

func newAuthSetCmd() *cobra.Command {
	var (
		localAuth      string
		allowReg       string
		anonAccess     string
		sessionTimeout int32
	)

	cmd := &cobra.Command{
		Use:   "set",
		Short: "Update mutable authentication settings directly in database",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()

			var localPtr *bool
			if localAuth != "" {
				b := strings.EqualFold(localAuth, "true") || localAuth == "1"
				localPtr = &b
			}

			var regPtr *bool
			if allowReg != "" {
				b := strings.EqualFold(allowReg, "true") || allowReg == "1"
				regPtr = &b
			}

			var anonPtr *bool
			if anonAccess != "" {
				b := strings.EqualFold(anonAccess, "true") || anonAccess == "1"
				anonPtr = &b
			}

			var timeoutPtr *int32
			if cmd.Flags().Changed("session-timeout") {
				if sessionTimeout < 300 {
					return fmt.Errorf("session timeout must be at least 300 seconds (5 minutes)")
				}
				timeoutPtr = &sessionTimeout
			}

			if localPtr == nil && regPtr == nil && anonPtr == nil && timeoutPtr == nil {
				return fmt.Errorf("no settings provided to update (use --local, --allow-registration, --anonymous-access, or --session-timeout)")
			}

			if err := app.Auth.UpdateSettings(ctx, localPtr, regPtr, anonPtr, timeoutPtr); err != nil {
				return fmt.Errorf("failed to update auth settings: %w", err)
			}

			fmt.Fprintln(cmd.OutOrStdout(), "Authentication settings updated successfully.")
			return nil
		},
	}

	cmd.Flags().StringVar(&localAuth, "local", "", "Enable or disable local authentication (true|false)")
	cmd.Flags().StringVar(&allowReg, "allow-registration", "", "Enable or disable local user registration (true|false)")
	cmd.Flags().StringVar(&anonAccess, "anonymous-access", "", "Enable or disable anonymous access (true|false)")
	cmd.Flags().Int32Var(&sessionTimeout, "session-timeout", 0, "Session timeout in seconds (minimum 300)")
	return cmd
}

func newAuthRecoveryKeyCmd() *cobra.Command {
	var resetUsers bool
	var force bool

	cmd := &cobra.Command{
		Use:   "recovery-key",
		Short: "View recovery key or execute recovery reset",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()

			if resetUsers {
				if !force {
					fmt.Fprint(cmd.OutOrStdout(), "WARNING: This will delete ALL users, sessions, and roles! Are you sure? (y/N): ")
					scanner := bufio.NewScanner(os.Stdin)
					if scanner.Scan() {
						ans := strings.ToLower(strings.TrimSpace(scanner.Text()))
						if ans != "y" && ans != "yes" {
							fmt.Fprintln(cmd.OutOrStdout(), "Operation cancelled.")
							return nil
						}
					}
				}
				if err := app.Store.ResetAllUsers(ctx); err != nil {
					return fmt.Errorf("failed to reset users: %w", err)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "All user accounts, sessions, and roles have been reset.")
				return nil
			}

			// Read recovery.key from data dir
			keyPath := filepath.Join(app.Config.Storage.DataDir, "recovery.key")
			keyBytes, err := os.ReadFile(keyPath)
			if err != nil {
				fmt.Fprintf(cmd.OutOrStdout(), "No recovery key found on disk at %s (%v)\n", keyPath, err)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Recovery Key on file (%s):\n%s\n", keyPath, strings.TrimSpace(string(keyBytes)))
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&resetUsers, "reset-users", false, "Reset all user accounts and sessions (emergency recovery)")
	cmd.Flags().BoolVarP(&force, "force", "f", false, "Skip confirmation when resetting all users")
	return cmd
}
