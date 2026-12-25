package main

import "github.com/spf13/cobra"

func newUninstallCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "uninstall",
		Short:   "Remove the service without a trace",
		Example: "  sudo theseus-tun uninstall",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireRoot(cmd); err != nil {
				return err
			}
			return uninstall()
		},
	}
}
