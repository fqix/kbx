//go:build integration

package integration

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const guiNS = "theseus-it-gui-write"

// TestGUIWrite exercises the GUI's write calls against the kind cluster over
// a direct connection.
func TestGUIWrite(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	id := list[0].ID
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), guiNS, metav1.DeleteOptions{}) })

	manifest := "apiVersion: v1\nkind: Namespace\nmetadata: {name: " + guiNS + "}\n---\n" +
		"apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: " + guiNS + "}\n" +
		"spec:\n  replicas: 1\n  selector: {matchLabels: {app: web}}\n  template:\n    metadata: {labels: {app: web}}\n" +
		"    spec: {containers: [{name: c, image: registry.k8s.io/pause:3.10}]}\n---\n" +
		"apiVersion: v1\nkind: Secret\nmetadata: {name: creds}\nstringData: {password: s3cret}\n"
	changes, err := b.Apply(ctx, id, manifest, guiNS, false)
	if err != nil || len(changes) != 3 || changes[2].Namespace != guiNS || changes[2].Action != "created" {
		t.Fatalf("apply: %+v %v", changes, err)
	}

	cm := service.ObjectRef{ConnID: id, Resource: "deployments", Namespace: guiNS, Name: "web"}
	y, err := b.YAML(ctx, cm, false)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(y, "replicas: 1", "replicas: 3", 1)
	ch, err := b.Edit(ctx, cm, y, edited, true)
	if err != nil || ch.Action != "configured" || !strings.Contains(ch.Diff, "+  replicas: 3") || !ch.DryRun {
		t.Fatalf("dry-run edit: %+v %v", ch, err)
	}
	if ch, err = b.Edit(ctx, cm, y, edited, false); err != nil || ch.Action != "configured" {
		t.Fatalf("edit: %+v %v", ch, err)
	}
	if d, _ := kc.AppsV1().Deployments(guiNS).Get(ctx, "web", metav1.GetOptions{}); *d.Spec.Replicas != 3 {
		t.Fatal("edit did not take effect")
	}
	// an edit of an older view sends only its own change: the label is added
	// and the replicas set by the first edit stay
	var m map[string]any
	if err := yaml.Unmarshal([]byte(y), &m); err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedField(m, "front", "metadata", "labels", "tier")
	lb, _ := yaml.Marshal(m)
	labeled := string(lb)
	if ch, err = b.Edit(ctx, cm, y, labeled, false); err != nil || !strings.Contains(ch.Diff, "+    tier: front") {
		t.Fatalf("edit from an older view: %+v %v", ch, err)
	}
	if d, _ := kc.AppsV1().Deployments(guiNS).Get(ctx, "web", metav1.GetOptions{}); *d.Spec.Replicas != 3 || d.Labels["tier"] != "front" {
		t.Fatalf("edit from an older view should keep other changes: replicas=%d labels=%v", *d.Spec.Replicas, d.Labels)
	}
	if _, err := b.Edit(ctx, cm, y, strings.Replace(edited, "name: web\n", "name: other\n", 1), true); err == nil || !strings.Contains(err.Error(), "name changed") {
		t.Fatalf("renaming should be refused: %v", err)
	}

	sec := service.ObjectRef{ConnID: id, Resource: "secrets", Namespace: guiNS, Name: "creds"}
	masked, _ := b.YAML(ctx, sec, false)
	if _, err := b.Edit(ctx, sec, masked, masked, false); err == nil || !strings.Contains(err.Error(), "masked") {
		t.Fatalf("editing a masked Secret should be refused: %v", err)
	}
	shown, _ := b.YAML(ctx, sec, true)
	if ch, err := b.Edit(ctx, sec, shown, strings.Replace(shown, "type: Opaque", "type: Opaque\nimmutable: false", 1), true); err != nil || !strings.Contains(ch.Diff, "+immutable: false") || strings.Contains(ch.Diff, "s3cret") {
		t.Fatalf("editing a shown Secret: %+v %v", ch, err)
	}

	if ch, err := b.Scale(ctx, cm, 0, false); err != nil || ch.Action != "scaled" {
		t.Fatalf("scale: %+v %v", ch, err)
	}
	if ch, err := b.Restart(ctx, cm); err != nil || ch.Action != "restarted" {
		t.Fatalf("restart: %+v %v", ch, err)
	}
	if _, err := b.Delete(ctx, sec); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.CoreV1().Secrets(guiNS).Get(ctx, "creds", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("secret should be gone: %v", err)
	}

	// production connections are read-only in the GUI too
	prod := list[0].Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Delete(ctx, cm); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("production should refuse writes: %v", err)
	}
}
