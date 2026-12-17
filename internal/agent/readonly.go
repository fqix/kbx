package agent

import (
	"net/http"
	"strings"
)

// Subresources denied on read-only connections: each can run commands or open connections in the cluster.
var deniedSubresources = map[string]bool{
	"exec":        true,
	"attach":      true,
	"portforward": true,
	"proxy":       true,
}

// readOnlyViolation reports why a request is denied on a read-only connection, or "" if it is allowed.
// apiPath is the API path with the /k8s/<id> prefix removed.
func readOnlyViolation(r *http.Request, apiPath string) string {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "method not allowed: " + r.Method
	}
	if r.Header.Get("Upgrade") != "" || strings.EqualFold(r.Header.Get("Connection"), "upgrade") {
		return "protocol upgrade not allowed"
	}
	if sub := subresource(apiPath); deniedSubresources[sub] {
		return "subresource not allowed: " + sub
	}
	return ""
}

// subresource returns the subresource name in an API path, or "" if there is none.
//
//	/api/v1/namespaces/{ns}/{resource}/{name}/{sub}
//	/apis/{group}/{version}/namespaces/{ns}/{resource}/{name}/{sub}
//	/api/v1/{resource}/{name}/{sub} (cluster-scoped, e.g. nodes/{name}/proxy)
func subresource(apiPath string) string {
	segs := strings.Split(strings.Trim(apiPath, "/"), "/")
	switch {
	case len(segs) >= 2 && segs[0] == "api":
		segs = segs[2:]
	case len(segs) >= 3 && segs[0] == "apis":
		segs = segs[3:]
	default:
		return ""
	}
	if len(segs) >= 1 && segs[0] == "proxy" { // legacy /api/v1/proxy/...
		return "proxy"
	}
	if len(segs) >= 2 && segs[0] == "namespaces" {
		switch len(segs) {
		case 3: // namespaces/{name}/{sub} (e.g. finalize) looks the same as namespaces/{ns}/{resource};
			// no resource is named exec/attach/portforward/proxy, so taking the third segment is safe
			return segs[2]
		case 2, 4: // the namespace itself, or namespaces/{ns}/{resource}/{name}
			return ""
		default: // namespaces/{ns}/{resource}/{name}/{sub}[/...]
			return segs[4]
		}
	}
	if len(segs) >= 3 {
		return segs[2]
	}
	return ""
}
