// Command theseus-tun is a small background service for Theseus. While the
// user is connected to a cluster's network, it owns a virtual network
// interface, the routes to it and the DNS settings for the cluster's names,
// which takes root. It hands every connection to Theseus and has no access to
// the cluster itself.
//
//	theseus-tun install -uid N   (as root) install or replace the service for a user
//	theseus-tun uninstall        (as root) remove it without a trace
//	theseus-tun serve -uid N     what the service runs
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "theseus-tun:", err)
		os.Exit(1)
	}
}

func command(args []string) error {
	const usage = "usage: theseus-tun install -uid N | uninstall | serve -uid N"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	uid := fs.Int("uid", 0, "the user who may use the service")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("this needs root")
	}
	if args[0] != "uninstall" && *uid <= 0 {
		return errors.New("-uid must be the ID of a user other than root")
	}
	switch args[0] {
	case "install":
		return install(*uid)
	case "uninstall":
		return uninstall()
	case "serve":
		return serve(*uid)
	}
	return errors.New(usage)
}
