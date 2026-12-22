//go:build integration

package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

const writeNS = "theseus-it-mcp-write"

func TestMCPWrite(t *testing.T) {
	kc := hostClient(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_ = kc.CoreV1().Namespaces().Delete(context.Background(), writeNS, metav1.DeleteOptions{})
	})
	cs := mcpSession(t, func(cfg *store.Config) {
		cfg.MCP.Mode, cfg.MCP.SkipConfirm = model.MCPReadWrite, true // the client of the tests cannot ask
		cfg.MCP.AllowedTools = policy.AllTools
		prod := cfg.Connections[1] // kind-ssh
		prod.ID, prod.Name, prod.Production = "p", "kind-prod", true
		cfg.Connections = append(cfg.Connections, prod)
		cfg.MCP.AllowedConnections = append(cfg.MCP.AllowedConnections, "p")
	})

	mustOK(t, cs, "theseus_apply", map[string]any{"connection": "kind-direct", "manifest": "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: " + writeNS + "\n"}, "Namespace/"+writeNS+": created")

	for _, conn := range []string{"kind-direct", "kind-ssh"} {
		t.Run(conn, func(t *testing.T) {
			name := "web-" + strings.TrimPrefix(conn, "kind-")
			manifest := fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata: {name: %[1]s}
spec:
  replicas: 1
  selector: {matchLabels: {app: %[1]s}}
  template:
    metadata: {labels: {app: %[1]s}}
    spec:
      containers: [{name: c, image: registry.k8s.io/pause:3.10}]
---
apiVersion: v1
kind: ConfigMap
metadata: {name: %[1]s}
data: {a: "1"}
`, name)
			args := func(kv ...any) map[string]any {
				m := map[string]any{"connection": conn, "namespace": writeNS}
				for i := 0; i < len(kv); i += 2 {
					m[kv[i].(string)] = kv[i+1]
				}
				return m
			}

			mustOK(t, cs, "theseus_apply", args("manifest", manifest, "dry_run", true), "Deployment/"+name+" in "+writeNS+": created (dry run", "+  replicas: 1")
			if _, err := kc.AppsV1().Deployments(writeNS).Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("dry run should store nothing: %v", err)
			}
			mustOK(t, cs, "theseus_apply", args("manifest", manifest), "Deployment/"+name+" in "+writeNS+": created", "ConfigMap/"+name+" in "+writeNS+": created")
			// the deployment controller adds its revision annotation a moment later, which would show as a change
			for i := 0; ; i++ {
				d, err := kc.AppsV1().Deployments(writeNS).Get(ctx, name, metav1.GetOptions{})
				if err == nil && d.Annotations["deployment.kubernetes.io/revision"] != "" {
					break
				}
				if i == 100 {
					t.Fatalf("no revision on the deployment after 10s: %v", err)
				}
				time.Sleep(100 * time.Millisecond)
			}
			mustOK(t, cs, "theseus_apply", args("manifest", manifest), "Deployment/"+name+" in "+writeNS+": unchanged", "ConfigMap/"+name+" in "+writeNS+": unchanged")
			mustOK(t, cs, "theseus_apply", args("manifest", strings.Replace(manifest, `a: "1"`, `a: "2"`, 1)), "ConfigMap/"+name+" in "+writeNS+": configured", `-  a: "1"`, `+  a: "2"`)

			mustOK(t, cs, "theseus_apply", args("manifest", manifest, "dry_run", true, "force_conflicts", true), "Takes over fields that other managers own")

			mustOK(t, cs, "theseus_scale", args("name", name, "replicas", 2), "scaled", "+spec.replicas: 2")
			if d, _ := kc.AppsV1().Deployments(writeNS).Get(ctx, name, metav1.GetOptions{}); d == nil || *d.Spec.Replicas != 2 {
				t.Fatal("scale did not take effect")
			}
			mustOK(t, cs, "theseus_scale", args("name", name, "replicas", 0, "dry_run", true), "dry run")
			if d, _ := kc.AppsV1().Deployments(writeNS).Get(ctx, name, metav1.GetOptions{}); *d.Spec.Replicas != 2 {
				t.Fatal("a dry-run scale changed replicas")
			}
			mustOK(t, cs, "theseus_rollout_restart", args("resource", "deploy", "name", name), "restarted")
			if d, _ := kc.AppsV1().Deployments(writeNS).Get(ctx, name, metav1.GetOptions{}); d.Spec.Template.Annotations["kubectl.kubernetes.io/restartedAt"] == "" {
				t.Fatal("restart did not set the annotation")
			}
			mustErr(t, cs, "theseus_rollout_restart", args("resource", "configmaps", "name", name), "cannot be restarted")

			secret := fmt.Sprintf("apiVersion: v1\nkind: Secret\nmetadata: {name: %s}\nstringData: {password: hunter2-%s}\n", name, conn)
			out := mustOK(t, cs, "theseus_apply", args("manifest", secret), "Secret/"+name)
			if strings.Contains(out, "hunter2") {
				t.Fatalf("secret value leaked in the diff:\n%s", out)
			}

			mustOK(t, cs, "theseus_delete", args("resource", "configmaps", "name", name, "dry_run", true), "deleted (dry run")
			mustOK(t, cs, "theseus_delete", args("resource", "configmaps", "name", name), "ConfigMap/"+name+" in "+writeNS+": deleted")
			if _, err := kc.CoreV1().ConfigMaps(writeNS).Get(ctx, name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Fatalf("configmap should be gone: %v", err)
			}
			mustErr(t, cs, "theseus_delete", args("name", name), `missing properties: ["resource"]`)

			// a pod of its own, commands in it, and that the same name is not taken over
			pod := "run-" + name
			run := args("image", busyboxImage, "name", pod, "command", []string{"sleep", "600"}, "port", 80)
			mustOK(t, cs, "theseus_run", run, "Pod/"+pod+" in "+writeNS+": created", "Service/"+pod+" in "+writeNS+": created")
			mustErr(t, cs, "theseus_run", run, "already exists")
			waitLong(t, ctx, "the pod to run", func() bool {
				p, err := kc.CoreV1().Pods(writeNS).Get(ctx, pod, metav1.GetOptions{})
				return err == nil && p.Status.Phase == corev1.PodRunning
			})
			mustOK(t, cs, "theseus_exec", args("pod", pod, "command", []string{"sh", "-c", "echo out; echo no >&2; exit 4"}), "out\n", "stderr:\nno\n", "exit code 4")
			mustOK(t, cs, "theseus_exec", args("pod", pod, "command", []string{"touch", "/x"}, "dry_run", true), "touch /x", "nothing was run")
			mustOK(t, cs, "theseus_exec", args("pod", pod, "command", []string{"ls", "/x"}), "exit code 1")

			// helm reaches the cluster through the local proxy, whatever the mode of the connection
			release := "rel-" + strings.TrimPrefix(conn, "kind-")
			installChart(t, release)
			mustOK(t, cs, "theseus_helm_uninstall", args("name", release, "dry_run", true), "would be uninstalled", "ConfigMap", release+"-cm")
			mustOK(t, cs, "theseus_helm_uninstall", args("name", release), "was uninstalled")
			if _, err := kc.CoreV1().ConfigMaps(writeNS).Get(ctx, release+"-cm", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Errorf("the release's object should be gone: %v", err)
			}
		})
	}

	// policy limits
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x}\n"
	mustErr(t, cs, "theseus_apply", map[string]any{"connection": "kind-prod", "namespace": writeNS, "manifest": cm}, "THESEUS_READ_ONLY")
	mustErr(t, cs, "theseus_exec", map[string]any{"connection": "kind-prod", "namespace": writeNS, "pod": "run-web-ssh", "command": []string{"id"}}, "THESEUS_READ_ONLY")
	mustErr(t, cs, "theseus_exec", map[string]any{"connection": "kind-kubectl", "namespace": writeNS, "pod": "run-web-ssh", "command": []string{"id"}}, "THESEUS_READ_ONLY")
	mustErr(t, cs, "theseus_exec", map[string]any{"connection": "kind-limited", "namespace": writeNS, "pod": "run-web-ssh", "command": []string{"id"}}, "may not access namespace")
	mustErr(t, cs, "theseus_helm_uninstall", map[string]any{"connection": "kind-limited", "namespace": "kube-system", "name": "metrics-server"}, "a chart can contain anything")
	mustErr(t, cs, "theseus_delete", map[string]any{"connection": "kind-prod", "namespace": writeNS, "resource": "deploy", "name": "web-ssh"}, "production")
	mustErr(t, cs, "theseus_apply", map[string]any{"connection": "kind-limited", "namespace": writeNS, "manifest": "apiVersion: v1\nkind: Secret\nmetadata: {name: x}\n"}, "may not access namespace")
	mustErr(t, cs, "theseus_apply", map[string]any{"connection": "kind-limited", "manifest": cm}, "may not access resource configmaps")
	mustErr(t, cs, "theseus_delete", map[string]any{"connection": "kind-limited", "resource": "namespaces", "name": writeNS}, "cluster-scoped")
	// every object is checked before any is written: the denied second object stops the first too
	mixed := "apiVersion: v1\nkind: Secret\nmetadata: {name: theseus-it-ok, namespace: kube-system}\n---\n" + cm
	mustErr(t, cs, "theseus_apply", map[string]any{"connection": "kind-limited", "manifest": mixed}, "may not access resource configmaps")
	if _, err := kc.CoreV1().Secrets("kube-system").Get(ctx, "theseus-it-ok", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		_ = kc.CoreV1().Secrets("kube-system").Delete(ctx, "theseus-it-ok", metav1.DeleteOptions{})
		t.Fatalf("a denied manifest should write nothing: %v", err)
	}
	mustErr(t, cs, "theseus_apply", map[string]any{"connection": "kind-direct", "namespace": writeNS, "manifest": "apiVersion: v1\nkind: Secret\nmetadata: {name: m}\nstringData: {p: \"***(6 bytes)\"}\n"}, "masked values")
}

// installChart installs a chart with one ConfigMap with helm on this computer.
func installChart(t *testing.T, release string) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range map[string]string{
		"Chart.yaml":        "apiVersion: v2\nname: it\nversion: 0.1.0\n",
		"templates/cm.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: \"{{ .Release.Name }}-cm\"}\n",
	} {
		f := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("helm", "install", release, dir, "--namespace", writeNS, "--kubeconfig", env(t, "THESEUS_IT_HOST_KUBECONFIG"), "--kube-context", env(t, "THESEUS_IT_HOST_CONTEXT")).CombinedOutput()
	if err != nil {
		t.Fatalf("helm install: %v\n%s", err, out)
	}
}
