package kube

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	storagev1 "k8s.io/api/storage/v1"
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
	Kind     string          `json:"kind"` // Nodes, Pods, ...
	Total    int             `json:"total"`
	Problems []HealthProblem `json:"problems"`
	Note     string          `json:"note,omitempty"` // why the check is incomplete or was left out
}

// HealthProblem is an object that is not healthy.
type HealthProblem struct {
	Kind      string `json:"kind"`
	Resource  string `json:"resource"` // names the kind for ResolveResource, e.g. pod or deployment.apps
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
	Count     int    `json:"count,omitempty"` // of events
}

// The kinds of checks that are not about one kind of object.
const (
	HealthEvents       = "Warning events"
	HealthCertificates = "Certificates"
	HealthDevices      = "Devices" // of DRA drivers; left out where there are none
)

// Health looks for what is wrong in the cluster, or in one namespace: nodes,
// devices, pods, workloads, claims, TLS certificates and the Warning events of
// the last hour. It only lists; Diagnose explains one of the objects. mayRead limits the types read;
// nil allows all.
func Health(ctx context.Context, kc kubernetes.Interface, ns string, mayRead func(group, resource string, namespaced bool) bool, now time.Time) []HealthCheck {
	type check struct {
		kind, object    string // object is the kind of what it checks, empty where the problems say it themselves
		group, resource string
		namespaced      bool
		run             func() (total int, ps []HealthProblem, more bool, err error)
	}
	checks := []check{
		{"Pods", "Pod", "", "pods", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListPods(ctx, kc, ns, healthMaxItems)
			var ps []HealthProblem
			for i := range items {
				if reason, detail := podProblem(&items[i], now); reason != "" {
					ps = append(ps, HealthProblem{Namespace: items[i].Namespace, Name: items[i].Name, Reason: reason, Detail: detail})
				}
			}
			return len(items), ps, more, err
		}},
		{"Deployments", "Deployment", "apps", "deployments", true, func() (int, []HealthProblem, bool, error) {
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
		{"StatefulSets", "StatefulSet", "apps", "statefulsets", true, func() (int, []HealthProblem, bool, error) {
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
		{"DaemonSets", "DaemonSet", "apps", "daemonsets", true, func() (int, []HealthProblem, bool, error) {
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
		{"Jobs", "Job", "batch", "jobs", true, func() (int, []HealthProblem, bool, error) {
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
		{"PersistentVolumeClaims", "PersistentVolumeClaim", "", "persistentvolumeclaims", true, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]corev1.PersistentVolumeClaim, string, error) {
				l, err := kc.CoreV1().PersistentVolumeClaims(ns).List(ctx, o)
				if err != nil {
					return nil, "", err
				}
				return l.Items, l.Continue, nil
			})
			var ps []HealthProblem
			var classes map[string]storagev1.StorageClass
			for i, c := range items {
				if c.Status.Phase == corev1.ClaimPending && classes == nil {
					classes = map[string]storagev1.StorageClass{}
					if mayRead == nil || mayRead("storage.k8s.io", "storageclasses", false) {
						if l, err := kc.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); err == nil {
							for _, sc := range l.Items {
								classes[sc.Name] = sc
							}
						}
					}
				}
				class, _ := claimClass(&items[i])
				if sc, ok := classes[class]; ok && c.Status.Phase == corev1.ClaimPending && waitsForPod(&items[i], &sc) {
					continue // nothing is wrong; a pod that uses it and is not scheduled is listed itself
				}
				if c.Status.Phase != corev1.ClaimBound {
					ps = append(ps, HealthProblem{Namespace: c.Namespace, Name: c.Name, Reason: string(c.Status.Phase), Detail: "for " + duration.HumanDuration(now.Sub(c.CreationTimestamp.Time))})
				}
			}
			return len(items), ps, more, err
		}},
		{HealthCertificates, "Secret", "", "secrets", true, func() (int, []HealthProblem, bool, error) {
			return certificates(ctx, kc, ns, mayRead == nil || mayRead("networking.k8s.io", "ingresses", true), now)
		}},
		{HealthEvents, "", "", "events", true, func() (int, []HealthProblem, bool, error) {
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
		checks = append([]check{{"Nodes", "Node", "", "nodes", false, func() (int, []HealthProblem, bool, error) {
			items, more, err := ListNodes(ctx, kc, healthMaxItems)
			var ps []HealthProblem
			for _, n := range items {
				for _, p := range nodeProblems(n) {
					ps = append(ps, HealthProblem{Name: n.Name, Reason: p[0], Detail: p[1]})
				}
			}
			return len(items), ps, more, err
		}}, {HealthDevices, "ResourceSlice", "resource.k8s.io", "resourceslices", false, func() (int, []HealthProblem, bool, error) {
			return devices(ctx, kc, mayRead, now)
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
			if c.object != "" {
				for i := range ps {
					ps[i].Kind, ps[i].Resource = c.object, KindResource(c.group+"/v1", c.object)
				}
			}
			out[i].Total, out[i].Problems = total, ps
			switch {
			case apierrors.IsForbidden(err) && total == 0:
				out[i].Note = "not allowed to read them"
			case err != nil:
				out[i].Note = err.Error()
			case more:
				out[i].Note = fmt.Sprintf("only the first %d were read", total)
			}
		})
	}
	wg.Wait()
	return slices.DeleteFunc(out, func(h HealthCheck) bool { return h.Kind == HealthDevices && h.Total == 0 && h.Note == "" })
}

// devices finds the DRA devices that a taint takes out of use.
func devices(ctx context.Context, kc kubernetes.Interface, mayRead func(group, resource string, namespaced bool) bool, now time.Time) (int, []HealthProblem, bool, error) {
	d := &DRA{}
	var more [3]bool
	var err error
	d.Slices, more[0], err = listSlices(ctx, kc, healthMaxItems)
	if apierrors.IsNotFound(err) || err == nil && len(d.Slices) == 0 {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	total := 0
	d.eachDevice(func(*resourcev1.ResourceSlice, *resourcev1.Device) { total++ })
	const group = "resource.k8s.io"
	if mayRead == nil || mayRead(group, "devicetaintrules", false) {
		if d.Rules, more[1], err = listTaintRules(ctx, kc, healthMaxItems); err != nil {
			err = fmt.Errorf("device taint rules: %w", err)
		}
	} else {
		err = errors.New("device taint rules: not allowed to read them")
	}
	all := func(string) bool { return true }
	if len(d.tainted(now, all)) > 0 && (mayRead == nil || mayRead(group, "resourceclaims", true)) {
		d.Claims, more[2], _ = listClaims(ctx, kc, "", healthMaxItems) // only to name the pods that use them
	}
	return total, deviceProblems(d.tainted(now, all)), more[0] || more[1] || more[2], err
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
	if ds := unhealthyDevices(p); len(ds) > 0 {
		detail = "container " + ds[0][0] + ": " + ds[0][1]
		if len(ds) > 1 {
			detail += fmt.Sprintf(" and %d more", len(ds)-1)
		}
		return "UnhealthyDevice", detail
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
			g = &HealthProblem{Kind: o.Kind, Resource: KindResource(o.APIVersion, o.Kind), Namespace: o.Namespace, Name: o.Name, Reason: e.Reason, Detail: e.Message}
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
		return strings.Compare(a.Namespace+a.Kind+a.Name+a.Reason, b.Namespace+b.Kind+b.Name+b.Reason)
	})
	return out
}
