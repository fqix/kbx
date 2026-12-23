package localproxy

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/fqix/theseus/internal/model"
)

// Subresources denied on read-only connections: each can run commands or open connections in the cluster.
var deniedSubresources = map[string]bool{
	"exec":        true,
	"attach":      true,
	"portforward": true,
	"proxy":       true,
}

// Reviews that only ask the authorizer a question; creating them changes nothing.
var reviewPaths = map[string]bool{
	"/apis/authorization.k8s.io/v1/selfsubjectaccessreviews": true,
	"/apis/authorization.k8s.io/v1/selfsubjectrulesreviews":  true,
}

// promQuery matches Prometheus queries through the service proxy, which
// read-only connections allow so Theseus can draw metrics: only GET of the query
// endpoints, under an optional route prefix.
var promQuery = regexp.MustCompile(`^/api/v1/namespaces/[a-z0-9-]+/services/[a-z0-9.:-]+/proxy(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*/api/v1/(query|query_range)$`)

// logTraceQuery matches the queries of Loki and Tempo in the same way.
var logTraceQuery = regexp.MustCompile(`^/api/v1/namespaces/[a-z0-9-]+/services/[a-z0-9.:-]+/proxy(/[A-Za-z0-9_-][A-Za-z0-9._-]*)*` +
	`(/loki/api/v1/(labels|label/[A-Za-z0-9_][^/]*/values|query_range)|/api/v2/traces/[A-Za-z0-9]+|/api/search|/api/v2/search/tags|/api/v2/search/tag/[A-Za-z0-9_][^/]*/values)$`)

// readOnlyViolation reports why a request is denied on a read-only connection, or "" if it is allowed.
func readOnlyViolation(r *http.Request, apiPath string) string {
	if r.Method == http.MethodPost && reviewPaths[apiPath] && r.URL.RawQuery == "" {
		return ""
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return "method not allowed: " + r.Method
	}
	if r.Method == http.MethodGet && (promQuery.MatchString(apiPath) || logTraceQuery.MatchString(apiPath)) && r.Header.Get("Upgrade") == "" {
		return ""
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

// ReadOnlyError says why a connection is read-only, and what to do about it.
func ReadOnlyError(c *model.Connection) error {
	if c.Mode == model.ModeSSHKubectl {
		return fmt.Errorf("%s runs kubectl get on an SSH host, which is read-only; use another connection mode to change it from Theseus", c.Name)
	}
	return fmt.Errorf("%s is marked production, which is read-only; clear the mark in its settings, or in its environment, to change it from Theseus", c.Name)
}
