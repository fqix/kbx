//go:build integration

package integration

import (
	"bytes"
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	gpuNS    = "theseus-it-gpu"
	testGPU  = "nvidia.com/gpu"
	testMIG  = "nvidia.com/mig-1g.5gb"
	fakeGPUs = `{"metadata":{"labels":{"nvidia.com/gpu.product":"Fake-GPU-SHARED","nvidia.com/gpu.count":"2"}}}`
	realNode = `{"metadata":{"labels":{"nvidia.com/gpu.product":null,"nvidia.com/gpu.count":null}}}`
)

// TestGPUs gives a node GPUs that do not exist (an extended resource needs no
// device plugin to be scheduled) and checks what each kind of connection sees
// of them.
func TestGPUs(t *testing.T) {
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	nodes, err := kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	node := nodes.Items[0]
	if _, ok := node.Status.Capacity[testGPU]; ok {
		t.Skip("the node has GPUs already")
	}
	patch := func(ctx context.Context, meta, status string) {
		t.Helper()
		if _, err := kc.CoreV1().Nodes().Patch(ctx, node.Name, types.MergePatchType, []byte(meta), metav1.PatchOptions{}); err != nil {
			t.Error(err)
		}
		if _, err := kc.CoreV1().Nodes().Patch(ctx, node.Name, types.MergePatchType, []byte(status), metav1.PatchOptions{}, "status"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, gpuNS, metav1.DeleteOptions{})
		none := `{"nvidia.com/gpu":null,"nvidia.com/mig-1g.5gb":null}`
		patch(ctx, realNode, `{"status":{"capacity":`+none+`,"allocatable":`+none+`}}`)
	})
	some := `{"nvidia.com/gpu":"8","nvidia.com/mig-1g.5gb":"7"}`
	patch(ctx, fakeGPUs, `{"status":{"capacity":`+some+`,"allocatable":`+some+`}}`)
	if t.Failed() {
		return
	}

	_ = kc.CoreV1().Namespaces().Delete(ctx, gpuNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, gpuNS, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: gpuNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]corev1.ResourceList{
		"holder":  {testGPU: resource.MustParse("3"), testMIG: resource.MustParse("2")},
		"waiting": {testGPU: resource.MustParse("100")},
	} {
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{Name: "main", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true,
				Command: []string{"sh", "-c", "read x"}, Resources: corev1.ResourceRequirements{Limits: req}}},
		}}
		if _, err := kc.CoreV1().Pods(gpuNS).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "holder to run and waiting to be refused", func() bool {
		h, err1 := kc.CoreV1().Pods(gpuNS).Get(ctx, "holder", metav1.GetOptions{})
		w, err2 := kc.CoreV1().Pods(gpuNS).Get(ctx, "waiting", metav1.GetOptions{})
		return err1 == nil && err2 == nil && h.Status.Phase == corev1.PodRunning && len(w.Status.Conditions) > 0
	})

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil); err != nil {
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
	totals := []service.GPUTotal{
		{Name: testGPU, Allocatable: 8, Requested: 3, Free: 5, Shared: true},
		{Name: testMIG, Allocatable: 7, Requested: 2, Free: 5},
	}
	same := func(got []service.GPUTotal) bool { return len(got) == 2 && got[0] == totals[0] && got[1] == totals[1] }
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			v, err := b.GPUs(ctx, conn.ID)
			if err != nil || len(v.Errors) != 0 || !same(v.Resources) {
				t.Fatalf("GPUs: %+v %v", v, err)
			}
			if len(v.Nodes) != 1 || v.Nodes[0].Name != node.Name || v.Nodes[0].Model != "Fake-GPU" || !v.Nodes[0].Ready || v.Nodes[0].Resources[0].Physical != 2 {
				t.Errorf("nodes: %+v", v.Nodes)
			}
			if len(v.Pods) != 1 || v.Pods[0].Name != "holder" || v.Pods[0].Node != node.Name || len(v.Pods[0].Requests) != 2 {
				t.Errorf("pods: %+v", v.Pods)
			}
			if len(v.Waiting) != 1 || v.Waiting[0].Name != "waiting" || v.Waiting[0].Reason != "Unschedulable" || v.Waiting[0].Message == "" {
				t.Errorf("waiting: %+v", v.Waiting)
			}
			if n, err := b.NodeGPUs(ctx, conn.ID); err != nil || len(n) != 1 || n[0].Resources[0].Requested != 3 {
				t.Errorf("node GPUs: %+v %v", n, err)
			}
			if ov, err := b.Overview(ctx, conn.ID, ""); err != nil || !same(ov.GPUs) {
				t.Errorf("overview: %+v %v", ov.GPUs, err)
			}
			// one namespace has what it requests, but no totals
			if ov, err := b.Overview(ctx, conn.ID, gpuNS); err != nil || len(ov.GPUs) != 2 || ov.GPUs[0].Requested != 3 || ov.GPUs[0].Allocatable != 0 {
				t.Errorf("overview of the namespace: %+v %v", ov.GPUs, err)
			}
			if ov, err := b.Overview(ctx, conn.ID, "kube-system"); err != nil || len(ov.GPUs) != 0 {
				t.Errorf("overview of a namespace without GPUs: %+v %v", ov.GPUs, err)
			}
		})
	}
}
