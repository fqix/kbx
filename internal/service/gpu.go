package service

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

// GPUView shows the GPUs (and other accelerators) that device plugins offer
// and the pods that hold or wait for them. Different resources, such as whole
// GPUs and MIG slices, are never added up. It has only what pods request: live
// utilization is not in the Kubernetes API, and devices allocated through
// ResourceClaims (DRA) are not included.
type GPUView struct {
	Resources []GPUTotal `json:"resources"`
	Nodes     []GPUNode  `json:"nodes"`
	Pods      []GPUPod   `json:"pods"`    // on a node and not finished, by node
	Waiting   []GPUPod   `json:"waiting"` // not scheduled yet, the oldest first
	Errors    []string   `json:"errors,omitempty"`
	Truncated bool       `json:"truncated,omitempty"` // some list hit maxOverviewItems
}

// GPUTotal sums one resource over the nodes.
type GPUTotal struct {
	Name        string `json:"name"` // e.g. nvidia.com/gpu
	Allocatable int64  `json:"allocatable"`
	Requested   int64  `json:"requested"`
	Free        int64  `json:"free"`   // only on nodes that are ready and not cordoned
	Shared      bool   `json:"shared"` // on some node the number counts shares, not cards
}

// GPUNode is a node with GPUs.
type GPUNode struct {
	Name          string            `json:"name"`
	Model         string            `json:"model"` // from the labels of the vendor's feature discovery; "" if there are none
	Ready         bool              `json:"ready"`
	Unschedulable bool              `json:"unschedulable"`
	Resources     []GPUNodeResource `json:"resources"`
}

// GPUNodeResource is one GPU resource of a node.
type GPUNodeResource struct {
	Name        string `json:"name"`
	Allocatable int64  `json:"allocatable"`
	Requested   int64  `json:"requested"`
	Shared      bool   `json:"shared"`    // each card is offered several times (HAMi, time-slicing, MPS)
	Physical    int64  `json:"physical"`  // the cards behind shared ones; 0 if unknown
	Unhealthy   int64  `json:"unhealthy"` // not in Allocatable
}

// GPUPod is a pod that requests GPUs.
type GPUPod struct {
	Namespace string      `json:"namespace"`
	Name      string      `json:"name"`
	Node      string      `json:"node,omitempty"`
	Status    string      `json:"status"`
	Age       string      `json:"age"`
	Requests  []GPUAmount `json:"requests"`          // the GPUs first, then their memory and cores where a sharing plugin has them
	Reason    string      `json:"reason,omitempty"`  // why it is not scheduled
	Message   string      `json:"message,omitempty"` // the scheduler's words
}

// GPUAmount is a requested amount of a resource, in the unit of its plugin.
type GPUAmount struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

const (
	nvidiaGPU = "nvidia.com/gpu"

	// labels of NVIDIA's GPU feature discovery
	nvidiaProductLabel     = "nvidia.com/gpu.product"
	nvidiaCountLabel       = "nvidia.com/gpu.count"
	nvidiaMIGStrategyLabel = "nvidia.com/mig.strategy"
	sharedSuffix           = "-SHARED" // of a product, with time-slicing or MPS

	amdProductLabel = "amd.com/gpu.product-name"

	// HAMi's record of the cards of a node; those of Ascend NPUs end in the model
	hamiNvidiaAnnotation = "hami.io/node-nvidia-register"
	hamiNodeAnnotation   = "hami.io/node-register-"

	volcanoGPUNumber = "volcano.sh/gpu-number"
	volcanoGPUMemory = "volcano.sh/gpu-memory"
)

// gpuNames are the resources that count devices, as the plugins name them by
// default: NVIDIA's, AMD's, Intel's, Huawei's and Volcano's, and those HAMi
// schedules (devices in its chart's values.yaml).
var gpuNames = regexp.MustCompile(`^(` + strings.Join([]string{
	`nvidia\.com/(gpu|mig-[^/]+)(\.shared)?`,
	`amd\.com/(gpu(-[^/]+)?|[a-z]+_nps\d+)`, // one name for all, by product, or by partition style
	`gpu\.intel\.com/(i915|xe)`,
	`huawei\.com/Ascend[^/]+`,
	`volcano\.sh/v?gpu-number`,
	`cambricon\.com/vmlu`,
	`hygon\.com/[a-z0-9]*cu[a-z0-9]*num`,
	`metax-tech\.com/s?gpu`,
	`mthreads\.com/vgpu`,
	`kunlunxin\.com/v?xpu`,
	`birentech\.com/gpu`,
	`enflame\.com/(gcu|drs-gcu)`,
	`iluvatar\.ai/[^/]+-vgpu`,
}, "|") + `)$`)

// sharedNames are those that always count shares of cards.
var sharedNames = regexp.MustCompile(`(\.shared|/vgpu-number|/vmlu|/sgpu|/vxpu|/drs-gcu|[/-]vgpu|num)$`)

// gpuPart matches the memory and cores that sharing plugins let pods request
// besides the number of GPUs.
var gpuPart = regexp.MustCompile(`(?i)(mem|core)`)

func isGPU(name corev1.ResourceName) bool {
	n := string(name)
	return gpuNames.MatchString(n) && !gpuPart.MatchString(n[strings.IndexByte(n, '/')+1:])
}

// isGPUPart reports whether name is the memory or cores of GPUs: of the same
// vendor as a GPU resource, but not a count.
func isGPUPart(name corev1.ResourceName, vendors map[string]bool) bool {
	vendor, rest, ok := strings.Cut(string(name), "/")
	return ok && vendors[vendor] && gpuPart.MatchString(rest)
}

// GPUs returns the GPUs of the cluster and the pods that hold or wait for them.
func (s *BrowseService) GPUs(ctx context.Context, connID string) (GPUView, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return GPUView{}, err
	}
	nodes, moreNodes, nodesErr := listNodes(ctx, cl.Kube)
	pods, morePods, err := listPods(ctx, cl.Kube, "")
	if err != nil {
		return GPUView{}, fmt.Errorf("list pods: %w", err)
	}
	v := gpuView(nodes, pods)
	v.Truncated = moreNodes || morePods
	if nodesErr != nil { // the pods are still worth showing
		v.Errors = append(v.Errors, fmt.Sprintf("nodes: %v", nodesErr))
	}
	return v, nil
}

// NodeGPUs returns the nodes with GPUs, for the list of nodes. Without any it
// does not list the pods.
func (s *BrowseService) NodeGPUs(ctx context.Context, connID string) ([]GPUNode, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	nodes, _, err := listNodes(ctx, cl.Kube)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	if len(gpuView(nodes, nil).Nodes) == 0 {
		return []GPUNode{}, nil
	}
	pods, _, err := listPods(ctx, cl.Kube, "")
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	return gpuView(nodes, pods).Nodes, nil
}

func listPods(ctx context.Context, kc kubernetes.Interface, ns string) ([]corev1.Pod, bool, error) {
	return listAll(ctx, func(o metav1.ListOptions) ([]corev1.Pod, string, error) {
		l, err := kc.CoreV1().Pods(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

// gpuView works out the view from all nodes and pods. Without nodes (they may
// not be listed, or the pods are of one namespace) it has only what is
// requested.
func gpuView(nodes []corev1.Node, pods []corev1.Pod) GPUView {
	v := GPUView{Resources: []GPUTotal{}, Nodes: []GPUNode{}, Pods: []GPUPod{}, Waiting: []GPUPod{}}
	requested := map[string]map[string]int64{} // by node and resource
	totals := map[string]*GPUTotal{}
	total := func(name string) *GPUTotal {
		if totals[name] == nil {
			totals[name] = &GPUTotal{Name: name}
		}
		return totals[name]
	}
	slices.SortStableFunc(pods, func(a, b corev1.Pod) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })
	for _, p := range pods {
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		req := gpuRequests(p)
		if len(req) == 0 {
			continue
		}
		gp := GPUPod{Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Status: podStatus(p), Requests: req,
			Age: duration.HumanDuration(time.Since(p.CreationTimestamp.Time))}
		if p.Spec.NodeName == "" {
			for _, c := range p.Status.Conditions {
				if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
					gp.Reason, gp.Message = c.Reason, c.Message
				}
			}
			v.Waiting = append(v.Waiting, gp)
			continue
		}
		v.Pods = append(v.Pods, gp)
		if requested[gp.Node] == nil {
			requested[gp.Node] = map[string]int64{}
		}
		for _, a := range req {
			if isGPU(corev1.ResourceName(a.Name)) {
				requested[gp.Node][a.Name] += a.Value
				total(a.Name).Requested += a.Value
			}
		}
	}
	slices.SortStableFunc(v.Pods, func(a, b GPUPod) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	for _, n := range nodes {
		gn, ok := gpuNode(n, requested[n.Name])
		if !ok {
			continue
		}
		v.Nodes = append(v.Nodes, gn)
		for _, r := range gn.Resources {
			t := total(r.Name)
			t.Allocatable += r.Allocatable
			t.Shared = t.Shared || r.Shared
			if gn.Ready && !gn.Unschedulable {
				t.Free += max(0, r.Allocatable-r.Requested)
			}
		}
	}
	slices.SortFunc(v.Nodes, func(a, b GPUNode) int { return strings.Compare(a.Name, b.Name) })
	for _, t := range totals {
		t.Shared = t.Shared || sharedNames.MatchString(t.Name)
		v.Resources = append(v.Resources, *t)
	}
	slices.SortFunc(v.Resources, func(a, b GPUTotal) int { return strings.Compare(a.Name, b.Name) })
	return v
}

// gpuNode describes the GPUs of a node; ok is false when it has none and no
// pod on it holds any.
func gpuNode(n corev1.Node, requested map[string]int64) (gn GPUNode, ok bool) {
	gn = GPUNode{Name: n.Name, Unschedulable: n.Spec.Unschedulable,
		Model: cmp.Or(strings.TrimSuffix(n.Labels[nvidiaProductLabel], sharedSuffix), n.Labels[amdProductLabel])}
	for _, c := range n.Status.Conditions {
		if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
			gn.Ready = true
		}
	}
	offered := map[string]int64{}
	for name, q := range n.Status.Allocatable {
		if c := n.Status.Capacity[name]; isGPU(name) && max(q.Value(), c.Value()) > 0 {
			offered[string(name)] = q.Value()
		}
	}
	// Volcano's plugin shows the number of cards too when pods request memory;
	// nothing then says how many of them are taken.
	if mem := n.Status.Allocatable[volcanoGPUMemory]; !mem.IsZero() {
		delete(offered, volcanoGPUNumber)
	}
	for name := range requested { // also of a plugin that is gone
		if _, has := offered[name]; !has {
			offered[name] = 0
		}
	}
	for name, count := range offered {
		r := GPUNodeResource{Name: name, Allocatable: count, Requested: requested[name], Shared: gpuShared(n, name)}
		// nothing is reserved of devices, so what is not allocatable has failed
		capacity := n.Status.Capacity[corev1.ResourceName(name)]
		r.Unhealthy = max(0, capacity.Value()-count)
		// with the single strategy the label counts MIG devices
		if r.Shared && strings.HasPrefix(name, nvidiaGPU) && n.Labels[nvidiaMIGStrategyLabel] != "single" {
			r.Physical, _ = strconv.ParseInt(n.Labels[nvidiaCountLabel], 10, 64)
		}
		gn.Resources = append(gn.Resources, r)
	}
	slices.SortFunc(gn.Resources, func(a, b GPUNodeResource) int { return strings.Compare(a.Name, b.Name) })
	return gn, len(gn.Resources) > 0
}

// gpuShared reports whether a node offers each card several times under name.
func gpuShared(n corev1.Node, name string) bool {
	if sharedNames.MatchString(name) {
		return true
	}
	_, model, _ := strings.Cut(name, "/")
	return name == nvidiaGPU && n.Annotations[hamiNvidiaAnnotation] != "" ||
		n.Annotations[hamiNodeAnnotation+model] != "" ||
		strings.HasSuffix(n.Labels[name+".product"], sharedSuffix) // nvidia.com/gpu.product, nvidia.com/mig-1g.5gb.product
}

// gpuRequests returns the GPUs a pod requests, as the scheduler counts them,
// and then their memory and cores; nil when it requests no GPU.
func gpuRequests(p corev1.Pod) []GPUAmount {
	req, _ := podResources(p)
	var gpus, parts []GPUAmount
	vendors := map[string]bool{}
	for name, q := range req {
		if isGPU(name) && q.Value() > 0 {
			gpus = append(gpus, GPUAmount{Name: string(name), Value: q.Value()})
			vendor, _, _ := strings.Cut(string(name), "/")
			vendors[vendor] = true
		}
	}
	for name, q := range req {
		if isGPUPart(name, vendors) && q.Value() > 0 {
			parts = append(parts, GPUAmount{Name: string(name), Value: q.Value()})
		}
	}
	byName := func(a, b GPUAmount) int { return strings.Compare(a.Name, b.Name) }
	slices.SortFunc(gpus, byName)
	slices.SortFunc(parts, byName)
	return append(gpus, parts...)
}
