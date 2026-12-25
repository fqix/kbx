package main

import (
	"github.com/spf13/cobra"

	"github.com/fqix/theseus/internal/cli"
)

// newRootCommand returns the command line, which calls serve with the data
// directory. MCP clients start theseus-mcp without arguments, and then
// standard output belongs to the protocol: errors go to standard error.
func newRootCommand(serve func(dir string) error) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "theseus-mcp",
		Short: "MCP server for the Kubernetes connections in Theseus",
		Long: `theseus-mcp serves Kubernetes tools over standard input and output to MCP
clients such as Claude Code. It uses the connections and permissions
configured in Theseus, and is read-only by default.

MCP clients start it without arguments.`,
		Args:              cobra.NoArgs,
		Version:           version,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	dataDir := cli.DataDirFlag(cmd)
	cmd.RunE = func(*cobra.Command, []string) error {
		cmd.SilenceUsage = true // errors from here on are not about how it is used
		dir, err := dataDir()
		if err != nil {
			return err
		}
		return serve(dir)
	}
	cmd.SetErrPrefix("theseus-mcp:")
	cmd.SetVersionTemplate("{{.Version}}\n") // the same as the version command
	cmd.AddCommand(newVersionCommand())
	return cmd
}
