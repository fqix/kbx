package kube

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
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

// GPUView shows the GPUs (and other accelerators) that device plugins and DRA
// drivers offer and the pods that hold or wait for them. Different resources,
// such as whole GPUs and MIG slices, are never added up. It has only what pods
// request or are allocated: live utilization is not in the Kubernetes API.
type GPUView struct {
	Resources []GPUTotal `json:"resources"`
	Nodes     []GPUNode  `json:"nodes"`
	Pods      []GPUPod   `json:"pods"`    // on a node and not finished, by node
	Waiting   []GPUPod   `json:"waiting"` // not scheduled yet, the oldest first
	// Tainted are the DRA GPUs with taints, at most maxTaintedDevices, those
	// that keep pods away first; TaintedTotal counts all.
	Tainted      []TaintedDevice `json:"tainted"`
	TaintedTotal int             `json:"tainted_total"`
	Errors       []string        `json:"errors,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"` // some list was cut short
}

// HasDRA reports whether there are GPUs of DRA drivers.
func (v GPUView) HasDRA() bool {
	return slices.ContainsFunc(v.Resources, func(r GPUTotal) bool { return r.DRA })
}

// GPUTotal sums one resource over the nodes.
type GPUTotal struct {
	Name        string `json:"name"` // e.g. nvidia.com/gpu
	Allocatable int64  `json:"allocatable"`
	Requested   int64  `json:"requested"`
	Free        int64  `json:"free"`          // only on nodes that are ready and not cordoned
	Unavailable int64  `json:"unavailable"`   // DRA devices of Allocatable that are neither allocated nor free, as a taint keeps pods away
	Shared      bool   `json:"shared"`        // on some node the number counts shares, not cards
	DRA         bool   `json:"dra,omitempty"` // devices of a DRA driver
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
	Shared      bool   `json:"shared"`      // each card is offered several times (HAMi, time-slicing, MPS)
	Physical    int64  `json:"physical"`    // the cards behind shared ones; 0 if unknown
	Unhealthy   int64  `json:"unhealthy"`   // of device plugins; not in Allocatable
	Unavailable int64  `json:"unavailable"` // of DRA drivers; in Allocatable, see GPUTotal
	DRA         bool   `json:"dra,omitempty"`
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
	Value int64  `json:"value"`         // 0 for a claim on all matching devices
	DRA   bool   `json:"dra,omitempty"` // through a ResourceClaim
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

// GPUs returns the GPUs of the cluster and the pods that hold or wait for
// them, listing up to max nodes, pods and objects of each DRA kind. mayRead
// limits the DRA kinds read, nil allows all: DRA is left out unless all but
// the DeviceTaintRules may be read.
func GPUs(ctx context.Context, kc kubernetes.Interface, max int, mayRead func(group, resource string, namespaced bool) bool) (GPUView, error) {
	nodes, moreNodes, nodesErr := ListNodes(ctx, kc, max)
	pods, morePods, err := ListPods(ctx, kc, "", max)
	if err != nil {
		return GPUView{}, fmt.Errorf("list pods: %w", err)
	}
	var dra *DRA
	var moreDRA bool
	var draErr error
	if withDRA, withRules := draReadable(mayRead); withDRA {
		dra, moreDRA, draErr = ListDRA(ctx, kc, "", max, withRules)
	}
	v := BuildGPUView(nodes, pods, dra)
	v.Truncated = moreNodes || morePods || moreDRA
	if nodesErr != nil { // the pods are still worth showing
		v.Errors = append(v.Errors, fmt.Sprintf("nodes: %v", nodesErr))
	}
	if draErr != nil {
		v.Errors = append(v.Errors, fmt.Sprintf("dynamic resource allocation: %v", draErr))
	}
	if dra != nil && dra.RulesErr != nil && v.HasDRA() {
		v.Errors = append(v.Errors, fmt.Sprintf("device taint rules, so GPUs they make unavailable may count as free: %v", dra.RulesErr))
	}
	return v, nil
}

// NodeGPUs returns the nodes with GPUs, for the list of nodes. Without any it
// does not list the pods.
func NodeGPUs(ctx context.Context, kc kubernetes.Interface, max int) ([]GPUNode, error) {
	nodes, _, err := ListNodes(ctx, kc, max)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	dra, _, _ := ListDRA(ctx, kc, "", max, true) // a column of the list: DRA is left out if it cannot be read
	if len(BuildGPUView(nodes, nil, dra).Nodes) == 0 {
		return []GPUNode{}, nil
	}
	pods, _, err := ListPods(ctx, kc, "", max)
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	return BuildGPUView(nodes, pods, dra).Nodes, nil
}

// BuildGPUView works out the view from all nodes and pods, and the DRA
// objects (nil without any). Without nodes (they may not be listed, or the
// pods are of one namespace) it has only what is requested.
func BuildGPUView(nodes []corev1.Node, pods []corev1.Pod, dra *DRA) GPUView {
	v := GPUView{Resources: []GPUTotal{}, Nodes: []GPUNode{}, Pods: []GPUPod{}, Waiting: []GPUPod{}, Tainted: []TaintedDevice{}}
	x := newDRAIndex(dra)
	if dra != nil {
		v.Tainted = append(v.Tainted, dra.tainted(time.Now(), func(driver string) bool { return draGPUDrivers[driver] })...)
		v.TaintedTotal = len(v.Tainted)
		v.Tainted = v.Tainted[:min(len(v.Tainted), maxTaintedDevices)]
	}
	offered := x.offered()
	// without the slices the devices allocated are unknown: count what pods hold
	podsCountDRA := len(x.devices) == 0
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
		req := append(gpuRequests(p), x.podRequests(p)...)
		if len(req) == 0 {
			continue
		}
		gp := GPUPod{Namespace: p.Namespace, Name: p.Name, Node: p.Spec.NodeName, Status: PodStatus(p), Requests: req,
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
			if a.DRA && podsCountDRA {
				total(a.Name).Requested += a.Value
				total(a.Name).DRA = true
			}
		}
	}
	for _, byName := range offered { // a device shared by several claims counts once
		for name, o := range byName {
			if o.requested > 0 {
				total(name).Requested += o.requested
				total(name).DRA = true
			}
		}
	}
	slices.SortStableFunc(v.Pods, func(a, b GPUPod) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	for _, n := range nodes {
		gn, ok := gpuNode(n, requested[n.Name], offered[n.Name])
		if !ok {
			continue
		}
		v.Nodes = append(v.Nodes, gn)
		for _, r := range gn.Resources {
			t := total(r.Name)
			t.Allocatable += r.Allocatable
			t.Unavailable += r.Unavailable
			t.Shared = t.Shared || r.Shared
			t.DRA = t.DRA || r.DRA
			if gn.Ready && !gn.Unschedulable {
				t.Free += max(0, r.Allocatable-r.Requested-r.Unavailable)
			}
		}
	}
	for name, o := range offered[""] { // devices reached from several nodes
		t := total(name)
		t.Allocatable += o.count
		t.Unavailable += o.unavailable
		t.Free += max(0, o.count-o.requested-o.unavailable)
		t.Shared, t.DRA = t.Shared || o.shared, true
	}
	slices.SortFunc(v.Nodes, func(a, b GPUNode) int { return strings.Compare(a.Name, b.Name) })
	for _, t := range totals {
		t.Shared = t.Shared || sharedNames.MatchString(t.Name)
		v.Resources = append(v.Resources, *t)
	}
	slices.SortFunc(v.Resources, func(a, b GPUTotal) int { return strings.Compare(a.Name, b.Name) })
	return v
}

// gpuNode describes the GPUs of a node, those of device plugins and those of
// DRA drivers; ok is false when it has none and no pod on it holds any.
func gpuNode(n corev1.Node, requested map[string]int64, dra map[string]*draOffer) (gn GPUNode, ok bool) {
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
	for name, o := range dra {
		gn.Resources = append(gn.Resources, GPUNodeResource{Name: name, Allocatable: o.count, Requested: o.requested, Unavailable: o.unavailable, Shared: o.shared, DRA: true})
		gn.Model = cmp.Or(gn.Model, o.model)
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
	req, _ := PodResources(p)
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
