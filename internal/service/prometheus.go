package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/kbx/internal/model"
)

// kbx reads metrics history from the cluster's Prometheus through the API
// server's service proxy, so it needs no extra port or address and works the
// same through a remote agent. The queries use cAdvisor's container metrics,
// which kube-prometheus, kube-prometheus-stack and the prometheus Helm chart
// all scrape.

// promTarget is where Prometheus answers: a service port and a route prefix.
type promTarget struct {
	Namespace, Service, Port, Prefix string
}

func (t promTarget) path(endpoint string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/services/%s:%s/proxy%s/api/v1/%s", t.Namespace, t.Service, t.Port, t.Prefix, endpoint)
}

func (t promTarget) String() string {
	return fmt.Sprintf("%s/%s:%s%s", t.Namespace, t.Service, t.Port, t.Prefix)
}

// Services well-known Prometheus installs create, best first.
var promServiceNames = []string{"prometheus-operated", "prometheus-k8s", "kube-prometheus-stack-prometheus", "prometheus-kube-prometheus-prometheus", "prometheus-server", "prometheus"}

var promServiceRE = regexp.MustCompile(`^([a-z0-9-]+)/([a-z0-9.-]+):([a-z0-9-]+)(/.*)?$`)

// parsePromService parses "namespace/name:port[/prefix]".
func parsePromService(s, prefix string) (promTarget, error) {
	m := promServiceRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return promTarget{}, fmt.Errorf("prometheus service %q is not namespace/name:port", s)
	}
	t := promTarget{Namespace: m[1], Service: m[2], Port: m[3], Prefix: strings.TrimRight(m[4], "/")}
	if p := strings.TrimRight(strings.TrimSpace(prefix), "/"); p != "" {
		t.Prefix = "/" + strings.TrimLeft(p, "/")
	}
	return t, nil
}

// findPrometheus picks a well-known Prometheus service and its web port.
func findPrometheus(ctx context.Context, kc kubernetes.Interface) (promTarget, error) {
	list, err := kc.CoreV1().Services("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return promTarget{}, fmt.Errorf("look for Prometheus: %w", err)
	}
	best, bestRank := (*corev1.Service)(nil), len(promServiceNames)+1
	for i := range list.Items {
		svc := &list.Items[i]
		rank := len(promServiceNames)
		for j, n := range promServiceNames {
			if svc.Name == n {
				rank = j
			}
		}
		if rank == len(promServiceNames) && svc.Labels["app.kubernetes.io/name"] != "prometheus" && svc.Labels["app"] != "prometheus" {
			continue
		}
		if promPort(svc) == "" {
			continue
		}
		if rank < bestRank {
			best, bestRank = svc, rank
		}
	}
	if best == nil {
		return promTarget{}, errors.New("no Prometheus service was found; set one in the connection's settings")
	}
	return promTarget{Namespace: best.Namespace, Service: best.Name, Port: promPort(best)}, nil
}

// promPort picks the web port of a Prometheus service: by name, else 9090, else the only port.
func promPort(svc *corev1.Service) string {
	for _, p := range svc.Spec.Ports {
		if p.Name == "web" || p.Name == "http-web" || p.Name == "http" {
			return p.Name
		}
	}
	for _, p := range svc.Spec.Ports {
		if p.Port == 9090 {
			return strconv.Itoa(int(p.Port))
		}
	}
	if len(svc.Spec.Ports) == 1 {
		return strconv.Itoa(int(svc.Spec.Ports[0].Port))
	}
	return ""
}

// MetricsRequest asks for metrics history of one thing.
type MetricsRequest struct {
	ConnID    string   `json:"conn_id"`
	Kind      string   `json:"kind"` // cluster | node | namespace | pod | pods (a workload's pods)
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"` // node or pod name
	Pods      []string `json:"pods"` // for kind=pods
	Minutes   int      `json:"minutes"`
}

// MetricSeries is one metric over time.
type MetricSeries struct {
	Name   string       `json:"name"`   // cpu (cores), memory (bytes), net_rx, net_tx (bytes/s)
	Points [][2]float64 `json:"points"` // [unix seconds, value]
}

// MetricsResult is the history, or why there is none (Available false is
// not a failure: the cluster may simply have no Prometheus).
type MetricsResult struct {
	Available bool           `json:"available"`
	Error     string         `json:"error,omitempty"`
	Source    string         `json:"source,omitempty"` // the Prometheus service used
	Series    []MetricSeries `json:"series"`
	Step      int            `json:"step"` // seconds between points
}

// promCache remembers a connection's Prometheus for a while, so each chart does not search again.
type promCache struct {
	mu      sync.Mutex
	targets map[string]promCacheEntry
}

type promCacheEntry struct {
	target promTarget
	key    string // the connection's setting it was found with
	at     time.Time
}

var promTargets = promCache{targets: map[string]promCacheEntry{}}

func (s *BrowseService) promTarget(ctx context.Context, c *model.Connection, kc kubernetes.Interface) (promTarget, error) {
	pc := c.Prometheus
	if pc != nil && pc.Disabled {
		return promTarget{}, errors.New("metrics history is turned off for this connection")
	}
	if pc != nil && pc.Service != "" {
		return parsePromService(pc.Service, pc.PathPrefix)
	}
	key := hashOfConnection(c) // a connection pointed at another cluster searches again
	promTargets.mu.Lock()
	e, ok := promTargets.targets[c.ID]
	promTargets.mu.Unlock()
	if ok && e.key == key && time.Since(e.at) < 5*time.Minute {
		return e.target, nil
	}
	t, err := findPrometheus(ctx, kc)
	if err != nil {
		return promTarget{}, err
	}
	if pc != nil && pc.PathPrefix != "" {
		t.Prefix = "/" + strings.Trim(pc.PathPrefix, "/")
	}
	promTargets.mu.Lock()
	promTargets.targets[c.ID] = promCacheEntry{target: t, key: key, at: time.Now()}
	promTargets.mu.Unlock()
	return t, nil
}

var labelValue = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// promQueries returns the queries for a request, by series name.
func promQueries(r MetricsRequest) (map[string]string, error) {
	for _, v := range append([]string{r.Namespace, r.Name}, r.Pods...) {
		if v != "" && !labelValue.MatchString(v) {
			return nil, fmt.Errorf("invalid name %q", v)
		}
	}
	var sel string // cAdvisor selector of the containers to sum
	var netSel string
	switch r.Kind {
	case "cluster":
		sel, netSel = `id="/"`, `id="/"`
	case "node":
		// the node's root cgroup; scrape configs name the node in "node" or in "instance"
		sel = fmt.Sprintf(`id="/",node=%q`, r.Name)
		netSel = sel
	case "namespace":
		sel = fmt.Sprintf(`namespace=%q,container!="",container!="POD"`, r.Namespace)
		netSel = fmt.Sprintf(`namespace=%q`, r.Namespace)
	case "pod":
		sel = fmt.Sprintf(`namespace=%q,pod=%q,container!="",container!="POD"`, r.Namespace, r.Name)
		netSel = fmt.Sprintf(`namespace=%q,pod=%q`, r.Namespace, r.Name)
	case "pods":
		if len(r.Pods) == 0 {
			return nil, errors.New("no pods to show metrics for")
		}
		quoted := make([]string, len(r.Pods))
		for i, p := range r.Pods {
			quoted[i] = regexp.QuoteMeta(p)
		}
		re := strings.Join(quoted, "|")
		sel = fmt.Sprintf(`namespace=%q,pod=~%q,container!="",container!="POD"`, r.Namespace, re)
		netSel = fmt.Sprintf(`namespace=%q,pod=~%q`, r.Namespace, re)
	default:
		return nil, fmt.Errorf("unknown metrics kind %q", r.Kind)
	}
	q := map[string]string{
		"cpu":    fmt.Sprintf(`sum(rate(container_cpu_usage_seconds_total{%s}[5m]))`, sel),
		"memory": fmt.Sprintf(`sum(container_memory_working_set_bytes{%s})`, sel),
		"net_rx": fmt.Sprintf(`sum(rate(container_network_receive_bytes_total{%s}[5m]))`, netSel),
		"net_tx": fmt.Sprintf(`sum(rate(container_network_transmit_bytes_total{%s}[5m]))`, netSel),
	}
	if r.Kind == "node" {
		// some scrape configs put the node name in "instance" rather than "node"
		alt := fmt.Sprintf(`id="/",instance=%q`, r.Name)
		for k, v := range q {
			q[k] = v + " or " + strings.ReplaceAll(v, sel, alt)
		}
	}
	return q, nil
}

// promResponse is the part of a query_range answer kbx reads.
type promResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Values [][2]any `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// Metrics returns the CPU, memory and network history of a pod, a
// workload's pods, a node, a namespace or the cluster from Prometheus.
func (s *BrowseService) Metrics(ctx context.Context, r MetricsRequest) (MetricsResult, error) {
	cfg, err := s.core.load()
	if err != nil {
		return MetricsResult{}, err
	}
	c, ok := cfg.Connection(r.ConnID)
	if !ok {
		return MetricsResult{}, fmt.Errorf("connection %s not found", r.ConnID)
	}
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		return MetricsResult{}, err
	}
	queries, err := promQueries(r)
	if err != nil {
		return MetricsResult{}, err
	}
	t, err := s.promTarget(ctx, c, cl.Kube)
	if err != nil {
		return MetricsResult{Error: err.Error(), Series: []MetricSeries{}}, nil
	}
	minutes := r.Minutes
	if minutes <= 0 {
		minutes = 60
	}
	step := max(15, minutes*60/240) // about 240 points
	end := time.Now()
	start := end.Add(-time.Duration(minutes) * time.Minute)
	res := MetricsResult{Available: true, Source: t.String(), Step: step, Series: []MetricSeries{}}
	names := make([]string, 0, len(queries))
	for n := range queries {
		names = append(names, n)
	}
	sort.Strings(names)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for _, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pts, err := promRange(ctx, cl.Kube, t, queries[n], start, end, step)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			res.Series = append(res.Series, MetricSeries{Name: n, Points: pts})
		}()
	}
	wg.Wait()
	if len(res.Series) == 0 && firstErr != nil {
		return MetricsResult{Error: fmt.Sprintf("query Prometheus at %s: %v", t, firstErr), Source: t.String(), Series: []MetricSeries{}}, nil
	}
	sort.Slice(res.Series, func(i, j int) bool { return res.Series[i].Name < res.Series[j].Name })
	return res, nil
}

// promRange runs a range query through the service proxy and returns the
// first series' points.
func promRange(ctx context.Context, kc kubernetes.Interface, t promTarget, query string, start, end time.Time, step int) ([][2]float64, error) {
	raw, err := kc.CoreV1().RESTClient().Get().AbsPath(t.path("query_range")).
		Param("query", query).
		Param("start", strconv.FormatInt(start.Unix(), 10)).
		Param("end", strconv.FormatInt(end.Unix(), 10)).
		Param("step", strconv.Itoa(step)).
		Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	var pr promResponse
	if err := json.Unmarshal(raw, &pr); err != nil {
		return nil, fmt.Errorf("not a Prometheus answer: %w", err)
	}
	if pr.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", pr.Error)
	}
	pts := [][2]float64{}
	if len(pr.Data.Result) == 0 {
		return pts, nil
	}
	for _, v := range pr.Data.Result[0].Values {
		ts, _ := v[0].(float64)
		str, _ := v[1].(string)
		f, err := strconv.ParseFloat(str, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			continue // JSON cannot carry these
		}
		pts = append(pts, [2]float64{ts, f})
	}
	return pts, nil
}

// hashOfConnection fingerprints a connection's settings.
func hashOfConnection(c *model.Connection) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}
