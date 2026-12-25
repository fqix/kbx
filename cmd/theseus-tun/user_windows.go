package main

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"golang.org/x/sys/windows"
)

// user is the security identifier (SID) of a user.
type user = *windows.SID

const (
	userArg = "--sid SID"
	// installExample is how to install the service by hand.
	installExample = "theseus-tun install --sid S-1-5-21-1004336348-1177238915-682003330-1001"
	removeExample  = "theseus-tun uninstall"
)

// personalSID matches the accounts of people, in Windows or a domain or in
// Entra ID, and not those that stand for many, such as Everyone.
var personalSID = regexp.MustCompile(`^S-1-(5-21|12-1)-[0-9]+-[0-9]+-[0-9]+-[0-9]+$`)

func addUserFlag(cmd *cobra.Command) {
	cmd.Flags().String("sid", "", "security identifier of the only user who may use the service, as whoami /user shows it (required) [$THESEUS_TUN_SID]")
}

// userOption returns the user of the option that addUserFlag adds.
func userOption(v *viper.Viper) (user, error) {
	s := v.GetString("sid")
	if !personalSID.MatchString(s) {
		return nil, errors.New("--sid is required and must be the security identifier of a user")
	}
	sid, err := windows.StringToSid(s)
	if err != nil {
		return nil, fmt.Errorf("--sid: %w", err)
	}
	return sid, nil
}

func checkRoot() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("this command needs an administrator; run it in a terminal that was opened as administrator")
	}
	return nil
}
