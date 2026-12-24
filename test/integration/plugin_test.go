//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

// TestPlugins installs the example plugin, approves it, renders its panel for
// CoreDNS's Deployment on kind, runs its write action, and checks that a
// production connection refuses that action.
func TestPlugins(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "deployment-info")
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "deployment-info"), "./examples/plugins/deployment-info")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the example plugin: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile("../../examples/plugins/deployment-info/theseus-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "theseus-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Version: "it"})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	id := list[0].ID
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ps := service.NewPluginService(core, b)
	defer ps.ServiceShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	name, err := ps.InstallFolder(dir)
	if err != nil || name != "deployment-info" {
		t.Fatalf("install: %q %v", name, err)
	}
	ref := service.ObjectRef{ConnID: id, Resource: "deployments.v1.apps", Namespace: "kube-system", Name: "coredns"}
	// not approved: nothing runs
	if panels, err := ps.Panels(ctx, ref); err != nil || len(panels) != 0 {
		t.Fatalf("panels before approval: %+v %v", panels, err)
	}
	if err := ps.SetEnabled(name, true); err == nil {
		t.Fatal("enabled without approval")
	}
	if err := ps.Approve(name); err != nil {
		t.Fatal(err)
	}
	panels, err := ps.Panels(ctx, ref)
	if err != nil || len(panels) != 1 || panels[0].Error != "" || len(panels[0].Blocks) != 4 || !strings.Contains(toJSON(panels[0].Blocks[2]), "coredns-") {
		t.Fatalf("panels: %s %v", toJSON(panels), err)
	}
	if acts, _ := ps.Actions("apps", "Deployment"); len(acts) != 1 || !acts[0].Write {
		t.Fatalf("actions: %+v", acts)
	}
	res, err := ps.RunAction(ctx, name, "mark-reviewed", "", ref)
	if err != nil || !strings.HasPrefix(res.Message, "Marked reviewed") || len(res.Changes) != 1 {
		t.Fatalf("action: %+v %v", res, err)
	}
	kc := hostClient(t)
	d, err := kc.AppsV1().Deployments("kube-system").Get(ctx, "coredns", metav1.GetOptions{})
	if err != nil || d.Annotations["example.theseus/reviewed"] == "" {
		t.Fatalf("the action did not annotate: %v", err)
	}
	defer func() {
		d, _ := kc.AppsV1().Deployments("kube-system").Get(context.Background(), "coredns", metav1.GetOptions{})
		delete(d.Annotations, "example.theseus/reviewed")
		_, _ = kc.AppsV1().Deployments("kube-system").Update(context.Background(), d, metav1.UpdateOptions{})
	}()
	if cmd, err := ps.RunCommand(ctx, name, "docs", id); err != nil || !strings.HasPrefix(cmd.OpenURL, "https://") {
		t.Fatalf("command: %+v %v", cmd, err)
	}

	prod := list[0].Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.RunAction(ctx, name, "mark-reviewed", "", ref); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("a write action on production: %v", err)
	}
	if panels, err := ps.Panels(ctx, ref); err != nil || len(panels) != 1 || panels[0].Error != "" {
		t.Fatalf("panels on production (reading is fine): %+v %v", panels, err)
	}
	if err := ps.Remove(name); err != nil {
		t.Fatal(err)
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
