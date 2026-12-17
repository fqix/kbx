package service

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metricsv1beta1 "k8s.io/metrics/pkg/apis/metrics/v1beta1"
)

// UsageValue is live CPU (cores) and memory (bytes) from metrics-server.
type UsageValue struct {
	CPU    float64 `json:"cpu"`
	Memory float64 `json:"memory"`
}

// UsageList is the live usage of pods, nodes or a pod's containers. When the
// metrics API cannot be read (metrics-server not installed, no permission)
// Available is false and Error says why; that is not a failure of the call.
type UsageList struct {
	Available bool                  `json:"available"`
	Error     string                `json:"error,omitempty"`
	Items     map[string]UsageValue `json:"items"` // pods: "namespace/name"; nodes: name; containers: name
	// Allocatable is what each node offers, for nodes only.
	Allocatable map[string]UsageValue `json:"allocatable,omitempty"`
}

func unavailable(err error) UsageList {
	return UsageList{Error: err.Error(), Items: map[string]UsageValue{}}
}

// Usage returns the live usage of all pods in namespace ("" for all) when
// kind is "pods", or of all nodes (with their allocatable) when it is "nodes".
func (s *BrowseService) Usage(ctx context.Context, connID, kind, namespace string) (UsageList, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return UsageList{}, err
	}
	m := cl.Metrics.MetricsV1beta1()
	out := UsageList{Available: true, Items: map[string]UsageValue{}}
	switch kind {
	case "nodes":
		list, err := m.NodeMetricses().List(ctx, metav1.ListOptions{})
		if err != nil {
			return unavailable(err), nil
		}
		for _, n := range list.Items {
			out.Items[n.Name] = usageOf(n.Usage)
		}
		nodes, _, err := listNodes(ctx, cl.Kube)
		if err == nil {
			out.Allocatable = map[string]UsageValue{}
			for _, n := range nodes {
				out.Allocatable[n.Name] = usageOf(n.Status.Allocatable)
			}
		}
	default:
		list, err := m.PodMetricses(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			return unavailable(err), nil
		}
		for _, p := range list.Items {
			out.Items[p.Namespace+"/"+p.Name] = podUsage(p)
		}
	}
	return out, nil
}

// ContainerUsage returns the live usage of a pod's containers.
func (s *BrowseService) ContainerUsage(ctx context.Context, connID, namespace, pod string) (UsageList, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return UsageList{}, err
	}
	pm, err := cl.Metrics.MetricsV1beta1().PodMetricses(namespace).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return unavailable(err), nil
	}
	out := UsageList{Available: true, Items: map[string]UsageValue{}}
	for _, c := range pm.Containers {
		out.Items[c.Name] = usageOf(c.Usage)
	}
	return out, nil
}

func usageOf(l corev1.ResourceList) UsageValue {
	return UsageValue{CPU: cores(l[corev1.ResourceCPU]), Memory: memBytes(l[corev1.ResourceMemory])}
}

func podUsage(p metricsv1beta1.PodMetrics) UsageValue {
	var u UsageValue
	for _, c := range p.Containers {
		cu := usageOf(c.Usage)
		u.CPU += cu.CPU
		u.Memory += cu.Memory
	}
	return u
}

// liveUsage sums the live usage of the nodes (namespace "") or of the pods in
// a namespace; ok is false when the metrics API cannot be read.
func liveUsage(ctx context.Context, s *BrowseService, connID, namespace string) (u UsageValue, ok bool) {
	kind := "pods"
	if namespace == "" {
		kind = "nodes"
	}
	l, err := s.Usage(ctx, connID, kind, namespace)
	if err != nil || !l.Available {
		return UsageValue{}, false
	}
	for _, v := range l.Items {
		u.CPU += v.CPU
		u.Memory += v.Memory
	}
	return u, true
}
