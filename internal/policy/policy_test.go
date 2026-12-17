package policy

import (
	"errors"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
)

func TestZeroValueIsStrictest(t *testing.T) {
	p := New(model.MCPPolicy{})
	c := &model.Connection{ID: "c1", Name: "dev"}
	if !p.ReadOnly() || !p.ConnectionReadOnly(c) {
		t.Fatal("the zero value should be read-only")
	}
	var pe *Error
	if err := p.CheckConnection(c); !errors.As(err, &pe) || pe.Code != CodeDenied {
		t.Fatalf("the zero value should expose no connections: %v", err)
	}
	if err := p.CheckTool("kbx_get"); err != nil {
		t.Fatalf("default tools should be enabled: %v", err)
	}
	if err := p.CheckTool("kbx_apply"); err == nil {
		t.Fatal("non-default tools should not be enabled")
	}
}

func TestConnectionReadOnly(t *testing.T) {
	p := New(model.MCPPolicy{Mode: model.MCPReadWrite, Connections: map[string]model.ConnPolicy{"ro": {ReadOnly: true}}})
	cases := map[*model.Connection]bool{
		{ID: "rw"}:                     false,
		{ID: "ro"}:                     true,
		{ID: "prod", Production: true}: true,
	}
	for c, want := range cases {
		if got := p.ConnectionReadOnly(c); got != want {
			t.Errorf("%s: ReadOnly=%v, want %v", c.ID, got, want)
		}
	}
}

func TestAllowedTools(t *testing.T) {
	p := New(model.MCPPolicy{AllowedTools: []string{"kbx_get"}})
	if p.CheckTool("kbx_get") != nil || p.CheckTool("kbx_logs") == nil {
		t.Fatal("only allowlisted tools should be enabled")
	}
}

func TestCheckResource(t *testing.T) {
	p := New(model.MCPPolicy{
		AllowedConnections: []string{"c1"},
		Connections: map[string]model.ConnPolicy{
			"c1": {Namespaces: []string{"app"}, DeniedResources: []string{"configmaps", "widgets.example.com"}},
		},
	})
	c := &model.Connection{ID: "c1", Name: "dev"}
	pods := Resource{Resource: "pods", Namespaced: true}
	cases := []struct {
		name string
		r    Resource
		ns   string
		ok   bool
	}{
		{"allowed namespace", pods, "app", true},
		{"other namespace", pods, "kube-system", false},
		{"all namespaces", pods, "", false},
		{"denied resource", Resource{Resource: "configmaps", Namespaced: true}, "app", false},
		{"denied CRD (with group)", Resource{Resource: "widgets", Group: "example.com", Namespaced: true}, "app", false},
		{"CRD with the same name in another group", Resource{Resource: "widgets", Group: "other.io", Namespaced: true}, "app", true},
		{"cluster-scoped resource allowed by default", Resource{Resource: "nodes"}, "", true},
		{"CRD definitions", Resource{Resource: "customresourcedefinitions", Group: "apiextensions.k8s.io"}, "", true},
		{"other cluster-scoped resource", Resource{Resource: "clusterroles", Group: "rbac.authorization.k8s.io"}, "", false},
	}
	for _, tc := range cases {
		err := p.CheckResource(c, tc.r, tc.ns)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err=%v, want allowed=%v", tc.name, err, tc.ok)
		}
	}
	err := p.CheckResource(c, pods, "")
	if err == nil || !strings.Contains(err.Error(), "app") || !strings.Contains(err.Error(), CodeDenied) {
		t.Fatalf("the error should carry the code and list the allowed namespaces: %v", err)
	}

	// Without a namespace limit every cluster-scoped resource is allowed.
	open := New(model.MCPPolicy{})
	if err := open.CheckResource(c, Resource{Resource: "clusterroles"}, ""); err != nil {
		t.Fatalf("should be allowed without a namespace limit: %v", err)
	}
}
