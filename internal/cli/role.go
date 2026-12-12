package cli

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

func newRoleCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "role",
		Short: "Manage Discopanel roles and permissions",
	}

	cmd.AddCommand(
		newRoleListCmd(),
		newRoleGetCmd(),
		newRoleCreateCmd(),
		newRoleDeleteCmd(),
	)

	return cmd
}

func newRoleListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all roles",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			roles, err := app.Store.ListRoles(ctx)
			if err != nil {
				return fmt.Errorf("failed to list roles: %w", err)
			}

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), roles)
			}

			w := newTabWriter(cmd.OutOrStdout())
			fmt.Fprintln(w, "NAME\tDESCRIPTION\tSYSTEM")
			for _, r := range roles {
				fmt.Fprintf(w, "%s\t%s\t%v\n", r.Name, r.Description, r.IsSystem)
			}
			return w.Flush()
		},
	}
}

func newRoleGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <name-or-id>",
		Short: "Get details and permissions for a role",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			role, err := findRole(ctx, app, args[0])
			if err != nil {
				return err
			}

			role.Permissions = app.Enforcer.GetPermissionsForRole(role.Name)

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), role)
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "ID:          %s\n", role.Id)
			fmt.Fprintf(out, "Name:        %s\n", role.Name)
			fmt.Fprintf(out, "Description: %s\n", role.Description)
			fmt.Fprintf(out, "System Role: %v\n", role.IsSystem)
			fmt.Fprintln(out, "\nPermissions:")
			if len(role.Permissions) == 0 {
				fmt.Fprintln(out, "  (none)")
			} else {
				w := newTabWriter(out)
				fmt.Fprintln(w, "  RESOURCE\tACTION\tOBJECT")
				for _, p := range role.Permissions {
					res := p.Resource.String()
					act := p.Action.String()
					obj := p.ObjectId
					if obj == "" {
						obj = "*"
					}
					fmt.Fprintf(w, "  %s\t%s\t%s\n", res, act, obj)
				}
				_ = w.Flush()
			}
			return nil
		},
	}
}

func newRoleCreateCmd() *cobra.Command {
	var desc string

	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a custom role",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if name == "" {
				return fmt.Errorf("role name cannot be empty")
			}

			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			// Check if already exists
			if _, err := findRole(ctx, app, name); err == nil {
				return fmt.Errorf("role %q already exists", name)
			}

			role := &v1.Role{
				Id:          uuid.New().String(),
				Name:        name,
				Description: desc,
				IsSystem:    false,
			}

			if err := app.Store.CreateRole(ctx, role); err != nil {
				return fmt.Errorf("failed to create role: %w", err)
			}

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), role)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Role %q created successfully.\n", role.Name)
			return nil
		},
	}

	cmd.Flags().StringVarP(&desc, "description", "d", "", "Role description")
	return cmd
}

func newRoleDeleteCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <name-or-id>",
		Short: "Delete a custom role",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			role, err := findRole(ctx, app, args[0])
			if err != nil {
				return err
			}

			if role.IsSystem {
				return fmt.Errorf("cannot delete built-in system role %q", role.Name)
			}

			if err := app.Store.DeleteRole(ctx, role.Id); err != nil {
				return fmt.Errorf("failed to delete role: %w", err)
			}

			fmt.Fprintf(cmd.OutOrStdout(), "Role %q deleted successfully.\n", role.Name)
			return nil
		},
	}
}

func findRole(ctx context.Context, app *App, nameOrID string) (*v1.Role, error) {
	if r, err := app.Store.GetRole(ctx, nameOrID); err == nil && r != nil {
		return r, nil
	}
	roles, err := app.Store.ListRoles(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range roles {
		if strings.EqualFold(r.Name, nameOrID) {
			return r, nil
		}
	}
	return nil, fmt.Errorf("role %q not found", nameOrID)
}
