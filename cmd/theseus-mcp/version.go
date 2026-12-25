package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// newVersionCommand prints nothing but the version: Theseus runs it to find
// out which theseus-mcp is installed.
func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), version)
			return err
		},
	}
}
