package main

import (
	"errors"
	"fmt"
	"os"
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

func addUIDFlag(cmd *cobra.Command) {
	cmd.Flags().Int("uid", 0, "ID of the only user who may use the service (required) [$THESEUS_TUN_UID]")
}

func uidOption(v *viper.Viper) (int, error) {
	// not GetInt, which makes something of any value
	uid, err := strconv.Atoi(v.GetString("uid"))
	if err != nil {
		return 0, fmt.Errorf("--uid: %w", err)
	}
	if uid <= 0 {
		return 0, errors.New("--uid is required and must be the ID of a user other than root")
	}
	return uid, nil
}

// requireRoot is the last check of the command line: errors from there on are
// not about how the command is used, so they come without the usage.
func requireRoot(cmd *cobra.Command) error {
	cmd.SilenceUsage = true
	if os.Geteuid() != 0 {
		return errors.New("this command needs root; run it with sudo")
	}
	return nil
}
