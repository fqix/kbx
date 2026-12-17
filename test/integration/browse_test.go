//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/service"
	"github.com/fqix/kbx/internal/store"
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

func hostClient(t *testing.T) kubernetes.Interface {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "KBX_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "KBX_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	return kubernetes.NewForConfigOrDie(cfg)
}

func TestBrowse(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	st := store.New(t.TempDir(), c)
	sink := &eventSink{}
	core := service.NewCore(service.Options{Store: st, Dist: dist, Home: t.TempDir(), Emit: sink.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "KBX_IT_HOST_KUBECONFIG"), []string{env(t, "KBX_IT_HOST_CONTEXT")}); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: model.Connection{
		Name: "ssh", Mode: model.ModeSSHRemote, SSH: sshTarget(t),
		Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")},
	}}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	kc := hostClient(t)
	pod := dnsPod(t)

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
				cats[rt.Name] = rt.Category
			}
			if cats["pods"] != "Workloads" || cats["deployments"] != "Workloads" || cats["nodes"] != "Cluster" || cats["secrets"] != "Config" {
				t.Fatalf("unexpected categories: pods=%s deployments=%s nodes=%s secrets=%s", cats["pods"], cats["deployments"], cats["nodes"], cats["secrets"])
			}

			nss, err := b.Namespaces(ctx, conn.ID)
			if err != nil || !contains(nss, "kube-system") {
				t.Fatalf("namespaces: %v %v", nss, err)
			}

			tbl, err := b.List(ctx, conn.ID, "pods", "kube-system", "")
			if err != nil {
				t.Fatal(err)
			}
			if tbl.Columns[0] != "Name" || len(tbl.Rows) == 0 || tbl.Rows[0].Namespace != "kube-system" || tbl.Rows[0].Name == "" {
				t.Fatalf("pods table: %+v", tbl)
			}
			all, err := b.List(ctx, conn.ID, "deployments.v1.apps", "", "")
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
			name := fmt.Sprintf("kbx-it-%d", time.Now().UnixNano())
			if _, err := kc.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			defer kc.CoreV1().ConfigMaps("default").Delete(context.Background(), name, metav1.DeleteOptions{})
			sink.waitFor(t, "watch change", func(ev any) bool {
				e, ok := ev.(service.ChangedEvent)
				return ok && e.Watch == watch
			})
			b.StopStream(watch)
			t.Logf("OK: %s: %d resource types, %d pods in kube-system, logs and watch work", conn.Mode, len(types), len(tbl.Rows))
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
