package kube

import (
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func draSlice(driver, pool string, gen int64, node string, devices ...resourcev1.Device) resourcev1.ResourceSlice {
	s := resourcev1.ResourceSlice{Spec: resourcev1.ResourceSliceSpec{Driver: driver, Pool: resourcev1.ResourcePool{Name: pool, Generation: gen, ResourceSliceCount: 1}, Devices: devices}}
	if node != "" {
		s.Spec.NodeName = &node
	} else {
		all := true
		s.Spec.AllNodes = &all
	}
	return s
}

func draDev(name string, attrs ...string) resourcev1.Device {
	d := resourcev1.Device{Name: name, Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{}}
	for i := 0; i < len(attrs); i += 2 {
		d.Attributes[resourcev1.QualifiedName(attrs[i])] = resourcev1.DeviceAttribute{StringValue: &attrs[i+1]}
	}
	return d
}

func allocated(ns, name string, results ...resourcev1.DeviceRequestAllocationResult) resourcev1.ResourceClaim {
	return resourcev1.ResourceClaim{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Status: resourcev1.ResourceClaimStatus{Allocation: &resourcev1.AllocationResult{Devices: resourcev1.DeviceAllocationResult{Results: results}}}}
}

func result(pool, device string) resourcev1.DeviceRequestAllocationResult {
	return resourcev1.DeviceRequestAllocationResult{Request: "gpu", Driver: "gpu.nvidia.com", Pool: pool, Device: device}
}

func exactly(class string, mode resourcev1.DeviceAllocationMode, count int64) resourcev1.ResourceClaimSpec {
	return resourcev1.ResourceClaimSpec{Devices: resourcev1.DeviceClaim{Requests: []resourcev1.DeviceRequest{
		{Name: "gpu", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: class, AllocationMode: mode, Count: count}}}}}
}

func TestDRAGPUs(t *testing.T) {
	str := func(s string) *string { return &s }
	mig := draDev("gpu-0-mig-1g", "type", "mig", "profile", "1g.5gb")
	mig.ConsumesCounters = []resourcev1.DeviceCounterConsumption{{CounterSet: "gpu-0"}}
	d := &DRA{
		Slices: []resourcev1.ResourceSlice{
			draSlice("gpu.nvidia.com", "a", 1, "a", draDev("gpu-0", "type", "gpu", "productName", "NVIDIA A100"), draDev("gpu-1", "gpu.nvidia.com/type", "gpu"), mig),
			draSlice("gpu.nvidia.com", "a", 0, "a", draDev("gpu-old")), // replaced by generation 1
			draSlice("net.example.com", "a", 1, "a", draDev("nic-0")),  // not a GPU
			draSlice("gpu.intel.com", "fabric", 1, "", draDev("xe-0", "model", "Max 1550")),
			draSlice("gpu.amd.com", "b", 1, "b", draDev("gpu-0", "type", "amdgpu", "productName", "MI300X"),
				draDev("gpu-1-cpx-0", "type", "amdgpu-partition", "partitionProfile", "cpx_nps1"),
				draDev("gpu-1-qpx-0", "type", "amdgpu-partition", "partitionProfile", "qpx_nps1")),
		},
		Classes: []resourcev1.DeviceClass{
			{ObjectMeta: metav1.ObjectMeta{Name: "gpu"}, Spec: resourcev1.DeviceClassSpec{Selectors: []resourcev1.DeviceSelector{{CEL: &resourcev1.CELDeviceSelector{Expression: `device.driver == 'gpu.nvidia.com'`}}}}},
			{ObjectMeta: metav1.ObjectMeta{Name: "nic"}, Spec: resourcev1.DeviceClassSpec{Selectors: []resourcev1.DeviceSelector{{CEL: &resourcev1.CELDeviceSelector{Expression: `device.driver == "net.example.com"`}}}}},
		},
		Claims: []resourcev1.ResourceClaim{
			allocated("ml", "train-0-gpu-x1", result("a", "gpu-0")),
			allocated("ml", "shared", result("a", "gpu-1")),
			allocated("ml", "also-shared", result("a", "gpu-1")), // the same device: counted once
			{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: "big"}, Spec: exactly("gpu", resourcev1.DeviceAllocationModeExactCount, 4)},
			{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: "nic"}, Spec: exactly("nic", resourcev1.DeviceAllocationModeExactCount, 1)},
		},
		Templates: []resourcev1.ResourceClaimTemplate{
			{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: "every-gpu"}, Spec: resourcev1.ResourceClaimTemplateSpec{Spec: exactly("gpu", resourcev1.DeviceAllocationModeAll, 0)}},
		},
	}
	admin := true
	monitor := result("a", "gpu-0")
	monitor.AdminAccess = &admin
	d.Claims = append(d.Claims, allocated("ml", "monitor", monitor))

	pod := func(name, node string, claims ...corev1.PodResourceClaim) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: name}, Spec: corev1.PodSpec{NodeName: node, ResourceClaims: claims},
			Status: corev1.PodStatus{Phase: corev1.PodRunning}}
	}
	fromTemplate := pod("train-0", "a", corev1.PodResourceClaim{Name: "gpu", ResourceClaimTemplateName: str("t")})
	fromTemplate.Status.ResourceClaimStatuses = []corev1.PodResourceClaimStatus{{Name: "gpu", ResourceClaimName: str("train-0-gpu-x1")}}
	pending := pod("big", "", corev1.PodResourceClaim{Name: "gpu", ResourceClaimName: str("big")})
	pending.Status.Phase = corev1.PodPending
	notYet := pod("all", "", corev1.PodResourceClaim{Name: "gpu", ResourceClaimTemplateName: str("every-gpu")})
	notYet.Status.Phase = corev1.PodPending
	pods := []corev1.Pod{
		fromTemplate,
		pod("s1", "a", corev1.PodResourceClaim{Name: "gpu", ResourceClaimName: str("shared")}),
		pod("s2", "a", corev1.PodResourceClaim{Name: "gpu", ResourceClaimName: str("also-shared")}),
		pod("monitor", "a", corev1.PodResourceClaim{Name: "gpu", ResourceClaimName: str("monitor")}),
		pod("nic", "a", corev1.PodResourceClaim{Name: "nic", ResourceClaimName: str("nic")}),
		pending, notYet,
	}
	nodes := []corev1.Node{
		{ObjectMeta: metav1.ObjectMeta{Name: "a"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b"}}, // not ready
	}

	v := BuildGPUView(nodes, pods, d)
	want := []GPUTotal{
		{Name: "gpu.amd.com", Allocatable: 1, DRA: true}, // node b is not ready: nothing is free
		{Name: "gpu.amd.com/amdgpu-partition-cpx_nps1", Allocatable: 1, DRA: true},
		{Name: "gpu.amd.com/amdgpu-partition-qpx_nps1", Allocatable: 1, DRA: true},
		{Name: "gpu.intel.com", Allocatable: 1, Free: 1, DRA: true},
		{Name: "gpu.nvidia.com", Allocatable: 2, Requested: 2, DRA: true},
		{Name: "gpu.nvidia.com/mig-1g.5gb", Allocatable: 1, Free: 1, Shared: true, DRA: true},
	}
	if !reflect.DeepEqual(v.Resources, want) {
		t.Errorf("totals:\n%+v\nwant\n%+v", v.Resources, want)
	}
	if len(v.Nodes) != 2 || v.Nodes[1].Model != "MI300X" || len(v.Nodes[1].Resources) != 3 || v.Nodes[0].Model != "NVIDIA A100" || len(v.Nodes[0].Resources) != 2 ||
		v.Nodes[0].Resources[0] != (GPUNodeResource{Name: "gpu.nvidia.com", Allocatable: 2, Requested: 2, DRA: true}) {
		t.Errorf("nodes: %+v", v.Nodes)
	}
	held := map[string][]GPUAmount{}
	for _, p := range v.Pods {
		held[p.Name] = p.Requests
	}
	one := []GPUAmount{{Name: "gpu.nvidia.com", Value: 1, DRA: true}}
	if len(held) != 3 || !reflect.DeepEqual(held["train-0"], one) || !reflect.DeepEqual(held["s1"], one) || !reflect.DeepEqual(held["s2"], one) {
		t.Errorf("pods (not the monitor with admin access, not the NIC): %+v", held)
	}
	if len(v.Waiting) != 2 || !reflect.DeepEqual(v.Waiting[0].Requests, []GPUAmount{{Name: "gpu.nvidia.com", Value: 4, DRA: true}}) ||
		!reflect.DeepEqual(v.Waiting[1].Requests, []GPUAmount{{Name: "gpu.nvidia.com", Value: 0, DRA: true}}) {
		t.Errorf("waiting: %+v", v.Waiting)
	}

	// one namespace: no slices, so the pods' devices are counted
	v = BuildGPUView(nil, pods, &DRA{Claims: d.Claims, Templates: d.Templates})
	if len(v.Resources) != 1 || v.Resources[0] != (GPUTotal{Name: "gpu.nvidia.com", Requested: 3, DRA: true}) {
		t.Errorf("without slices: %+v", v.Resources)
	}
}
