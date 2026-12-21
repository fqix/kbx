package kube

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ListAll pages through a list, up to max objects; more reports that it
// stopped there.
func ListAll[T any](ctx context.Context, max int, list func(metav1.ListOptions) ([]T, string, error)) (items []T, more bool, err error) {
	opts := metav1.ListOptions{Limit: 500}
	for {
		page, cont, err := list(opts)
		if err != nil {
			return items, false, err
		}
		items = append(items, page...)
		if cont == "" {
			return items, false, nil
		}
		if len(items) >= max {
			return items, true, nil
		}
		if err := ctx.Err(); err != nil {
			return items, false, err
		}
		opts.Continue = cont
	}
}

// ListNodes lists up to max nodes; see ListAll.
func ListNodes(ctx context.Context, kc kubernetes.Interface, max int) ([]corev1.Node, bool, error) {
	return ListAll(ctx, max, func(o metav1.ListOptions) ([]corev1.Node, string, error) {
		l, err := kc.CoreV1().Nodes().List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

// ListPods lists up to max pods of a namespace, or of all with ""; see ListAll.
func ListPods(ctx context.Context, kc kubernetes.Interface, ns string, max int) ([]corev1.Pod, bool, error) {
	return ListAll(ctx, max, func(o metav1.ListOptions) ([]corev1.Pod, string, error) {
		l, err := kc.CoreV1().Pods(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
}

// PodResources returns a pod's effective requests and limits as the scheduler
// sees them: the sum over app containers and restartable init (sidecar)
// containers, at least the largest other init container, plus the overhead.
func PodResources(p corev1.Pod) (req, lim corev1.ResourceList) {
	req, lim = corev1.ResourceList{}, corev1.ResourceList{}
	add := func(dst, src corev1.ResourceList) {
		for k, v := range src {
			q := dst[k]
			q.Add(v)
			dst[k] = q
		}
	}
	for _, c := range p.Spec.Containers {
		add(req, c.Resources.Requests)
		add(lim, c.Resources.Limits)
	}
	sidecarReq, sidecarLim := corev1.ResourceList{}, corev1.ResourceList{}
	initReq, initLim := corev1.ResourceList{}, corev1.ResourceList{}
	for _, c := range p.Spec.InitContainers {
		if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			add(sidecarReq, c.Resources.Requests)
			add(sidecarLim, c.Resources.Limits)
			continue
		}
		// an init container runs alongside the sidecars started before it
		maxInto(initReq, c.Resources.Requests, sidecarReq)
		maxInto(initLim, c.Resources.Limits, sidecarLim)
	}
	add(req, sidecarReq)
	add(lim, sidecarLim)
	maxList(req, initReq)
	maxList(lim, initLim)
	add(req, p.Spec.Overhead)
	if len(lim) > 0 {
		add(lim, p.Spec.Overhead)
	}
	return req, lim
}

// maxInto raises dst to c plus base where that is larger.
func maxInto(dst, c, base corev1.ResourceList) {
	for k, v := range c {
		sum := v
		if b, ok := base[k]; ok {
			sum.Add(b)
		}
		if cur, ok := dst[k]; !ok || sum.Cmp(cur) > 0 {
			dst[k] = sum
		}
	}
}

// maxList raises dst to src where that is larger.
func maxList(dst, src corev1.ResourceList) {
	for k, v := range src {
		if cur, ok := dst[k]; !ok || v.Cmp(cur) > 0 {
			dst[k] = v
		}
	}
}

// PodStatus is a pod's phase, or Unknown.
func PodStatus(p corev1.Pod) string {
	switch p.Status.Phase {
	case corev1.PodRunning, corev1.PodPending, corev1.PodSucceeded, corev1.PodFailed:
		return string(p.Status.Phase)
	default:
		return "Unknown"
	}
}
