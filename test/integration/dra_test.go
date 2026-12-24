//go:build integration

package integration

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	draNS     = "theseus-it-dra"
	draDriver = "gpu.nvidia.com"
	draName   = "theseus-it-dra"
)

// TestDRAGPUs publishes four GPUs that do not exist in a ResourceSlice of the
// node, as NVIDIA's DRA driver would, and has the scheduler allocate one of
// them to a pod's claim: no driver runs, so the pod stays ContainerCreating,
// but it is scheduled and the claim allocated. Another pod asks for more than
// there are and waits. The driver taints one GPU and a rule another: they are
// not free.
func TestDRAGPUs(t *testing.T) {
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if _, err := kc.ResourceV1().DeviceClasses().List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		t.Skipf("the cluster does not serve resource.k8s.io/v1: %v", err)
	}
	nodes, err := kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	node := nodes.Items[0].Name
	cleanup := func(ctx context.Context) {
		_ = kc.CoreV1().Namespaces().Delete(ctx, draNS, metav1.DeleteOptions{})
		_ = kc.ResourceV1().ResourceSlices().Delete(ctx, draName, metav1.DeleteOptions{})
		_ = kc.ResourceV1().DeviceClasses().Delete(ctx, draName, metav1.DeleteOptions{})
		_ = kc.ResourceV1().DeviceTaintRules().Delete(ctx, draName, metav1.DeleteOptions{})
	}
	t.Cleanup(func() { // and wait, so that the claims do not show in the tests that follow
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cleanup(ctx)
		for ctx.Err() == nil {
			if _, err := kc.CoreV1().Namespaces().Get(ctx, draNS, metav1.GetOptions{}); err != nil {
				return
			}
			time.Sleep(time.Second)
		}
		t.Errorf("namespace %s was not deleted in 2 minutes", draNS)
	})
	cleanup(ctx)
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, draNS, metav1.GetOptions{})
		return err != nil
	})

	str := func(s string) *string { return &s }
	gpu := func(name, uuid string) resourcev1.Device {
		return resourcev1.Device{Name: name, Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
			"type": {StringValue: str("gpu")}, "productName": {StringValue: str("Fake-DRA-GPU")}, "uuid": {StringValue: str(uuid)},
		}}
	}
	failed := gpu("gpu-2", "GPU-it-2")
	failed.Taints = []resourcev1.DeviceTaint{{Key: "gpu.nvidia.com/xid", Value: "79", Effect: resourcev1.DeviceTaintEffectNoSchedule}}
	// an admin takes another one out of use, where the cluster has the rules (Kubernetes 1.37)
	rules := true
	if _, err := kc.ResourceV1().DeviceTaintRules().Create(ctx, &resourcev1.DeviceTaintRule{ObjectMeta: metav1.ObjectMeta{Name: draName},
		Spec: resourcev1.DeviceTaintRuleSpec{DeviceSelector: &resourcev1.DeviceTaintSelector{Driver: str(draDriver), Device: str("gpu-3")},
			Taint: resourcev1.DeviceTaint{Key: "maintenance", Effect: resourcev1.DeviceTaintEffectNoExecute}},
	}, metav1.CreateOptions{}); apierrors.IsNotFound(err) {
		rules = false
	} else if err != nil {
		t.Fatal(err)
	}
	want := service.GPUTotal{Name: draDriver, Allocatable: 4, Requested: 1, Free: 1, Unavailable: 2, DRA: true}
	if !rules {
		want.Free, want.Unavailable = 2, 1
	}
	if _, err := kc.ResourceV1().DeviceClasses().Create(ctx, &resourcev1.DeviceClass{ObjectMeta: metav1.ObjectMeta{Name: draName},
		Spec: resourcev1.DeviceClassSpec{Selectors: []resourcev1.DeviceSelector{{CEL: &resourcev1.CELDeviceSelector{Expression: `device.driver == "` + draDriver + `"`}}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.ResourceV1().ResourceSlices().Create(ctx, &resourcev1.ResourceSlice{ObjectMeta: metav1.ObjectMeta{Name: draName},
		Spec: resourcev1.ResourceSliceSpec{Driver: draDriver, NodeName: &node, Pool: resourcev1.ResourcePool{Name: node, ResourceSliceCount: 1},
			Devices: []resourcev1.Device{failed, gpu("gpu-0", "GPU-it-0"), gpu("gpu-1", "GPU-it-1"), gpu("gpu-3", "GPU-it-3")}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: draNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, count := range map[string]int64{"one": 1, "five": 5} {
		tmpl := &resourcev1.ResourceClaimTemplate{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: resourcev1.ResourceClaimTemplateSpec{Spec: resourcev1.ResourceClaimSpec{
			Devices: resourcev1.DeviceClaim{Requests: []resourcev1.DeviceRequest{{Name: "gpu", Exactly: &resourcev1.ExactDeviceRequest{DeviceClassName: draName, Count: count}}}},
		}}}
		if _, err := kc.ResourceV1().ResourceClaimTemplates(draNS).Create(ctx, tmpl, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			ResourceClaims:                []corev1.PodResourceClaim{{Name: "gpu", ResourceClaimTemplateName: str(name)}},
			Containers: []corev1.Container{{Name: "main", Image: shellImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sh", "-c", "read x"}, Stdin: true,
				Resources: corev1.ResourceRequirements{Claims: []corev1.ResourceClaim{{Name: "gpu"}}}}},
		}}
		if _, err := kc.CoreV1().Pods(draNS).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	var claim string
	waitUntil(t, "one to be scheduled and five to be refused", func() bool {
		one, err1 := kc.CoreV1().Pods(draNS).Get(ctx, "one", metav1.GetOptions{})
		five, err2 := kc.CoreV1().Pods(draNS).Get(ctx, "five", metav1.GetOptions{})
		if err1 != nil || err2 != nil || one.Spec.NodeName == "" || len(one.Status.ResourceClaimStatuses) == 0 || len(five.Status.Conditions) == 0 {
			return false
		}
		claim = *one.Status.ResourceClaimStatuses[0].ResourceClaimName
		return true
	})

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			v, err := b.GPUs(ctx, conn.ID)
			if err != nil || len(v.Errors) != 0 {
				t.Fatalf("GPUs: %+v %v", v, err)
			}
			var total *service.GPUTotal
			for i := range v.Resources {
				if v.Resources[i].Name == draDriver {
					total = &v.Resources[i]
				}
			}
			if total == nil || *total != want {
				t.Fatalf("totals: %+v, want %+v", v.Resources, want)
			}
			if v.TaintedTotal != int(want.Unavailable) || v.Tainted[0].Device != "gpu-2" || !v.Tainted[0].Blocked || v.Tainted[0].Allocated || v.Tainted[0].Taints[0].Age == "" {
				t.Errorf("tainted: %+v", v.Tainted)
			}
			if rules && (v.Tainted[1].Device != "gpu-3" || v.Tainted[1].Taints[0].Rule != draName) {
				t.Errorf("tainted by the rule: %+v", v.Tainted)
			}
			h, err := b.Health(ctx, conn.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			devices := 0
			for _, c := range h.Checks {
				if c.Kind == "Devices" && c.Total == 4 && c.Note == "" {
					devices = c.Found
				}
			}
			if devices != int(want.Unavailable) {
				t.Errorf("health: %+v", h.Checks)
			}
			d, err := b.Diagnose(ctx, service.ObjectRef{ConnID: conn.ID, Resource: "pods", Namespace: draNS, Name: "five"})
			if err != nil || len(d.Pods) != 1 || d.Pods[0].Findings[0].Code != "devices-unavailable" || !strings.Contains(strings.Join(d.Pods[0].Findings[0].Evidence, " "), "gpu-2 on "+node) {
				t.Errorf("diagnosis: %+v %v", d, err)
			}
			found := false
			for _, n := range v.Nodes {
				for _, r := range n.Resources {
					if n.Name == node && r.Name == draDriver && r.DRA && r.Requested == 1 && n.Model == "Fake-DRA-GPU" {
						found = true
					}
				}
			}
			if !found {
				t.Errorf("nodes: %+v", v.Nodes)
			}
			held, waiting := false, false
			for _, p := range v.Pods {
				held = held || p.Namespace == draNS && p.Name == "one" && len(p.Requests) == 1 && p.Requests[0].Value == 1 && p.Requests[0].DRA
			}
			for _, p := range v.Waiting {
				waiting = waiting || p.Namespace == draNS && p.Name == "five" && len(p.Requests) == 1 && p.Requests[0].Value == 5 && p.Reason == "Unschedulable"
			}
			if !held || !waiting {
				t.Errorf("pods %+v, waiting %+v", v.Pods, v.Waiting)
			}
			if ov, err := b.Overview(ctx, conn.ID, ""); err != nil || !slices.Contains(ov.GPUs, want) {
				t.Errorf("overview: %+v %v", ov.GPUs, err)
			}

			// related objects: the node's slices, the pod's claim and the claim's pod
			related := func(resource, ns, name, title, want string) {
				t.Helper()
				groups, err := b.Related(ctx, service.ObjectRef{ConnID: conn.ID, Resource: resource, Namespace: ns, Name: name})
				if err != nil {
					t.Fatalf("related of %s %s: %v", resource, name, err)
				}
				for _, g := range groups {
					if g.Title == title {
						for _, r := range g.Table.Rows {
							if r.Name == want {
								return
							}
						}
					}
				}
				t.Errorf("related of %s %s: no %s %s in %+v", resource, name, title, want, groups)
			}
			related("nodes", "", node, "Resource Slices", draName)
			related("pods", draNS, "one", "Resource Claims", claim)
			related("resourceclaims.resource.k8s.io", draNS, claim, "Pods", "one")
			related("resourceclaimtemplates.resource.k8s.io", draNS, "five", "Pods", "five")
		})
	}

	cs := mcpSession(t)
	for _, conn := range []string{"kind-direct", "kind-ssh", "kind-kubectl"} {
		t.Run("mcp "+conn, func(t *testing.T) {
			out := mustOK(t, cs, "theseus_gpus", map[string]any{"connection": conn}, draDriver+" (DRA)", "Fake-DRA-GPU")
			if !strings.Contains(out, draDriver+" (DRA)=5") {
				t.Errorf("the waiting pod's request:\n%s", out)
			}
			if !strings.Contains(out, "gpu.nvidia.com/xid=79:NoSchedule") || rules != strings.Contains(out, "maintenance:NoExecute by rule "+draName) {
				t.Errorf("the taints:\n%s", out)
			}
		})
	}
}
