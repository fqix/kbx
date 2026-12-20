package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/store"
)

type staticConfig struct{ cfg *store.Config }

func (s staticConfig) LoadConfig() (*store.Config, error) { return s.cfg, nil }

// staticSecrets is the value of every secret.
type staticSecrets string

func (s staticSecrets) GetSecret(model.SecretRef) ([]byte, error) { return []byte(s), nil }

func connect(t *testing.T, cfg *store.Config) *mcp.ClientSession {
	t.Helper()
	s := New(Options{Config: staticConfig{cfg}, Secrets: staticSecrets("t")})
	t.Cleanup(s.Close)
	ms, err := s.MCPServer("test")
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := ms.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callText(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

func testConfig() *store.Config {
	return &store.Config{
		Connections: []model.Connection{
			{ID: "c1", Name: "dev", Env: "dev", Mode: model.ModeDirect, Note: "dev cluster"},
			{ID: "c2", Name: "prod", Env: "prod", Production: true, Mode: model.ModeSSHTunnel, SSH: &model.SSHTarget{Host: "prod-jump"}},
			{ID: "c3", Name: "hidden", Mode: model.ModeDirect},
		},
		MCP: model.MCPPolicy{AllowedConnections: []string{"c1", "c2"}},
	}
}

func TestToolList(t *testing.T) {
	cs := connect(t, testConfig())
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) != len(policy.DefaultTools) {
		t.Fatalf("want %d tools, got %d", len(policy.DefaultTools), len(res.Tools))
	}
	for _, tl := range res.Tools {
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s should be annotated read-only", tl.Name)
		}
	}

	cfg := testConfig()
	cfg.MCP.AllowedTools = []string{"theseus_list_connections"}
	res, _ = connect(t, cfg).ListTools(context.Background(), nil)
	if len(res.Tools) != 1 || res.Tools[0].Name != "theseus_list_connections" {
		t.Fatalf("only allowlisted tools should be registered: %+v", res.Tools)
	}

	cfg = testConfig()
	cfg.MCP.AllowedTools = policy.AllTools
	res, _ = connect(t, cfg).ListTools(context.Background(), nil)
	if len(res.Tools) != len(policy.AllTools) {
		t.Fatalf("want all %d tools, got %d", len(policy.AllTools), len(res.Tools))
	}
	for _, tl := range res.Tools {
		if slices.Contains(policy.WriteTools, tl.Name) && (tl.Annotations == nil || tl.Annotations.ReadOnlyHint || tl.Annotations.DestructiveHint == nil) {
			t.Errorf("%s should be annotated as a write tool", tl.Name)
		}
	}
}

// Teleport drops the objects the user may not see after the API server has cut
// the page, so a page can be empty although more follow: that is not "none".
func TestEmptyPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		meta := `"metadata":{"continue":"next","remainingItemCount":276}`
		switch {
		case r.URL.Path == "/api":
			fmt.Fprint(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case r.URL.Path == "/apis":
			fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`)
		case r.URL.Path == "/api/v1":
			fmt.Fprint(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["list"]},{"name":"events","namespaced":true,"kind":"Event","verbs":["list"]}]}`)
		case r.URL.Path == "/api/v1/events":
			fmt.Fprint(w, `{"kind":"EventList","apiVersion":"v1",`+meta+`,"items":[]}`)
		case strings.Contains(r.Header.Get("Accept"), "as=Table"):
			fmt.Fprint(w, `{"kind":"Table","apiVersion":"meta.k8s.io/v1",`+meta+`,"columnDefinitions":[],"rows":[]}`)
		default:
			fmt.Fprint(w, `{"kind":"PodList","apiVersion":"v1",`+meta+`,"items":[]}`)
		}
	}))
	defer srv.Close()
	cfg := testConfig()
	cfg.Connections[0].Cluster = &model.ClusterAccess{Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t"}}
	cs := connect(t, cfg)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"theseus_get", map[string]any{"resource": "pods"}},
		{"theseus_get", map[string]any{"resource": "pods", "output": "yaml"}},
		{"theseus_events", map[string]any{}},
	} {
		c.args["connection"], c.args["all_namespaces"], c.args["limit"] = "dev", true, 3
		if out, isErr := callText(t, cs, c.tool, c.args); isErr || !strings.Contains(out, "276 more exist") || !strings.Contains(out, "incomplete") {
			t.Errorf("%s %v: %q", c.tool, c.args["output"], out)
		}
	}
}

func TestWriteDenied(t *testing.T) {
	cfg := testConfig()
	cfg.MCP.AllowedTools = policy.AllTools
	cm := map[string]any{"connection": "dev", "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n"}
	// global read-only (the default mode): refused before any cluster call
	if out, isErr := callText(t, connect(t, cfg), "theseus_apply", cm); !isErr || !strings.Contains(out, policy.CodeReadOnly) || !strings.Contains(out, "read-only") {
		t.Fatalf("read-only mode should refuse writes: %s", out)
	}
	cfg.MCP.Mode = model.MCPReadWrite
	cs := connect(t, cfg)
	// production stays read-only, and is refused without contacting the (unreachable) host
	out, isErr := callText(t, cs, "theseus_delete", map[string]any{"connection": "prod", "resource": "pods", "name": "x"})
	if !isErr || !strings.Contains(out, policy.CodeReadOnly) || !strings.Contains(out, "production") {
		t.Fatalf("production should refuse writes: %s", out)
	}
	if out, isErr := callText(t, cs, "theseus_scale", map[string]any{"connection": "dev", "name": "x"}); !isErr || !strings.Contains(out, "replicas") {
		t.Fatalf("scale without replicas should fail: %s", out)
	}
}

func TestListConnections(t *testing.T) {
	out, isErr := callText(t, connect(t, testConfig()), "theseus_list_connections", nil)
	if isErr {
		t.Fatal(out)
	}
	if !strings.Contains(out, "dev cluster") || !strings.Contains(out, "ssh prod-jump") || strings.Contains(out, "hidden") {
		t.Fatalf("should list only exposed connections:\n%s", out)
	}

	empty := testConfig()
	empty.MCP = model.MCPPolicy{}
	out, _ = callText(t, connect(t, empty), "theseus_list_connections", nil)
	if !strings.Contains(out, "No connections are exposed") {
		t.Fatalf("the zero policy should expose nothing: %s", out)
	}
}

func TestDeniedCalls(t *testing.T) {
	cs := connect(t, testConfig())
	cases := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"theseus_get", map[string]any{"connection": "hidden", "resource": "pods"}, policy.CodeDenied},
		{"theseus_get", map[string]any{"connection": "nope", "resource": "pods"}, "unknown connection"},
		{"theseus_logs", map[string]any{"connection": "", "pod": "x"}, policy.CodeDenied},
	}
	for _, c := range cases {
		out, isErr := callText(t, cs, c.tool, c.args)
		if !isErr || !strings.Contains(out, c.want) {
			t.Errorf("%s %v: want error containing %q, got (%v) %s", c.tool, c.args, c.want, isErr, out)
		}
	}
	// a required argument is validated by the SDK before the handler runs
	if out, isErr := callText(t, cs, "theseus_get", map[string]any{"connection": "dev"}); !isErr {
		t.Fatalf("missing resource should be rejected: %s", out)
	}
}

func TestMapError(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{&remote.SSHError{Stage: "port forwarding", Err: errors.New("x")}, CodeSSHFailed},
		{&conncmd.Error{What: "connect command", Err: errors.New("x")}, CodeConnectCommand},
		{secret.ErrKeyringAccess, CodeKeyringAccess},
		{apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "x", errors.New("rbac")), CodeClusterError},
		{context.DeadlineExceeded, CodeClusterError},
	}
	for _, c := range cases {
		got := mapError(c.err)
		if !strings.Contains(got.Error(), "["+c.code+"]") {
			t.Errorf("mapError(%v) = %v, want code %s", c.err, got, c.code)
		}
	}
}

const testOpenAPI = `{"components":{"schemas":{
 "io.k8s.api.apps.v1.Deployment":{"type":"object","description":"Deployment enables declarative updates.",
   "x-kubernetes-group-version-kind":[{"group":"apps","version":"v1","kind":"Deployment"}],
   "properties":{"spec":{"allOf":[{"$ref":"#/components/schemas/io.k8s.api.apps.v1.DeploymentSpec"}],"description":"Specification of the desired behavior."},
                 "metadata":{"type":"object","description":"Standard object metadata."}}},
 "io.k8s.api.apps.v1.DeploymentSpec":{"type":"object","description":"DeploymentSpec is the spec.","required":["selector"],
   "properties":{"replicas":{"type":"integer","format":"int32","description":"Number of desired pods. Defaults to 1."},
                 "selector":{"type":"object","description":"Label selector."},
                 "template":{"allOf":[{"$ref":"#/components/schemas/io.k8s.api.core.v1.PodTemplateSpec"}]},
                 "strategy":{"type":"object","properties":{"rollingUpdate":{"type":"object","properties":{"maxSurge":{"x-kubernetes-int-or-string":true}}}}}}},
 "io.k8s.api.core.v1.PodTemplateSpec":{"type":"object","properties":{"spec":{"type":"object","properties":{"containers":{"type":"array","items":{"allOf":[{"$ref":"#/components/schemas/io.k8s.api.core.v1.Container"}]}}}}}},
 "io.k8s.api.core.v1.Container":{"type":"object","description":"A single container.","properties":{"image":{"type":"string","description":"Container image name."},"env":{"type":"array","items":{"type":"object"}}}}
}}}`

func TestExplainSchema(t *testing.T) {
	out, err := explainSchema([]byte(testOpenAPI), "apps", "v1", "Deployment", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "KIND:     Deployment") || !strings.Contains(out, "spec <Object>") {
		t.Fatalf("type overview is wrong:\n%s", out)
	}
	out, err = explainSchema([]byte(testOpenAPI), "apps", "v1", "Deployment", "deployment.spec")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "FIELD:    spec <Object>") || !strings.Contains(out, "Specification of the desired") ||
		!strings.Contains(out, "selector <Object> -required-") || !strings.Contains(out, "replicas <integer>") {
		t.Fatalf("spec is wrong:\n%s", out)
	}
	out, err = explainSchema([]byte(testOpenAPI), "apps", "v1", "Deployment", "spec.template.spec.containers")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "<[]Object>") || !strings.Contains(out, "image <string>") || !strings.Contains(out, "env <[]Object>") {
		t.Fatalf("array fields are wrong:\n%s", out)
	}
	out, _ = explainSchema([]byte(testOpenAPI), "apps", "v1", "Deployment", "spec.strategy.rollingUpdate")
	if !strings.Contains(out, "maxSurge <IntOrString>") {
		t.Fatalf("int-or-string is wrong:\n%s", out)
	}
	if _, err := explainSchema([]byte(testOpenAPI), "apps", "v1", "Deployment", "spec.nope"); err == nil || !strings.Contains(err.Error(), "replicas") {
		t.Fatalf("unknown fields should list the valid ones: %v", err)
	}
}

func TestTailKeeper(t *testing.T) {
	k := &tailKeeper{max: 10}
	for _, chunk := range []string{"0123456", "789abc", "def"} {
		k.Write([]byte(chunk))
	}
	if string(k.data) != "6789abcdef" || k.total != 16 {
		t.Fatalf("want the last 10 bytes of 16, got %q (total %d)", k.data, k.total)
	}
}

func TestFindConnectionAmbiguous(t *testing.T) {
	cfg := &store.Config{Connections: []model.Connection{{ID: "a", Name: "prod"}, {ID: "b", Name: "prod"}, {ID: "c", Name: "dev"}}}
	if _, err := findConnection(cfg, "prod"); err == nil || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("an ambiguous name should list the IDs: %v", err)
	}
	if c, err := findConnection(cfg, "b"); err != nil || c.ID != "b" {
		t.Fatalf("lookup by ID should work: %v %v", c, err)
	}
	if c, err := findConnection(cfg, "dev"); err != nil || c.ID != "c" {
		t.Fatalf("a unique name should resolve: %v %v", c, err)
	}
}
