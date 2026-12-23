//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	gpuNS    = "theseus-it-gpu"
	testGPU  = "nvidia.com/gpu"
	testMIG  = "nvidia.com/mig-1g.5gb"
	fakeGPUs = `{"metadata":{"labels":{"nvidia.com/gpu.product":"Fake-GPU-SHARED","nvidia.com/gpu.count":"2"}}}`
	realNode = `{"metadata":{"labels":{"nvidia.com/gpu.product":null,"nvidia.com/gpu.count":null}}}`
)

// TestGPUs gives a node GPUs that do not exist (an extended resource needs no
// device plugin to be scheduled) and checks what each kind of connection sees
// of them. A fake DCGM exporter, scraped by the Prometheus that run.sh
// installs, gives them utilization: one GPU under the exporter's names before
// 4.9.0 and with the pod labels that honor_labels off renames, the other
// under the current names.
func TestGPUs(t *testing.T) {
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	nodes, err := kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	node := nodes.Items[0]
	if _, ok := node.Status.Capacity[testGPU]; ok {
		t.Skip("the node has GPUs already")
	}
	patch := func(ctx context.Context, meta, status string) {
		t.Helper()
		if _, err := kc.CoreV1().Nodes().Patch(ctx, node.Name, types.MergePatchType, []byte(meta), metav1.PatchOptions{}); err != nil {
			t.Error(err)
		}
		if _, err := kc.CoreV1().Nodes().Patch(ctx, node.Name, types.MergePatchType, []byte(status), metav1.PatchOptions{}, "status"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, gpuNS, metav1.DeleteOptions{})
		none := `{"nvidia.com/gpu":null,"nvidia.com/mig-1g.5gb":null}`
		patch(ctx, realNode, `{"status":{"capacity":`+none+`,"allocatable":`+none+`}}`)
	})
	some := `{"nvidia.com/gpu":"8","nvidia.com/mig-1g.5gb":"7"}`
	patch(ctx, fakeGPUs, `{"status":{"capacity":`+some+`,"allocatable":`+some+`}}`)
	if t.Failed() {
		return
	}

	_ = kc.CoreV1().Namespaces().Delete(ctx, gpuNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, gpuNS, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: gpuNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]corev1.ResourceList{
		"holder":  {testGPU: resource.MustParse("3"), testMIG: resource.MustParse("2")},
		"waiting": {testGPU: resource.MustParse("100")},
	} {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{Name: "main", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true,
				Command: []string{"sh", "-c", "read x"}, Resources: corev1.ResourceRequirements{Limits: req}}},
		}}
		if _, err := kc.CoreV1().Pods(gpuNS).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := kc.CoreV1().Pods(gpuNS).Create(ctx, fakeExporter(node.Name), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "holder to run and waiting to be refused", func() bool {
		h, err1 := kc.CoreV1().Pods(gpuNS).Get(ctx, "holder", metav1.GetOptions{})
		w, err2 := kc.CoreV1().Pods(gpuNS).Get(ctx, "waiting", metav1.GetOptions{})
		return err1 == nil && err2 == nil && h.Status.Phase == corev1.PodRunning && len(w.Status.Conditions) > 0
	})

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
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
	totals := []service.GPUTotal{
		{Name: testGPU, Allocatable: 8, Requested: 3, Free: 5, Shared: true},
		{Name: testMIG, Allocatable: 7, Requested: 2, Free: 5},
	}
	same := func(got []service.GPUTotal) bool { return len(got) == 2 && got[0] == totals[0] && got[1] == totals[1] }
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			v, err := b.GPUs(ctx, conn.ID)
			if err != nil || len(v.Errors) != 0 || !same(v.Resources) {
				t.Fatalf("GPUs: %+v %v", v, err)
			}
			if len(v.Nodes) != 1 || v.Nodes[0].Name != node.Name || v.Nodes[0].Model != "Fake-GPU" || !v.Nodes[0].Ready || v.Nodes[0].Resources[0].Physical != 2 {
				t.Errorf("nodes: %+v", v.Nodes)
			}
			if len(v.Pods) != 1 || v.Pods[0].Name != "holder" || v.Pods[0].Node != node.Name || len(v.Pods[0].Requests) != 2 {
				t.Errorf("pods: %+v", v.Pods)
			}
			if len(v.Waiting) != 1 || v.Waiting[0].Name != "waiting" || v.Waiting[0].Reason != "Unschedulable" || v.Waiting[0].Message == "" {
				t.Errorf("waiting: %+v", v.Waiting)
			}
			if n, err := b.NodeGPUs(ctx, conn.ID); err != nil || len(n) != 1 || n[0].Resources[0].Requested != 3 {
				t.Errorf("node GPUs: %+v %v", n, err)
			}
			if ov, err := b.Overview(ctx, conn.ID, ""); err != nil || !same(ov.GPUs) {
				t.Errorf("overview: %+v %v", ov.GPUs, err)
			}
			// one namespace has what it requests, but no totals
			if ov, err := b.Overview(ctx, conn.ID, gpuNS); err != nil || len(ov.GPUs) != 2 || ov.GPUs[0].Requested != 3 || ov.GPUs[0].Allocatable != 0 {
				t.Errorf("overview of the namespace: %+v %v", ov.GPUs, err)
			}
			if ov, err := b.Overview(ctx, conn.ID, "kube-system"); err != nil || len(ov.GPUs) != 0 {
				t.Errorf("overview of a namespace without GPUs: %+v %v", ov.GPUs, err)
			}

			// utilization, once Prometheus has scraped the fake exporter
			var u service.GPUUsage
			waitLong(t, ctx, "GPU utilization in Prometheus", func() bool {
				u, err = b.GPUUsage(ctx, conn.ID)
				return err == nil && u.Available && len(u.Devices) == 2
			})
			d0, d1 := u.Devices[0], u.Devices[1]
			if d0.Node != node.Name || d0.Index != "0" || d0.Model != "Fake GPU" || *d0.Util != 0.4 || *d0.MemoryUsed != 1<<30 || *d0.MemoryTotal != 4<<30 || *d0.Temperature != 50 || *d0.Power != 100 {
				t.Errorf("GPU 0 (old names): %s", show(d0))
			}
			if d1.Node != node.Name || d1.Index != "1" || *d1.Util != 0.1 || *d1.MemoryUsed != 2<<30 || *d1.MemoryTotal != 5<<30 || *d1.Temperature != 40 || *d1.Power != 60 {
				t.Errorf("GPU 1 (current names): %s", show(d1))
			}
			holder := false
			for _, p := range u.Pods {
				if p.Name == "dcgm-exporter" { // the idle GPU 1 carries the exporter's own pod
					t.Errorf("the exporter holds no GPU: %s", show(p))
				}
				if p.Namespace == gpuNS && p.Name == "holder" {
					holder = p.GPUs == 1 && *p.Util == 0.4 && *p.MemoryUsed == 1<<30
				}
			}
			if !holder {
				t.Errorf("pods: %s", show(u.Pods))
			}

			// history: a pod has its GPU, a node the average of its GPUs and their memory
			last := func(r service.MetricsRequest, series string) float64 {
				var v float64
				waitLong(t, ctx, series+" history of "+r.Kind, func() bool {
					m, err := b.Metrics(ctx, r)
					for _, s := range m.Series {
						if err == nil && s.Name == series && len(s.Points) > 0 {
							v = s.Points[len(s.Points)-1][1]
							return true
						}
					}
					return false
				})
				return v
			}
			pod := service.MetricsRequest{ConnID: conn.ID, Kind: "pod", Namespace: gpuNS, Name: "holder", Minutes: 10}
			nodeReq := service.MetricsRequest{ConnID: conn.ID, Kind: "node", Name: node.Name, Minutes: 10}
			if v := last(pod, "gpu_util"); v != 0.4 {
				t.Errorf("pod gpu_util %v", v)
			}
			if v := last(pod, "gpu_memory"); v != 1<<30 {
				t.Errorf("pod gpu_memory %v", v)
			}
			m, err := b.Metrics(ctx, service.MetricsRequest{ConnID: conn.ID, Kind: "pod", Namespace: gpuNS, Name: "dcgm-exporter", Minutes: 10})
			if err != nil || !m.Available {
				t.Errorf("metrics of the exporter: %+v %v", m, err)
			}
			for _, s := range m.Series {
				if strings.HasPrefix(s.Name, "gpu_") && len(s.Points) > 0 {
					t.Errorf("the exporter holds no GPU, but has %s: %s", s.Name, show(s.Points))
				}
			}
			if v := last(nodeReq, "gpu_util"); v != 0.25 {
				t.Errorf("node gpu_util %v", v)
			}
			if v := last(nodeReq, "gpu_memory"); v != 3<<30 {
				t.Errorf("node gpu_memory %v", v)
			}
		})
	}

	// theseus-mcp shows the same, but not to a connection limited to namespaces
	cs := mcpSession(t)
	for _, conn := range []string{"kind-direct", "kind-kubectl"} {
		mustOK(t, cs, "theseus_gpus", map[string]any{"connection": conn}, "Fake-GPU", "holder", "Running", "Unschedulable", "Fake GPU", "1024Mi / 4096Mi", "2048Mi / 5120Mi")
		mustOK(t, cs, "theseus_metrics", map[string]any{"connection": conn, "kind": "pod", "namespace": gpuNS, "name": "holder", "minutes": 10}, "gpu_util", "40%", "gpu_memory", "1024Mi")
	}
	mustErr(t, cs, "theseus_gpus", map[string]any{"connection": "kind-limited"}, "THESEUS_POLICY_DENIED")
}

// fakeExporter serves fixed DCGM exporter metrics for two GPUs of a node, with
// nc for a web server, and asks Prometheus to scrape it.
func fakeExporter(node string) *corev1.Pod {
	gpu0 := fmt.Sprintf(`gpu="0",UUID="GPU-0",modelName="Fake GPU",Hostname=%q,exported_namespace=%q,exported_pod="holder",exported_container="main"`, node, gpuNS)
	gpu1 := fmt.Sprintf(`gpu="1",UUID="GPU-1",modelName="Fake GPU",hostname=%q`, node)
	metrics := strings.Join([]string{
		"DCGM_FI_DEV_GPU_UTIL{" + gpu0 + "} 40",
		"DCGM_FI_DEV_FB_USED{" + gpu0 + "} 1024",
		"DCGM_FI_DEV_FB_FREE{" + gpu0 + "} 3072",
		"DCGM_FI_DEV_GPU_TEMP{" + gpu0 + "} 50",
		"DCGM_FI_DEV_POWER_USAGE{" + gpu0 + "} 100",
		"DCGM_FI_DEV_GPU_UTIL_RATIO{" + gpu1 + "} 0.1",
		"DCGM_FI_DEV_FB_USED_BYTES{" + gpu1 + "} 2147483648",
		"DCGM_FI_DEV_FB_FREE_BYTES{" + gpu1 + "} 2147483648",
		"DCGM_FI_DEV_FB_RESERVED_BYTES{" + gpu1 + "} 1073741824",
		"DCGM_FI_DEV_GPU_TEMP_CELSIUS{" + gpu1 + "} 40",
		"DCGM_FI_DEV_BOARD_POWER_WATTS{" + gpu1 + "} 60",
	}, "\n") + "\n"
	serve := `printf '%s' "$METRICS" > /m; while true; do { printf 'HTTP/1.0 200 OK\r\nContent-Type: text/plain; version=0.0.4\r\nContent-Length: %s\r\n\r\n' "$(wc -c < /m)"; cat /m; } | nc -l -p 9400 >/dev/null; done`
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "dcgm-exporter", Annotations: map[string]string{"prometheus.io/scrape": "true", "prometheus.io/port": "9400"}},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{Name: "exporter", Image: busyboxImage, ImagePullPolicy: corev1.PullIfNotPresent,
				Command: []string{"sh", "-c", serve}, Env: []corev1.EnvVar{{Name: "METRICS", Value: metrics}},
				Ports: []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9400}}}},
		},
	}
}

// waitLong waits up to 3 minutes, for Prometheus to scrape.
func waitLong(t *testing.T, ctx context.Context, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Minute); !ok(); time.Sleep(3 * time.Second) {
		if time.Now().After(deadline) || ctx.Err() != nil {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func show(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
