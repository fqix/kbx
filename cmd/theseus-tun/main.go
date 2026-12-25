// Command theseus-tun is a small background service for Theseus. While the
// user is connected to a cluster's network, it owns a virtual network
// interface, the routes to it and the DNS settings for the cluster's names,
// which takes root. It hands every connection to Theseus and has no access to
// the cluster itself.
package main

import (
	"log"
	"os"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if err := newRootCommand().Execute(); err != nil {
		os.Exit(1)
	}
}
