package agent

import (
	"bufio"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"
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
		// access reviews change nothing
		{"POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", "", false},
		{"POST", "/apis/authorization.k8s.io/v1/subjectaccessreviews", "", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "http://x"+c.path, nil)
		if c.upgrade != "" {
			r.Header.Set("Upgrade", c.upgrade)
		}
		if got := ReadOnlyViolation(r, c.path) != ""; got != c.denied {
			t.Errorf("%s %s upgrade=%q: denied=%v, want %v", c.method, c.path, c.upgrade, got, c.denied)
		}
	}
}

// fakeAPIServer mimics an API server: it checks the token and serves a list and a streaming watch.
func fakeAPIServer(t *testing.T, release <-chan struct{}) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/v1/namespaces" && r.URL.Query().Get("watch") == "1":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintln(w, `{"type":"ADDED"}`)
			w.(http.Flusher).Flush()
			<-release
			fmt.Fprintln(w, `{"type":"DELETED"}`)
		case r.URL.Path == "/api/v1/namespaces":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"kind":"NamespaceList","method":%q}`, r.Method)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// startAgent runs Serve over in-memory pipes and returns the local h2 client connection.
func startAgent(t *testing.T, cfg SessionConfig) *http2.ClientConn {
	t.Helper()
	inR, inW := io.Pipe()   // local -> agent
	outR, outW := io.Pipe() // agent -> local
	go func() {
		err := Serve(inR, outW, io.Discard)
		outW.CloseWithError(err)
	}()
	t.Cleanup(func() { inW.Close() })

	line, _ := json.Marshal(cfg)
	if _, err := inW.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(outR)
	ready, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(ready, ReadyPrefix) {
		t.Fatalf("no ready line: %q %v", ready, err)
	}
	cc, err := (&http2.Transport{AllowHTTP: true}).NewClientConn(NewStreamConn(br, inW, inW.Close))
	if err != nil {
		t.Fatal(err)
	}
	return cc
}

func doReq(t *testing.T, cc *http2.ClientConn, method, path string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, "http://kbx-agent"+path, nil)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(body)
}

func TestServeProxy(t *testing.T) {
	release := make(chan struct{})
	srv := fakeAPIServer(t, release)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	cc := startAgent(t, SessionConfig{
		Protocol: ProtocolVersion,
		Contexts: []ContextConfig{
			{ID: "ro", Source: "kbx", Server: srv.URL, CAData: ca, Token: "tok", ReadOnly: true},
			{ID: "rw", Source: "kbx", Server: srv.URL, CAData: ca, Token: "tok"},
			{ID: "bad", Source: "kbx"},
		},
	})

	if resp, body := doReq(t, cc, "GET", "/k8s/ro/api/v1/namespaces"); resp.StatusCode != 200 || !strings.Contains(body, "NamespaceList") {
		t.Fatalf("GET on a read-only connection should succeed: %d %s", resp.StatusCode, body)
	}
	if resp, body := doReq(t, cc, "POST", "/k8s/ro/api/v1/namespaces"); resp.StatusCode != 403 || !strings.Contains(body, "KbxReadOnly") {
		t.Fatalf("POST on a read-only connection should be denied: %d %s", resp.StatusCode, body)
	}
	if resp, body := doReq(t, cc, "POST", "/k8s/rw/api/v1/namespaces"); resp.StatusCode != 200 || !strings.Contains(body, `"POST"`) {
		t.Fatalf("POST on a writable connection should be proxied: %d %s", resp.StatusCode, body)
	}
	if resp, body := doReq(t, cc, "GET", "/k8s/bad/api/v1/namespaces"); resp.StatusCode != 502 || !strings.Contains(body, "KbxContextError") {
		t.Fatalf("a context that failed to initialize should return 502: %d %s", resp.StatusCode, body)
	}
	if resp, _ := doReq(t, cc, "GET", "/k8s/none/api/v1/namespaces"); resp.StatusCode != 404 {
		t.Fatalf("an unknown connection should return 404: %d", resp.StatusCode)
	}

	// Streaming: the first event must arrive before the upstream response ends.
	req, _ := http.NewRequest("GET", "http://kbx-agent/k8s/ro/api/v1/namespaces?watch=1", nil)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(resp.Body).ReadString('\n')
		first <- l
	}()
	select {
	case l := <-first:
		if !strings.Contains(l, "ADDED") {
			t.Fatalf("wrong first event: %q", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("watch event was not forwarded immediately")
	}
	close(release)
}

func TestListContexts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	kc := `apiVersion: v1
kind: Config
current-context: b
clusters:
- name: c1
  cluster: {server: "https://1.2.3.4:6443"}
contexts:
- name: a
  context: {cluster: c1, user: u}
- name: b
  context: {cluster: c1, user: u, namespace: ns1}
users:
- name: u
  user: {token: secret-token}
`
	if err := os.WriteFile(p, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	infos, err := ListContexts(p)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(infos)
	if len(infos) != 2 || strings.Contains(string(data), "secret-token") {
		t.Fatalf("wrong result or leaked credentials: %s", data)
	}
	for _, i := range infos {
		if i.Name == "b" && (!i.Current || i.Namespace != "ns1" || i.Server != "https://1.2.3.4:6443") {
			t.Fatalf("wrong info for context b: %+v", i)
		}
	}
}
