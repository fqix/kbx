package main

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newInstallCommand(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "install " + userArg,
		Short:   "Install the service for a user, or replace an older one",
		Example: "  " + installExample,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			u, err := userOption(v)
			if err != nil {
				return err
			}
			if err := requireRoot(cmd); err != nil {
				return err
			}
			return install(u)
		},
	}
	addUserFlag(cmd)
	return cmd
}
