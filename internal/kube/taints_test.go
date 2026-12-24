package kube

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func tainted(d resourcev1.Device, key, value string, effect resourcev1.DeviceTaintEffect, added time.Time) resourcev1.Device {
	d.Taints = append(d.Taints, resourcev1.DeviceTaint{Key: key, Value: value, Effect: effect, TimeAdded: &metav1.Time{Time: added}})
	return d
}

func taintRule(name string, sel *resourcev1.DeviceTaintSelector, effect resourcev1.DeviceTaintEffect) resourcev1.DeviceTaintRule {
	return resourcev1.DeviceTaintRule{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: resourcev1.DeviceTaintRuleSpec{DeviceSelector: sel, Taint: resourcev1.DeviceTaint{Key: "maintenance", Effect: effect}}}
}

func TestRuleSelects(t *testing.T) {
	s := func(v string) *string { return &v }
	yes := true
	k := draKey{"gpu.nvidia.com", "a", "gpu-0"}
	for name, tc := range map[string]struct {
		sel  *resourcev1.DeviceTaintSelector
		want bool
	}{
		"no selector":  {nil, false},
		"empty":        {&resourcev1.DeviceTaintSelector{}, true},
		"all":          {&resourcev1.DeviceTaintSelector{All: &yes}, true},
		"driver":       {&resourcev1.DeviceTaintSelector{Driver: s("gpu.nvidia.com")}, true},
		"other driver": {&resourcev1.DeviceTaintSelector{Driver: s("gpu.amd.com")}, false},
		"device":       {&resourcev1.DeviceTaintSelector{Pool: s("a"), Device: s("gpu-0")}, true},
		"other pool":   {&resourcev1.DeviceTaintSelector{Pool: s("b"), Device: s("gpu-0")}, false},
	} {
		if got := ruleSelects(tc.sel, k); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// taintedDRA has a node with six GPUs: free, allocated, failed, failed under a
// pod, with a note only, and in maintenance by a rule.
func taintedDRA(now time.Time) *DRA {
	device := "gpu-5"
	old := now.Add(-3 * time.Hour)
	held := allocated("ml", "bad", result("a", "gpu-3"))
	held.Status.ReservedFor = []resourcev1.ResourceClaimConsumerReference{{Resource: "pods", Name: "train-0"}, {APIGroup: "x", Resource: "jobs", Name: "j"}}
	slice := draSlice("gpu.nvidia.com", "a", 1, "a", draDev("gpu-0"), draDev("gpu-1"),
		tainted(draDev("gpu-2"), "gpu.nvidia.com/xid", "79", resourcev1.DeviceTaintEffectNoSchedule, old),
		tainted(draDev("gpu-3"), "gpu.nvidia.com/gpu-lost", "", resourcev1.DeviceTaintEffectNoSchedule, old),
		tainted(draDev("gpu-4"), "gpu.nvidia.com/xid", "43", resourcev1.DeviceTaintEffectNone, old),
		draDev("gpu-5"))
	slice.Name = "a-gpus"
	stale := draSlice("gpu.nvidia.com", "a", 0, "a", tainted(draDev("gpu-9"), "old", "", resourcev1.DeviceTaintEffectNoExecute, old))
	nic := draSlice("net.example.com", "a", 1, "a", tainted(draDev("nic-0"), "down", "", resourcev1.DeviceTaintEffectNoExecute, old))
	nic.Name = "a-nics"
	amd := draSlice("gpu.amd.com", "b", 1, "", tainted(draDev("cpx-0", "type", "amdgpu-partition"), amdMemoryTaint, "nps1", resourcev1.DeviceTaintEffectNoExecute, old))
	amd.Name = "b-gpus"
	return &DRA{Slices: []resourcev1.ResourceSlice{slice, stale, nic, amd},
		Claims: []resourcev1.ResourceClaim{allocated("ml", "good", result("a", "gpu-1")), held},
		Rules: []resourcev1.DeviceTaintRule{
			taintRule("fan", &resourcev1.DeviceTaintSelector{Device: &device}, resourcev1.DeviceTaintEffectNoExecute),
			taintRule("nothing", nil, resourcev1.DeviceTaintEffectNoExecute),
		}}
}

func TestTaintedGPUs(t *testing.T) {
	now := time.Now()
	d := taintedDRA(now)
	nodes := []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "a"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}}
	v := BuildGPUView(nodes, nil, d)
	want := []GPUTotal{
		{Name: "gpu.amd.com/amdgpu-partition", Allocatable: 1, Unavailable: 1, DRA: true},
		// gpu-0 and gpu-4 are free; gpu-3 is tainted but counts as allocated
		{Name: "gpu.nvidia.com", Allocatable: 6, Requested: 2, Free: 2, Unavailable: 2, DRA: true},
	}
	if !reflect.DeepEqual(v.Resources, want) {
		t.Errorf("totals:\n%+v\nwant\n%+v", v.Resources, want)
	}
	if r := v.Nodes[0].Resources[0]; r.Unavailable != 2 || r.Allocatable != 6 {
		t.Errorf("node: %+v", r)
	}
	var got []string
	for _, x := range v.Tainted {
		s := x.Device + " " + x.Taints[0].String()
		if x.Blocked {
			s += " blocked"
		}
		if x.Allocated {
			s += " allocated"
		}
		for _, p := range x.Pods {
			s += " " + p.Namespace + "/" + p.Name
		}
		got = append(got, s)
	}
	wantTainted := []string{
		"gpu-3 gpu.nvidia.com/gpu-lost:NoSchedule for 3h blocked allocated ml/train-0",
		"cpx-0 gpu.amd.com/memory-partition-conflict=nps1:NoExecute for 3h blocked",
		"gpu-2 gpu.nvidia.com/xid=79:NoSchedule for 3h blocked",
		"gpu-5 maintenance:NoExecute by rule fan blocked",
		"gpu-4 gpu.nvidia.com/xid=43:None for 3h",
	}
	if !reflect.DeepEqual(got, wantTainted) || v.TaintedTotal != 5 {
		t.Errorf("tainted (%d):\n%s\nwant\n%s", v.TaintedTotal, strings.Join(got, "\n"), strings.Join(wantTainted, "\n"))
	}
	if v := BuildGPUView(nil, nil, nil); v.Tainted == nil {
		t.Error("tainted is null without DRA")
	}
}

func draObjects(d *DRA) []runtime.Object {
	var out []runtime.Object
	for i := range d.Slices {
		s := d.Slices[i].DeepCopy()
		if s.Name == "" {
			s.Name = "stale"
		}
		out = append(out, s)
	}
	for i := range d.Claims {
		out = append(out, &d.Claims[i])
	}
	for i := range d.Rules {
		out = append(out, &d.Rules[i])
	}
	return out
}

func check(t *testing.T, checks []HealthCheck, kind string) *HealthCheck {
	t.Helper()
	for i := range checks {
		if checks[i].Kind == kind {
			return &checks[i]
		}
	}
	return nil
}

func TestDeviceHealth(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	d := taintedDRA(now)
	kc := fake.NewClientset(draObjects(d)...)
	c := check(t, Health(ctx, kc, "", nil, now), HealthDevices)
	if c == nil || c.Total != 8 || c.Note != "" {
		t.Fatalf("devices: %+v", c)
	}
	var got []string
	for _, p := range c.Problems {
		got = append(got, p.Resource+"/"+p.Name+" "+p.Reason+" "+p.Detail)
	}
	// not the note, not AMD's partition that does not fit the memory mode
	want := []string{
		"resourceslice.resource.k8s.io/a-gpus NoSchedule device gpu-3 on node a: gpu.nvidia.com/gpu-lost:NoSchedule for 3h; used by ml/train-0",
		"resourceslice.resource.k8s.io/a-gpus NoSchedule device gpu-2 on node a: gpu.nvidia.com/xid=79:NoSchedule for 3h",
		"resourceslice.resource.k8s.io/a-gpus NoExecute device gpu-5 on node a: maintenance:NoExecute by rule fan",
		"resourceslice.resource.k8s.io/a-nics NoExecute device nic-0 on node a: down:NoExecute for 3h",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// without the rules the driver's taints still show, and the check says it is incomplete
	c = check(t, Health(ctx, kc, "", func(_, resource string, _ bool) bool { return resource != "devicetaintrules" }, now), HealthDevices)
	if len(c.Problems) != 3 || !strings.Contains(c.Note, "device taint rules: not allowed") {
		t.Errorf("without the rules: %+v", c)
	}
	// before Kubernetes 1.37 there are no rules, before 1.34 no devices
	missing := func(resource string) *fake.Clientset {
		kc := fake.NewClientset(draObjects(d)...)
		kc.PrependReactor("list", resource, func(ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: resource}, "")
		})
		return kc
	}
	if c = check(t, Health(ctx, missing("devicetaintrules"), "", nil, now), HealthDevices); len(c.Problems) != 3 || c.Note != "" {
		t.Errorf("no rules served: %+v", c)
	}
	if c = check(t, Health(ctx, missing("resourceslices"), "", nil, now), HealthDevices); c != nil {
		t.Errorf("no DRA: %+v", c)
	}
	if c = check(t, Health(ctx, kc, "ml", nil, now), HealthDevices); c != nil {
		t.Errorf("one namespace: %+v", c)
	}

	// a rule that cannot be read is an error of its own: the GPUs still show
	kc.PrependReactor("list", "devicetaintrules", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "devicetaintrules"}, "", nil)
	})
	v, err := GPUs(ctx, kc, 100, nil)
	if err != nil || len(v.Errors) != 1 || !strings.HasPrefix(v.Errors[0], "device taint rules") || v.TaintedTotal != 4 {
		t.Errorf("rules forbidden: %+v %v", v, err)
	}
	none := fake.NewClientset()
	none.PrependReactor("list", "devicetaintrules", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "devicetaintrules"}, "", nil)
	})
	if v, err := GPUs(ctx, none, 100, nil); err != nil || len(v.Errors) != 0 {
		t.Errorf("rules forbidden where there are no DRA GPUs: %+v %v", v.Errors, err)
	}
	if c = check(t, Health(ctx, kc, "", nil, now), HealthDevices); c.Total != 8 || !strings.HasPrefix(c.Note, "device taint rules") {
		t.Errorf("rules forbidden: %+v", c)
	}
}

func devicePod(name string, health corev1.ResourceHealthStatus) *corev1.Pod {
	msg := "XID 79"
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: name, UID: "u1", Labels: map[string]string{"app": name}},
		Spec: corev1.PodSpec{NodeName: "a"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "main", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
				AllocatedResourcesStatus: []corev1.ResourceStatus{{Name: "claim:gpu", Resources: []corev1.ResourceHealth{{ResourceID: "gpu.nvidia.com/a/gpu-3", Health: health, Message: &msg}}}}}}}}
}

func TestUnhealthyDevice(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	bad := devicePod("train", corev1.ResourceHealthStatusUnhealthy)
	kc := fake.NewClientset(bad)
	c := check(t, Health(ctx, kc, "", nil, now), "Pods")
	if len(c.Problems) != 1 || c.Problems[0].Reason != "UnhealthyDevice" || c.Problems[0].Detail != "container main: claim:gpu gpu.nvidia.com/a/gpu-3: XID 79" {
		t.Errorf("health: %+v", c.Problems)
	}
	d, err := Diagnose(ctx, kc, "Pod", "ml", "train", DiagnoseOptions{})
	if err != nil || d.Healthy || d.Unhealthy != 1 || len(d.Pods[0].Findings) != 1 || d.Pods[0].Findings[0].Code != "device-unhealthy" || d.Pods[0].Findings[0].Container != "main" {
		t.Errorf("diagnosis: %+v %v", d, err)
	}
	// a ready pod behind a workload is diagnosed for its device too
	g := &diagnoser{kc: kc, d: &Diagnosis{}, seen: map[types.UID]bool{}}
	if _, err := g.pods(ctx, "ml", "app=train", ""); err != nil || len(g.unhealthy) != 1 {
		t.Errorf("pods of a workload: %v %v", g.unhealthy, err)
	}
	for _, p := range []*corev1.Pod{devicePod("train", corev1.ResourceHealthStatusUnknown), devicePod("train", corev1.ResourceHealthStatusHealthy)} {
		if ds := unhealthyDevices(p); len(ds) != 0 {
			t.Errorf("%v", ds)
		}
	}
	bad.Status.Phase = corev1.PodFailed
	if ds := unhealthyDevices(bad); len(ds) != 0 {
		t.Errorf("a pod that ended: %v", ds)
	}
}

func TestDevicesUnavailable(t *testing.T) {
	d := taintedDRA(time.Now())
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "ml", Name: "big"}, Status: corev1.PodStatus{Phase: corev1.PodPending,
		Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/1 nodes are available: 1 cannot allocate all claims. still not schedulable, preemption: 0/1 nodes are available: 1 Preemption is not helpful for scheduling."}}}}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "a"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
	kc := fake.NewClientset(append(draObjects(d), p, node)...)
	got, err := Diagnose(context.Background(), kc, "Pod", "ml", "big", DiagnoseOptions{})
	if err != nil || len(got.Pods[0].Findings) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	f := got.Pods[0].Findings[0]
	ev := strings.Join(f.Evidence, "\n")
	if f.Code != "devices-unavailable" || !strings.Contains(ev, "gpu.nvidia.com 2 of 6") || !strings.Contains(ev, "gpu-2 on a (gpu.nvidia.com/xid=79:NoSchedule for 3h)") || strings.Contains(ev, "gpu-3") || strings.Contains(ev, "gpu-4") {
		t.Errorf("%+v", f)
	}
	// without permission it still names the cause
	got, _ = Diagnose(context.Background(), kc, "Pod", "ml", "big", DiagnoseOptions{MayRead: func(group, _ string, _ bool) bool { return group != "resource.k8s.io" }})
	if f := got.Pods[0].Findings[0]; f.Code != "devices-unavailable" || len(f.Evidence) != 0 || len(got.Notes) == 0 {
		t.Errorf("not allowed: %+v %v", f, got.Notes)
	}
}
