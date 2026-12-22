package kube

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

const (
	healthMaxItems    = 20000 // read per kind
	healthRestarts    = 5     // of a container, worth a look when the last was within a day
	healthEventWindow = time.Hour
)

// HealthCheck is one part of a health check: what was looked at and what is
// wrong with it.
type HealthCheck struct {
	Kind     string // Nodes, Pods, ...
	Total    int
	Problems []HealthProblem
	Note     string // why the check is incomplete or was left out
}

// HealthProblem is an object that is not healthy.
type HealthProblem struct {
	Namespace, Name, Reason, Detail string
	Count                           int // of events; 0 elsewhere
}

// Health looks for what is wrong in the cluster, or in one namespace: nodes,
// pods, workloads, claims and the Warning events of the last hour. It only
// lists; Diagnose explains one of the objects. mayRead limits the types read;
// nil allows all.
func Health(ctx context.Context, kc kubernetes.Interface, ns string, mayRead func(group, resource string, namespaced bool) bool, now time.Time) []HealthCheck {
	type check struct {
		kind, group, resource string
		namespaced            bool
		run                   func() (total int, ps []HealthProblem, more bool, err error)
	}
	checks := []check{
		{"Pods", "", "pods", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListPods(ctx, kc, ns, healthMaxItems)
			var ps []HealthProblem
			for i := range items {
				if reason, detail := podProblem(&items[i], now); reason != "" {
					ps = append(ps, HealthProblem{Namespace: items[i].Namespace, Name: items[i].Name, Reason: reason, Detail: detail})
				}
			}
			return len(items), ps, more, err
		}},
		{"Deployments", "apps", "deployments", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]appsv1.Deployment, string, error) {
				l, err := kc.AppsV1().Deployments(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			for _, d := range items {
				if reason, detail := deploymentProblem(d); reason != "" {
					ps = append(ps, HealthProblem{Namespace: d.Namespace, Name: d.Name, Reason: reason, Detail: detail})
				}
			}
			return len(items), ps, more, err
		}},
		{"StatefulSets", "apps", "statefulsets", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]appsv1.StatefulSet, string, error) {
				l, err := kc.AppsV1().StatefulSets(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			for _, s := range items {
				if want := replicasOr1(s.Spec.Replicas); s.Status.ReadyReplicas < want {
					ps = append(ps, HealthProblem{Namespace: s.Namespace, Name: s.Name, Reason: "NotReady", Detail: fmt.Sprintf("%d of %d replicas ready", s.Status.ReadyReplicas, want)})
				}
			}
			return len(items), ps, more, err
		}},
		{"DaemonSets", "apps", "daemonsets", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]appsv1.DaemonSet, string, error) {
				l, err := kc.AppsV1().DaemonSets(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			for _, d := range items {
				if d.Status.NumberReady < d.Status.DesiredNumberScheduled {
					ps = append(ps, HealthProblem{Namespace: d.Namespace, Name: d.Name, Reason: "NotReady", Detail: fmt.Sprintf("%d of %d nodes ready", d.Status.NumberReady, d.Status.DesiredNumberScheduled)})
				}
			}
			return len(items), ps, more, err
		}},
		{"Jobs", "batch", "jobs", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]batchv1.Job, string, error) {
				l, err := kc.BatchV1().Jobs(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			for i := range items {
				if f, failed := jobFailed(&items[i]); failed {
					ps = append(ps, HealthProblem{Namespace: items[i].Namespace, Name: items[i].Name, Reason: "Failed", Detail: f.Detail})
				}
			}
			return len(items), ps, more, err
		}},
		{"PersistentVolumeClaims", "", "persistentvolumeclaims", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
				l, err := kc.CoreV1().PersistentVolumeClaims(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			for _, c := range items {
				if c.Status.Phase != corev1.ClaimBound {
					ps = append(ps, HealthProblem{Namespace: c.Namespace, Name: c.Name, Reason: string(c.Status.Phase), Detail: "for " + duration.HumanDuration(now.Sub(c.CreationTimestamp.Time))})
				}
			}
			return len(items), ps, more, err
		}},
		{"Warning events", "", "events", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]corev1.Event, string, error) {
				o.FieldSelector = "type=" + corev1.EventTypeWarning
				l, err := kc.CoreV1().Events(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			ps := groupEvents(items, now)
			total := 0
			for _, p := range ps {
				total += p.Count
			}
			return total, ps, more, err
		}},
	}
	if ns == "" {
		checks = append([]check{{"Nodes", "", "nodes", false, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListNodes(ctx, kc, healthMaxItems)
			var ps []HealthProblem
			for _, n := range items {
				for _, p := range nodeProblems(n) {
					ps = append(ps, HealthProblem{Name: n.Name, Reason: p[0], Detail: p[1]})
				}
			}
			return len(items), ps, more, err
		}}}, checks...)
	}
	out := make([]HealthCheck, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		out[i].Kind = c.kind
		if mayRead != nil && !mayRead(c.group, c.resource, c.namespaced) {
			out[i].Note = "not allowed to read them"
			continue
		}
		wg.Go(func() {
			total, ps, more, err := c.run()
			out[i].Total, out[i].Problems = total, ps
			switch {
			case apierrors.IsForbidden(err):
				out[i].Note = "not allowed to read them"
			case err != nil:
				out[i].Note = err.Error()
			case more:
				out[i].Note = fmt.Sprintf("only the first %d were read", total)
			}
		})
	}
	wg.Wait()
	return out
}

func replicasOr1(n *int32) int32 {
	if n == nil {
		return 1
	}
	return *n
}

// podProblem returns why a pod needs a look: it is not healthy, or a container
// of it keeps restarting.
func podProblem(p *corev1.Pod, now time.Time) (reason, detail string) {
	if !podHealthy(p) {
		// a pod that has just been created or deleted is on its way
		since := p.CreationTimestamp.Time
		if p.DeletionTimestamp != nil {
			since = p.DeletionTimestamp.Time
		}
		if now.Sub(since) < time.Minute && podPhaseReason(p) != "CrashLoopBackOff" {
			return "", ""
		}
		reason = podPhaseReason(p)
		if reason == string(corev1.PodRunning) {
			reason = "NotReady"
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				return c.Reason, c.Message
			}
		}
		return reason, "for " + duration.HumanDuration(now.Sub(since))
	}
	for _, cs := range p.Status.ContainerStatuses {
		if t := cs.LastTerminationState.Terminated; t != nil && cs.RestartCount >= healthRestarts && now.Sub(t.FinishedAt.Time) < 24*time.Hour {
			return "Restarting", fmt.Sprintf("container %s restarted %d times, last %s ago (%s, exit code %d)", cs.Name, cs.RestartCount, duration.HumanDuration(now.Sub(t.FinishedAt.Time)), t.Reason, t.ExitCode)
		}
	}
	return "", ""
}

func deploymentProblem(d appsv1.Deployment) (reason, detail string) {
	want := replicasOr1(d.Spec.Replicas)
	ready := fmt.Sprintf("%d of %d replicas available", d.Status.AvailableReplicas, want)
	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse {
			return c.Reason, ready
		}
	}
	if d.Status.AvailableReplicas < want {
		return "NotAvailable", ready
	}
	return "", ""
}

func nodeProblems(n corev1.Node) [][2]string {
	var out [][2]string
	ready := false
	for _, c := range n.Status.Conditions {
		switch {
		case c.Type == corev1.NodeReady:
			ready = true
			if c.Status != corev1.ConditionTrue {
				out = append(out, [2]string{"NotReady", c.Message})
			}
		case c.Status == corev1.ConditionTrue: // the pressures, and what node-problem-detector finds
			out = append(out, [2]string{string(c.Type), c.Message})
		}
	}
	if !ready {
		out = append(out, [2]string{"NotReady", "the node reports no Ready condition"})
	}
	if n.Spec.Unschedulable {
		out = append(out, [2]string{"Cordoned", "takes no new pods"})
	}
	return out
}

// groupEvents joins the events of the last hour that tell the same about the
// same object, the most frequent first.
func groupEvents(evs []corev1.Event, now time.Time) []HealthProblem {
	groups := map[[4]string]*HealthProblem{}
	for _, e := range evs {
		last := lastSeen(e)
		if e.Series != nil && e.Series.LastObservedTime.After(last) {
			last = e.Series.LastObservedTime.Time
		}
		if now.Sub(last) > healthEventWindow {
			continue
		}
		o := e.InvolvedObject
		k := [4]string{o.Namespace, o.Kind, o.Name, e.Reason}
		g := groups[k]
		if g == nil {
			g = &HealthProblem{Namespace: o.Namespace, Name: strings.ToLower(o.Kind) + "/" + o.Name, Reason: e.Reason, Detail: e.Message}
			groups[k] = g
		}
		n := int(e.Count)
		if e.Series != nil {
			n = int(e.Series.Count)
		}
		g.Count += max(n, 1)
	}
	out := make([]HealthProblem, 0, len(groups))
	for _, g := range groups {
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b HealthProblem) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		return strings.Compare(a.Namespace+a.Name+a.Reason, b.Namespace+b.Name+b.Reason)
	})
	return out
}
