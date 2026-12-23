package localproxy

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/model"
)

// Tools that run at the same time share the kubeconfig: getting it again must
// not write it, as one of them may be reading it.
func TestKubeconfigShared(t *testing.T) {
	c := &model.Connection{ID: "c", Name: "dev"}
	m := &Manager{Connection: func(string) (*model.Connection, error) { return c, nil }}
	defer m.Close()
	path, err := m.Kubeconfig("c")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	written := func() bool {
		t.Helper()
		if _, err := m.Kubeconfig("c"); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return !st.ModTime().Equal(old)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if written() {
		t.Error("the same kubeconfig was written again")
	}
	c.DefaultNamespace = "shop"
	if !written() {
		t.Error("the new default namespace was not written")
	}
}

// The service token reaches services in the cluster and nothing else, also when
// a service answers with a redirect.
func TestServiceToken(t *testing.T) {
	const service = "/api/v1/namespaces/obs/services/tempo:3200/proxy/"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == service+"moved" {
			w.Header().Set("Location", "../../../../../secrets/s")
			w.WriteHeader(http.StatusFound)
			return
		}
		io.WriteString(w, "reached "+r.URL.Path)
	}))
	defer api.Close()
	m := &Manager{
		Connection: func(string) (*model.Connection, error) { return &model.Connection{ID: "c", Name: "dev"}, nil },
		Clients: func(context.Context, string) (*cluster.Clients, error) {
			return &cluster.Clients{Config: &rest.Config{Host: api.URL}, HTTP: &http.Client{Transport: http.DefaultTransport}}, nil
		},
	}
	defer m.Close()
	path, err := m.Kubeconfig("c")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, c := range []struct {
		token, path string
		code        int
	}{
		{m.ServiceToken("c"), service + "api/search", 200},
		{m.ServiceToken("c"), service + "moved", 302},
		{m.ServiceToken("c"), "/api/v1/namespaces/obs/secrets/s", 403},
		{m.ServiceToken("c"), "/api/v1/namespaces/obs/pods/p/proxy/x", 403},
		{m.ServiceToken("c"), service + "%2e%2e/%2e%2e/%2e%2e/secrets/s", 403},
		{rc.BearerToken, "/api/v1/namespaces/obs/secrets/s", 200},
		{"", service + "api/search", 401}, // also not without a token
	} {
		req, _ := http.NewRequest("GET", rc.Host+c.path, nil)
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.code || resp.Header.Get("Location") != "" {
			t.Errorf("%s: want %d, got %d, Location %q", c.path, c.code, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	if m.ServiceToken("other") != "" {
		t.Error("a connection without a proxy has a token")
	}
}
