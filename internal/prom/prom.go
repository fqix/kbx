package prom

import (
	"context"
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
)

// Package prom reads metrics history from the cluster's Prometheus through the API
// server's service proxy, so it needs no extra port or address and works the
// same through a remote agent. The queries use cAdvisor's container metrics,
// which kube-prometheus, kube-prometheus-stack and the prometheus Helm chart
// all scrape.

// Target is where Prometheus answers: a service port and a route prefix.
type Target struct {
	Namespace, Service, Port, Prefix string
}

func (t Target) path(endpoint string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/services/%s:%s/proxy%s/api/v1/%s", t.Namespace, t.Service, t.Port, t.Prefix, endpoint)
}

func (t Target) String() string {
	return fmt.Sprintf("%s/%s:%s%s", t.Namespace, t.Service, t.Port, t.Prefix)
}

// Services well-known Prometheus installs create, best first.
var serviceNames = []string{"prometheus-operated", "prometheus-k8s", "kube-prometheus-stack-prometheus", "prometheus-kube-prometheus-prometheus", "prometheus-server", "prometheus"}

var serviceRE = regexp.MustCompile(`^([a-z0-9-]+)/([a-z0-9.-]+):([a-z0-9-]+)(/.*)?$`)

// Parse parses "namespace/name:port[/prefix]".
func Parse(s, prefix string) (Target, error) {
	m := serviceRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Target{}, fmt.Errorf("prometheus service %q is not namespace/name:port", s)
	}
	t := Target{Namespace: m[1], Service: m[2], Port: m[3], Prefix: strings.TrimRight(m[4], "/")}
	if p := strings.TrimRight(strings.TrimSpace(prefix), "/"); p != "" {
		t.Prefix = "/" + strings.TrimLeft(p, "/")
	}
	return t, nil
}

// Find picks a well-known Prometheus service and its web port.
func Find(ctx context.Context, kc kubernetes.Interface) (Target, error) {
	list, err := kc.CoreV1().Services("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return Target{}, fmt.Errorf("look for Prometheus: %w", err)
	}
	best, bestRank := (*corev1.Service)(nil), len(serviceNames)+1
	for i := range list.Items {
		svc := &list.Items[i]
		rank := len(serviceNames)
		for j, n := range serviceNames {
			if svc.Name == n {
				rank = j
			}
		}
		if rank == len(serviceNames) && svc.Labels["app.kubernetes.io/name"] != "prometheus" && svc.Labels["app"] != "prometheus" {
			continue
		}
		if webPort(svc) == "" {
			continue
		}
		if rank < bestRank {
			best, bestRank = svc, rank
		}
	}
	if best == nil {
		return Target{}, errors.New("no Prometheus service was found; set one in the connection's settings")
	}
	return Target{Namespace: best.Namespace, Service: best.Name, Port: webPort(best)}, nil
}

// webPort picks the web port of a Prometheus service: by name, else 9090, else the only port.
func webPort(svc *corev1.Service) string {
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

// Request asks for metrics history of one thing.
type Request struct {
	ConnID    string   `json:"conn_id"`
	Kind      string   `json:"kind"` // cluster | node | namespace | pod | pods (a workload's pods)
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"` // node or pod name
	Pods      []string `json:"pods"` // for kind=pods
	Minutes   int      `json:"minutes"`
}

// Series is one metric over time.
type Series struct {
	Name   string       `json:"name"`   // cpu (cores), memory (bytes), net_rx, net_tx (bytes/s)
	Points [][2]float64 `json:"points"` // [unix seconds, value]
}

// Result is the history, or why there is none (Available false is
// not a failure: the cluster may simply have no Prometheus).
type Result struct {
	Available bool     `json:"available"`
	Error     string   `json:"error,omitempty"`
	Source    string   `json:"source,omitempty"` // the Prometheus service used
	Series    []Series `json:"series"`
	Step      int      `json:"step"` // seconds between points
}

var labelValue = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// Queries returns the queries for a request, by series name.
func Queries(r Request) (map[string]string, error) {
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

// response is the part of a query_range answer kbx reads.
type response struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Values [][2]any `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

// Range runs a range query through the service proxy and returns the
// first series' points.
func Range(ctx context.Context, kc kubernetes.Interface, t Target, query string, start, end time.Time, step int) ([][2]float64, error) {
	raw, err := kc.CoreV1().RESTClient().Get().AbsPath(t.path("query_range")).
		Param("query", query).
		Param("start", strconv.FormatInt(start.Unix(), 10)).
		Param("end", strconv.FormatInt(end.Unix(), 10)).
		Param("step", strconv.Itoa(step)).
		Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	var pr response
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

// Query runs the queries of a request against Prometheus at t over the last
// r.Minutes (60 by default), about 240 points. A Prometheus that cannot be
// queried gives Available false with the reason, not an error.
func Query(ctx context.Context, kc kubernetes.Interface, t Target, r Request) (Result, error) {
	queries, err := Queries(r)
	if err != nil {
		return Result{}, err
	}
	minutes := r.Minutes
	if minutes <= 0 {
		minutes = 60
	}
	step := max(15, minutes*60/240)
	end := time.Now()
	start := end.Add(-time.Duration(minutes) * time.Minute)
	res := Result{Available: true, Source: t.String(), Step: step, Series: []Series{}}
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
			pts, err := Range(ctx, kc, t, queries[n], start, end, step)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			res.Series = append(res.Series, Series{Name: n, Points: pts})
		}()
	}
	wg.Wait()
	if len(res.Series) == 0 && firstErr != nil {
		return Result{Error: fmt.Sprintf("query Prometheus at %s: %v", t, firstErr), Source: t.String(), Series: []Series{}}, nil
	}
	sort.Slice(res.Series, func(i, j int) bool { return res.Series[i].Name < res.Series[j].Name })
	return res, nil
}
