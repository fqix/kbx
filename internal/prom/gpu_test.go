package prom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestGPUQueries(t *testing.T) {
	q, _ := Queries(Request{Kind: "pod", Namespace: "ml", Name: "train-0"})
	// merged per GPU before the average: nodes may run exporters of different versions;
	// a target's own labels are those of up: the exporter does not hold the idle GPUs
	want := `avg(max by (hostname, Hostname, gpu, UUID, GPU_I_ID) (DCGM_FI_DEV_GPU_UTIL_RATIO{exported_namespace="ml",exported_pod="train-0"} or DCGM_FI_DEV_GPU_UTIL_RATIO{namespace="ml",pod="train-0"} unless on (job, instance, namespace, pod) up)` +
		` or max by (hostname, Hostname, gpu, UUID, GPU_I_ID) (DCGM_FI_DEV_GPU_UTIL{exported_namespace="ml",exported_pod="train-0"} or DCGM_FI_DEV_GPU_UTIL{namespace="ml",pod="train-0"} unless on (job, instance, namespace, pod) up) * 0.01)`
	if q["gpu_util"] != want {
		t.Errorf("pod gpu_util:\n%s\nwant\n%s", q["gpu_util"], want)
	}
	if !strings.Contains(q["gpu_memory"], "sum(max by") || !strings.HasSuffix(q["gpu_memory"], " * 1.048576e+06)") {
		t.Errorf("pod gpu_memory: %s", q["gpu_memory"])
	}
	q, _ = Queries(Request{Kind: "node", Name: "n1"})
	if g := q["gpu_memory"]; !strings.Contains(g, `{hostname="n1"} or DCGM_FI_DEV_FB_USED_BYTES{Hostname="n1"}`) || strings.Contains(g, "instance") {
		t.Errorf("node gpu_memory: %s", g)
	}
	q, _ = Queries(Request{Kind: "pods", Namespace: "ml", Pods: []string{"a.0", "b"}})
	if !strings.Contains(q["gpu_util"], `exported_pod=~"a\\.0|b"`) {
		t.Errorf("pods gpu_util: %s", q["gpu_util"])
	}
	q, _ = Queries(Request{Kind: "cluster"})
	if !strings.HasPrefix(q["gpu_util"], "avg(max by (hostname, Hostname, gpu, UUID, GPU_I_ID) (DCGM_FI_DEV_GPU_UTIL_RATIO) or ") {
		t.Errorf("cluster gpu_util: %s", q["gpu_util"])
	}
	if q, _ := Queries(Request{Kind: "namespace", Namespace: "ml"}); q["gpu_util"] != "" {
		t.Errorf("namespace has GPU series: %s", q["gpu_util"])
	}
}

func TestGPUUsage(t *testing.T) {
	l := func(kv ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	g0 := l("Hostname", "n1", "gpu", "0", "UUID", "GPU-a", "modelName", "A100")
	g1 := l("hostname", "n1", "gpu", "1", "UUID", "GPU-b", "modelName", "A100")
	g10 := l("hostname", "n1", "gpu", "10")
	pod := func(base map[string]string, ns, name string) map[string]string {
		m := l("namespace", ns, "pod", name)
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	u := gpuUsage(map[string][]Sample{
		"util":     {{g10, 0}, {g1, 0.25}, {g0, 0.5}},
		"used":     {{g0, 4 << 30}, {g10, 2 << 30}},
		"free":     {{g0, 35 << 30}, {g1, 40 << 30}, {g10, 30 << 30}},
		"reserved": {{g0, 1 << 30}, {g0, 1 << 30}, {g1, 1 << 30}}, // g0 twice: two exporters on its node
		"temp":     {{g0, 61}},
		"pod_util": {{pod(g0, "ml", "train-0"), 0.5}, {pod(g1, "ml", "train-0"), 0.25}, {pod(g1, "gpu-operator", "dcgm-exporter-x"), 0.25}},
		"pod_used": {{pod(g0, "ml", "train-0"), 4 << 30}},
	})
	if len(u.Devices) != 3 || u.Devices[0].Index != "0" || u.Devices[2].Index != "10" {
		t.Fatalf("devices %+v", u.Devices)
	}
	d := u.Devices[0]
	if d.Node != "n1" || d.UUID != "GPU-a" || d.Model != "A100" || *d.Util != 0.5 || *d.MemoryUsed != 4<<30 || *d.MemoryTotal != 40<<30 || *d.Temperature != 61 || d.Power != nil {
		t.Errorf("device 0: %+v", d)
	}
	if d := u.Devices[2]; *d.MemoryTotal != 32<<30 { // older exporters do not give the reserved memory
		t.Errorf("device 10: %+v", d)
	}
	if d := u.Devices[1]; d.MemoryUsed != nil || d.MemoryTotal != nil { // no total without the used memory
		t.Errorf("device 1: %+v", d)
	}
	if len(u.Pods) != 2 {
		t.Fatalf("pods %+v", u.Pods)
	}
	p := u.Pods[1]
	if p.Name != "train-0" || p.GPUs != 2 || *p.Util != 0.375 || *p.MemoryUsed != 4<<30 {
		t.Errorf("pod: %+v", p)
	}
}

// An exporter run with -n has no node label: the UUID still tells GPUs apart.
func TestGPUUsageWithoutHostname(t *testing.T) {
	a := map[string]string{"gpu": "0", "UUID": "GPU-a"}
	b := map[string]string{"gpu": "0", "UUID": "GPU-b"}
	u := gpuUsage(map[string][]Sample{"util": {{a, 0.5}, {b, 0.25}}})
	if len(u.Devices) != 2 || u.Devices[0].UUID == u.Devices[1].UUID {
		t.Fatalf("devices %+v", u.Devices)
	}
}

func TestGPUsWithoutExporter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/proxy/api/v1/query") {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	}))
	defer srv.Close()
	kc := kubernetes.NewForConfigOrDie(&rest.Config{Host: srv.URL})
	u, err := GPUs(context.Background(), kc, Target{Namespace: "monitoring", Service: "prometheus-k8s", Port: "web"})
	if err != nil || u.Available || !strings.Contains(u.Error, "DCGM exporter") || u.Devices == nil {
		t.Fatalf("%+v %v", u, err)
	}
}

func TestInstant(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"gpu":"0"},"value":[1700000000,"0.5"]},{"metric":{"gpu":"1"},"value":[1700000000,"NaN"]}]}}`)
	}))
	defer srv.Close()
	kc := kubernetes.NewForConfigOrDie(&rest.Config{Host: srv.URL})
	s, err := Instant(context.Background(), kc, Target{Namespace: "m", Service: "p", Port: "web"}, "up")
	if err != nil || len(s) != 1 || s[0].Labels["gpu"] != "0" || s[0].Value != 0.5 {
		t.Fatalf("%+v %v", s, err)
	}
}
