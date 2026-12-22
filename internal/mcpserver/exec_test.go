package mcpserver

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
)

func TestExecContainer(t *testing.T) {
	run := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "a"}, {Name: "b"}, {Name: "down"}}},
		Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "a", State: run}, {Name: "b", State: run}, {Name: "down"}}, EphemeralContainerStatuses: []corev1.ContainerStatus{{Name: "debug", State: run}}},
	}
	for name, want := range map[string]string{"": "a", "b": "b", "debug": "debug", "down": "error", "none": "error"} {
		if got, err := execContainer(p, name); got != want && (err == nil || want != "error") {
			t.Errorf("container %q: %q, %v", name, got, err)
		}
	}
	p.Annotations = map[string]string{"kubectl.kubernetes.io/default-container": "b"}
	if got, _ := execContainer(p, ""); got != "b" {
		t.Errorf("default container %q", got)
	}
}

// A command that was given up may go on writing.
func TestTailKeeperConcurrent(t *testing.T) {
	k := &tailKeeper{max: 100}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2000 {
			_, _ = k.Write([]byte("0123456789"))
		}
	}()
	for range 200 {
		if out := renderExec(k, &tailKeeper{max: 1}); len(out) > 300 {
			t.Fatalf("kept %d bytes", len(out))
		}
	}
	<-done
	if data, total := k.kept(); len(data) != 100 || total != 20000 {
		t.Errorf("kept %d of %d", len(data), total)
	}
}

func TestCommandLine(t *testing.T) {
	if got := commandLine([]string{"sh", "-c", "echo 'a b'; rm x", "", "a=b"}); got != `sh -c 'echo '\''a b'\''; rm x' '' a=b` {
		t.Errorf("got %s", got)
	}
}

func TestRunManifest(t *testing.T) {
	name := func(in runInput) string {
		if _, err := runManifest(&in); err != nil {
			t.Fatal(err)
		}
		return in.Name
	}
	in := runInput{Image: "ghcr.io/x/My_App:1@sha256:abc", Command: []string{"a"}}
	dry := in
	dry.DryRun = true
	if name(in) != name(dry) || !strings.HasPrefix(name(in), "my-app-") {
		t.Errorf("a dry run names the pod %s, the run %s", name(dry), name(in))
	}
	other := in
	other.Command = []string{"b"}
	if name(in) == name(other) {
		t.Error("two different pods have one name")
	}
	if n := name(runInput{Image: "7zip"}); !strings.HasPrefix(n, "run-7zip-") {
		t.Errorf("name %s", n)
	}
	m, err := runManifest(&runInput{Image: "i", Name: "web", Port: 80, Env: map[string]string{"B": "2", "A": "1"}})
	if err != nil || !strings.Contains(m, "kind: Service") || !strings.Contains(m, "restartPolicy: Always") || strings.Index(m, "name: A") > strings.Index(m, "name: B") {
		t.Errorf("%v\n%s", err, m)
	}
	for _, bad := range []runInput{{}, {Image: "a b"}, {Image: "i", Name: "Bad_"}, {Image: "i", Port: 70000}} {
		if _, err := runManifest(&bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestCheckChart(t *testing.T) {
	for _, ok := range [][3]string{{"repo/chart", "", ""}, {"oci://r/c", "", "1.0"}, {"https://x/c.tgz", "", ""}, {"chart", "https://x", ""}} {
		if err := checkChart(ok[0], ok[1], ok[2]); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][3]string{{"", "", ""}, {"chart", "", ""}, {"--set=x", "https://x", ""}, {"r/c", "", "--x"}, {"/etc/c", "", ""}, {"./c", "", ""}, {"../c", "", ""}, {"~/c", "", ""}, {`C:\c`, "", ""}, {"file:///c", "", ""}, {"c", "http://x", ""}, {"r/c\nx", "", ""}} {
		if checkChart(bad[0], bad[1], bad[2]) == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

// helm gets a kubeconfig without credentials, and Secrets it renders are masked.
func TestHelmInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake helm is a shell script")
	}
	bin := t.TempDir()
	log := filepath.Join(bin, "log")
	script := `#!/bin/sh
for a; do echo "$a"; done > ` + log + `
while [ $# -gt 0 ]; do [ "$1" = --kubeconfig ] && cat "$2" >> ` + log + `; shift; done
echo 'WARNING: something'
cat <<'JSON'
{"name":"db","namespace":"default","version":1,"info":{"status":"pending-install","notes":"password is hunter2"},"chart":{"metadata":{"name":"pg","version":"1.2"}},
"manifest":"---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: s\nstringData:\n  p: hunter2\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: svc\n",
"hooks":[{"name":"init","kind":"Job","events":["pre-install"],"manifest":"apiVersion: batch/v1\nkind: Job\nmetadata:\n  name: init\nspec: {privileged-thing: yes}\n"},{"name":"hs","kind":"Secret","events":["pre-install"],"manifest":"apiVersion: v1\nkind: Secret\nmetadata:\n  name: hs\nstringData:\n  p: hunter2\n"}]}
JSON
`
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		"/api/v1/namespaces/default/secrets":    answer(`{"kind":"SecretList","apiVersion":"v1","metadata":{},"items":[]}`),
		"/api/v1/namespaces/default/configmaps": answer(`{"kind":"ConfigMapList","apiVersion":"v1","metadata":{},"items":[]}`),
	})
	cfg.MCP.Mode, cfg.MCP.AllowedTools, cfg.MCP.SkipConfirm = model.MCPReadWrite, policy.AllTools, true
	args := map[string]any{"connection": "dev", "namespace": "default", "name": "db", "chart": "pg", "repo": "https://charts.example", "create_namespace": true, "dry_run": true}
	out, isErr := callText(t, connect(t, cfg), "theseus_helm_install", args)
	raw, _ := os.ReadFile(log)
	if isErr || strings.Contains(out, "hunter2") || !strings.Contains(out, "Service") || !strings.Contains(out, "***(7 bytes)") {
		t.Errorf("(%v) %s", isErr, out)
	}
	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, "from pg of https://charts.example") || !strings.Contains(first, "creating the namespace") {
		t.Errorf("the first line does not say what is asked for: %s", first)
	}
	if !strings.Contains(out, "# hook: pre-install\napiVersion: batch/v1") || !strings.Contains(out, "privileged-thing") {
		t.Errorf("what the hooks run is not shown:\n%s", out)
	}
	if !strings.Contains(string(raw), "--dry-run=server") || !strings.Contains(string(raw), "server: https://127.0.0.1:") {
		t.Errorf("helm got %s", raw)
	}
	for name, limits := range map[string]model.ConnPolicy{"namespaces": {Namespaces: []string{"default"}}, "resources": {DeniedResources: []string{"nodes"}}, "read-only": {ReadOnly: true}} {
		os.Remove(log)
		cfg.MCP.Connections = map[string]model.ConnPolicy{"c1": limits}
		if out, isErr := callText(t, connect(t, cfg), "theseus_helm_install", args); !isErr || !strings.Contains(out, "THESEUS_") {
			t.Errorf("%s: %s", name, out)
		}
		if _, err := os.Stat(log); err == nil {
			t.Errorf("%s: helm ran", name)
		}
	}
}
