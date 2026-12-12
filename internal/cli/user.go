package cli

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/spf13/cobra"
)

func newUserCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage Discopanel users and passwords",
	}

	cmd.AddCommand(
		newUserListCmd(),
		newUserGetCmd(),
		newUserResetPasswordCmd(),
		newUserCreateCmd(),
		newUserUpdateCmd(),
		newUserDeleteCmd(),
		newUserRoleCmd(),
	)

	return cmd
}

func newUserListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all users",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			users, err := app.Store.ListUsers(ctx)
			if err != nil {
				return fmt.Errorf("failed to list users: %w", err)
			}

			for _, u := range users {
				roles, _ := app.Store.GetUserRoleNames(ctx, u.Id)
				u.Roles = roles
			}

			if isJSON(cmd) {
				redacted := make([]*v1.User, len(users))
				for i, u := range users {
					redacted[i] = u.Redact()
				}
				return printJSON(cmd.OutOrStdout(), redacted)
			}

			w := newTabWriter(cmd.OutOrStdout())
			fmt.Fprintln(w, "ID\tUSERNAME\tEMAIL\tROLES\tPROVIDER\tACTIVE\tLAST LOGIN")
			for _, u := range users {
				email := "-"
				if u.Email != nil && *u.Email != "" {
					email = *u.Email
				}
				rolesStr := strings.Join(u.Roles, ",")
				if rolesStr == "" {
					rolesStr = "-"
				}
				lastLogin := formatTimestamp(u.LastLogin)
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%v\t%s\n",
					u.Id,
					u.Username,
					email,
					rolesStr,
					formatProvider(u.AuthProvider),
					u.IsActive,
					lastLogin,
				)
			}
			return w.Flush()
		},
	}
}

func newUserGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <username-or-id>",
		Short: "Show details for a specific user",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			user, err := app.Store.GetUserByIdentifier(ctx, args[0])
			if err != nil {
				return err
			}

			user.Roles, _ = app.Store.GetUserRoleNames(ctx, user.Id)

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), user.Redact())
			}

			out := cmd.OutOrStdout()
			email := "-"
			if user.Email != nil && *user.Email != "" {
				email = *user.Email
			}
			rolesStr := strings.Join(user.Roles, ", ")
			if rolesStr == "" {
				rolesStr = "-"
			}

			fmt.Fprintf(out, "ID:            %s\n", user.Id)
			fmt.Fprintf(out, "Username:      %s\n", user.Username)
			fmt.Fprintf(out, "Email:         %s\n", email)
			fmt.Fprintf(out, "Auth Provider: %s\n", formatProvider(user.AuthProvider))
			fmt.Fprintf(out, "Active:        %v\n", user.IsActive)
			fmt.Fprintf(out, "Roles:         %s\n", rolesStr)
			fmt.Fprintf(out, "Created At:    %s\n", formatTimestamp(user.CreatedAt))
			fmt.Fprintf(out, "Last Login:    %s\n", formatTimestamp(user.LastLogin))
			return nil
		},
	}
}

func newUserResetPasswordCmd() *cobra.Command {
	var password string

	cmd := &cobra.Command{
		Use:   "reset-password <username-or-id>",
		Short: "Reset a user's password directly",
		Long: `Reset a user's password directly in the database without requiring their current password.
If the --password flag is not provided, you will be securely prompted for a new password.
All existing active sessions for this user will be revoked immediately.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			user, err := app.Store.GetUserByIdentifier(ctx, args[0])
			if err != nil {
				return err
			}

			newPassword := password
			if newPassword == "" {
				newPassword, err = promptNewPassword()
				if err != nil {
					return err
				}
			}

			if err := app.Auth.ResetPassword(ctx, user.Id, newPassword); err != nil {
				return fmt.Errorf("failed to reset password: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Successfully reset password for user %q (ID: %s).\n", user.Username, user.Id)
			fmt.Fprintln(cmd.OutOrStdout(), "All active sessions for this user have been invalidated.")
			return nil
		},
	}

	cmd.Flags().StringVarP(&password, "password", "p", "", "New password (prompted interactively if omitted)")
	return cmd
}

func newUserCreateCmd() *cobra.Command {
	var (
		password string
		email    string
		roles    []string
	)

	cmd := &cobra.Command{
		Use:   "create <username>",
		Short: "Create a new local user",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			username := args[0]
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()

			// Check if username already exists
			if _, err := app.Store.GetUserByUsernameAndProvider(ctx, username, v1.AuthProvider_AUTH_PROVIDER_LOCAL); err == nil {
				return fmt.Errorf("user %q already exists", username)
			}

			pwd := password
			if pwd == "" {
				pwd, err = promptNewPassword()
				if err != nil {
					return err
				}
			}

			user, err := app.Auth.CreateLocalUser(ctx, username, email, pwd)
			if err != nil {
				return fmt.Errorf("failed to create user: %w", err)
			}

			// Assign specified roles or defaults
			if len(roles) > 0 {
				for _, r := range roles {
					r = strings.TrimSpace(r)
					if r != "" {
						_ = app.Store.AssignRole(ctx, user.Id, r, v1.RoleSource_ROLE_SOURCE_LOCAL)
					}
				}
			} else {
				// If first user, make admin, else default roles
				userCount, _ := app.Store.CountUsers(ctx)
				if userCount <= 1 {
					_ = app.Store.AssignRole(ctx, user.Id, "admin", v1.RoleSource_ROLE_SOURCE_LOCAL)
				} else {
					defaultRoles, _ := app.Store.GetDefaultRoles(ctx)
					for _, dr := range defaultRoles {
						_ = app.Store.AssignRole(ctx, user.Id, dr.Name, v1.RoleSource_ROLE_SOURCE_LOCAL)
					}
				}
			}

			user.Roles, _ = app.Store.GetUserRoleNames(ctx, user.Id)

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), user.Redact())
			}

			fmt.Fprintf(cmd.OutOrStdout(), "User %q (ID: %s) created successfully with roles: %s\n",
				user.Username, user.Id, strings.Join(user.Roles, ", "))
			return nil
		},
	}

	cmd.Flags().StringVarP(&password, "password", "p", "", "Password for the new user (prompted if omitted)")
	cmd.Flags().StringVarP(&email, "email", "e", "", "Email address")
	cmd.Flags().StringSliceVarP(&roles, "roles", "r", nil, "Comma-separated roles (defaults to 'admin' if first user)")
	return cmd
}

func newUserUpdateCmd() *cobra.Command {
	var (
		email    string
		active   bool
		inactive bool
	)

	cmd := &cobra.Command{
		Use:   "update <username-or-id>",
		Short: "Update user properties (email, active status)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("email") && !cmd.Flags().Changed("active") && !cmd.Flags().Changed("inactive") {
				return fmt.Errorf("no update flags provided (use --email, --active, or --inactive)")
			}
			if active && inactive {
				return fmt.Errorf("cannot specify both --active and --inactive")
			}

			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			user, err := app.Store.GetUserByIdentifier(ctx, args[0])
			if err != nil {
				return err
			}

			if cmd.Flags().Changed("email") {
				if email == "" {
					user.Email = nil
				} else {
					user.Email = &email
				}
			}

			if active {
				user.IsActive = true
			} else if inactive {
				user.IsActive = false
			}

			if err := app.Store.UpdateUser(ctx, user); err != nil {
				return fmt.Errorf("failed to update user: %w", err)
			}

			user.Roles, _ = app.Store.GetUserRoleNames(ctx, user.Id)

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), user.Redact())
			}

			fmt.Fprintf(cmd.OutOrStdout(), "User %q (ID: %s) updated successfully.\n", user.Username, user.Id)
			return nil
		},
	}

	cmd.Flags().StringVarP(&email, "email", "e", "", "Set or update email address")
	cmd.Flags().BoolVar(&active, "active", false, "Mark user as active")
	cmd.Flags().BoolVar(&inactive, "inactive", false, "Mark user as inactive")
	return cmd
}

func newUserDeleteCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "delete <username-or-id>",
		Short: "Delete a user account",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			user, err := app.Store.GetUserByIdentifier(ctx, args[0])
			if err != nil {
				return err
			}

			// Ensure we are not deleting the last admin
			roles, _ := app.Store.GetUserRoleNames(ctx, user.Id)
			if slices.Contains(roles, "admin") {
				admins, err := app.Store.CountUsersWithRole(ctx, "admin")
				if err == nil && admins <= 1 {
					return fmt.Errorf("cannot delete the last admin account (%s)", user.Username)
				}
			}

			if !force {
				fmt.Fprintf(cmd.OutOrStdout(), "Are you sure you want to delete user %q (ID: %s)? (y/N): ", user.Username, user.Id)
				scanner := bufio.NewScanner(os.Stdin)
				if scanner.Scan() {
					ans := strings.ToLower(strings.TrimSpace(scanner.Text()))
					if ans != "y" && ans != "yes" {
						fmt.Fprintln(cmd.OutOrStdout(), "Operation cancelled.")
						return nil
					}
				}
			}

			_ = app.Store.DeleteSessionsByUser(ctx, user.Id)
			if err := app.Store.DeleteUser(ctx, user.Id); err != nil {
				return fmt.Errorf("failed to delete user: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "User %q (ID: %s) deleted successfully.\n", user.Username, user.Id)
			return nil
		},
	}

	cmd.Flags().BoolVarP(&force, "force", "f", false, "Skip deletion confirmation prompt")
	return cmd
}

func newUserRoleCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "role",
		Short: "Manage role assignments for a user",
	}

	cmd.AddCommand(
		&cobra.Command{
			Use:   "add <username-or-id> <role-name>",
			Short: "Assign a role to a user",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				app, err := getApp(cmd)
				if err != nil {
					return err
				}
				defer app.Close()

				ctx := context.Background()
				user, err := app.Store.GetUserByIdentifier(ctx, args[0])
				if err != nil {
					return err
				}

				roleName := args[1]
				if err := app.Store.AssignRole(ctx, user.Id, roleName, v1.RoleSource_ROLE_SOURCE_LOCAL); err != nil {
					return fmt.Errorf("failed to assign role: %w", err)
				}

				fmt.Fprintf(cmd.OutOrStdout(), "Role %q assigned to user %q (ID: %s).\n", roleName, user.Username, user.Id)
				return nil
			},
		},
		&cobra.Command{
			Use:   "remove <username-or-id> <role-name>",
			Short: "Remove a role from a user",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				app, err := getApp(cmd)
				if err != nil {
					return err
				}
				defer app.Close()

				ctx := context.Background()
				user, err := app.Store.GetUserByIdentifier(ctx, args[0])
				if err != nil {
					return err
				}

				roleName := args[1]
				if roleName == "admin" {
					admins, err := app.Store.CountUsersWithRole(ctx, "admin")
					if err == nil && admins <= 1 {
						return fmt.Errorf("cannot remove admin role from the last admin user")
					}
				}

				if err := app.Store.UnassignRole(ctx, user.Id, roleName); err != nil {
					return fmt.Errorf("failed to remove role: %w", err)
				}

				fmt.Fprintf(cmd.OutOrStdout(), "Role %q removed from user %q (ID: %s).\n", roleName, user.Username, user.Id)
				return nil
			},
		},
	)

	return cmd
}

func formatProvider(p v1.AuthProvider) string {
	switch p {
	case v1.AuthProvider_AUTH_PROVIDER_LOCAL:
		return "local"
	case v1.AuthProvider_AUTH_PROVIDER_OIDC:
		return "oidc"
	case v1.AuthProvider_AUTH_PROVIDER_ANONYMOUS:
		return "anonymous"
	case v1.AuthProvider_AUTH_PROVIDER_NONE:
		return "none"
	case v1.AuthProvider_AUTH_PROVIDER_MODULE:
		return "module"
	default:
		return strings.ToLower(strings.TrimPrefix(p.String(), "AUTH_PROVIDER_"))
	}
}
