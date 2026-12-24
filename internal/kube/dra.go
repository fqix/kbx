package kube

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// GPUs allocated through dynamic resource allocation (DRA) are the devices
// that the GPU drivers publish in ResourceSlices and that ResourceClaims are
// given. Only resource.k8s.io/v1 (Kubernetes 1.34 and later) is read; older
// clusters show no DRA GPUs.
//
// A device's resource is named after its driver, with its type where that is
// not a whole GPU (gpu.nvidia.com/mig-1g.5gb), as device plugins name MIG
// slices. Devices that consume shared counters are partitions of one card
// (a whole GPU and its MIG slices may both be offered), so they are marked
// shared: their numbers overlap. Devices with a taint that keeps new pods away
// are unavailable while no claim has them (see taints.go).

// draGPUDrivers are the DRA drivers of GPUs: NVIDIA's k8s-dra-driver-gpu,
// AMD's k8s-gpu-dra-driver and Intel's intel-resource-drivers-for-kubernetes.
var draGPUDrivers = map[string]bool{"gpu.nvidia.com": true, "gpu.amd.com": true, "gpu.intel.com": true}

// DRA holds the objects of dynamic resource allocation the GPU view reads.
type DRA struct {
	Slices    []resourcev1.ResourceSlice
	Claims    []resourcev1.ResourceClaim
	Templates []resourcev1.ResourceClaimTemplate
	Classes   []resourcev1.DeviceClass
	Rules     []resourcev1.DeviceTaintRule
	// RulesErr says why the rules could not be read: the devices they make
	// unavailable then count as available.
	RulesErr error
}

func listClaims(ctx context.Context, kc kubernetes.Interface, ns string, max int) ([]resourcev1.ResourceClaim, bool, error) {
	return ListAll(ctx, max, func(o metav1.ListOptions) ([]resourcev1.ResourceClaim, string, error) {
		l, err := kc.ResourceV1().ResourceClaims(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

func listSlices(ctx context.Context, kc kubernetes.Interface, max int) ([]resourcev1.ResourceSlice, bool, error) {
	return ListAll(ctx, max, func(o metav1.ListOptions) ([]resourcev1.ResourceSlice, string, error) {
		l, err := kc.ResourceV1().ResourceSlices().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

// listTaintRules lists the rules with which admins taint devices, none where
// resource.k8s.io/v1 does not have them yet (before Kubernetes 1.37).
func listTaintRules(ctx context.Context, kc kubernetes.Interface, max int) ([]resourcev1.DeviceTaintRule, bool, error) {
	rules, more, err := ListAll(ctx, max, func(o metav1.ListOptions) ([]resourcev1.DeviceTaintRule, string, error) {
		l, err := kc.ResourceV1().DeviceTaintRules().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
	if apierrors.IsNotFound(err) {
		return nil, false, nil
	}
	return rules, more, err
}

// ListDRA lists up to max objects of each DRA kind. With a namespace it lists
// only the claims and templates there. It returns nil when the cluster does
// not serve resource.k8s.io/v1. Without withRules it leaves the
// DeviceTaintRules out.
func ListDRA(ctx context.Context, kc kubernetes.Interface, ns string, max int, withRules bool) (*DRA, bool, error) {
	r := kc.ResourceV1()
	d := &DRA{}
	var more [5]bool
	var err error
	d.Claims, more[0], err = listClaims(ctx, kc, ns, max)
	if apierrors.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("list resourceclaims: %w", err)
	}
	d.Templates, more[1], err = ListAll(ctx, max, func(o metav1.ListOptions) ([]resourcev1.ResourceClaimTemplate, string, error) {
		l, err := r.ResourceClaimTemplates(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("list resourceclaimtemplates: %w", err)
	}
	if ns == "" {
		d.Slices, more[2], err = listSlices(ctx, kc, max)
		if err != nil {
			return nil, false, fmt.Errorf("list resourceslices: %w", err)
		}
		d.Classes, more[3], err = ListAll(ctx, max, func(o metav1.ListOptions) ([]resourcev1.DeviceClass, string, error) {
			l, err := r.DeviceClasses().List(ctx, o)
			if err != nil {
				return nil, "", err
			}
			return l.Items, l.Continue, nil
		})
		if err != nil {
			return nil, false, fmt.Errorf("list deviceclasses: %w", err)
		}
		if withRules {
			d.Rules, more[4], d.RulesErr = listTaintRules(ctx, kc, max)
		}
	}
	return d, more[0] || more[1] || more[2] || more[3] || more[4], nil
}

// draDevice is a GPU device a ResourceSlice publishes.
type draDevice struct {
	node, resource, model string
	shared                bool
	blocked               bool // tainted, so that new pods do not get it
}

type draKey struct{ driver, pool, device string }

// eachDevice calls fn for the devices of all drivers. A pool may be in the
// middle of an update: only its newest slices count.
func (d *DRA) eachDevice(fn func(s *resourcev1.ResourceSlice, dev *resourcev1.Device)) {
	latest := map[[2]string]int64{}
	for _, s := range d.Slices {
		k := [2]string{s.Spec.Driver, s.Spec.Pool.Name}
		latest[k] = max(latest[k], s.Spec.Pool.Generation)
	}
	for i := range d.Slices {
		s := &d.Slices[i]
		if s.Spec.Pool.Generation < latest[[2]string{s.Spec.Driver, s.Spec.Pool.Name}] {
			continue
		}
		for j := range s.Spec.Devices {
			fn(s, &s.Spec.Devices[j])
		}
	}
}

// draNode is the node of a device, "" for one reached from several nodes.
func draNode(s *resourcev1.ResourceSlice, dev *resourcev1.Device) string {
	switch {
	case dev.NodeName != nil:
		return *dev.NodeName
	case s.Spec.NodeName != nil:
		return *s.Spec.NodeName
	}
	return ""
}

// draIndex finds the GPU devices of the slices and how classes map to drivers.
type draIndex struct {
	devices  map[draKey]draDevice
	classes  map[string]string // device class to the driver its selectors require
	claims   map[[2]string]*resourcev1.ResourceClaim
	template map[[2]string]*resourcev1.ResourceClaimTemplate
}

// driverOf matches a CEL selector that requires one driver.
var driverOf = regexp.MustCompile(`device\.driver\s*==\s*["']([^"']+)["']`)

func newDRAIndex(d *DRA) *draIndex {
	x := &draIndex{devices: map[draKey]draDevice{}, classes: map[string]string{},
		claims: map[[2]string]*resourcev1.ResourceClaim{}, template: map[[2]string]*resourcev1.ResourceClaimTemplate{}}
	if d == nil {
		return x
	}
	d.eachDevice(func(s *resourcev1.ResourceSlice, dev *resourcev1.Device) {
		if !draGPUDrivers[s.Spec.Driver] {
			return
		}
		k := draKey{s.Spec.Driver, s.Spec.Pool.Name, dev.Name}
		x.devices[k] = draDevice{
			node:     draNode(s, dev),
			resource: draResource(s.Spec.Driver, *dev),
			model:    cmp.Or(draAttr(s.Spec.Driver, *dev, "productName"), draAttr(s.Spec.Driver, *dev, "model")),
			shared:   len(dev.ConsumesCounters) > 0,
			blocked:  slices.ContainsFunc(d.taints(k, dev, time.Now()), DeviceTaint.blocks),
		}
	})
	for _, c := range d.Classes {
		for _, sel := range c.Spec.Selectors {
			if sel.CEL != nil {
				if m := driverOf.FindStringSubmatch(sel.CEL.Expression); m != nil {
					x.classes[c.Name] = m[1]
				}
			}
		}
	}
	for i := range d.Claims {
		c := &d.Claims[i]
		x.claims[[2]string{c.Namespace, c.Name}] = c
	}
	for i := range d.Templates {
		t := &d.Templates[i]
		x.template[[2]string{t.Namespace, t.Name}] = t
	}
	return x
}

// wholeGPU are the device types of a whole card: NVIDIA's and Intel's
// "gpu", AMD's "amdgpu".
var wholeGPU = map[string]bool{"": true, "gpu": true, "amdgpu": true}

// draResource names the resource of a device: its driver, and its type with
// its profile (NVIDIA's MIG "profile", AMD's "partitionProfile") unless it is
// a whole GPU, so that partitions of different sizes are never added up.
func draResource(driver string, dev resourcev1.Device) string {
	typ := draAttr(driver, dev, "type")
	if wholeGPU[typ] {
		return driver
	}
	if p := cmp.Or(draAttr(driver, dev, "profile"), draAttr(driver, dev, "partitionProfile")); p != "" {
		return driver + "/" + typ + "-" + p
	}
	return driver + "/" + typ
}

// draAttr returns a string attribute, named with or without the driver's domain.
func draAttr(driver string, dev resourcev1.Device, name string) string {
	for _, k := range []resourcev1.QualifiedName{resourcev1.QualifiedName(name), resourcev1.QualifiedName(driver + "/" + name)} {
		if a, ok := dev.Attributes[k]; ok && a.StringValue != nil {
			return *a.StringValue
		}
	}
	return ""
}

// draOffer is what a node offers of one DRA resource, and how much of it is allocated.
type draOffer struct {
	count, requested int64
	unavailable      int64 // tainted and not allocated
	shared           bool
	model            string
}

// offered sums the GPU devices by node ("" for those reached from several
// nodes) and resource, with the devices allocated to claims, each once
// however many claims share it.
func (x *draIndex) offered() map[string]map[string]*draOffer {
	out := map[string]map[string]*draOffer{}
	get := func(dev draDevice) *draOffer {
		if out[dev.node] == nil {
			out[dev.node] = map[string]*draOffer{}
		}
		if out[dev.node][dev.resource] == nil {
			out[dev.node][dev.resource] = &draOffer{}
		}
		return out[dev.node][dev.resource]
	}
	for _, dev := range x.devices {
		o := get(dev)
		o.count++
		o.shared = o.shared || dev.shared
		o.model = cmp.Or(o.model, dev.model)
	}
	seen := map[draKey]bool{}
	for _, c := range x.claims {
		if c.Status.Allocation == nil {
			continue
		}
		for _, r := range c.Status.Allocation.Devices.Results {
			k := draKey{r.Driver, r.Pool, r.Device}
			dev, ok := x.devices[k]
			if !ok || seen[k] || (r.AdminAccess != nil && *r.AdminAccess) {
				continue
			}
			seen[k] = true
			get(dev).requested++
		}
	}
	for k, dev := range x.devices {
		if dev.blocked && !seen[k] {
			get(dev).unavailable++
		}
	}
	return out
}

// podRequests returns the GPUs a pod gets through its claims: the devices
// allocated, or before that what the claim (or its template) requests of a
// class that selects a GPU driver. A request for all matching devices counts 0.
func (x *draIndex) podRequests(p corev1.Pod) []GPUAmount {
	byName := map[string]int64{}
	for _, pc := range p.Spec.ResourceClaims {
		claim := x.podClaim(p, pc)
		if claim != nil && claim.Status.Allocation != nil {
			for _, r := range claim.Status.Allocation.Devices.Results {
				if !draGPUDrivers[r.Driver] || (r.AdminAccess != nil && *r.AdminAccess) {
					continue
				}
				name := r.Driver
				if dev, ok := x.devices[draKey{r.Driver, r.Pool, r.Device}]; ok {
					name = dev.resource
				}
				byName[name]++
			}
			continue
		}
		var spec *resourcev1.ResourceClaimSpec
		if claim != nil {
			spec = &claim.Spec
		} else if pc.ResourceClaimTemplateName != nil {
			if t := x.template[[2]string{p.Namespace, *pc.ResourceClaimTemplateName}]; t != nil {
				spec = &t.Spec.Spec
			}
		}
		if spec == nil {
			continue
		}
		for _, r := range spec.Devices.Requests {
			class, mode, count := "", resourcev1.DeviceAllocationModeExactCount, int64(1)
			switch {
			case r.Exactly != nil:
				class, mode, count = r.Exactly.DeviceClassName, r.Exactly.AllocationMode, r.Exactly.Count
			case len(r.FirstAvailable) > 0: // the first choice
				class, mode, count = r.FirstAvailable[0].DeviceClassName, r.FirstAvailable[0].AllocationMode, r.FirstAvailable[0].Count
			}
			driver := x.classes[class]
			if !draGPUDrivers[driver] {
				continue
			}
			switch {
			case mode == resourcev1.DeviceAllocationModeAll: // as many as there are
				count = 0
			case count < 1:
				count = 1
			}
			byName[driver] += count
		}
	}
	out := make([]GPUAmount, 0, len(byName))
	for n, v := range byName {
		out = append(out, GPUAmount{Name: n, Value: v, DRA: true})
	}
	return out
}

// podClaim finds the claim behind one of a pod's claim references.
func (x *draIndex) podClaim(p corev1.Pod, pc corev1.PodResourceClaim) *resourcev1.ResourceClaim {
	name := ""
	if pc.ResourceClaimName != nil {
		name = *pc.ResourceClaimName
	}
	for _, s := range p.Status.ResourceClaimStatuses { // the claim made from a template
		if s.Name == pc.Name && s.ResourceClaimName != nil {
			name = *s.ResourceClaimName
		}
	}
	if name == "" {
		return nil
	}
	return x.claims[[2]string{p.Namespace, name}]
}
