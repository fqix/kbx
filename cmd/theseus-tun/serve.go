package main

import (
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func newServeCommand(v *viper.Viper) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "serve --uid UID",
		Short: "Run the service in the foreground, as the system does once it is installed",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			uid, err := uidOption(v)
			if err != nil {
				return err
			}
			if err := requireRoot(cmd); err != nil {
				return err
			}
			return serve(uid)
		},
	}
	addUIDFlag(cmd)
	return cmd
}
