package kube

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/fqix/theseus/internal/cluster"
)

var (
	deploymentRes  = Resource{GVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}, Namespaced: true}
	statefulSetRes = Resource{GVK: schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "StatefulSet"}, Namespaced: true}
)

func podTemplate(image string, labels map[string]string) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: labels},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image}}},
	}
}

func testDeployment(image string, paused bool) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns", UID: "d-uid",
			Annotations: map[string]string{revisionAnnotation: "3", "team": "shop"}},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Template: podTemplate(image, map[string]string{"app": "web"}),
			Paused:   paused,
		},
	}
}

func testReplicaSet(d *appsv1.Deployment, revision, image, cause string) *appsv1.ReplicaSet {
	tmpl := podTemplate(image, map[string]string{"app": "web", appsv1.DefaultDeploymentUniqueLabelKey: "h" + revision})
	ann := map[string]string{revisionAnnotation: revision}
	if cause != "" {
		ann[changeCauseAnnotation] = cause
	}
	return &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{Name: "web-" + revision, Namespace: "ns", Labels: tmpl.Labels, Annotations: ann,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(d, appsv1.SchemeGroupVersion.WithKind("Deployment"))}},
		Spec: appsv1.ReplicaSetSpec{Replicas: new(int32(0)), Template: tmpl},
	}
}

func fakeClients(objs ...runtime.Object) (*cluster.Clients, *fake.Clientset) {
	cs := fake.NewClientset(objs...)
	return &cluster.Clients{Kube: cs}, cs
}

func TestDeploymentHistory(t *testing.T) {
	d := testDeployment("web:3", false)
	other := testReplicaSet(&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "other", UID: "o-uid"}}, "9", "other:1", "")
	other.Name = "other-9"
	noRevision := testReplicaSet(d, "x", "web:x", "")
	cl, _ := fakeClients(d, testReplicaSet(d, "1", "web:1", "first"), testReplicaSet(d, "3", "web:3", ""),
		testReplicaSet(d, "2", "web:2", ""), other, noRevision)
	h, err := History(context.Background(), cl, deploymentRes, "ns", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 || h[0].Revision != 1 || h[2].Revision != 3 || !h[2].Current || h[0].Current || h[1].Current {
		t.Fatalf("history: %+v", h)
	}
	if h[0].ChangeCause != "first" || h[0].Images[0] != "web:1" || h[0].Name != "web-1" || *h[0].Replicas != 0 {
		t.Errorf("revision 1: %+v", h[0])
	}
	y, err := RevisionYAML(context.Background(), cl, deploymentRes, "ns", "web", 2)
	if err != nil || !strings.Contains(y, "image: web:2") || strings.Contains(y, "pod-template-hash") || strings.Contains(y, "creationTimestamp") {
		t.Errorf("yaml: %q %v", y, err)
	}
	diff, err := RevisionDiff(context.Background(), cl, deploymentRes, "ns", "web", 1, 3)
	if err != nil || !strings.Contains(diff, "-  - image: web:1") || !strings.Contains(diff, "+  - image: web:3") || !strings.Contains(diff, "(revision 1)") {
		t.Errorf("diff: %q %v", diff, err)
	}
	if _, err := RevisionYAML(context.Background(), cl, deploymentRes, "ns", "web", 7); err == nil || !strings.Contains(err.Error(), "revision 7 not found") {
		t.Errorf("missing revision: %v", err)
	}
}

func TestRollbackDeployment(t *testing.T) {
	ctx := context.Background()
	d := testDeployment("web:3", false)
	rs1 := testReplicaSet(d, "1", "web:1", "first")
	rs1.Annotations["note"] = "from rs1"
	cl, cs := fakeClients(d, rs1, testReplicaSet(d, "2", "web:2", ""), testReplicaSet(d, "3", "web:3", ""))
	o := WriteOptions{FieldManager: "theseus"}

	ch, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 1, o)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Action != "rolled back to revision 1" || !strings.Contains(ch.Diff, "-  - image: web:3") || !strings.Contains(ch.Diff, "+  - image: web:1") {
		t.Errorf("change: %+v", ch)
	}
	got, _ := cs.AppsV1().Deployments("ns").Get(ctx, "web", metav1.GetOptions{})
	if img := got.Spec.Template.Spec.Containers[0].Image; img != "web:1" {
		t.Errorf("image %s", img)
	}
	if _, ok := got.Spec.Template.Labels[appsv1.DefaultDeploymentUniqueLabelKey]; ok {
		t.Error("the ReplicaSet's hash label went into the Deployment")
	}
	// annotations as kubectl sets them: the Deployment's revision stays, the ReplicaSet's others come along
	if a := got.Annotations; a[revisionAnnotation] != "3" || a["note"] != "from rs1" || a[changeCauseAnnotation] != "first" || a["team"] != "" {
		t.Errorf("annotations: %v", a)
	}

	// revision 0 is the one before the current: here revision 2
	cl, cs = fakeClients(d, testReplicaSet(d, "1", "web:1", ""), testReplicaSet(d, "2", "web:2", ""), testReplicaSet(d, "3", "web:3", ""))
	if ch, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 0, o); err != nil || ch.Action != "rolled back to revision 2" {
		t.Errorf("previous: %+v %v", ch, err)
	}
	// rolling back to the current template changes nothing
	cl, cs = fakeClients(d, testReplicaSet(d, "3", "web:3", ""), testReplicaSet(d, "2", "web:2", ""))
	if ch, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 3, o); err != nil || ch.Action != "unchanged" || ch.Diff != "" {
		t.Errorf("current: %+v %v", ch, err)
	}
	if n := len(cs.Actions()); cs.Actions()[n-1].GetVerb() == "patch" {
		t.Error("patched although nothing changes")
	}
	// a dry run sends the patch with dryRun
	cl, cs = fakeClients(d, testReplicaSet(d, "1", "web:1", ""), testReplicaSet(d, "3", "web:3", ""))
	if ch, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 1, WriteOptions{DryRun: true}); err != nil || !ch.DryRun || ch.Diff == "" {
		t.Errorf("dry run: %+v %v", ch, err)
	}
	last := cs.Actions()[len(cs.Actions())-1]
	if last.GetVerb() != "patch" {
		t.Fatalf("last action %s", last.GetVerb())
	}
}

func TestRollbackRefused(t *testing.T) {
	ctx := context.Background()
	d := testDeployment("web:2", true)
	cl, _ := fakeClients(d, testReplicaSet(d, "1", "web:1", ""), testReplicaSet(d, "2", "web:2", ""))
	if _, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 1, WriteOptions{}); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Errorf("paused: %v", err)
	}
	d = testDeployment("web:1", false)
	cl, _ = fakeClients(d, testReplicaSet(d, "1", "web:1", ""))
	if _, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 0, WriteOptions{}); err == nil || !strings.Contains(err.Error(), "no earlier revision") {
		t.Errorf("only one revision: %v", err)
	}
	if _, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 5, WriteOptions{}); err == nil || !strings.Contains(err.Error(), "revision 5 not found") {
		t.Errorf("missing revision: %v", err)
	}
	pods := Resource{GVK: schema.GroupVersionKind{Version: "v1", Kind: "Pod"}, Namespaced: true}
	if _, err := Rollback(ctx, cl, pods, "ns", "p", 1, WriteOptions{}); err == nil || !strings.Contains(err.Error(), "no rollout history") {
		t.Errorf("pod: %v", err)
	}
	denied := WriteOptions{Check: func(Resource, string) error { return errRefused }}
	if _, err := Rollback(ctx, cl, deploymentRes, "ns", "web", 1, denied); err != errRefused {
		t.Errorf("policy: %v", err)
	}
}

var errRefused = &refusedError{}

type refusedError struct{}

func (*refusedError) Error() string { return "refused" }

func controllerRevision(owner *appsv1.StatefulSet, revision int64, image string) *appsv1.ControllerRevision {
	tmpl := podTemplate(image, map[string]string{"app": "db"})
	data := map[string]any{"spec": map[string]any{"template": tmpl}}
	data["spec"].(map[string]any)["template"] = func() map[string]any {
		m, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&tmpl)
		m["$patch"] = "replace"
		return m
	}()
	raw, _ := json.Marshal(data)
	return &appsv1.ControllerRevision{
		ObjectMeta: metav1.ObjectMeta{Name: "db-" + image, Namespace: "ns", Labels: map[string]string{"app": "db"},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(owner, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Revision: revision, Data: runtime.RawExtension{Raw: raw},
	}
}

func TestStatefulSetHistoryAndRollback(t *testing.T) {
	ctx := context.Background()
	s := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "ns", UID: "s-uid"},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "db"}},
			Template: podTemplate("db:2", map[string]string{"app": "db"}),
		},
	}
	cl, cs := fakeClients(s, controllerRevision(s, 1, "db:1"), controllerRevision(s, 2, "db:2"))
	h, err := History(ctx, cl, statefulSetRes, "ns", "db")
	if err != nil || len(h) != 2 || !h[1].Current || h[0].Images[0] != "db:1" || h[0].Replicas != nil {
		t.Fatalf("history: %+v %v", h, err)
	}
	if ch, err := Rollback(ctx, cl, statefulSetRes, "ns", "db", 2, WriteOptions{}); err != nil || ch.Action != "unchanged" {
		t.Errorf("current: %+v %v", ch, err)
	}
	ch, err := Rollback(ctx, cl, statefulSetRes, "ns", "db", 1, WriteOptions{})
	if err != nil || ch.Action != "rolled back to revision 1" || !strings.Contains(ch.Diff, "+  - image: db:1") {
		t.Fatalf("rollback: %+v %v", ch, err)
	}
	got, _ := cs.AppsV1().StatefulSets("ns").Get(ctx, "db", metav1.GetOptions{})
	if img := got.Spec.Template.Spec.Containers[0].Image; img != "db:1" {
		t.Errorf("image %s", img)
	}
}
