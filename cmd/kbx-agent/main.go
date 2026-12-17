// kbx-agent runs on the remote host and is started by kbx over an ssh / tsh session.
//
//	kbx-agent serve --stdio            serve an h2c proxy on stdin/stdout
//	kbx-agent contexts [--kubeconfig]  list contexts in the remote kubeconfig
//	kbx-agent version
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/fqix/kbx/internal/agent"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		stdio := fs.Bool("stdio", false, "serve on stdin/stdout")
		_ = fs.Parse(os.Args[2:])
		if !*stdio {
			fmt.Fprintln(os.Stderr, "only --stdio is supported")
			os.Exit(2)
		}
		if err := agent.Serve(os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "kbx-agent:", err)
			os.Exit(1)
		}
	case "contexts":
		fs := flag.NewFlagSet("contexts", flag.ExitOnError)
		kubeconfig := fs.String("kubeconfig", "", "kubeconfig path, default $KUBECONFIG or ~/.kube/config")
		_ = fs.Parse(os.Args[2:])
		infos, err := agent.ListContexts(*kubeconfig)
		if err != nil {
			fmt.Printf("%s %s\n", agent.ErrorPrefix, err)
			os.Exit(1)
		}
		data, _ := json.Marshal(infos)
		fmt.Printf("%s %s\n", agent.ContextsPrefix, data)
	case "version":
		fmt.Println(version)
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: kbx-agent serve --stdio | contexts [--kubeconfig path] | version")
	os.Exit(2)
}
