package policy

import (
	"errors"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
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
	if err := p.CheckTool("theseus_get"); err != nil {
		t.Fatalf("default tools should be enabled: %v", err)
	}
	if err := p.CheckTool("theseus_apply"); err == nil {
		t.Fatal("non-default tools should not be enabled")
	}
}

func TestConnectionReadOnly(t *testing.T) {
	p := New(model.MCPPolicy{Mode: model.MCPReadWrite, Connections: map[string]model.ConnPolicy{"ro": {ReadOnly: true}}})
	cases := map[*model.Connection]bool{
		{ID: "rw"}:                               false,
		{ID: "ro"}:                               true,
		{ID: "prod", Production: true}:           true,
		{ID: "jump", Mode: model.ModeSSHKubectl}: true,
	}
	for c, want := range cases {
		if got := p.ConnectionReadOnly(c); got != want {
			t.Errorf("%s: ReadOnly=%v, want %v", c.ID, got, want)
		}
	}
}

func TestAllowedTools(t *testing.T) {
	p := New(model.MCPPolicy{AllowedTools: []string{"theseus_get"}})
	if p.CheckTool("theseus_get") != nil || p.CheckTool("theseus_logs") == nil {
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

func TestCheckWrite(t *testing.T) {
	pods := Resource{Resource: "pods", Namespaced: true}
	nodes := Resource{Resource: "nodes"}
	rw := model.MCPPolicy{Mode: model.MCPReadWrite, Connections: map[string]model.ConnPolicy{
		"ro":      {ReadOnly: true},
		"limited": {Namespaces: []string{"team"}, DeniedResources: []string{"secrets"}},
	}}
	code := func(err error) string {
		if pe, ok := errors.AsType[*Error](err); ok {
			return pe.Code
		}
		return ""
	}
	cases := []struct {
		pol  model.MCPPolicy
		conn *model.Connection
		r    Resource
		ns   string
		want string // "" for allowed
	}{
		{model.MCPPolicy{}, &model.Connection{ID: "rw"}, pods, "a", CodeReadOnly},
		{rw, &model.Connection{ID: "rw"}, pods, "a", ""},
		{rw, &model.Connection{ID: "rw"}, nodes, "", ""},
		{rw, &model.Connection{ID: "ro"}, pods, "a", CodeReadOnly},
		{rw, &model.Connection{ID: "prod", Production: true}, pods, "a", CodeReadOnly},
		{rw, &model.Connection{ID: "limited"}, pods, "team", ""},
		{rw, &model.Connection{ID: "limited"}, pods, "other", CodeDenied},
		{rw, &model.Connection{ID: "limited"}, nodes, "", CodeDenied}, // readable by default, not writable
		{rw, &model.Connection{ID: "limited"}, Resource{Resource: "secrets", Namespaced: true}, "team", CodeDenied},
	}
	for i, tc := range cases {
		err := New(tc.pol).CheckWrite(tc.conn, tc.r, tc.ns)
		if code(err) != tc.want || (tc.want == "" && err != nil) {
			t.Errorf("case %d (%s %s/%s): got %v, want %q", i, tc.conn.ID, tc.ns, tc.r.Resource, err, tc.want)
		}
	}
	if !strings.Contains(New(rw).CheckWrite(&model.Connection{ID: "prod", Name: "p", Production: true}, pods, "a").Error(), "production") {
		t.Error("the error should say why")
	}
}
