package main

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newInstallCommand(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "install --uid UID",
		Short:   "Install the service for a user, or replace an older one",
		Example: `  sudo theseus-tun install --uid "$(id -u)"`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			uid, err := uidOption(v)
			if err != nil {
				return err
			}
			if err := requireRoot(cmd); err != nil {
				return err
			}
			return install(uid)
		},
	}
	addUIDFlag(cmd)
	return cmd
}
