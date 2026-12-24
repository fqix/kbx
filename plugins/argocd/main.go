// Command argocd is the Argo CD plugin of Theseus: a page with the sync and
// health of all applications, a panel in an Application's details, and
// actions that sync, refresh and roll it back. It only uses Application objects, through
// Theseus, and never talks to the Argo CD server; so what differs in a
// resource, line by line, is not shown.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
)

// theseus is what the plugin asks of Theseus.
type theseus interface {
	call(method string, params, out any) error
}

func main() {
	log.SetOutput(os.Stderr) // stdout is the protocol; Theseus shows stderr as the plugin's log
	serve(os.Stdin, os.Stdout, handle)
}

func handle(t theseus, method string, raw json.RawMessage) (any, error) {
	var in struct {
		ID         string `json:"id"`
		Connection string `json:"connection"`
		Object     app    `json:"object"`
		Option     string `json:"option"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, err
		}
	}
	switch method {
	case "initialize":
		return struct{}{}, nil
	case "page.render":
		return page(t, in.Connection)
	case "details.render":
		return details(in.Object), nil
	case "action.options":
		if in.ID == "rollback" {
			return rollbackOptions(in.Object)
		}
		return nil, fmt.Errorf("action %s has no options", in.ID)
	case "action.run":
		switch in.ID {
		case "sync":
			return syncApp(t, in.Connection, in.Object.Metadata)
		case "refresh":
			return refresh(t, in.Connection, in.Object.Metadata, "normal")
		case "hard-refresh":
			return refresh(t, in.Connection, in.Object.Metadata, "hard")
		case "rollback":
			return rollback(t, in.Connection, in.Object.Metadata, in.Option)
		}
		return nil, fmt.Errorf("unknown action %s", in.ID)
	}
	return nil, fmt.Errorf("unknown method %s", method)
}
