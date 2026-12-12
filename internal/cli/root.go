package cli

import (
	"fmt"
	"strings"

	"github.com/discohaus/discopanel/pkg/config"
	"github.com/spf13/cobra"
)

var (
	configPathFlag string
	dbPathFlag     string
	jsonOutputFlag bool
)

// NewRootCmd constructs the primary cobra command for the CLI.
func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "discopanel",
		Short: "Discopanel server daemon and direct management CLI",
		Long: `Discopanel provides an HTTP/RPC server daemon and direct offline management.
Run "discopanel start" (or "discopanel" without subcommands) to launch the panel daemon.
Run subcommands (such as "user", "role", "auth", "server") to directly manage the panel offline.`,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if serverRunner != nil {
				configPath, _ := cmd.Flags().GetString("config")
				return serverRunner(configPath)
			}
			return cmd.Help()
		},
	}

	cmd.PersistentFlags().StringVarP(&configPathFlag, "config", "c", "", "Path to config file (searches default locations if empty)")
	cmd.PersistentFlags().StringVar(&dbPathFlag, "db", "", "Path to SQLite database (overrides config database.path)")
	cmd.PersistentFlags().BoolVar(&jsonOutputFlag, "json", false, "Output results in JSON format")

	cmd.AddCommand(
		newStartCmd(),
		newUserCmd(),
		newRoleCmd(),
		newServerCmd(),
		newAuthCmd(),
		newVersionCmd(),
	)

	return cmd
}

// Execute runs the root command.
func Execute() error {
	return NewRootCmd().Execute()
}

// IsSubcommand checks whether an argument corresponds to a CLI subcommand.
func IsSubcommand(arg string) bool {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "start", "serve", "run", "user", "role", "server", "auth", "settings", "version", "cli", "help", "--help", "-h":
		return true
	default:
		return false
	}
}

func getApp(cmd *cobra.Command) (*App, error) {
	configPath, _ := cmd.Flags().GetString("config")
	dbPath, _ := cmd.Flags().GetString("db")
	return InitApp(configPath, dbPath)
}

func isJSON(cmd *cobra.Command) bool {
	json, _ := cmd.Flags().GetBool("json")
	return json
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print Discopanel CLI version",
		Run: func(cmd *cobra.Command, args []string) {
			v := config.AppVersion()
			if v == "" {
				v = "dev"
			}
			if isJSON(cmd) {
				_ = printJSON(cmd.OutOrStdout(), map[string]string{"version": v})
				return
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Discopanel CLI version %s\n", v)
		},
	}
}
