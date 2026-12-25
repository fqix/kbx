//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// user is the ID of a user.
type user = int

const (
	userArg = "--uid UID"
	// installExample is how to install the service by hand.
	installExample = `sudo theseus-tun install --uid "$(id -u)"`
	removeExample  = "sudo theseus-tun uninstall"
)

func addUserFlag(cmd *cobra.Command) {
	cmd.Flags().Int("uid", 0, "ID of the only user who may use the service (required) [$THESEUS_TUN_UID]")
}

// userOption returns the user of the option that addUserFlag adds.
func userOption(v *viper.Viper) (user, error) {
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

func checkRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("this command needs root; run it with sudo")
	}
	return nil
}
