package main

import (
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/fqix/theseus/internal/tunctl"
)

// newRootCommand returns the command line. Viper takes each option from its
// flag or else from the environment: --uid is also THESEUS_TUN_UID. It must not
// read configuration files, as the commands run as root: a file that a user can
// change would decide who may use the service.
func newRootCommand() *cobra.Command {
	v := viper.New()
	v.SetEnvPrefix("THESEUS_TUN")
	v.AutomaticEnv()
	cmd := &cobra.Command{
		Use:   "theseus-tun",
		Short: "Background service that connects this computer to cluster networks for Theseus",
		Long: `theseus-tun is the background service behind Theseus's cluster network. It owns
the virtual network interface, its routes and the DNS settings for the
cluster's names. It has no access to the cluster itself.

Theseus installs, updates and removes it when asked to in its side panel.`,
		Version:           strconv.Itoa(tunctl.Version),
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return v.BindPFlags(cmd.Flags()) },
	}
	cmd.AddCommand(newInstallCommand(v), newUninstallCommand(), newServeCommand(v))
	return cmd
}

// requireRoot is the last check of the command line: errors from there on are
// not about how the command is used, so they come without the usage.
func requireRoot(cmd *cobra.Command) error {
	cmd.SilenceUsage = true
	return checkRoot()
}
