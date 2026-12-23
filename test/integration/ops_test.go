//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const opsNS = "theseus-it-ops"

// TestOps covers this round's GUI calls over a direct and an ssh-tunnel
// connection: attach, logs of all containers, CronJob actions, cordon,
// access reviews, metrics without Prometheus, Helm through the
// local proxy, the local terminal and the node shell.
func TestOps(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	terms := &termSink{out: map[string]*strings.Builder{}, end: map[string]service.TermEvent{}}
	logs := &eventSink{}
	saveDir := t.TempDir()
	core := service.NewCore(service.Options{
		Store: store.New(t.TempDir(), c), Home: os.Getenv("HOME"),
		Emit:     func(name string, data any) { terms.emit(name, data); logs.emit(name, data) },
		SaveFile: func(_, name string) (string, error) { return filepath.Join(saveDir, name), nil },
	})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	setupOpsNS(ctx, t)
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), opsNS, metav1.DeleteOptions{}) })
	chart := writeChart(t)

	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()

			// attach to a process reading its stdin
			stream := "attach-" + conn.ID
			if err := b.StartExec(ctx, stream, service.ExecRequest{ConnID: conn.ID, Namespace: opsNS, Pod: "probe", Container: "echoer", Attach: true, Cols: 80, Rows: 24}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			if err := b.ExecInput(stream, "hello\r"); err != nil {
				t.Fatal(err)
			}
			waitOutput(t, terms, stream, "got-hello")
			b.StopStream(stream)

			// and to one without a TTY: its output comes through, as with kubectl attach
			stream = "attach-notty-" + conn.ID
			if err := b.StartExec(ctx, stream, service.ExecRequest{ConnID: conn.ID, Namespace: opsNS, Pod: "probe", Container: "talker", Attach: true, Cols: 80, Rows: 24}); err != nil {
				t.Fatal(err)
			}
			waitOutput(t, terms, stream, "line-")
			b.StopStream(stream)

			// logs of all containers, with timestamps, followed and saved
			stream = "logs-" + conn.ID
			o := service.LogOptions{ConnID: conn.ID, Namespace: opsNS, Pod: "probe", AllContainers: true, Timestamps: true, Tail: 5}
			if err := b.FollowLogs(ctx, stream, o); err != nil {
				t.Fatal(err)
			}
			logs.waitFor(t, "a talker line with a timestamp", func(ev any) bool {
				e, ok := ev.(service.LogEvent)
				return ok && e.Stream == stream && strings.Contains(e.Text, "[talker] 20") && strings.Contains(e.Text, "line-")
			})
			b.StopStream(stream)
			path, err := b.SaveLogs(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(path); !strings.Contains(string(data), "[talker]") {
				t.Fatalf("saved log: %q", data)
			}

			// CronJob: run now, suspend, resume
			cj := service.ObjectRef{ConnID: conn.ID, Resource: "cronjobs.v1.batch", Namespace: opsNS, Name: "tick"}
			ch, err := b.TriggerCronJob(ctx, cj)
			if err != nil || ch.Kind != "Job" || !strings.HasPrefix(ch.Name, "tick-manual-") {
				t.Fatalf("trigger: %+v %v", ch, err)
			}
			if j, err := kc.BatchV1().Jobs(opsNS).Get(ctx, ch.Name, metav1.GetOptions{}); err != nil || j.OwnerReferences[0].Name != "tick" {
				t.Fatalf("triggered job: %v", err)
			}
			if _, err := b.SuspendCronJob(ctx, cj, true); err != nil {
				t.Fatal(err)
			}
			if c, _ := kc.BatchV1().CronJobs(opsNS).Get(ctx, "tick", metav1.GetOptions{}); c.Spec.Suspend == nil || !*c.Spec.Suspend {
				t.Fatal("cronjob not suspended")
			}
			if _, err := b.SuspendCronJob(ctx, cj, false); err != nil {
				t.Fatal(err)
			}

			// cordon and uncordon
			node := "k8s-control-plane"
			if _, err := b.Cordon(ctx, conn.ID, node, true); err != nil {
				t.Fatal(err)
			}
			if n, _ := kc.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); !n.Spec.Unschedulable {
				t.Fatal("node not cordoned")
			}
			if _, err := b.Cordon(ctx, conn.ID, node, false); err != nil {
				t.Fatal(err)
			}
			if n, _ := kc.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{}); n.Spec.Unschedulable {
				t.Fatal("node still cordoned")
			}

			// access reviews: an admin may list pods
			types, err := b.ResourceTypes(ctx, conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, rt := range types {
				if rt.Name == "pods" && !rt.Allowed {
					t.Fatal("pods reported as not listable")
				}
			}

			// run.sh installs Prometheus: it is found, and the node has history
			m, err := b.Metrics(ctx, service.MetricsRequest{ConnID: conn.ID, Kind: "node", Name: "k8s-control-plane", Minutes: 30})
			if err != nil || !m.Available || m.Source != "monitoring/prometheus-server:http" || len(m.Series) != 6 { // gpu_util and gpu_memory are empty
				t.Fatalf("metrics: %+v %v", m, err)
			}
			for _, s := range m.Series {
				if (s.Name == "cpu" || s.Name == "memory") && len(s.Points) == 0 {
					t.Fatalf("no %s history for the node", s.Name)
				}
			}
			// a pod's metrics are found too, even when the pod is too new for points
			if m, err := b.Metrics(ctx, service.MetricsRequest{ConnID: conn.ID, Kind: "pod", Namespace: opsNS, Name: "probe"}); err != nil || !m.Available {
				t.Fatalf("pod metrics: %+v %v", m, err)
			}

			// Helm through the local proxy: install, upgrade, roll back, uninstall
			rel := "demo-" + conn.Mode
			if out, err := b.HelmUpgrade(ctx, service.HelmUpgradeRequest{ConnID: conn.ID, Namespace: opsNS, Name: rel, Chart: chart, Install: true, Values: "greeting: hi\n"}); err != nil {
				t.Fatalf("helm install: %v\n%s", err, out)
			}
			if cm, err := kc.CoreV1().ConfigMaps(opsNS).Get(ctx, rel, metav1.GetOptions{}); err != nil || cm.Data["greeting"] != "hi" {
				t.Fatalf("installed configmap: %v", err)
			}
			if out, err := b.HelmUpgrade(ctx, service.HelmUpgradeRequest{ConnID: conn.ID, Namespace: opsNS, Name: rel, Chart: chart, Values: "greeting: hey\n", DryRun: true}); err != nil || !strings.Contains(out, "hey") {
				t.Fatalf("helm upgrade dry run: %v\n%s", err, out)
			}
			if _, err := b.HelmUpgrade(ctx, service.HelmUpgradeRequest{ConnID: conn.ID, Namespace: opsNS, Name: rel, Chart: chart, Values: "greeting: hey\n"}); err != nil {
				t.Fatal(err)
			}
			if _, err := b.HelmRollback(ctx, conn.ID, opsNS, rel, 1); err != nil {
				t.Fatal(err)
			}
			if cm, _ := kc.CoreV1().ConfigMaps(opsNS).Get(ctx, rel, metav1.GetOptions{}); cm.Data["greeting"] != "hi" {
				t.Fatalf("after rollback: %v", cm.Data)
			}
			if rels, _ := b.HelmReleases(ctx, conn.ID, opsNS); len(rels) == 0 {
				t.Fatal("the release is not listed")
			}
			if _, err := b.HelmUninstall(ctx, conn.ID, opsNS, rel, false); err != nil {
				t.Fatal(err)
			}

			// a local terminal with kubectl on this connection, exec included
			stream = "local-" + conn.ID
			if err := b.StartLocalTerminal(ctx, stream, conn.ID, 120, 30); err != nil {
				t.Fatal(err)
			}
			time.Sleep(2 * time.Second) // let the login shell start
			if err := b.ExecInput(stream, "kubectl get ns "+opsNS+" -o name; kubectl -n "+opsNS+" exec probe -c echoer -- sh -c 'echo exec-$((40+2))'; exit\r"); err != nil {
				t.Fatal(err)
			}
			out, end := terms.waitEnd(t, stream)
			if !strings.Contains(out, "namespace/"+opsNS) || !strings.Contains(out, "exec-42") || end.Error != "" {
				t.Fatalf("local terminal: %+v\n%s", end, out)
			}
			t.Logf("OK: %s: attach, logs, cronjob, cordon, access, metrics, helm and the local terminal work", conn.Mode)
		})
	}

	// the node shell needs an image with nsenter; skip it when that cannot be pulled
	t.Run("node-shell", func(t *testing.T) {
		stream := "node-shell"
		err := b.StartNodeShell(ctx, stream, service.NodeShellRequest{ConnID: list[0].ID, Node: "k8s-control-plane", Op: "ns", Cols: 80, Rows: 24})
		if err != nil && strings.Contains(err.Error(), "cannot be pulled") {
			t.Skip(err)
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if err := b.ExecInput(stream, "hostname; exit\r"); err != nil {
			t.Fatal(err)
		}
		out, end := terms.waitEnd(t, stream)
		if !strings.Contains(out, "k8s-control-plane") || end.Error != "" {
			t.Fatalf("node shell: %+v\n%s", end, out)
		}
		time.Sleep(2 * time.Second)
		pods, _ := kc.CoreV1().Pods("kube-system").List(ctx, metav1.ListOptions{LabelSelector: "theseus.fqix.io/node-shell"})
		for _, p := range pods.Items {
			if p.DeletionTimestamp == nil {
				t.Errorf("node shell pod %s was not deleted", p.Name)
			}
		}
	})

	// production connections: Helm changes are refused, and the local proxy is read-only
	direct := list[0]
	for _, c := range list {
		if c.Mode == model.ModeDirect {
			direct = c
		}
	}
	prod := direct.Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.HelmUninstall(ctx, direct.ID, opsNS, "any", false); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("helm on production: %v", err)
	}
	stream := "local-prod"
	if err := b.StartLocalTerminal(ctx, stream, direct.ID, 120, 30); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if err := b.ExecInput(stream, "kubectl -n "+opsNS+" create configmap theseus-prod-check; kubectl get ns "+opsNS+" -o name; exit\r"); err != nil {
		t.Fatal(err)
	}
	out, _ := terms.waitEnd(t, stream)
	if !strings.Contains(out, "read-only") || !strings.Contains(out, "namespace/"+opsNS) {
		t.Fatalf("production terminal:\n%s", out)
	}
	if _, err := kc.CoreV1().ConfigMaps(opsNS).Get(ctx, "theseus-prod-check", metav1.GetOptions{}); err == nil {
		t.Fatal("a production terminal created an object")
	}
}

// waitOutput waits for text in a terminal's output.
func waitOutput(t *testing.T, s *termSink, stream, text string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		out := ""
		if s.out[stream] != nil {
			out = s.out[stream].String()
		}
		s.mu.Unlock()
		if strings.Contains(out, text) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("terminal %s never printed %q", stream, text)
}

func setupOpsNS(ctx context.Context, t *testing.T) {
	t.Helper()
	kc := hostClient(t)
	_ = kc.CoreV1().Namespaces().Delete(ctx, opsNS, metav1.DeleteOptions{})
	for i := 0; i < 90; i++ {
		if _, err := kc.CoreV1().Namespaces().Get(ctx, opsNS, metav1.GetOptions{}); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: opsNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "probe"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			// prints a line a second; read -t 1 on the open stdin is its sleep
			{Name: "talker", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true,
				Command: []string{"sh", "-c", "i=0; while :; do echo line-$i; i=$((i+1)); read -t 1 x; done"}},
			// answers each line on its terminal, for attach
			{Name: "echoer", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true, TTY: true,
				Command: []string{"sh", "-c", "while read l; do echo got-$l; done"}},
		}},
	}
	if _, err := kc.CoreV1().Pods(opsNS).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	cj := &batchv1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "tick"},
		Spec: batchv1.CronJobSpec{Schedule: "0 0 1 1 *", JobTemplate: batchv1.JobTemplateSpec{Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers:    []corev1.Container{{Name: "c", Image: shellImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sh", "-c", "exit 0"}}},
		}}}}},
	}
	if _, err := kc.BatchV1().CronJobs(opsNS).Create(ctx, cj, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 60; i++ {
		p, err := kc.CoreV1().Pods(opsNS).Get(ctx, "probe", metav1.GetOptions{})
		if err == nil && p.Status.Phase == corev1.PodRunning && len(p.Status.ContainerStatuses) == 2 && p.Status.ContainerStatuses[0].Ready && p.Status.ContainerStatuses[1].Ready {
			time.Sleep(3 * time.Second) // let the talker print and the kubelet know the containers
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("probe pod did not become ready")
}

// writeChart writes a tiny chart: one ConfigMap with a greeting from the values.
func writeChart(t *testing.T) string {
	dir := filepath.Join(t.TempDir(), "demo")
	files := map[string]string{
		"Chart.yaml":               "apiVersion: v2\nname: demo\nversion: 0.1.0\nappVersion: \"1.0\"\n",
		"values.yaml":              "greeting: hello\n",
		"templates/configmap.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  greeting: {{ .Values.greeting | quote }}\n",
	}
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
