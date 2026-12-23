//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const oldNS = "theseus-it-old"

// TestOldCluster runs against a separate multi-node cluster on Kubernetes
// 1.29 (THESEUS_IT_OLD_KUBECONFIG, THESEUS_IT_OLD_CONTEXT): exec and port-forward
// fall back from WebSocket to SPDY there, and drain moves pods to another
// node while a disruption budget holds. It is skipped without that cluster.
func TestOldCluster(t *testing.T) {
	kubeconfig, ctxName := os.Getenv("THESEUS_IT_OLD_KUBECONFIG"), os.Getenv("THESEUS_IT_OLD_CONTEXT")
	if kubeconfig == "" || ctxName == "" {
		t.Skip("THESEUS_IT_OLD_KUBECONFIG and THESEUS_IT_OLD_CONTEXT name a 1.29 multi-node cluster")
	}
	rc, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: kubeconfig},
		&clientcmd.ConfigOverrides{CurrentContext: ctxName}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	kc := kubernetes.NewForConfigOrDie(rc)
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	terms := &termSink{out: map[string]*strings.Builder{}, end: map[string]service.TermEvent{}}
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: terms.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(kubeconfig, []string{ctxName}, nil, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	id := list[0].ID
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()

	_ = kc.CoreV1().Namespaces().Delete(ctx, oldNS, metav1.DeleteOptions{})
	waitGoneNS(ctx, t, kc, oldNS)
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: oldNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), oldNS, metav1.DeleteOptions{}) })
	v, _ := kc.Discovery().ServerVersion()
	t.Logf("server %s", v.GitVersion)

	// exec and port-forward
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "web", Image: "docker.io/library/busybox:1.37", Ports: []corev1.ContainerPort{{ContainerPort: 8080}},
			Command: []string{"sh", "-c", "mkdir -p /www && echo hello-old > /www/index.html && httpd -f -p 8080 -h /www"},
		}}},
	}
	if _, err := kc.CoreV1().Pods(oldNS).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitPodRunning(ctx, t, kc, "web")
	stream := "old-exec"
	if err := b.StartExec(ctx, stream, service.ExecRequest{ConnID: id, Namespace: oldNS, Pod: "web", Container: "web", Command: []string{"sh", "-c", "echo spdy-$((1+1)); exit 4"}, Cols: 80, Rows: 24}); err != nil {
		t.Fatal(err)
	}
	out, end := terms.waitEnd(t, stream)
	if !strings.Contains(out, "spdy-2") || end.Code != 4 || end.Error != "" {
		t.Fatalf("exec on %s: %+v %q", v.GitVersion, end, out)
	}
	fw, err := b.StartPortForward(ctx, service.PortForwardRequest{ConnID: id, Namespace: oldNS, Kind: "Pod", Name: "web", Port: 8080})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(fmt.Sprintf("http://%s/", fw.Address))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.TrimSpace(string(body)) != "hello-old" {
		t.Fatalf("port forward: %q", body)
	}
	b.StopPortForward(fw.ID)

	// drain the worker: two replicas, a budget of one, and the control plane to move to
	nodes, _ := kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	worker := ""
	for _, n := range nodes.Items {
		if _, cp := n.Labels["node-role.kubernetes.io/control-plane"]; !cp {
			worker = n.Name
		}
	}
	if worker == "" {
		t.Fatal("no worker node")
	}
	t.Cleanup(func() { _, _ = b.Cordon(context.Background(), id, worker, false) })
	two := int32(2)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Spec: appsv1.DeploymentSpec{
			Replicas: &two,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "app"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "app"}},
				Spec: corev1.PodSpec{
					// may run on the control plane too, where evicted pods go
					Tolerations: []corev1.Toleration{{Key: "node-role.kubernetes.io/control-plane", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}},
					Containers:  []corev1.Container{{Name: "c", Image: "docker.io/library/busybox:1.37", Command: []string{"sh", "-c", "sleep 3600"}}},
				},
			},
		},
	}
	if _, err := kc.AppsV1().Deployments(oldNS).Create(ctx, dep, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	one := intstr.FromInt32(1)
	if _, err := kc.PolicyV1().PodDisruptionBudgets(oldNS).Create(ctx, &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Spec:       policyv1.PodDisruptionBudgetSpec{MinAvailable: &one, Selector: dep.Spec.Selector},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitReplicas(ctx, t, kc, "app", 2)
	// a pod without a controller would be lost: drain names it and stops, unless forced
	webNode := ""
	if p, err := kc.CoreV1().Pods(oldNS).Get(ctx, "web", metav1.GetOptions{}); err == nil {
		webNode = p.Spec.NodeName
	}
	if webNode == worker {
		if _, err := b.Drain(ctx, service.DrainRequest{ConnID: id, Node: worker, Op: "drain", TimeoutSeconds: 240}); err == nil || !strings.Contains(err.Error(), oldNS+"/web") {
			t.Fatalf("drain without force: %v", err)
		}
	}
	ch, err := b.Drain(ctx, service.DrainRequest{ConnID: id, Node: worker, Op: "drain", Force: true, TimeoutSeconds: 240})
	if err != nil {
		t.Fatalf("drain: %v", err)
	}
	t.Logf("drain: %s", strings.ReplaceAll(ch.Diff, "\n", "; "))
	n, _ := kc.CoreV1().Nodes().Get(ctx, worker, metav1.GetOptions{})
	if !n.Spec.Unschedulable {
		t.Fatal("the worker is not cordoned")
	}
	pods, _ := kc.CoreV1().Pods(oldNS).List(ctx, metav1.ListOptions{})
	for _, p := range pods.Items {
		if p.Spec.NodeName == worker && p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning {
			t.Fatalf("pod %s still runs on the drained worker", p.Name)
		}
	}
	if _, err := b.Cordon(ctx, id, worker, false); err != nil {
		t.Fatal(err)
	}
}

func waitGoneNS(ctx context.Context, t *testing.T, kc kubernetes.Interface, ns string) {
	for i := 0; i < 120; i++ {
		if _, err := kc.CoreV1().Namespaces().Get(ctx, ns, metav1.GetOptions{}); err != nil {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("namespace %s did not go away", ns)
}

func waitPodRunning(ctx context.Context, t *testing.T, kc kubernetes.Interface, name string) {
	for i := 0; i < 180; i++ {
		p, err := kc.CoreV1().Pods(oldNS).Get(ctx, name, metav1.GetOptions{})
		if err == nil && p.Status.Phase == corev1.PodRunning {
			time.Sleep(2 * time.Second)
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("pod %s did not run", name)
}

func waitReplicas(ctx context.Context, t *testing.T, kc kubernetes.Interface, name string, want int32) {
	for i := 0; i < 180; i++ {
		d, err := kc.AppsV1().Deployments(oldNS).Get(ctx, name, metav1.GetOptions{})
		if err == nil && d.Status.ReadyReplicas >= want {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("deployment %s did not get %d ready replicas", name, want)
}
