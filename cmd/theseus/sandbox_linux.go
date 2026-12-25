package main

import (
	"errors"
	"os"
)

// checkSandbox says why Theseus's interface cannot start here, or returns nil.
//
// WebKitGTK runs its web processes in a sandbox made of user namespaces, and
// stops the whole program when it cannot build it. Ubuntu 24.04 and later let
// only programs with an AppArmor profile create user namespaces. The .deb
// brings a profile for /opt/theseus/theseus; a copy elsewhere (the tar.gz) has
// none, and only an administrator can add one.
func checkSandbox(exe string) error {
	// the restriction is not for root, and with this variable (anything but 0) WebKitGTK builds no sandbox
	if v := os.Getenv("WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS"); os.Geteuid() == 0 || v != "" && v != "0" {
		return nil
	}
	restrict, _ := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns")
	label, err := os.ReadFile("/proc/self/attr/apparmor/current")
	if err != nil {
		label, _ = os.ReadFile("/proc/self/attr/current")
	}
	if !sandboxBlocked(string(restrict), string(label)) {
		return nil
	}
	return errors.New(sandboxHelp(exe, os.Getuid()))
}
