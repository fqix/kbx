package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

// Overview summarizes a cluster, or one namespace of it, for the overview page.
type Overview struct {
	Namespace string          `json:"namespace"`           // "" for the whole cluster
	Nodes     *NodeStats      `json:"nodes,omitempty"`     // only for the whole cluster, if nodes can be listed
	CPU       Usage           `json:"cpu"`                 // cores
	Memory    Usage           `json:"memory"`              // bytes
	Workloads []WorkloadStats `json:"workloads"`           // in a fixed order
	Warnings  []WarningEvent  `json:"warnings"`            // newest first
	Errors    []string        `json:"errors,omitempty"`    // parts that could not be loaded
	Truncated bool            `json:"truncated,omitempty"` // some list hit maxOverviewItems
	Metrics   bool            `json:"metrics"`             // CPU.Usage and Memory.Usage are set from metrics-server
}

// NodeStats counts nodes.
type NodeStats struct {
	Total         int `json:"total"`
	Ready         int `json:"ready"`
	Unschedulable int `json:"unschedulable"`
}

// Usage compares what pods request and are limited to, and use when
// metrics-server runs, with what nodes offer. Capacity and Allocatable are
// zero when nodes were not listed.
type Usage struct {
	Capacity    float64 `json:"capacity"`
	Allocatable float64 `json:"allocatable"`
	Requests    float64 `json:"requests"`
	Limits      float64 `json:"limits"`
	Usage       float64 `json:"usage"` // live, from metrics-server: the nodes', or the namespace's pods'
}

// WorkloadStats counts the objects of a workload kind by status.
type WorkloadStats struct {
	Kind     string        `json:"kind"`
	Resource string        `json:"resource"`
	Total    int           `json:"total"`
	Statuses []StatusCount `json:"statuses"` // in the order of workloadStatuses
	Error    string        `json:"error,omitempty"`
}

// StatusCount is the number of objects in one status.
type StatusCount struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

// WarningEvent is a recent Warning event and the object it is about.
type WarningEvent struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Resource  string `json:"resource"` // to open the object, e.g. pod or replicaset.apps
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Count     int32  `json:"count"`
	Age       string `json:"age"`
}

const (
	maxOverviewItems = 20000 // per kind
	maxWarnings      = 50
)

// workloadStatuses fixes the statuses shown per kind and their order.
var workloadStatuses = map[string][]string{
	"Pod":         {"Running", "Pending", "Succeeded", "Failed", "Unknown"},
	"Deployment":  {"Ready", "Updating", "Failed", "Scaled to zero"},
	"StatefulSet": {"Ready", "Not ready", "Scaled to zero"},
	"DaemonSet":   {"Ready", "Not ready"},
	"ReplicaSet":  {"Ready", "Not ready", "Scaled to zero"},
	"Job":         {"Succeeded", "Running", "Failed", "Suspended"},
	"CronJob":     {"Active", "Scheduled", "Suspended"},
}

// Overview summarizes the cluster, or one namespace when namespace is set:
// node health, CPU and memory requests (and live usage, with metrics-server)
// against capacity, workloads by status and recent Warning events. Parts the connection may not read are reported in
// Errors; the rest is still returned.
func (s *BrowseService) Overview(ctx context.Context, connID, namespace string) (Overview, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return Overview{}, err
	}
	kc := cl.Kube
	ov := Overview{Namespace: namespace}
	var mu sync.Mutex
	fail := func(what string, err error) {
		mu.Lock()
		ov.Errors = append(ov.Errors, fmt.Sprintf("%s: %v", what, err))
		mu.Unlock()
	}
	truncated := func() {
		mu.Lock()
		ov.Truncated = true
		mu.Unlock()
	}

	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	if namespace == "" {
		run(func() {
			nodes, more, err := listNodes(ctx, kc)
			if err != nil {
				fail("nodes", err)
				return
			}
			if more {
				truncated()
			}
			st, cpu, mem := nodeStats(nodes)
			mu.Lock()
			ov.Nodes = &st
			ov.CPU.Capacity, ov.CPU.Allocatable = cpu[0], cpu[1]
			ov.Memory.Capacity, ov.Memory.Allocatable = mem[0], mem[1]
			mu.Unlock()
		})
	}
	stats := make([]WorkloadStats, len(workloadKinds))
	for i, k := range workloadKinds {
		run(func() {
			counts, pods, more, err := k.count(ctx, kc, namespace)
			stats[i] = newWorkloadStats(k.kind, k.resource, counts)
			if err != nil {
				stats[i].Error = err.Error()
				return
			}
			if more {
				truncated()
			}
			if pods != nil {
				cpu, mem := podRequests(pods)
				mu.Lock()
				ov.CPU.Requests, ov.CPU.Limits = cpu[0], cpu[1]
				ov.Memory.Requests, ov.Memory.Limits = mem[0], mem[1]
				mu.Unlock()
			}
		})
	}
	run(func() {
		u, ok := liveUsage(ctx, s, connID, namespace)
		mu.Lock()
		ov.Metrics, ov.CPU.Usage, ov.Memory.Usage = ok, u.CPU, u.Memory
		mu.Unlock()
	})
	run(func() {
		ws, err := warnings(ctx, kc, namespace)
		if err != nil {
			fail("events", err)
			return
		}
		mu.Lock()
		ov.Warnings = ws
		mu.Unlock()
	})
	wg.Wait()
	ov.Workloads = stats
	sort.Strings(ov.Errors)
	return ov, nil
}

func newWorkloadStats(kind, resource string, counts map[string]int) WorkloadStats {
	ws := WorkloadStats{Kind: kind, Resource: resource, Statuses: []StatusCount{}}
	for _, st := range workloadStatuses[kind] {
		ws.Statuses = append(ws.Statuses, StatusCount{Status: st, Count: counts[st]})
		ws.Total += counts[st]
	}
	return ws
}

// workloadKind lists one workload kind and counts it by status; for pods it
// also returns the pods, to sum their requests.
type workloadKind struct {
	kind, resource string
	count          func(ctx context.Context, kc kubernetes.Interface, ns string) (counts map[string]int, pods []corev1.Pod, more bool, err error)
}

var workloadKinds = []workloadKind{
	{"Pod", "pods", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]corev1.Pod, string, error) {
			l, err := kc.CoreV1().Pods(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, p := range items {
			counts[podStatus(p)]++
		}
		return counts, items, more, err
	}},
	{"Deployment", "deployments.v1.apps", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]appsv1.Deployment, string, error) {
			l, err := kc.AppsV1().Deployments(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, d := range items {
			counts[deploymentStatus(d)]++
		}
		return counts, nil, more, err
	}},
	{"StatefulSet", "statefulsets.v1.apps", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
			l, err := kc.AppsV1().StatefulSets(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, s := range items {
			counts[replicaStatus(s.Spec.Replicas, s.Status.ReadyReplicas)]++
		}
		return counts, nil, more, err
	}},
	{"DaemonSet", "daemonsets.v1.apps", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
			l, err := kc.AppsV1().DaemonSets(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, d := range items {
			if d.Status.NumberReady >= d.Status.DesiredNumberScheduled {
				counts["Ready"]++
			} else {
				counts["Not ready"]++
			}
		}
		return counts, nil, more, err
	}},
	{"ReplicaSet", "replicasets.v1.apps", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]appsv1.ReplicaSet, string, error) {
			l, err := kc.AppsV1().ReplicaSets(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, r := range items {
			counts[replicaStatus(r.Spec.Replicas, r.Status.ReadyReplicas)]++
		}
		return counts, nil, more, err
	}},
	{"Job", "jobs.v1.batch", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]batchv1.Job, string, error) {
			l, err := kc.BatchV1().Jobs(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, j := range items {
			counts[jobStatus(j)]++
		}
		return counts, nil, more, err
	}},
	{"CronJob", "cronjobs.v1.batch", func(ctx context.Context, kc kubernetes.Interface, ns string) (map[string]int, []corev1.Pod, bool, error) {
		items, more, err := listAll(ctx, func(o metav1.ListOptions) ([]batchv1.CronJob, string, error) {
			l, err := kc.BatchV1().CronJobs(ns).List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		counts := map[string]int{}
		for _, c := range items {
			switch {
			case c.Spec.Suspend != nil && *c.Spec.Suspend:
				counts["Suspended"]++
			case len(c.Status.Active) > 0:
				counts["Active"]++
			default:
				counts["Scheduled"]++
			}
		}
		return counts, nil, more, err
	}},
}

// listAll pages through a list, up to maxOverviewItems objects; more reports
// that it stopped there.
func listAll[T any](ctx context.Context, list func(metav1.ListOptions) ([]T, string, error)) (items []T, more bool, err error) {
	opts := metav1.ListOptions{Limit: 500}
	for {
		page, cont, err := list(opts)
		if err != nil {
			return items, false, err
		}
		items = append(items, page...)
		if cont == "" {
			return items, false, nil
		}
		if len(items) >= maxOverviewItems {
			return items, true, nil
		}
		if err := ctx.Err(); err != nil {
			return items, false, err
		}
		opts.Continue = cont
	}
}

func listNodes(ctx context.Context, kc kubernetes.Interface) ([]corev1.Node, bool, error) {
	return listAll(ctx, func(o metav1.ListOptions) ([]corev1.Node, string, error) {
		l, err := kc.CoreV1().Nodes().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

// nodeStats counts nodes and sums their CPU (cores) and memory (bytes) as
// [capacity, allocatable].
func nodeStats(nodes []corev1.Node) (st NodeStats, cpu, mem [2]float64) {
	for _, n := range nodes {
		st.Total++
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				st.Ready++
			}
		}
		if n.Spec.Unschedulable {
			st.Unschedulable++
		}
		cpu[0] += cores(n.Status.Capacity[corev1.ResourceCPU])
		cpu[1] += cores(n.Status.Allocatable[corev1.ResourceCPU])
		mem[0] += memBytes(n.Status.Capacity[corev1.ResourceMemory])
		mem[1] += memBytes(n.Status.Allocatable[corev1.ResourceMemory])
	}
	return st, cpu, mem
}

// podRequests sums the CPU (cores) and memory (bytes) requests and limits of
// the pods that hold resources (not finished), as [requests, limits].
func podRequests(pods []corev1.Pod) (cpu, mem [2]float64) {
	for _, p := range pods {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		req, lim := podResources(p)
		cpu[0] += cores(req[corev1.ResourceCPU])
		mem[0] += memBytes(req[corev1.ResourceMemory])
		cpu[1] += cores(lim[corev1.ResourceCPU])
		mem[1] += memBytes(lim[corev1.ResourceMemory])
	}
	return cpu, mem
}

// podResources returns a pod's effective requests and limits as the scheduler
// sees them: the sum over app containers and restartable init (sidecar)
// containers, at least the largest other init container, plus the overhead.
func podResources(p corev1.Pod) (req, lim corev1.ResourceList) {
	req, lim = corev1.ResourceList{}, corev1.ResourceList{}
	add := func(dst, src corev1.ResourceList) {
		for k, v := range src {
			q := dst[k]
			q.Add(v)
			dst[k] = q
		}
	}
	for _, c := range p.Spec.Containers {
		add(req, c.Resources.Requests)
		add(lim, c.Resources.Limits)
	}
	sidecarReq, sidecarLim := corev1.ResourceList{}, corev1.ResourceList{}
	initReq, initLim := corev1.ResourceList{}, corev1.ResourceList{}
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			add(sidecarReq, c.Resources.Requests)
			add(sidecarLim, c.Resources.Limits)
			continue
		}
		// an init container runs alongside the sidecars started before it
		maxInto(initReq, c.Resources.Requests, sidecarReq)
		maxInto(initLim, c.Resources.Limits, sidecarLim)
	}
	add(req, sidecarReq)
	add(lim, sidecarLim)
	maxList(req, initReq)
	maxList(lim, initLim)
	add(req, p.Spec.Overhead)
	if len(lim) > 0 {
		add(lim, p.Spec.Overhead)
	}
	return req, lim
}

// maxInto raises dst to c plus base where that is larger.
func maxInto(dst, c, base corev1.ResourceList) {
	for k, v := range c {
		sum := v.DeepCopy()
		if b, ok := base[k]; ok {
			sum.Add(b)
		}
		if cur, ok := dst[k]; !ok || sum.Cmp(cur) > 0 {
			dst[k] = sum
		}
	}
}

// maxList raises dst to src where that is larger.
func maxList(dst, src corev1.ResourceList) {
	for k, v := range src {
		if cur, ok := dst[k]; !ok || v.Cmp(cur) > 0 {
			dst[k] = v
		}
	}
}

func cores(q resource.Quantity) float64    { return float64(q.MilliValue()) / 1000 }
func memBytes(q resource.Quantity) float64 { return float64(q.Value()) }

func podStatus(p corev1.Pod) string {
	switch p.Status.Phase {
	case corev1.PodRunning, corev1.PodPending, corev1.PodSucceeded, corev1.PodFailed:
		return string(p.Status.Phase)
	default:
		return "Unknown"
	}
}

func deploymentStatus(d appsv1.Deployment) string {
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	if want == 0 {
		return "Scaled to zero"
	}
	for _, c := range d.Status.Conditions {
		if (c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse) ||
			(c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue) {
			return "Failed"
		}
	}
	if d.Status.UpdatedReplicas >= want && d.Status.AvailableReplicas >= want {
		return "Ready"
	}
	return "Updating"
}

func replicaStatus(replicas *int32, ready int32) string {
	want := int32(1)
	if replicas != nil {
		want = *replicas
	}
	switch {
	case want == 0:
		return "Scaled to zero"
	case ready >= want:
		return "Ready"
	default:
		return "Not ready"
	}
}

func jobStatus(j batchv1.Job) string {
	for _, c := range j.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			return "Succeeded"
		case batchv1.JobFailed:
			return "Failed"
		}
	}
	if j.Spec.Suspend != nil && *j.Spec.Suspend {
		return "Suspended"
	}
	return "Running"
}

// warnings returns the newest Warning events.
func warnings(ctx context.Context, kc kubernetes.Interface, ns string) ([]WarningEvent, error) {
	list, err := kc.CoreV1().Events(ns).List(ctx, metav1.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("type", corev1.EventTypeWarning).String(),
		Limit:         1000,
	})
	if err != nil {
		return nil, err
	}
	items := list.Items
	sort.Slice(items, func(i, j int) bool { return eventTime(items[i]).After(eventTime(items[j])) })
	out := []WarningEvent{}
	for _, e := range items {
		if len(out) == maxWarnings {
			break
		}
		count := e.Count
		if count == 0 && e.Series != nil {
			count = e.Series.Count
		}
		o := e.InvolvedObject
		out = append(out, WarningEvent{
			Namespace: o.Namespace, Kind: o.Kind, Name: o.Name, Resource: kindResource(o.APIVersion, o.Kind),
			Reason: e.Reason, Message: e.Message, Count: max(count, 1),
			Age: duration.HumanDuration(time.Since(eventTime(e))),
		})
	}
	return out, nil
}

// kindResource names a kind so that kube.Resolve finds it: the lowercase kind,
// which the REST mapper takes as the singular resource, with its group.
func kindResource(apiVersion, kind string) string {
	if kind == "" {
		return ""
	}
	gv, _ := schema.ParseGroupVersion(apiVersion)
	if gv.Group == "" {
		return strings.ToLower(kind)
	}
	return strings.ToLower(kind) + "." + gv.Group
}
