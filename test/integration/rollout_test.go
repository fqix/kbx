//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const rolloutNS = "theseus-it-rollout"

// rolloutWorkloads creates a Deployment, StatefulSet and DaemonSet with three
// revisions each: STAGE=1, 2 and 3 in the pod template.
func rolloutWorkloads(t *testing.T, ctx context.Context, kc kubernetes.Interface, ns string) {
	t.Helper()
	_ = kc.CoreV1().Namespaces().Delete(ctx, ns, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), ns, metav1.DeleteOptions{}) })
	sel := func(app string) *metav1.LabelSelector {
		return &metav1.LabelSelector{MatchLabels: map[string]string{"app": app}}
	}
	tmpl := func(app string) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": app}}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{Name: "c", Image: "registry.k8s.io/pause:3.10", ImagePullPolicy: corev1.PullIfNotPresent,
				Env: []corev1.EnvVar{{Name: "STAGE", Value: "1"}}}},
		}}
	}
	apps := kc.AppsV1()
	if _, err := apps.Deployments(ns).Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{Replicas: new(int32(1)), Selector: sel("web"), Template: tmpl("web")}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := apps.StatefulSets(ns).Create(ctx, &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "db"},
		Spec: appsv1.StatefulSetSpec{Replicas: new(int32(1)), ServiceName: "db", Selector: sel("db"), Template: tmpl("db")}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := apps.DaemonSets(ns).Create(ctx, &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent"},
		Spec: appsv1.DaemonSetSpec{Selector: sel("agent"), Template: tmpl("agent")}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for stage := 2; stage <= 3; stage++ {
		waitRevisions(t, ctx, kc, ns, stage-1)
		patch := []byte(fmt.Sprintf(`{"spec":{"template":{"spec":{"containers":[{"name":"c","env":[{"name":"STAGE","value":"%d"}]}]}}}}`, stage))
		for kind, patchFn := range map[string]func() error{
			"deployment": func() error {
				_, err := apps.Deployments(ns).Patch(ctx, "web", types.StrategicMergePatchType, patch, metav1.PatchOptions{})
				return err
			},
			"statefulset": func() error {
				_, err := apps.StatefulSets(ns).Patch(ctx, "db", types.StrategicMergePatchType, patch, metav1.PatchOptions{})
				return err
			},
			"daemonset": func() error {
				_, err := apps.DaemonSets(ns).Patch(ctx, "agent", types.StrategicMergePatchType, patch, metav1.PatchOptions{})
				return err
			},
		} {
			if err := patchFn(); err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
		}
	}
	waitRevisions(t, ctx, kc, ns, 3)
}

// waitRevisions waits until each workload has n revisions recorded.
func waitRevisions(t *testing.T, ctx context.Context, kc kubernetes.Interface, ns string, n int) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("%d revisions of each workload", n), func() bool {
		rs, err1 := kc.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{})
		crs, err2 := kc.AppsV1().ControllerRevisions(ns).List(ctx, metav1.ListOptions{})
		return err1 == nil && err2 == nil && len(rs.Items) == n && len(crs.Items) == 2*n
	})
}

func stage(t *testing.T, tmpl corev1.PodTemplateSpec) string {
	t.Helper()
	for _, e := range tmpl.Spec.Containers[0].Env {
		if e.Name == "STAGE" {
			return e.Value
		}
	}
	t.Fatalf("no STAGE in %+v", tmpl.Spec.Containers[0].Env)
	return ""
}

// TestRollout reads the history of all three kinds on every connection mode
// and rolls them back where writes are allowed.
func TestRollout(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: os.Getenv("HOME")})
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rolloutWorkloads(t, ctx, kc, rolloutNS)
	apps := kc.AppsV1()
	templates := map[string]func() corev1.PodTemplateSpec{
		"deployments": func() corev1.PodTemplateSpec {
			d, _ := apps.Deployments(rolloutNS).Get(ctx, "web", metav1.GetOptions{})
			return d.Spec.Template
		},
		"statefulsets": func() corev1.PodTemplateSpec {
			s, _ := apps.StatefulSets(rolloutNS).Get(ctx, "db", metav1.GetOptions{})
			return s.Spec.Template
		},
		"daemonsets": func() corev1.PodTemplateSpec {
			d, _ := apps.DaemonSets(rolloutNS).Get(ctx, "agent", metav1.GetOptions{})
			return d.Spec.Template
		},
	}
	names := map[string]string{"deployments": "web", "statefulsets": "db", "daemonsets": "agent"}
	// direct rolls back to revision 1 (STAGE=1, renumbered 4), then ssh-tunnel to the one before: revision 3
	wantStage := map[string]string{model.ModeDirect: "1", model.ModeSSHTunnel: "3"}
	modes := []string{model.ModeDirect, model.ModeSSHTunnel, model.ModeSSHKubectl}
	for _, mode := range modes {
		var conn service.ConnectionView
		for _, c := range list {
			if c.Mode == mode {
				conn = c
			}
		}
		t.Run(mode, func(t *testing.T) {
			for res, name := range names {
				ref := service.ObjectRef{ConnID: conn.ID, Resource: res, Namespace: rolloutNS, Name: name}
				revs, err := b.RolloutHistory(ctx, ref)
				if err != nil {
					t.Fatalf("%s: %v", res, err)
				}
				last := revs[len(revs)-1]
				if !last.Current || len(revs) < 3 || revs[0].Current {
					t.Errorf("%s history: %+v", res, revs)
				}
				first := revs[0].Revision
				diff, err := b.RolloutDiff(ctx, ref, first, last.Revision)
				if err != nil || !strings.Contains(diff, "value: ") {
					t.Errorf("%s diff %d..%d: %q %v", res, first, last.Revision, diff, err)
				}
				if y, err := b.RolloutRevision(ctx, ref, first); err != nil || !strings.Contains(y, "name: STAGE") {
					t.Errorf("%s revision %d: %q %v", res, first, y, err)
				}

				if mode == model.ModeSSHKubectl {
					if _, err := b.Rollback(ctx, ref, 0, true); err == nil || !strings.Contains(err.Error(), "read-only") {
						t.Errorf("%s: ssh-kubectl rollback: %v", res, err)
					}
					continue
				}
				target := int64(1)
				if mode == model.ModeSSHTunnel {
					target = 0
				}
				before := stage(t, templates[res]())
				ch, err := b.Rollback(ctx, ref, target, true)
				if err != nil || !ch.DryRun || !strings.Contains(ch.Diff, "value: \""+before+"\"") {
					t.Fatalf("%s dry run: %+v %v", res, ch, err)
				}
				if got := stage(t, templates[res]()); got != before {
					t.Fatalf("%s: a dry run changed the template to stage %s", res, got)
				}
				if ch, err = b.Rollback(ctx, ref, target, false); err != nil || !strings.HasPrefix(ch.Action, "rolled back to revision") {
					t.Fatalf("%s: %+v %v", res, ch, err)
				}
				if got := stage(t, templates[res]()); got != wantStage[mode] {
					t.Errorf("%s: stage %s after the rollback, want %s", res, got, wantStage[mode])
				}
				// the controller records the template it rolled back to as the newest revision
				waitUntil(t, res+" to record the rollback", func() bool {
					revs, err := b.RolloutHistory(ctx, ref)
					return err == nil && revs[len(revs)-1].Revision > last.Revision
				})
				// rolling back to the current revision changes nothing
				now, _ := b.RolloutHistory(ctx, ref)
				if ch, err = b.Rollback(ctx, ref, now[len(now)-1].Revision, false); err != nil || ch.Action != "unchanged" {
					t.Errorf("%s: rolling back to the current revision: %+v %v", res, ch, err)
				}
			}
		})
	}

	// a paused Deployment is refused, as kubectl does
	var direct string
	for _, c := range list {
		if c.Mode == model.ModeDirect {
			direct = c.ID
		}
	}
	if _, err := apps.Deployments(rolloutNS).Patch(ctx, "web", types.MergePatchType, []byte(`{"spec":{"paused":true}}`), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Rollback(ctx, service.ObjectRef{ConnID: direct, Resource: "deployments", Namespace: rolloutNS, Name: "web"}, 2, false); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Errorf("paused: %v", err)
	}
	if _, err := b.RolloutHistory(ctx, service.ObjectRef{ConnID: direct, Resource: "pods", Namespace: "kube-system", Name: "x"}); err == nil || !strings.Contains(err.Error(), "no rollout history") {
		t.Errorf("pods: %v", err)
	}
}

// TestMCPRollout uses theseus_rollout_history and theseus_rollout_undo.
func TestMCPRollout(t *testing.T) {
	const ns = rolloutNS + "-mcp"
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	rolloutWorkloads(t, ctx, kc, ns)
	cs := mcpSession(t, func(cfg *store.Config) {
		cfg.MCP.Mode, cfg.MCP.SkipConfirm = model.MCPReadWrite, true
		cfg.MCP.AllowedTools = policy.AllTools
	})
	args := func(conn string, kv ...any) map[string]any {
		m := map[string]any{"connection": conn, "namespace": ns, "name": "web"}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	for _, conn := range []string{"kind-direct", "kind-ssh", "kind-kubectl", "kind-kubectl-own"} {
		out := mustOK(t, cs, "theseus_rollout_history", args(conn), "REVISION", "CURRENT")
		if !strings.Contains(out, "\n3 ") {
			t.Errorf("%s: %s", conn, out)
		}
		mustOK(t, cs, "theseus_rollout_history", args(conn, "resource", "statefulsets", "name", "db", "revision", 1), "value: \"1\"")
		mustOK(t, cs, "theseus_rollout_history", args(conn, "resource", "ds", "name", "agent", "revision", 3, "compare_to", 1), `-      value: "1"`, `+      value: "3"`)
	}
	mustErr(t, cs, "theseus_rollout_undo", args("kind-kubectl"), "THESEUS_READ_ONLY")
	mustErr(t, cs, "theseus_rollout_history", map[string]any{"connection": "kind-limited", "namespace": ns, "name": "web"}, "may not access namespace")

	mustOK(t, cs, "theseus_rollout_undo", args("kind-ssh", "to_revision", 1, "dry_run", true), "rolled back to revision 1 (dry run", `+      value: "1"`)
	d, _ := kc.AppsV1().Deployments(ns).Get(ctx, "web", metav1.GetOptions{})
	if got := stage(t, d.Spec.Template); got != "3" {
		t.Fatalf("a dry run changed the template to stage %s", got)
	}
	mustOK(t, cs, "theseus_rollout_undo", args("kind-direct"), "rolled back to revision 2")
	d, _ = kc.AppsV1().Deployments(ns).Get(ctx, "web", metav1.GetOptions{})
	if got := stage(t, d.Spec.Template); got != "2" {
		t.Fatalf("stage %s after the undo", got)
	}
	mustErr(t, cs, "theseus_rollout_undo", args("kind-direct", "to_revision", 9), "revision 9 not found")
}
