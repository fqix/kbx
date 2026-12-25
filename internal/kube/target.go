package kube

import (
	"fmt"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// ServicePortOf returns the port of a Service that connections can be
// forwarded to: it must exist, and the Service must select pods.
func ServicePortOf(svc *corev1.Service, port int) (*corev1.ServicePort, error) {
	var sp *corev1.ServicePort
	for i := range svc.Spec.Ports {
		if int(svc.Spec.Ports[i].Port) == port {
			sp = &svc.Spec.Ports[i]
		}
	}
	if sp == nil {
		return nil, fmt.Errorf("service %s has no port %d", svc.Name, port)
	}
	if len(svc.Spec.Selector) == 0 {
		return nil, fmt.Errorf("service %s has no selector, so it has no pods to forward to", svc.Name)
	}
	return sp, nil
}

// ServicePod picks the pod for a connection to a Service among those that it
// selects, and the pod's port. Counting turn up spreads connections over the
// pods, unless the Service wants a client to stay with one.
func ServicePod(svc *corev1.Service, sp *corev1.ServicePort, pods []corev1.Pod, turn int) (*corev1.Pod, int, error) {
	if svc.Spec.SessionAffinity == corev1.ServiceAffinityClientIP {
		turn = 0
	}
	// as in the cluster, a pod without the named port gets no connections
	with := slices.DeleteFunc(slices.Clone(pods), func(p corev1.Pod) bool {
		_, err := targetPort(sp, &p)
		return err != nil
	})
	if p := PickPod(with, turn); p != nil {
		port, err := targetPort(sp, p)
		return p, port, err
	}
	p := PickPod(pods, turn)
	if p == nil {
		return nil, 0, fmt.Errorf("service %s has no running pods", svc.Name)
	}
	_, err := targetPort(sp, p)
	return nil, 0, err
}

// PickPod picks one of the ready pods by turn, or of the running ones when
// none is ready; nil means that none runs.
func PickPod(pods []corev1.Pod, turn int) *corev1.Pod {
	var ready, running []*corev1.Pod
	for i := range pods {
		p := &pods[i]
		if p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil {
			continue
		}
		running = append(running, p)
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				ready = append(ready, p)
			}
		}
	}
	if len(ready) == 0 {
		ready = running
	}
	if len(ready) == 0 {
		return nil
	}
	return ready[turn%len(ready)]
}

// targetPort resolves a Service port's targetPort (a number, a container port
// name, or unset for the same number) on a pod.
func targetPort(sp *corev1.ServicePort, p *corev1.Pod) (int, error) {
	switch {
	case sp.TargetPort.Type == intstr.Int && sp.TargetPort.IntVal == 0:
		return int(sp.Port), nil
	case sp.TargetPort.Type == intstr.Int:
		return int(sp.TargetPort.IntVal), nil
	}
	for _, c := range p.Spec.Containers {
		for _, cp := range c.Ports {
			if cp.Name == sp.TargetPort.StrVal {
				return int(cp.ContainerPort), nil
			}
		}
	}
	return 0, fmt.Errorf("pod %s has no container port named %q", p.Name, sp.TargetPort.StrVal)
}
