package plugin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/fqix/theseus/internal/kube"
)

type fakeAPI struct {
	mu       sync.Mutex
	patches  []string
	readOnly bool
}

func (f *fakeAPI) Resolve(_ context.Context, _, resource string) (string, string, error) {
	switch resource {
	case "pods":
		return "", "pods", nil
	case "secrets":
		return "", "secrets", nil
	case "deployments.apps", "deployment.apps":
		return "apps", "deployments", nil
	}
	return "", resource, nil
}

func (f *fakeAPI) Get(context.Context, string, string, string, string) (map[string]any, error) {
	return map[string]any{}, nil
}

func (f *fakeAPI) List(_ context.Context, _, _, ns, sel string, _ []string) ([]map[string]any, error) {
	return []map[string]any{{"metadata": map[string]any{"name": "web-1", "namespace": ns, "labels": sel}, "status": map[string]any{"phase": "Running"}, "spec": map[string]any{"nodeName": "n1"}}}, nil
}

func (f *fakeAPI) Patch(_ context.Context, _, _, ns, name string, patch map[string]any, fm string) (kube.Change, error) {
	b, _ := json.Marshal(patch)
	f.mu.Lock()
	f.patches = append(f.patches, fm+" "+ns+"/"+name+" "+string(b))
	f.mu.Unlock()
	return kube.Change{Action: "patched"}, nil
}

func (f *fakeAPI) Apply(context.Context, string, string, string, string) ([]kube.Change, error) {
	return nil, nil
}

func (f *fakeAPI) Delete(context.Context, string, string, string, string, string) (kube.Change, error) {
	return kube.Change{}, nil
}

func (f *fakeAPI) ReadOnly(string) bool { return f.readOnly }

// buildExample builds the example plugin into a folder with its manifest.
func buildExample(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "deployment-info")
	src := filepath.Join("..", "..", "examples", "plugins", "deployment-info")
	bin := "deployment-info"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(dir, bin), ".")
	cmd.Dir = src
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build the example plugin: %v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(src, ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHost(t *testing.T) {
	api := &fakeAPI{}
	var progress []string
	h := NewHost(filepath.Join(t.TempDir(), "plugins"), api, "test", func(p, text string) { progress = append(progress, p+": "+text) })
	defer h.Close()
	m, err := h.Install(buildExample(t))
	if err != nil {
		t.Fatal(err)
	}
	if ms, errs := h.Installed(); len(ms) != 1 || len(errs) != 0 {
		t.Fatalf("installed: %v %v", ms, errs)
	}
	ctx := context.Background()
	deploy := map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "apps"},
		"spec": map[string]any{"replicas": 2, "selector": map[string]any{"matchLabels": map[string]any{"app": "web"}},
			"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"image": "nginx:1.27"}}}}},
		"status": map[string]any{"readyReplicas": 1},
	}

	// a panel, built with a kube.list call back to Theseus
	var panel struct {
		Blocks []map[string]any `json:"blocks"`
	}
	if err := h.Call(ctx, m, "details.render", map[string]any{"connection": "c1", "object": deploy}, &panel, "c1", false); err != nil {
		t.Fatal(err)
	}
	if len(panel.Blocks) != 4 || panel.Blocks[0]["tone"] != "warning" || !strings.Contains(toJSON(panel.Blocks[2]), "web-1") || !strings.Contains(toJSON(panel.Blocks[1]), "nginx:1.27") {
		t.Fatalf("panel: %s", toJSON(panel.Blocks))
	}

	// a write action writes only while Theseus runs it as one
	act := map[string]any{"id": "mark-reviewed", "connection": "c1", "object": deploy}
	if err := h.Call(ctx, m, "action.run", act, nil, "c1", false); err == nil || !strings.Contains(err.Error(), "only while an action") {
		t.Fatalf("write outside an action: %v", err)
	}
	var res struct{ Message string }
	if err := h.Call(ctx, m, "action.run", act, &res, "c1", true); err != nil || !strings.HasPrefix(res.Message, "Marked reviewed") {
		t.Fatalf("action: %+v %v", res, err)
	}
	if len(api.patches) != 1 || !strings.HasPrefix(api.patches[0], "theseus-plugin-deployment-info apps/web ") || len(progress) != 2 {
		t.Fatalf("patches %v, progress %v", api.patches, progress)
	}
	api.readOnly = true
	if err := h.Call(ctx, m, "action.run", act, nil, "c1", true); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("write on a read-only connection: %v", err)
	}

	// what the manifest does not list is refused
	p := h.procs[m.Name]
	call := func(method string, params map[string]any) error {
		b, _ := json.Marshal(params)
		_, err := h.handler(m, p)(ctx, method, b)
		return err
	}
	if err := call("kube.get", map[string]any{"connection": "c1", "resource": "secrets", "namespace": "apps", "name": "x"}); err == nil || !strings.Contains(err.Error(), "may not read secrets") {
		t.Fatalf("read secrets: %v", err)
	}
	// only the connection of a call in progress; none runs now
	if err := call("kube.list", map[string]any{"connection": "c1", "resource": "pods", "namespace": "apps"}); err == nil || !strings.Contains(err.Error(), "only the connection") {
		t.Fatalf("read outside a call: %v", err)
	}
	if err := call("kube.nope", nil); err == nil {
		t.Fatal("an unknown method was answered")
	}

	var cmd struct {
		OpenURL string `json:"open_url"`
	}
	if err := h.Call(ctx, m, "command.run", map[string]any{"id": "docs"}, &cmd, "", false); err != nil || !strings.HasPrefix(cmd.OpenURL, "https://kubernetes.io/") {
		t.Fatalf("command: %+v %v", cmd, err)
	}
	if logs := h.Logs(m.Name); len(logs) == 0 || !strings.Contains(logs[0], "started") {
		t.Fatalf("logs: %v", logs)
	}

	// a plugin that exits is started again on the next call
	h.Stop(m.Name)
	if err := h.Call(ctx, m, "command.run", map[string]any{"id": "docs"}, &cmd, "", false); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	if err := h.Remove(m.Name); err != nil {
		t.Fatal(err)
	}
}

func TestManifest(t *testing.T) {
	m := Manifest{Name: "x", Command: []string{"./x"}, Permissions: Permissions{Read: []string{"pods", "apps/*"}}}
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		group, resource string
		want            bool
	}{{"", "pods", true}, {"apps", "deployments", true}, {"", "secrets", false}, {"batch", "jobs", false}} {
		if allows(m.Permissions.Read, c.group, c.resource) != c.want {
			t.Errorf("allows %s/%s", c.group, c.resource)
		}
	}
	bad := []Manifest{
		{Name: "Bad Name", Command: []string{"x"}},
		{Name: "x"},
		{Name: "x", Command: []string{"../../bin/sh"}},
		{Name: "x", Command: []string{"x"}, Contributes: Contributes{Actions: []ActionContribution{{ID: "a", Kind: "Pod", Write: true}}}},
	}
	for _, b := range bad {
		if b.validate() == nil {
			t.Errorf("accepted %+v", b)
		}
	}
	a, b := m, m
	b.Permissions.Write = []string{"pods"}
	if a.PermissionsHash() == b.PermissionsHash() {
		t.Error("more permissions, same hash")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
