package kube

import (
	"reflect"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func amounts(kv map[string]string) corev1.ResourceList {
	l := corev1.ResourceList{"cpu": resource.MustParse("64")}
	for k, v := range kv {
		l[corev1.ResourceName(k)] = resource.MustParse(v)
	}
	return l
}

func gpuTestNode(name string, allocatable, labels map[string]string) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels, Annotations: map[string]string{}},
		Status: corev1.NodeStatus{Allocatable: amounts(allocatable),
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}},
	}
}

func gpuTestPod(name, node string, requests map[string]string) corev1.Pod {
	p := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ml", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
		Spec:       corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: amounts(requests)}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if node == "" {
		p.Status.Phase = corev1.PodPending
	}
	return p
}

func TestIsGPU(t *testing.T) {
	for name, want := range map[corev1.ResourceName]bool{
		"nvidia.com/gpu": true, "nvidia.com/gpu.shared": true, "nvidia.com/mig-1g.5gb": true, "nvidia.com/mig-1g.5gb.shared": true,
		"amd.com/gpu": true, "amd.com/cpx_nps4": true, "amd.com/gpu-mi300x-spx-nps1": true,
		"gpu.intel.com/i915": true, "huawei.com/Ascend910B4-1": true, "huawei.com/Ascend310P": true,
		"volcano.sh/vgpu-number": true, "cambricon.com/vmlu": true, "hygon.com/hcunum": true, "iluvatar.ai/MR-V100-vgpu": true,
		"cpu": false, "memory": false, "hugepages-2Mi": false, "rdma/hca": false,
		"nvidia.com/gpumem": false, "nvidia.com/gpucores": false, "nvidia.com/gpumem-percentage": false, "nvidia.com/priority": false,
		"amd.com/gpumem": false, "gpu.intel.com/i915_monitoring": false, "huawei.com/Ascend910B4-memory": false, "huawei.com/Ascend910B4-core": false,
		"volcano.sh/vgpu-memory": false, "volcano.sh/gpu-memory": false,
	} {
		if got := isGPU(name); got != want {
			t.Errorf("isGPU(%s) = %v", name, got)
		}
	}
}

func TestGPUView(t *testing.T) {
	const gpu = "nvidia.com/gpu"
	product := func(p string) map[string]string {
		return map[string]string{"nvidia.com/gpu.product": p, "nvidia.com/gpu.count": "8"}
	}
	whole := gpuTestNode("whole", map[string]string{gpu: "8"}, product("H100"))
	hami := gpuTestNode("hami", map[string]string{gpu: "80"}, nil)
	hami.Annotations["hami.io/node-nvidia-register"] = "[...]"
	sliced := gpuTestNode("sliced", map[string]string{gpu: "32"}, product("T4-SHARED"))
	renamed := gpuTestNode("renamed", map[string]string{"nvidia.com/gpu.shared": "32"}, product("T4"))
	mig := gpuTestNode("mig", map[string]string{gpu: "1", "nvidia.com/mig-1g.5gb": "7"}, product("A100"))
	migSingle := gpuTestNode("mig-single", map[string]string{gpu: "112"}, map[string]string{
		"nvidia.com/gpu.product": "A100-MIG-1g.5gb-SHARED", "nvidia.com/gpu.count": "56", "nvidia.com/mig.strategy": "single"})
	npu := gpuTestNode("npu", map[string]string{"huawei.com/Ascend910B4": "80", "huawei.com/Ascend910B4-memory": "1000"}, nil)
	npu.Annotations["hami.io/node-register-Ascend910B4"] = "[...]"
	for _, c := range []struct {
		node  corev1.Node
		model string
		want  []GPUNodeResource
	}{
		{whole, "H100", []GPUNodeResource{{Name: gpu, Allocatable: 8}}},
		{hami, "", []GPUNodeResource{{Name: gpu, Allocatable: 80, Shared: true}}},
		{sliced, "T4", []GPUNodeResource{{Name: gpu, Allocatable: 32, Shared: true, Physical: 8}}},
		{renamed, "T4", []GPUNodeResource{{Name: "nvidia.com/gpu.shared", Allocatable: 32, Shared: true, Physical: 8}}},
		{mig, "A100", []GPUNodeResource{{Name: gpu, Allocatable: 1}, {Name: "nvidia.com/mig-1g.5gb", Allocatable: 7}}},
		{migSingle, "A100-MIG-1g.5gb", []GPUNodeResource{{Name: gpu, Allocatable: 112, Shared: true}}},
		{npu, "", []GPUNodeResource{{Name: "huawei.com/Ascend910B4", Allocatable: 80, Shared: true}}},
	} {
		v := BuildGPUView([]corev1.Node{c.node}, nil, nil)
		if len(v.Nodes) != 1 || v.Nodes[0].Model != c.model || !reflect.DeepEqual(v.Nodes[0].Resources, c.want) {
			t.Errorf("%s: %+v", c.node.Name, v.Nodes)
		}
	}
	memoryOnly := gpuTestNode("volcano", map[string]string{"volcano.sh/gpu-number": "8", "volcano.sh/gpu-memory": "1000"}, nil)
	if v := BuildGPUView([]corev1.Node{gpuTestNode("cpu", nil, nil), memoryOnly}, nil, nil); len(v.Nodes) != 0 || len(v.Resources) != 0 {
		t.Errorf("nodes without a count of GPUs: %+v", v)
	}
}

func TestGPUViewPods(t *testing.T) {
	const gpu, slice = "nvidia.com/gpu", "nvidia.com/mig-1g.5gb"
	cordoned := gpuTestNode("b", map[string]string{gpu: "8"}, nil)
	cordoned.Spec.Unschedulable = true
	nodes := []corev1.Node{cordoned, gpuTestNode("a", map[string]string{gpu: "8", slice: "7"}, nil), gpuTestNode("cpu", nil, nil)}

	done := gpuTestPod("done", "a", map[string]string{gpu: "4"})
	done.Status.Phase = corev1.PodSucceeded
	starting := gpuTestPod("starting", "a", map[string]string{gpu: "1"}) // bound, not running yet
	starting.Status.Phase = corev1.PodPending
	waiting := gpuTestPod("waiting", "", map[string]string{gpu: "16"})
	waiting.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "Insufficient nvidia.com/gpu"}}
	older := gpuTestPod("older", "", map[string]string{gpu: "1"})
	older.CreationTimestamp = metav1.NewTime(time.Now().Add(-2 * time.Hour))
	initOnly := gpuTestPod("init", "a", map[string]string{slice: "1"})
	initOnly.Spec.InitContainers = []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: amounts(map[string]string{slice: "2"})}}}
	pods := []corev1.Pod{
		gpuTestPod("train", "b", map[string]string{gpu: "8"}), done, starting, waiting, older, initOnly,
		gpuTestPod("vgpu", "a", map[string]string{gpu: "1", "nvidia.com/gpumem": "8192", "nvidia.com/gpucores": "50", "nvidia.com/priority": "1"}),
		gpuTestPod("web", "cpu", nil),
		gpuTestPod("lost", "cpu", map[string]string{"amd.com/gpu": "1"}), // the plugin of its node is gone
	}
	v := BuildGPUView(nodes, pods, nil)
	if want := []GPUTotal{
		{Name: "amd.com/gpu", Requested: 1},
		{Name: gpu, Allocatable: 16, Requested: 10, Free: 6}, // b is full, and cordoned
		{Name: slice, Allocatable: 7, Requested: 2, Free: 5},
	}; !reflect.DeepEqual(v.Resources, want) {
		t.Errorf("totals: %+v", v.Resources)
	}
	var names []string
	for _, p := range v.Pods {
		names = append(names, p.Node+"/"+p.Name)
	}
	if want := []string{"a/init", "a/starting", "a/vgpu", "b/train", "cpu/lost"}; !reflect.DeepEqual(names, want) {
		t.Errorf("pods: %v", names)
	}
	if want := []GPUAmount{{Name: gpu, Value: 1}, {Name: "nvidia.com/gpucores", Value: 50}, {Name: "nvidia.com/gpumem", Value: 8192}}; !reflect.DeepEqual(v.Pods[2].Requests, want) {
		t.Errorf("a pod's requests: %+v", v.Pods[2].Requests)
	}
	if len(v.Waiting) != 2 || v.Waiting[0].Name != "older" || v.Waiting[1].Reason != "Unschedulable" || v.Waiting[1].Message == "" {
		t.Errorf("waiting: %+v", v.Waiting)
	}
	if len(v.Nodes) != 3 || v.Nodes[0].Name != "a" || !v.Nodes[1].Unschedulable || v.Nodes[2].Resources[0] != (GPUNodeResource{Name: "amd.com/gpu", Requested: 1}) {
		t.Errorf("nodes: %+v", v.Nodes)
	}

	// free GPUs of a node that takes no pods are not free to use
	if v := BuildGPUView([]corev1.Node{cordoned}, nil, nil); v.Resources[0].Free != 0 {
		t.Errorf("cordoned: %+v", v.Resources)
	}
	// one namespace, or nodes that may not be listed
	if v := BuildGPUView(nil, pods, nil); len(v.Nodes) != 0 || len(v.Pods) != 5 || v.Resources[1] != (GPUTotal{Name: gpu, Requested: 10}) {
		t.Errorf("without nodes: %+v", v)
	}
}

// The kubelet counts devices that failed in the capacity only.
func TestGPUViewUnhealthy(t *testing.T) {
	const gpu, slice = "nvidia.com/gpu", "nvidia.com/mig-1g.5gb"
	n := gpuTestNode("broken", map[string]string{gpu: "0", slice: "6"}, nil)
	n.Status.Capacity = amounts(map[string]string{gpu: "8", slice: "7"})
	// with MIG's mixed strategy a node may report no whole GPUs at all
	none := gpuTestNode("none", map[string]string{gpu: "0"}, nil)
	none.Status.Capacity = amounts(map[string]string{gpu: "0"})
	v := BuildGPUView([]corev1.Node{n, none}, nil, nil)
	want := []GPUNodeResource{{Name: gpu, Unhealthy: 8}, {Name: slice, Allocatable: 6, Unhealthy: 1}}
	if len(v.Nodes) != 1 || !reflect.DeepEqual(v.Nodes[0].Resources, want) {
		t.Errorf("nodes: %+v", v.Nodes)
	}
}
