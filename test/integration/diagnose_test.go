//go:build integration

package integration

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const diagNS = "theseus-it-diagnose"

// TestDiagnose breaks pods in the ways people meet most and checks that the
// diagnosis names the cause, over every kind of connection and theseus-mcp.
func TestDiagnose(t *testing.T) {
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	_ = kc.CoreV1().Namespaces().Delete(ctx, diagNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, diagNS, metav1.GetOptions{})
		return err != nil
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, diagNS, metav1.DeleteOptions{})
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: diagNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	zero := int64(0)
	pod := func(name string, c corev1.Container, mod ...func(*corev1.PodSpec)) {
		t.Helper()
		spec := corev1.PodSpec{TerminationGracePeriodSeconds: &zero, Containers: []corev1.Container{c}}
		for _, m := range mod {
			m(&spec)
		}
		if _, err := kc.CoreV1().Pods(diagNS).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	sh := func(script string) corev1.Container {
		return corev1.Container{Name: "main", Image: busyboxImage, ImagePullPolicy: corev1.PullIfNotPresent, Command: []string{"sh", "-c", script}}
	}
	pod("bad-host", corev1.Container{Name: "main", Image: "theseus-it.invalid/app:1"})
	pod("crash", sh("echo starting; echo 'fatal: cannot open /etc/app.conf' >&2; exit 3"))
	oom := sh("tail /dev/zero")
	oom.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("16Mi")}
	pod("oom", oom)
	big := sh("sleep 3600")
	big.Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1000")}
	pod("too-big", big)
	cfg := sh("sleep 3600")
	cfg.EnvFrom = []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-env"}}}}
	pod("no-config", cfg)
	notReady := sh("sleep 3600")
	notReady.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(9999)}}, PeriodSeconds: 2}
	pod("not-ready", notReady)
	labels := map[string]string{"app": "web"}
	one := int32(1)
	if _, err := kc.AppsV1().Deployments(diagNS).Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{Replicas: &one, Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels},
			Spec:       corev1.PodSpec{TerminationGracePeriodSeconds: &zero, Containers: []corev1.Container{{Name: "web", Image: "theseus-it.invalid/web:1"}}}}}},
		metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	waitLong(t, ctx, "the pods to fail in their ways", func() bool {
		l, err := kc.CoreV1().Pods(diagNS).List(ctx, metav1.ListOptions{})
		if err != nil {
			return false
		}
		state := map[string]bool{}
		for _, p := range l.Items {
			for _, cs := range p.Status.ContainerStatuses {
				switch {
				case p.Name == "crash" || p.Name == "oom":
					state[p.Name] = cs.RestartCount >= 1 && cs.LastTerminationState.Terminated != nil
				case p.Name == "not-ready":
					state[p.Name] = cs.State.Running != nil
				case cs.State.Waiting != nil && cs.State.Waiting.Reason != "ContainerCreating":
					state[p.Name] = true
				}
			}
			if p.Name == "too-big" && p.Status.Phase == corev1.PodPending && len(p.Status.Conditions) > 0 {
				state[p.Name] = true
			}
		}
		return len(state) >= 6 && !slices.Contains(mapValues(state), false)
	})
	time.Sleep(8 * time.Second) // a few failed readiness probes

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

	cases := []struct {
		resource, name, code, evidence string
	}{
		{"pods", "bad-host", "image-registry-network", "theseus-it.invalid"},
		{"pods", "crash", "app-exited", "log: fatal: cannot open /etc/app.conf"},
		{"pods", "oom", "oom-killed", "memory limit: 16Mi"},
		{"pods", "too-big", "insufficient-resources", "requests cpu: 1k"},
		{"pods", "no-config", "config-missing", ""},
		{"pods", "not-ready", "readiness-failing", "Readiness probe failed"},
	}
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			for _, tc := range cases {
				d, err := b.Diagnose(ctx, service.ObjectRef{ConnID: conn.ID, Resource: tc.resource, Namespace: diagNS, Name: tc.name})
				if err != nil {
					t.Fatalf("%s: %v", tc.name, err)
				}
				fs := d.Pods[0].Findings
				i := slices.IndexFunc(fs, func(f service.Finding) bool { return f.Code == tc.code })
				if i < 0 {
					t.Errorf("%s: no %s in %+v", tc.name, tc.code, fs)
					continue
				}
				if ev := strings.Join(append(fs[i].Evidence, fs[i].Detail), "\n"); !strings.Contains(ev, tc.evidence) {
					t.Errorf("%s: evidence %q missing in %q", tc.name, tc.evidence, ev)
				}
			}
			d, err := b.Diagnose(ctx, service.ObjectRef{ConnID: conn.ID, Resource: "deployments.apps", Namespace: diagNS, Name: "web"})
			if err != nil || d.Total != 1 || d.Unhealthy != 1 || len(d.Pods) != 1 || d.Pods[0].Findings[0].Code != "image-registry-network" || d.Healthy {
				t.Errorf("deployment: %+v %v", d, err)
			}
		})
	}

	cs := mcpSession(t)
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-direct", "namespace": diagNS, "name": "crash"},
		"Diagnosis of Pod "+diagNS+"/crash", "The application exits with an error", "fatal: cannot open /etc/app.conf", "Theseus changed nothing")
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-kubectl", "resource": "deploy", "namespace": diagNS, "name": "web"},
		"1 of 1 pods unhealthy", "The node cannot reach the registry")
	mustErr(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-direct", "resource": "configmaps", "namespace": diagNS, "name": "x"}, "cannot be diagnosed")
}

func mapValues(m map[string]bool) []bool {
	out := make([]bool, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
