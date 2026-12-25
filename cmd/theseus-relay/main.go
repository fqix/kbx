// Command theseus-relay runs in a cluster, where Theseus creates it for a
// Service. It passes requests to the computers of the users who asked for
// them and the others to the Service's pods; see internal/relay.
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
