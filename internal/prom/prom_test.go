package prom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
)

func TestFindPrometheus(t *testing.T) {
	svc := func(ns, name string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
		return &corev1.Service{Namespace: ns, Name: name, Labels: labels, Spec: corev1.ServiceSpec{Ports: ports}}
	}
	kc := fake.NewClientset(
		svc("default", "web", nil, corev1.ServicePort{Port: 80}),
		svc("obs", "my-prom", map[string]string{"app.kubernetes.io/name": "prometheus"}, corev1.ServicePort{Port: 9090}),
		svc("monitoring", "prometheus-k8s", nil, corev1.ServicePort{Name: "reloader", Port: 8080}, corev1.ServicePort{Name: "web", Port: 9090}),
	)
	got, err := Find(context.Background(), kc)
	if err != nil || got.String() != "monitoring/prometheus-k8s:web" {
		t.Fatalf("found %s, %v", got, err)
	}
	if _, err := Find(context.Background(), fake.NewClientset(svc("default", "web", nil, corev1.ServicePort{Port: 80}))); err == nil {
		t.Error("found a Prometheus where there is none")
	}
}

func TestPromQueries(t *testing.T) {
	q, err := Queries(Request{Kind: "pods", Namespace: "apps", Pods: []string{"web-1.a", "web-2"}})
	if err != nil || !strings.Contains(q["cpu"], `pod=~"web-1\\.a|web-2"`) {
		t.Fatalf("pods: %v %v", q, err)
	}
	q, _ = Queries(Request{Kind: "node", Name: "n1"})
	if !strings.Contains(q["memory"], `node="n1"`) || !strings.Contains(q["memory"], `or sum(container_memory_working_set_bytes{id="/",instance="n1"})`) {
		t.Errorf("node: %s", q["memory"])
	}
	if _, err := Queries(Request{Kind: "pod", Namespace: "a", Name: `x"}) or vector(1`}); err == nil {
		t.Error("a name that breaks out of the label matcher was accepted")
	}
}

func TestPromRange(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/monitoring/services/prometheus-k8s:web/proxy/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[1700000000,"0.25"],[1700000060,"NaN"],[1700000120,"0.5"]]}]}}`)
	}))
	defer srv.Close()
	kc := kubernetes.NewForConfigOrDie(&rest.Config{Host: srv.URL})
	tg := Target{Namespace: "monitoring", Service: "prometheus-k8s", Port: "web"}
	pts, err := Range(context.Background(), kc, tg, "up", time.Now().Add(-time.Hour), time.Now(), 60)
	if err != nil || gotQuery != "up" || len(pts) != 2 || pts[1] != [2]float64{1700000120, 0.5} {
		t.Fatalf("points %v, query %q, %v", pts, gotQuery, err)
	}
}

func TestStopped(t *testing.T) {
	end := time.Unix(1_800_000_000, 0)
	for name, c := range map[string]struct {
		last time.Duration // age of the last point; 0 for no points
		step int
		want int
	}{
		"no points":                  {0, 15, 0},
		"goes on":                    {5 * time.Second, 15, 0},
		"one step and a late scrape": {75 * time.Second, 15, 0},
		"stopped":                    {22 * time.Minute, 15, 1320},
		"long range, goes on":        {41 * time.Minute, 2520, 0},
		"long range, stopped":        {3 * time.Hour, 2520, 10800},
	} {
		var pts [][2]float64
		if c.last > 0 {
			at := float64(end.Add(-c.last).Unix())
			pts = [][2]float64{{at - 15, 1}, {at, 2}}
		}
		if got := stopped(pts, end, c.step); got != c.want {
			t.Errorf("%s: stopped = %d, want %d", name, got, c.want)
		}
	}
}
