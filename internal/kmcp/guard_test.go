package kmcp

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
)

type fakeTransport struct {
	body string
	reqs []string
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.reqs = append(f.reqs, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.URL.RawQuery))
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(f.body))}, nil
}

type mapper struct{ *meta.DefaultRESTMapper }

func (mapper) Reset() {}

func testGuard(m mode, cp model.ConnPolicy, body string) (*guard, *fakeTransport) {
	rm := meta.NewDefaultRESTMapper(nil)
	rm.Add(schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, meta.RESTScopeNamespace)
	rm.Add(schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, meta.RESTScopeNamespace)
	rm.Add(schema.GroupVersionKind{Version: "v1", Kind: "Node"}, meta.RESTScopeRoot)
	f := &fakeTransport{body: body}
	return &guard{next: f, mode: m, c: Cluster{
		Connection: &model.Connection{ID: "c", Name: "dev"},
		Policy:     policy.New(model.MCPPolicy{Mode: model.MCPReadWrite, Connections: map[string]model.ConnPolicy{"c": cp}}),
		Clients:    &cluster.Clients{Mapper: mapper{rm}},
	}}, f
}

func TestGuardRefuses(t *testing.T) {
	shop := model.ConnPolicy{Namespaces: []string{"shop"}}
	for _, c := range []struct {
		name, method, path string
		mode               mode
		cp                 model.ConnPolicy
		upgrade, refused   bool
	}{
		{name: "read", method: "GET", path: "/api/v1/namespaces/shop/pods/p/log", cp: shop},
		{name: "another namespace", method: "GET", path: "/api/v1/namespaces/other/pods", cp: shop, refused: true},
		{name: "all namespaces", method: "GET", path: "/api/v1/pods", cp: shop, refused: true},
		{name: "nodes", method: "GET", path: "/api/v1/nodes", cp: shop}, // readable by default
		{name: "cluster-scoped", method: "GET", path: "/api/v1/persistentvolumes", cp: shop, refused: true},
		{name: "denied logs", method: "GET", path: "/api/v1/namespaces/shop/pods/p/log", cp: model.ConnPolicy{DeniedResources: []string{"pods/log"}}, refused: true},
		{name: "not a resource", method: "GET", path: "/metrics", refused: true},
		{name: "legacy watch", method: "GET", path: "/api/v1/watch/secrets", refused: true},
		{name: "dots", method: "GET", path: "/api/v1/namespaces/shop/../other/pods", refused: true},
		{name: "exec", method: "GET", path: "/api/v1/namespaces/shop/pods/p/exec", mode: writing, refused: true},
		{name: "service proxy", method: "GET", path: "/api/v1/namespaces/shop/services/s/proxy/x", mode: writing, refused: true},
		{name: "upgrade", method: "GET", path: "/apis/subresources.kubevirt.io/v1/namespaces/shop/virtualmachineinstances/v/vnc", upgrade: true, refused: true},
		{name: "a read tool that writes", method: "POST", path: "/api/v1/namespaces/shop/pods", mode: reading, refused: true},
		{name: "a read tool that deletes", method: "DELETE", path: "/api/v1/namespaces/shop/pods/p", mode: reading, refused: true},
	} {
		g, f := testGuard(c.mode, c.cp, `{}`)
		req, err := http.NewRequest(c.method, "https://x"+c.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if c.upgrade {
			req.Header.Set("Upgrade", "websocket")
		}
		if _, err := g.RoundTrip(req); (err != nil) != c.refused || c.refused && len(f.reqs) > 0 {
			t.Errorf("%s: refused = %v (%v), sent %q", c.name, err != nil, err, f.reqs)
		}
	}
}

func TestGuardMasksSecrets(t *testing.T) {
	const one = `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"s"},"data":{"k":"aHVudGVyMg=="}}`
	const list = `{"apiVersion":"v1","kind":"SecretList","items":[{"metadata":{"name":"s"},"data":{"k":"aHVudGVyMg=="}}]}`
	const table = `{"apiVersion":"meta.k8s.io/v1","kind":"Table","rows":[{"object":{"data":{"k":"aHVudGVyMg=="}}}]}`
	for name, c := range map[string]struct {
		path, body string
		show, ok   bool
	}{
		"object":        {"/api/v1/namespaces/shop/secrets/s", one, false, true},
		"list":          {"/api/v1/namespaces/shop/secrets", list, false, true},
		"table":         {"/api/v1/namespaces/shop/secrets", table, false, false},
		"not JSON":      {"/api/v1/namespaces/shop/secrets/s", "k8s\x00aHVudGVyMg==", false, false},
		"watch":         {"/api/v1/namespaces/shop/secrets?watch=true", one, false, false},
		"user shows it": {"/api/v1/namespaces/shop/secrets/s", one, true, true},
	} {
		g, _ := testGuard(reading, model.ConnPolicy{ShowSecretValues: c.show}, c.body)
		req, _ := http.NewRequest("GET", "https://x"+c.path, nil)
		resp, err := g.RoundTrip(req)
		if (err == nil) != c.ok {
			t.Errorf("%s: error %v", name, err)
		}
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(b), "aHVudGVyMg==") != c.show || !c.show && !strings.Contains(string(b), "7 bytes") {
			t.Errorf("%s: got %s", name, b)
		}
	}
}

// Nothing without a dry run is sent during a preview.
func TestGuardPreview(t *testing.T) {
	for path, sent := range map[string]bool{
		"/apis/tekton.dev/v1/namespaces/shop/pipelineruns":                                          true,
		"/apis/subresources.kubevirt.io/v1/namespaces/shop/virtualmachineinstances/v/pause":         false,
		"/apis/subresources.template.kubevirt.io/v1beta1/namespaces/shop/virtualmachinetemplates/x": false,
		"/apis/example.com/v1/namespaces/shop/things":                                               false,
	} {
		g, f := testGuard(previewing, model.ConnPolicy{}, `{"apiVersion":"tekton.dev/v1","kind":"PipelineRun","metadata":{"name":"a-1","generateName":"a-"}}`)
		req, _ := http.NewRequest("POST", "https://x"+path, strings.NewReader(`{}`))
		_, err := g.RoundTrip(req)
		if (err == nil) != sent || (len(f.reqs) > 0) != sent || (g.blind == "") != sent {
			t.Errorf("%s: error %v, sent %q, blind %q", path, err, f.reqs, g.blind)
		}
		for _, r := range f.reqs {
			if !strings.HasSuffix(r, "dryRun=All") {
				t.Errorf("%s: sent without dryRun: %s", path, r)
			}
		}
	}
}

func TestOperatorAddresses(t *testing.T) {
	r := resolver{"https://127.0.0.1:1"}
	const base = "https://127.0.0.1:1/api/v1/namespaces/obs/services/"
	loki, _ := r.ResolveGatewayURL(t.Context(), nil, "obs", "l", "openshift-network")
	if want := base + "https:l-gateway-http:8080/proxy/api/logs/v1"; loki != want {
		t.Errorf("want %s, got %s", want, loki)
	}
	for name, want := range map[string]string{"tempo-x-gateway": "https:tempo-x-gateway:8080/proxy", "tempo-x-query-frontend": "tempo-x-query-frontend:3200/proxy"} {
		if got, _ := r.ResolveEndpoint(t.Context(), nil, "obs", name); got != base+want {
			t.Errorf("want %s, got %s", base+want, got)
		}
	}
}

// The tools name each other as Theseus does.
func TestDescriptions(t *testing.T) {
	for _, tl := range Tools() {
		texts := []string{tl.Description}
		for _, p := range tl.Schema.Properties {
			texts = append(texts, p.Description)
		}
		for _, s := range texts {
			if strings.Contains(s, "theseus_theseus") || strings.Contains(strings.ReplaceAll(s, tl.Name, ""), " "+tl.original) {
				t.Errorf("%s: %s", tl.Name, s)
			}
		}
	}
}

// lateMapper learns of a resource only when it is reset, like the cached one
// after a CRD was installed.
type lateMapper struct {
	*meta.DefaultRESTMapper
	resets int
}

func (m *lateMapper) Reset() {
	m.resets++
	m.Add(schema.GroupVersionKind{Group: "loki.grafana.com", Version: "v1", Kind: "LokiStack"}, meta.RESTScopeNamespace)
}

func TestSeesNewCRDs(t *testing.T) {
	m := &lateMapper{DefaultRESTMapper: meta.NewDefaultRESTMapper(nil)}
	c := &client{cl: &cluster.Clients{Mapper: m}}
	if !c.serves(operated["loki"]) {
		t.Error("an operator installed later is not seen")
	}
	if c.serves(operated["loki"]); m.resets != 1 {
		t.Errorf("reset %d times", m.resets)
	}
}
