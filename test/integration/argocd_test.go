//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	argoNS = "theseus-it-argocd"

	// like Argo CD's, without the schema: no status subresource, so the operation
	// and the status are written together
	argoCRD = `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: applications.argoproj.io, annotations: {api-approved.kubernetes.io: unapproved}}
spec:
  group: argoproj.io
  scope: Namespaced
  names: {kind: Application, listKind: ApplicationList, plural: applications, singular: application, shortNames: [app, apps]}
  versions:
  - {name: v1alpha1, served: true, storage: true, schema: {openAPIV3Schema: {type: object, x-kubernetes-preserve-unknown-fields: true}}}
`
	argoApp = `
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata: {name: %s}
spec: {project: default, source: {repoURL: https://git.example/shop, path: deploy}, destination: {server: https://kubernetes.default.svc, namespace: %[3]s}, syncPolicy: {syncOptions: [ServerSideApply=true]}}
status: {sync: {status: %[2]s, revision: 1.0.0}, health: {status: Healthy}, resources: [{kind: ConfigMap, name: kube-root-ca.crt, namespace: %[3]s, status: %[2]s}],
  history: [{id: 1, revision: 0.9.0, deployedAt: "2026-01-01T00:00:00Z", source: {repoURL: https://git.example/shop, path: old}}, {id: 2, revision: 1.0.0, deployedAt: "2026-01-02T00:00:00Z", source: {repoURL: https://git.example/shop, path: deploy}}]}
`
)

// TestArgoCDPlugin runs the Argo CD plugin against Application objects on
// kind, with the test in the place of Argo CD's controller.
func TestArgoCDPlugin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "argocd")
	build := exec.Command("go", "build", "-o", filepath.Join(dir, "argocd"), "./plugins/argocd")
	build.Dir = "../.."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the plugin: %v\n%s", err, out)
	}
	manifest, err := os.ReadFile("../../plugins/argocd/theseus-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "theseus-plugin.json"), manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	kc := hostClient(t)
	raw := kc.CoreV1().RESTClient()
	const crdPath = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions/applications.argoproj.io"
	if err := raw.Get().AbsPath(crdPath).Do(ctx).Error(); err == nil {
		t.Skip("the cluster has Argo CD's CRD already")
	}

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Version: "it", Emit: func(string, any) {}})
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

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = raw.Delete().AbsPath(crdPath).Do(ctx).Error()
		_ = kc.CoreV1().Namespaces().Delete(ctx, argoNS, metav1.DeleteOptions{})
	})
	if _, err := b.Apply(ctx, id, argoCRD, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: argoNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "Applications to be served", func() bool {
		return raw.Get().AbsPath("/apis/argoproj.io/v1alpha1/applications").Do(ctx).Error() == nil
	})
	b.Disconnect(ctx, id) // forget which resources there were
	for name, sync := range map[string]string{"shop": "OutOfSync", "pay": "Synced"} {
		if _, err := b.Apply(ctx, id, fmt.Sprintf(argoApp, name, sync, argoNS), argoNS, false); err != nil {
			t.Fatal(err)
		}
	}

	name, err := ps.InstallFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	if pages, err := ps.Pages(); err != nil || len(pages) != 0 {
		t.Fatalf("pages before approval: %+v %v", pages, err)
	}
	if _, err := ps.RenderPage(ctx, name, "applications", id); err == nil {
		t.Fatal("rendered before approval")
	}
	if err := ps.Approve(name); err != nil {
		t.Fatal(err)
	}
	pages, err := ps.Pages()
	if err != nil || len(pages) != 1 || pages[0].Group != "argoproj.io" || pages[0].Resource != "applications" {
		t.Fatalf("pages: %+v %v", pages, err)
	}
	blocks, err := ps.RenderPage(ctx, name, pages[0].ID, id)
	if err != nil || len(blocks) != 2 {
		t.Fatalf("page: %s %v", toJSON(blocks), err)
	}
	if s := toJSON(blocks[1]["rows"]); !strings.HasPrefix(s, `[["shop","default",{"text":"OutOfSync","tone":"warning"}`) || !strings.Contains(s, `"pay"`) {
		t.Errorf("the page's applications: %s", s)
	}
	if _, err := ps.RenderPage(ctx, name, "gone", id); err == nil {
		t.Error("rendered a page the plugin does not have")
	}

	ref := service.ObjectRef{ConnID: id, Resource: "applications.argoproj.io", Namespace: argoNS, Name: "shop"}
	panels, err := ps.Panels(ctx, ref)
	if err != nil || len(panels) != 1 || panels[0].Error != "" || !strings.Contains(toJSON(panels[0].Blocks), "kube-root-ca.crt") {
		t.Fatalf("panel: %s %v", toJSON(panels), err)
	}

	path := "/apis/argoproj.io/v1alpha1/namespaces/" + argoNS + "/applications/shop"
	go func() { // the controller: takes operations up and finishes them
		for ctx.Err() == nil {
			got, _ := raw.Get().AbsPath(path).Do(ctx).Raw()
			if bytes.Contains(got, []byte(`"operation":{`)) {
				done := `{"operation": null, "status": {"sync": {"status": "Synced"}, "operationState": {"phase": "Succeeded", "message": "successfully synced (all tasks run)", "finishedAt": "` + time.Now().UTC().Format(time.RFC3339) + `"}}}`
				_ = raw.Patch(types.MergePatchType).AbsPath(path).Body([]byte(done)).Do(ctx).Error()
			}
			time.Sleep(300 * time.Millisecond)
		}
	}()
	res, err := ps.RunAction(ctx, name, "sync", "", ref)
	if err != nil || !strings.Contains(res.Message, "all tasks run") || len(res.Changes) != 1 || !strings.Contains(res.Changes[0].Diff, "ServerSideApply=true") {
		t.Fatalf("sync: %s %v", toJSON(res), err)
	}
	if _, err := ps.RunAction(ctx, name, "refresh", "", ref); err != nil {
		t.Fatal(err)
	}
	if got, _ := raw.Get().AbsPath(path).Do(ctx).Raw(); !bytes.Contains(got, []byte(`"argocd.argoproj.io/refresh":"normal"`)) {
		t.Errorf("refresh did not annotate: %s", got)
	}

	options, err := ps.ActionOptions(ctx, name, "rollback", ref)
	if err != nil || len(options) != 1 || options[0].Value != "1" || options[0].Label != "0.9.0" || !strings.Contains(options[0].Detail, "path old") {
		t.Fatalf("rollback options: %+v %v", options, err)
	}
	if _, err := ps.RunAction(ctx, name, "rollback", "", ref); err == nil || !strings.Contains(err.Error(), "option") {
		t.Errorf("rollback without a choice: %v", err)
	}
	res, err = ps.RunAction(ctx, name, "rollback", options[0].Value, ref)
	if err != nil || !strings.Contains(res.Message, "Rolled back") || len(res.Changes) != 1 || !strings.Contains(res.Changes[0].Diff, `"path":"old"`) {
		t.Fatalf("rollback: %s %v", toJSON(res), err)
	}
	if _, err := ps.ActionOptions(ctx, name, "sync", ref); err == nil {
		t.Error("options of an action that has none")
	}

	prod := list[0].Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if _, err := ps.RunAction(ctx, name, "sync", "", ref); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("sync on production: %v", err)
	}
	if _, err := ps.ActionOptions(ctx, name, "rollback", ref); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("rollback on production: %v", err)
	}
	if blocks, err := ps.RenderPage(ctx, name, pages[0].ID, id); err != nil || !strings.Contains(toJSON(blocks), "Synced") {
		t.Errorf("the page on production (reading is fine): %v", err)
	}
	if err := ps.SetEnabled(name, false); err != nil {
		t.Fatal(err)
	}
	if pages, _ := ps.Pages(); len(pages) != 0 {
		t.Errorf("pages of a plugin that is off: %+v", pages)
	}
}
