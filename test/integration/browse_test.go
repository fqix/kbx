//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

type eventSink struct {
	mu     sync.Mutex
	events []any
}

func (e *eventSink) emit(_ string, data any) {
	e.mu.Lock()
	e.events = append(e.events, data)
	e.mu.Unlock()
}

// waitFor polls the collected events until match returns true.
func (e *eventSink) waitFor(t *testing.T, what string, match func(any) bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		for _, ev := range e.events {
			if match(ev) {
				e.mu.Unlock()
				return
			}
		}
		e.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

const noNamespaceEvent = "theseus-it-no-namespace"

func hostClient(t *testing.T) kubernetes.Interface {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "THESEUS_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "THESEUS_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	return kubernetes.NewForConfigOrDie(cfg)
}

func TestBrowse(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	st := store.New(t.TempDir(), c)
	sink := &eventSink{}
	core := service.NewCore(service.Options{Store: st, Home: t.TempDir(), Emit: sink.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	kc := hostClient(t)
	pod := dnsPod(t)

	// some controllers leave out the namespace of the object an event is about
	now := metav1.Now()
	noNS, err := kc.CoreV1().Events("default").Create(context.Background(), &corev1.Event{ObjectMeta: metav1.ObjectMeta{GenerateName: "theseus-it-"}, Type: corev1.EventTypeWarning,
		InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Endpoints", Name: noNamespaceEvent}, Reason: "Test", FirstTimestamp: now, LastTimestamp: now, Count: 1}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = kc.CoreV1().Events("default").Delete(context.Background(), noNS.Name, metav1.DeleteOptions{})
	})

	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()

			types, err := b.ResourceTypes(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			cats := map[string]string{}
			for _, rt := range types {
				cats[rt.Resource] = rt.Category
			}
			if cats["pods"] != "Workloads" || cats["deployments.v1.apps"] != "Workloads" || cats["nodes"] != "Cluster" || cats["secrets"] != "Config" {
				t.Fatalf("unexpected categories: pods=%s deployments=%s nodes=%s secrets=%s", cats["pods"], cats["deployments.v1.apps"], cats["nodes"], cats["secrets"])
			}
			// metrics-server serves pods and nodes too; they must not land next to the real ones
			if c, ok := cats["pods.v1beta1.metrics.k8s.io"]; ok && c != "Other" {
				t.Fatalf("metrics pods category = %s, want Other", c)
			}

			nss, err := b.Namespaces(ctx, conn.ID)
			if err != nil || !contains(nss, "kube-system") {
				t.Fatalf("namespaces: %v %v", nss, err)
			}

			tbl, err := b.List(ctx, conn.ID, "pods", "kube-system", "", service.ExtraColumns{})
			if err != nil {
				t.Fatal(err)
			}
			if tbl.Columns[0] != "Name" || len(tbl.Rows) == 0 || tbl.Rows[0].Namespace != "kube-system" || tbl.Rows[0].Name == "" {
				t.Fatalf("pods table: %+v", tbl)
			}
			all, err := b.List(ctx, conn.ID, "deployments.v1.apps", "", "", service.ExtraColumns{})
			if err != nil || len(all.Rows) == 0 || !all.Namespaced {
				t.Fatalf("deployments in all namespaces: %+v %v", all, err)
			}

			ref := service.ObjectRef{ConnID: conn.ID, Resource: "deployments.v1.apps", Namespace: "kube-system", Name: "coredns"}
			y, err := b.YAML(ctx, ref, false)
			if err != nil || !strings.Contains(y, "kind: Deployment") || strings.Contains(y, "managedFields") {
				t.Fatalf("yaml: %v\n%s", err, y)
			}
			if _, err := b.Events(ctx, ref); err != nil {
				t.Fatal(err)
			}
			ctrs, err := b.Containers(ctx, conn.ID, "kube-system", pod)
			if err != nil || len(ctrs) == 0 {
				t.Fatalf("containers: %v %v", ctrs, err)
			}

			// follow logs: at least one chunk arrives
			stream := "logs-" + conn.ID
			if err := b.FollowLogs(ctx, stream, service.LogOptions{ConnID: conn.ID, Namespace: "kube-system", Pod: pod, Tail: 5}); err != nil {
				t.Fatal(err)
			}
			sink.waitFor(t, "log text", func(ev any) bool {
				e, ok := ev.(service.LogEvent)
				return ok && e.Stream == stream && e.Text != ""
			})
			b.StopStream(stream)

			// watch: creating a configmap triggers a change event
			watch := "watch-" + conn.ID
			if err := b.Watch(ctx, watch, conn.ID, "configmaps", "default", ""); err != nil {
				t.Fatal(err)
			}
			name := fmt.Sprintf("theseus-it-%d", time.Now().UnixNano())
			if _, err := kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			defer kc.CoreV1().ConfigMaps("default").Delete(context.Background(), name, metav1.DeleteOptions{})
			sink.waitFor(t, "watch change", func(ev any) bool {
				e, ok := ev.(service.ChangedEvent)
				return ok && e.Watch == watch
			})
			b.StopStream(watch)

			testColumns(ctx, t, b, conn.ID, pod)
			testDetails(ctx, t, b, conn.ID, pod)
			if conn.Mode == model.ModeSSHKubectl {
				text, err := conns.HostKubeconfig(ctx, conn.ID)
				if err != nil || !strings.Contains(text, env(t, "THESEUS_IT_SERVER_INTERNAL")) || !strings.Contains(text, "client-key-data: DATA+OMITTED") {
					t.Errorf("the host's kubeconfig: %v\n%s", err, text)
				}
			}
			t.Logf("OK: %s: %d resource types, %d pods in kube-system, logs, watch, details and overview work", conn.Mode, len(types), len(tbl.Rows))
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// testColumns covers the columns besides the default ones; they are the same in
// every mode, but for the case of the names.
func testColumns(ctx context.Context, t *testing.T, b *service.BrowseService, connID, pod string) {
	t.Helper()
	list := func(resource, ns string, extra service.ExtraColumns) (service.TableView, string) {
		t.Helper()
		v, err := b.List(ctx, connID, resource, ns, "", extra)
		if err != nil {
			t.Fatalf("%s %+v: %v", resource, extra, err)
		}
		for _, r := range v.Rows {
			if len(r.Cells) != len(v.Columns) {
				t.Fatalf("%s %+v: %d cells for the columns %q", resource, extra, len(r.Cells), v.Columns)
			}
		}
		return v, strings.ToLower(strings.Join(v.Columns, "|"))
	}
	wide := service.ExtraColumns{Wide: true, Labels: []string{"k8s-app", "theseus.example.com/none"}}
	v, cols := list("pods", "kube-system", wide)
	if cols != "name|ready|status|restarts|age|ip|node|nominated node|readiness gates|k8s-app|theseus.example.com/none" || fmt.Sprint(v.Wide) != "[5 6 7 8]" {
		t.Errorf("wide pods: columns %s, wide %v", cols, v.Wide)
	}
	found := false
	for _, r := range v.Rows {
		if r.Name == pod {
			found = true
			if r.Cells[0] != pod || strings.Count(r.Cells[5], ".") != 3 || r.Cells[6] == "" || r.Cells[9] != "kube-dns" || r.Cells[10] != "" {
				t.Errorf("wide pod: %q", r.Cells)
			}
		}
	}
	if !found {
		t.Errorf("%s is not in the wide list", pod)
	}
	if v, cols := list("pods", "", service.ExtraColumns{Labels: []string{"k8s-app"}}); cols != "name|ready|status|restarts|age|k8s-app" || len(v.Wide) != 0 || !hasRow(v, pod) {
		t.Errorf("pods with a label: columns %s, wide %v", cols, v.Wide)
	}
	if v, cols := list("nodes", "", wide); !strings.Contains(cols, "|internal-ip|") || len(v.Wide) == 0 || len(v.Rows) == 0 {
		t.Errorf("wide nodes: columns %s, wide %v", cols, v.Wide)
	}
	// no wide columns, and none at all where there is no table
	if v, cols := list("configmaps", "kube-system", wide); !strings.HasPrefix(cols, "name|data|age|") || len(v.Wide) != 0 {
		t.Errorf("wide configmaps: columns %s, wide %v", cols, v.Wide)
	}
	if v, cols := list("pods.v1beta1.metrics.k8s.io", "kube-system", wide); !strings.HasSuffix(cols, "|k8s-app|theseus.example.com/none") || !hasRow(v, pod) {
		t.Errorf("metrics of pods: columns %s, wide %v", cols, v.Wide)
	}
	list("events", "", wide)
}

// testDetails covers the details panel (object, related objects) and the
// overview page against kube-system's coredns.
func testDetails(ctx context.Context, t *testing.T, b *service.BrowseService, connID, pod string) {
	t.Helper()
	deploy := service.ObjectRef{ConnID: connID, Resource: "deployments.v1.apps", Namespace: "kube-system", Name: "coredns"}
	obj, err := b.Object(ctx, deploy)
	if err != nil || obj["kind"] != "Deployment" {
		t.Fatalf("object: %v %v", obj["kind"], err)
	}
	if md, _ := obj["metadata"].(map[string]any); md["managedFields"] != nil {
		t.Fatal("object keeps managedFields")
	}

	rel, err := b.Related(ctx, deploy)
	if err != nil || len(rel) != 2 || rel[0].Title != "ReplicaSets" || len(rel[0].Table.Rows) == 0 || rel[1].Title != "Pods" || !hasRow(rel[1].Table, pod) {
		t.Fatalf("deployment related: %+v %v", rel, err)
	}
	// the ReplicaSet found above lists its pods, owned by it
	rs := service.ObjectRef{ConnID: connID, Resource: rel[0].Resource, Namespace: "kube-system", Name: rel[0].Table.Rows[0].Name}
	if rel, err := b.Related(ctx, rs); err != nil || len(rel) != 1 || len(rel[0].Table.Rows) == 0 {
		t.Fatalf("replicaset related: %+v %v", rel, err)
	}
	svc := service.ObjectRef{ConnID: connID, Resource: "services", Namespace: "kube-system", Name: "kube-dns"}
	if rel, err := b.Related(ctx, svc); err != nil || len(rel) != 1 || !hasRow(rel[0].Table, pod) {
		t.Fatalf("service related: %+v %v", rel, err)
	}
	p, err := b.Object(ctx, service.ObjectRef{ConnID: connID, Resource: "pods", Namespace: "kube-system", Name: pod})
	if err != nil {
		t.Fatal(err)
	}
	node, _ := p["spec"].(map[string]any)["nodeName"].(string)
	if rel, err := b.Related(ctx, service.ObjectRef{ConnID: connID, Resource: "nodes", Name: node}); err != nil || len(rel) != 1 || !hasRow(rel[0].Table, pod) {
		t.Fatalf("node related: %+v %v", rel, err)
	}
	if rel, err := b.Related(ctx, service.ObjectRef{ConnID: connID, Resource: "configmaps", Namespace: "kube-system", Name: "coredns"}); err != nil || len(rel) != 0 {
		t.Fatalf("configmap related: %+v %v", rel, err)
	}

	ov, err := b.Overview(ctx, connID, "")
	if err != nil || len(ov.Errors) != 0 || ov.Nodes == nil || ov.Nodes.Total == 0 || ov.Nodes.Ready == 0 || ov.CPU.Allocatable <= 0 || ov.Memory.Allocatable <= 0 || ov.CPU.Requests <= 0 {
		t.Fatalf("cluster overview: %+v %v", ov, err)
	}
	counts := map[string]int{}
	for _, w := range ov.Workloads {
		if w.Error != "" {
			t.Fatalf("overview %s: %s", w.Kind, w.Error)
		}
		counts[w.Kind] = w.Total
	}
	if len(ov.Workloads) != 7 || counts["Pod"] == 0 || counts["Deployment"] == 0 || counts["DaemonSet"] == 0 {
		t.Fatalf("overview workloads: %+v", ov.Workloads)
	}
	nsov, err := b.Overview(ctx, connID, "kube-system")
	if err != nil || nsov.Nodes != nil || nsov.CPU.Allocatable != 0 || nsov.CPU.Requests <= 0 || nsov.Workloads[0].Total == 0 || nsov.Workloads[0].Total > counts["Pod"] {
		t.Fatalf("namespace overview: %+v %v", nsov, err)
	}
	if !slices.ContainsFunc(ov.Warnings, func(w service.WarningEvent) bool { return w.Name == noNamespaceEvent && w.Resource == "" }) {
		t.Errorf("a warning about an object without its namespace: %+v", ov.Warnings)
	}
	// a warning event names a resource the details panel can open
	for _, w := range ov.Warnings {
		if w.Resource != "" && w.Name != "" {
			if _, err := b.Object(ctx, service.ObjectRef{ConnID: connID, Resource: w.Resource, Namespace: w.Namespace, Name: w.Name}); err != nil && !strings.Contains(err.Error(), "not found") {
				t.Fatalf("open %s %s/%s from a warning: %v", w.Resource, w.Namespace, w.Name, err)
			}
			break
		}
	}
}

func hasRow(tv service.TableView, name string) bool {
	for _, r := range tv.Rows {
		if r.Name == name {
			return true
		}
	}
	return false
}
