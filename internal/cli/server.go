package cli

import (
	"context"
	"fmt"
	"strings"

	v1 "github.com/discohaus/discopanel/pkg/proto/discopanel/v1"
	"github.com/spf13/cobra"
)

func newServerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Inspect Discopanel servers directly from database",
	}

	cmd.AddCommand(
		newServerListCmd(),
		newServerGetCmd(),
	)

	return cmd
}

func newServerListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List all configured servers",
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			servers, err := app.Store.ListServers(ctx)
			if err != nil {
				return fmt.Errorf("failed to list servers: %w", err)
			}

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), servers)
			}

			w := newTabWriter(cmd.OutOrStdout())
			fmt.Fprintln(w, "ID\tNAME\tSTATUS\tPORT\tCONTAINER ID\tAUTO-START")
			for _, s := range servers {
				cid := s.ContainerId
				if len(cid) > 12 {
					cid = cid[:12]
				} else if cid == "" {
					cid = "-"
				}
				status := strings.ToLower(strings.TrimPrefix(s.Status.String(), "SERVER_STATUS_"))
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%v\n",
					s.Id, s.Name, status, s.Port, cid, s.AutoStart)
			}
			return w.Flush()
		},
	}
}

func newServerGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <name-or-id>",
		Short: "Get configuration details for a server",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app, err := getApp(cmd)
			if err != nil {
				return err
			}
			defer app.Close()

			ctx := context.Background()
			server, err := findServer(ctx, app, args[0])
			if err != nil {
				return err
			}

			if isJSON(cmd) {
				return printJSON(cmd.OutOrStdout(), server)
			}

			out := cmd.OutOrStdout()
			cid := server.ContainerId
			if cid == "" {
				cid = "-"
			}
			status := strings.ToLower(strings.TrimPrefix(server.Status.String(), "SERVER_STATUS_"))

			fmt.Fprintf(out, "ID:           %s\n", server.Id)
			fmt.Fprintf(out, "Name:         %s\n", server.Name)
			fmt.Fprintf(out, "Status:       %s\n", status)
			fmt.Fprintf(out, "Port:         %d\n", server.Port)
			fmt.Fprintf(out, "Auto-Start:   %v\n", server.AutoStart)
			fmt.Fprintf(out, "Container ID: %s\n", cid)
			if len(server.ProxyHostnames) > 0 {
				fmt.Fprintf(out, "Hostnames:    %s\n", strings.Join(server.ProxyHostnames, ", "))
			}
			fmt.Fprintf(out, "Created At:   %s\n", formatTimestamp(server.CreatedAt))
			return nil
		},
	}
}

func findServer(ctx context.Context, app *App, nameOrID string) (*v1.Server, error) {
	if s, err := app.Store.GetServer(ctx, nameOrID); err == nil && s != nil {
		return s, nil
	}
	servers, err := app.Store.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range servers {
		if strings.EqualFold(s.Name, nameOrID) {
			return s, nil
		}
	}
	return nil, fmt.Errorf("server %q not found", nameOrID)
}
