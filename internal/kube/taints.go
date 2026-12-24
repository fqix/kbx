package kube

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/util/duration"
)

// A DRA device is taken out of use by taints: those its driver publishes in
// the ResourceSlice, for one that has failed for example, and those of admins'
// DeviceTaintRules. What a taint means is up to who set it, so it is shown as
// it is and not called a failure: AMD's driver also taints the partitions that
// do not fit the memory mode a card is in.
//
// A device a pod already has is judged by its driver or device plugin instead:
// the kubelet writes its health to the pod's status.

// maxTaintedDevices is how many tainted devices a GPUView has.
const maxTaintedDevices = 200

// amdMemoryTaint marks partitions that cannot be used with those in use on the
// same node, which is no fault.
const amdMemoryTaint = "gpu.amd.com/memory-partition-conflict"

// DeviceTaint is a taint of a DRA device.
type DeviceTaint struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Effect string `json:"effect"`
	Rule   string `json:"rule"` // the DeviceTaintRule that sets it, "" for the driver
	Age    string `json:"age"`  // "" if unknown
}

// blocks reports whether the taint keeps away pods whose claims do not
// tolerate it. None only informs, and unknown effects are to be taken for it.
func (t DeviceTaint) blocks() bool {
	return t.Effect == string(resourcev1.DeviceTaintEffectNoSchedule) || t.Effect == string(resourcev1.DeviceTaintEffectNoExecute)
}

func (t DeviceTaint) String() string {
	s := t.Key
	if t.Value != "" {
		s += "=" + t.Value
	}
	s += ":" + t.Effect
	if t.Rule != "" {
		s += " by rule " + t.Rule
	}
	if t.Age != "" {
		s += " for " + t.Age
	}
	return s
}

// TaintedDevice is a DRA device with taints.
type TaintedDevice struct {
	Driver    string        `json:"driver"`
	Pool      string        `json:"pool"`
	Device    string        `json:"device"`
	Slice     string        `json:"slice"`    // the ResourceSlice it is in
	Resource  string        `json:"resource"` // as in GPUTotal
	Node      string        `json:"node"`     // "" for one reached from several nodes
	Taints    []DeviceTaint `json:"taints"`
	Blocked   bool          `json:"blocked"`   // some taint keeps new pods away
	Allocated bool          `json:"allocated"` // a claim has it
	Pods      []PodRef      `json:"pods"`      // that use it
}

// PodRef names a pod.
type PodRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// taints returns the taints of a device, of its driver and of the rules that
// select it.
func (d *DRA) taints(k draKey, dev *resourcev1.Device, now time.Time) []DeviceTaint {
	var out []DeviceTaint
	add := func(t resourcev1.DeviceTaint, rule string) {
		dt := DeviceTaint{Key: t.Key, Value: t.Value, Effect: string(t.Effect), Rule: rule}
		if t.TimeAdded != nil {
			dt.Age = duration.HumanDuration(now.Sub(t.TimeAdded.Time))
		}
		out = append(out, dt)
	}
	for _, t := range dev.Taints {
		add(t, "")
	}
	for _, r := range d.Rules {
		if ruleSelects(r.Spec.DeviceSelector, k) {
			add(r.Spec.Taint, r.Name)
		}
	}
	return out
}

// ruleSelects reports whether a DeviceTaintRule is about a device: without a
// selector it is about none, with an empty one about all.
func ruleSelects(s *resourcev1.DeviceTaintSelector, k draKey) bool {
	is := func(want *string, have string) bool { return want == nil || *want == have }
	return s != nil && is(s.Driver, k.driver) && is(s.Pool, k.pool) && is(s.Device, k.device)
}

// tainted lists the devices with taints of the drivers that match, those that
// keep pods away first, and of these the ones pods use.
func (d *DRA) tainted(now time.Time, match func(driver string) bool) []TaintedDevice {
	var out []TaintedDevice
	at := map[draKey]int{}
	d.eachDevice(func(s *resourcev1.ResourceSlice, dev *resourcev1.Device) {
		k := draKey{s.Spec.Driver, s.Spec.Pool.Name, dev.Name}
		if !match(k.driver) {
			return
		}
		ts := d.taints(k, dev, now)
		if len(ts) == 0 {
			return
		}
		at[k] = len(out)
		out = append(out, TaintedDevice{Driver: k.driver, Pool: k.pool, Device: k.device, Slice: s.Name, Resource: draResource(k.driver, *dev), Node: draNode(s, dev),
			Taints: ts, Blocked: slices.ContainsFunc(ts, DeviceTaint.blocks), Pods: []PodRef{}})
	})
	for _, c := range d.Claims {
		if c.Status.Allocation == nil {
			continue
		}
		for _, r := range c.Status.Allocation.Devices.Results {
			i, ok := at[draKey{r.Driver, r.Pool, r.Device}]
			if !ok || (r.AdminAccess != nil && *r.AdminAccess) {
				continue
			}
			t := &out[i]
			t.Allocated = true
			for _, by := range c.Status.ReservedFor {
				p := PodRef{c.Namespace, by.Name}
				if by.APIGroup == "" && by.Resource == "pods" && !slices.Contains(t.Pods, p) {
					t.Pods = append(t.Pods, p)
				}
			}
		}
	}
	rank := func(t TaintedDevice) int {
		switch {
		case t.Blocked && t.Allocated:
			return 0
		case t.Blocked:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(out, func(a, b TaintedDevice) int {
		return cmp.Or(rank(a)-rank(b), strings.Compare(a.Node, b.Node), strings.Compare(a.Driver, b.Driver), strings.Compare(a.Pool, b.Pool), strings.Compare(a.Device, b.Device))
	})
	return out
}

// deviceProblems are the devices taken out of use, for the health check.
func deviceProblems(ds []TaintedDevice) []HealthProblem {
	var ps []HealthProblem
	for _, d := range ds {
		var why []string
		effect := resourcev1.DeviceTaintEffectNoSchedule
		for _, t := range d.Taints {
			if !t.blocks() || t.Key == amdMemoryTaint {
				continue
			}
			why = append(why, t.String())
			if t.Effect == string(resourcev1.DeviceTaintEffectNoExecute) {
				effect = resourcev1.DeviceTaintEffectNoExecute
			}
		}
		if len(why) == 0 {
			continue
		}
		detail := "device " + d.Device
		if d.Node != "" {
			detail += " on node " + d.Node
		}
		detail += ": " + strings.Join(why, ", ")
		if len(d.Pods) > 0 {
			var users []string
			for _, p := range d.Pods {
				users = append(users, p.Namespace+"/"+p.Name)
			}
			detail += "; used by " + listed(users)
		}
		ps = append(ps, HealthProblem{Name: d.Slice, Reason: string(effect), Detail: detail})
	}
	return ps
}

// draReadable reports whether DRA may be read, and its DeviceTaintRules.
func draReadable(mayRead func(group, resource string, namespaced bool) bool) (dra, rules bool) {
	if mayRead == nil {
		return true, true
	}
	const group = "resource.k8s.io"
	dra = mayRead(group, "resourceclaims", true) && mayRead(group, "resourceclaimtemplates", true) &&
		mayRead(group, "resourceslices", false) && mayRead(group, "deviceclasses", false)
	return dra, dra && mayRead(group, "devicetaintrules", false)
}

// unhealthyDevices describes the devices of a running pod that are reported
// unhealthy, by container. Unknown is no sign of a fault: it is also what the
// kubelet writes when a driver does not report health.
func unhealthyDevices(p *corev1.Pod) [][2]string {
	if p.Status.Phase != corev1.PodRunning { // not updated any more after the end
		return nil
	}
	var out [][2]string
	for _, cs := range p.Status.ContainerStatuses {
		for _, rs := range cs.AllocatedResourcesStatus {
			for _, r := range rs.Resources {
				if r.Health != corev1.ResourceHealthStatusUnhealthy {
					continue
				}
				s := fmt.Sprintf("%s %s", rs.Name, r.ResourceID)
				if r.Message != nil && *r.Message != "" {
					s += ": " + *r.Message
				}
				out = append(out, [2]string{cs.Name, s})
			}
		}
	}
	return out
}
