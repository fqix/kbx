package intercept

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/relay"
)

// ErrNotReady says that a relay's pod does not run.
var ErrNotReady = errors.New("the relay does not run")

// Ready waits for a Service's relay and returns its pod. It returns ErrEnded
// when the relay is removed meanwhile. progress may be nil.
func Ready(ctx context.Context, kc kubernetes.Interface, namespace, service string, progress func(string)) (*corev1.Pod, error) {
	last := ""
	for {
		sa, err := account(ctx, kc, namespace, service)
		if err != nil {
			return nil, err
		}
		if sa == nil || sa.DeletionTimestamp != nil || sa.Annotations[endingAnnotation] != "" {
			return nil, ErrEnded
		}
		pods, err := kc.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(relay.Selector(service)).String()})
		if err != nil {
			return nil, err
		}
		state := "waiting for the relay's pod"
		for i := range pods.Items {
			p := &pods.Items[i]
			if p.DeletionTimestamp != nil {
				continue
			}
			if slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool {
				return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue
			}) {
				return p, nil
			}
			var fatal error
			if state, fatal = PodState(p); fatal != nil {
				return nil, fatal
			}
		}
		if len(pods.Items) == 0 {
			// quotas and admission rules can refuse the pod
			d, err := kc.AppsV1().Deployments(namespace).Get(ctx, relayName(service), metav1.GetOptions{})
			if err != nil && !apierrors.IsNotFound(err) {
				return nil, err
			}
			for _, c := range d.Status.Conditions {
				if err == nil && c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue {
					return nil, fmt.Errorf("%w: the cluster refuses its pod: %s", ErrNotReady, c.Message)
				}
			}
		}
		if progress != nil && state != last {
			progress(state)
			last = state
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (%s): %w", ErrNotReady, state, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// PodState describes a pod of a relay that is not ready, and returns an error if waiting will not help.
func PodState(p *corev1.Pod) (string, error) {
	for _, c := range p.Status.ContainerStatuses {
		if w := c.State.Waiting; w != nil && w.Reason != "" {
			if strings.Contains(w.Reason, "ErrImage") || strings.Contains(w.Reason, "ImagePull") || w.Reason == "InvalidImageName" {
				return "", fmt.Errorf("%w: its image %s cannot be pulled (%s: %s)", ErrNotReady, c.Image, w.Reason, w.Message)
			}
			return "the relay is " + w.Reason, nil
		}
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Message != "" {
			return "the relay's pod waits for a node: " + c.Message, nil
		}
	}
	return "the relay's pod is " + string(p.Status.Phase), nil
}

// TunnelPort is the port of a relay's pod that Theseus connects to.
func TunnelPort(p *corev1.Pod) (int, error) {
	if n := namedPort(p, tunnelPort, false); n != 0 {
		return n, nil
	}
	return 0, errors.New("the relay's pod has no port for Theseus")
}
