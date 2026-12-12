package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

var serverRunner func(configPath string) error

// SetServerRunner registers the callback that starts the Discopanel HTTP/RPC server daemon.
func SetServerRunner(runner func(configPath string) error) {
	serverRunner = runner
}

func newStartCmd() *cobra.Command {
	var configPath string

	cmd := &cobra.Command{
		Use:     "start",
		Aliases: []string{"serve", "run"},
		Short:   "Start the Discopanel HTTP and RPC server daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			if serverRunner == nil {
				return errors.New("server runner is not configured")
			}
			if configPath == "" {
				configPath, _ = cmd.Flags().GetString("config")
			}
			return serverRunner(configPath)
		},
	}

	cmd.Flags().StringVarP(&configPath, "config", "c", "", "Path to config file (searches default locations if empty)")
	return cmd
}
