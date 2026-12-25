package kube

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestServicePod(t *testing.T) {
	pod := func(name string, phase corev1.PodPhase, ready corev1.ConditionStatus, http int32) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: http}}}}},
			Status: corev1.PodStatus{Phase: phase, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}}}
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "web"},
		Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}, {Port: 81, TargetPort: intstr.FromInt32(8081)}, {Port: 82}, {Port: 83, TargetPort: intstr.FromString("grpc")}}}}
	deleted := pod("deleted", corev1.PodRunning, corev1.ConditionTrue, 1)
	deleted.DeletionTimestamp = &metav1.Time{}
	starting := pod("starting", corev1.PodRunning, corev1.ConditionFalse, 1)
	other := pod("a-other", corev1.PodRunning, corev1.ConditionTrue, 7070)
	other.Spec.Containers[0].Ports[0].Name = "metrics"
	pods := []corev1.Pod{pod("pending", corev1.PodPending, corev1.ConditionFalse, 1), deleted, starting,
		pod("a", corev1.PodRunning, corev1.ConditionTrue, 8080), pod("b", corev1.PodRunning, corev1.ConditionTrue, 9090)}

	for _, c := range []struct {
		port, turn int
		pods       []corev1.Pod
		pod        string
		target     int
		err        string
	}{
		{port: 80, turn: 0, pods: pods, pod: "a", target: 8080},
		{port: 80, turn: 1, pods: pods, pod: "b", target: 9090}, // the named port is that pod's
		{port: 80, turn: 2, pods: pods, pod: "a", target: 8080},
		{port: 80, turn: 0, pods: append([]corev1.Pod{other}, pods...), pod: "a", target: 8080}, // the first has no such port
		{port: 80, turn: 1, pods: append([]corev1.Pod{other}, pods...), pod: "b", target: 9090},
		{port: 81, pods: pods, pod: "a", target: 8081},
		{port: 82, pods: pods, pod: "a", target: 82},
		{port: 82, turn: 5, pods: pods[:3], pod: "starting", target: 82}, // none is ready
		{port: 82, pods: pods[:2], err: "service web has no running pods"},
		{port: 83, pods: pods, err: `pod a has no container port named "grpc"`},
		{port: 84, pods: pods, err: "service web has no port 84"},
	} {
		sp, err := ServicePortOf(svc, c.port)
		var p *corev1.Pod
		var target int
		if err == nil {
			p, target, err = ServicePod(svc, sp, c.pods, c.turn)
		}
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%d: %v, want %q", c.port, err, c.err)
			}
			continue
		}
		if err != nil || p.Name != c.pod || target != c.target {
			t.Errorf("%d turn %d: %v:%d %v, want %s:%d", c.port, c.turn, p, target, err, c.pod, c.target)
		}
	}

	svc.Spec.SessionAffinity = corev1.ServiceAffinityClientIP
	if p, _, err := ServicePod(svc, &svc.Spec.Ports[0], pods, 1); err != nil || p.Name != "a" {
		t.Errorf("with session affinity: %v %v", p, err)
	}

	svc.Spec.Selector = nil
	if _, err := ServicePortOf(svc, 80); err == nil || !strings.Contains(err.Error(), "no selector") {
		t.Errorf("no selector: %v", err)
	}
}
