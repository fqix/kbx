package localproxy

import (
	"net/http/httptest"
	"testing"
)

func TestSubresource(t *testing.T) {
	cases := map[string]string{
		"/api/v1/namespaces":                               "",
		"/api/v1/namespaces/proxy":                         "",
		"/api/v1/namespaces/x/finalize":                    "finalize",
		"/api/v1/namespaces/proxy/pods":                    "pods", // same shape as namespaces/{name}/{sub}; the third segment is returned, which is harmless
		"/api/v1/namespaces/default/pods/p1":               "",
		"/api/v1/namespaces/default/pods/p1/exec":          "exec",
		"/api/v1/namespaces/default/pods/p1/log":           "log",
		"/api/v1/namespaces/default/services/s:80/proxy/x": "proxy",
		"/api/v1/nodes/n1/proxy/metrics":                   "proxy",
		"/api/v1/nodes/n1":                                 "",
		"/api/v1/proxy/nodes/n1":                           "proxy",
		"/apis/apps/v1/namespaces/d/deployments/x/scale":   "scale",
		"/apis/apps/v1/deployments":                        "",
		"/version":                                         "",
	}
	for p, want := range cases {
		if got := subresource(p); got != want {
			t.Errorf("subresource(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestReadOnlyViolation(t *testing.T) {
	cases := []struct {
		method, path, upgrade string
		denied                bool
	}{
		{"GET", "/api/v1/namespaces/default/pods", "", false},
		{"GET", "/api/v1/namespaces/default/pods/p/log", "", false},
		{"HEAD", "/version", "", false},
		{"POST", "/api/v1/namespaces/default/pods", "", true},
		{"DELETE", "/api/v1/namespaces/default/pods/p", "", true},
		{"GET", "/api/v1/namespaces/default/pods/p/exec", "", true},
		{"GET", "/api/v1/namespaces/default/pods/p/attach", "", true},
		{"GET", "/api/v1/namespaces/default/pods/p/portforward", "", true},
		{"GET", "/api/v1/namespaces/default/pods", "websocket", true},
		// Prometheus queries through the service proxy, and nothing else of the proxy
		{"GET", "/api/v1/namespaces/monitoring/services/prometheus-k8s:web/proxy/api/v1/query_range", "", false},
		{"GET", "/api/v1/namespaces/monitoring/services/prom:9090/proxy/prometheus/api/v1/query", "", false},
		{"POST", "/api/v1/namespaces/monitoring/services/prom:9090/proxy/api/v1/query", "", true},
		{"GET", "/api/v1/namespaces/monitoring/services/prom:9090/proxy/api/v1/admin/tsdb/snapshot", "", true},
		{"GET", "/api/v1/namespaces/monitoring/services/prom:9090/proxy/../api/v1/query", "", true},
		{"GET", "/api/v1/namespaces/default/pods/p/proxy/api/v1/query", "", true},
		// queries of Loki and Tempo
		{"GET", "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/query_range", "", false},
		{"GET", "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/label/app/values", "", false},
		{"GET", "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/label/../values", "", true},
		{"POST", "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/push", "", true},
		{"GET", "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/delete", "", true},
		{"GET", "/api/v1/namespaces/obs/services/tempo:3200/proxy/api/v2/traces/abc123", "", false},
		{"GET", "/api/v1/namespaces/obs/services/https:tempo-x-gateway:8080/proxy/api/traces/v1/dev/tempo/api/search", "", false},
		{"GET", "/api/v1/namespaces/obs/services/tempo:3200/proxy/api/v2/search/tag/resource.service.name/values", "", false},
		{"GET", "/api/v1/namespaces/obs/services/tempo:3200/proxy/status/config", "", true},
		{"GET", "/api/v1/namespaces/obs/services/tempo:3200/proxy/api/search", "websocket", true},
		// access reviews change nothing
		{"POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", "", false},
		{"POST", "/apis/authorization.k8s.io/v1/subjectaccessreviews", "", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "http://x"+c.path, nil)
		if c.upgrade != "" {
			r.Header.Set("Upgrade", c.upgrade)
		}
		if got := readOnlyViolation(r, c.path) != ""; got != c.denied {
			t.Errorf("%s %s upgrade=%q: denied=%v, want %v", c.method, c.path, c.upgrade, got, c.denied)
		}
	}
}
