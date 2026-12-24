package kube

import (
	"bufio"
	"cmp"
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// Diagnosis says why a pod, or the pods of a workload, are not healthy: what
// the API shows of it (status, events, the last run's logs, its node) read
// against the usual causes. It only reads, so it works on every connection.
type Diagnosis struct {
	Kind      string         `json:"kind"`
	Namespace string         `json:"namespace"`
	Name      string         `json:"name"`
	Healthy   bool           `json:"healthy"`
	Findings  []Finding      `json:"findings"` // of the workload itself
	Pods      []PodDiagnosis `json:"pods"`
	Unhealthy int            `json:"unhealthy"`       // pods of a workload that are not healthy, all of them
	Total     int            `json:"total"`           // pods of a workload
	Notes     []string       `json:"notes,omitempty"` // what could not be read
}

// PodDiagnosis is what was found on one pod.
type PodDiagnosis struct {
	Name     string    `json:"name"`
	Status   string    `json:"status"`
	Node     string    `json:"node,omitempty"`
	Findings []Finding `json:"findings"`
}

// Finding is one cause, or one fact worth knowing. Code and Params let the
// GUI word it in the user's language; Title, Detail and Hint are English.
type Finding struct {
	Code      string            `json:"code"`
	Severity  string            `json:"severity"` // error, warning or info
	Container string            `json:"container,omitempty"`
	Title     string            `json:"title"`
	Detail    string            `json:"detail,omitempty"`
	Hint      string            `json:"hint,omitempty"` // what to look at or do next; Theseus does not do it
	Params    map[string]string `json:"params,omitempty"`
	Evidence  []string          `json:"evidence,omitempty"` // event messages, log lines, field values
}

// DiagnoseOptions tunes a diagnosis.
type DiagnoseOptions struct {
	// MemoryPeak returns the highest memory use of a container over the last
	// days (Prometheus), for an OOM finding; nil or false leaves it out.
	MemoryPeak func(ctx context.Context, ns, pod, container string) (float64, bool)
	// MayRead limits the types read besides the object, its pods, their logs
	// and events; nil allows all.
	MayRead func(group, resource string, namespaced bool) bool
	// Now is the time to measure ages against; zero means now.
	Now time.Time
}

const (
	maxDiagnosedPods = 3
	logTail          = 500 // a Python traceback of a wrapped exception alone takes over 100 lines
	logEvidence      = 12
)

// DiagnoseKinds are the kinds Diagnose takes.
var DiagnoseKinds = []string{"Pod", "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob", "Service", "Ingress", "PersistentVolumeClaim"}

// CanDiagnose reports whether Diagnose takes a kind. The group matters:
// Volcano has a Job and Knative a Service of their own.
func CanDiagnose(gk schema.GroupKind) bool {
	group := ""
	switch gk.Kind {
	case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet":
		group = "apps"
	case "Job", "CronJob":
		group = "batch"
	case "Ingress":
		group = "networking.k8s.io"
	}
	return gk.Group == group && slices.Contains(DiagnoseKinds, gk.Kind)
}

// Diagnose diagnoses an object and the unhealthy pods behind it (up to three,
// the newest first): the pods of a workload, those a Service selects or an
// Ingress leads to, and those of a CronJob's latest Jobs.
func Diagnose(ctx context.Context, kc kubernetes.Interface, kind, ns, name string, o DiagnoseOptions) (Diagnosis, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	d := Diagnosis{Kind: kind, Namespace: ns, Name: name, Findings: []Finding{}, Pods: []PodDiagnosis{}}
	g := &diagnoser{kc: kc, o: o, d: &d, seen: map[types.UID]bool{}}
	if err := g.object(ctx, kind, ns, name); err != nil {
		return d, err
	}
	slices.SortFunc(g.unhealthy, func(a, b *corev1.Pod) int { return b.CreationTimestamp.Compare(a.CreationTimestamp.Time) })
	for i, p := range g.unhealthy {
		if i == maxDiagnosedPods {
			g.note(fmt.Sprintf("%d more unhealthy pods were not diagnosed", len(g.unhealthy)-maxDiagnosedPods))
			break
		}
		d.Pods = append(d.Pods, g.pod(ctx, p))
	}
	d.Unhealthy = len(g.unhealthy)
	if kind == "Pod" && hasProblem(d.Pods[0].Findings) {
		d.Unhealthy = 1 // a pod can look healthy and still have a problem, on its node for one
	}
	d.Healthy = d.Unhealthy == 0 && !hasProblem(d.Findings)
	return d, nil
}

// object adds the findings of an object itself and collects the pods behind it.
func (g *diagnoser) object(ctx context.Context, kind, ns, name string) error {
	switch kind {
	case "Pod":
		p, err := g.kc.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		g.d.Pods, g.d.Total = append(g.d.Pods, g.pod(ctx, p)), 1
		return nil
	case "Service":
		svc, err := g.kc.CoreV1().Services(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		g.terminating(kind, svc)
		return g.service(ctx, svc)
	case "Ingress":
		ing, err := g.kc.NetworkingV1().Ingresses(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		g.terminating(kind, ing)
		return g.ingress(ctx, ing)
	case "PersistentVolumeClaim":
		pvc, err := g.kc.CoreV1().PersistentVolumeClaims(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if pvc.DeletionTimestamp != nil {
			var users []string
			for _, p := range g.claimUsers(ctx, pvc) {
				users = append(users, "pod "+p.Name+" uses it")
			}
			g.terminating(kind, pvc, limit(users, maxListed)...)
		}
		g.add(g.claim(ctx, pvc)...)
		return nil
	case "CronJob":
		cj, err := g.kc.BatchV1().CronJobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		g.terminating(kind, cj)
		return g.cronJob(ctx, cj)
	}
	selector, uid, err := g.workload(ctx, kind, ns, name)
	if err != nil {
		return err
	}
	_, err = g.pods(ctx, ns, selector, uid)
	return err
}

// terminating adds a finding for an object that was deleted but is still there.
func (g *diagnoser) terminating(kind string, o metav1.Object, evidence ...string) {
	ts := o.GetDeletionTimestamp()
	if ts == nil || g.o.Now.Sub(ts.Time) < 30*time.Second {
		return
	}
	g.add(finding("object-terminating", "error", "The "+kind+" is stuck being deleted", "it was deleted "+age(g.o.Now, ts.Time)+" ago and is still there",
		"A finalizer holds it until its controller has cleaned up; a claim is held as long as a pod uses it.", map[string]string{"kind": kind},
		append(finalizersEvidence(o.GetFinalizers()), evidence...)...))
}

// pods lists the pods of a selector, only those owned by uid unless it is "",
// and counts them, keeping the unhealthy ones for a diagnosis.
func (g *diagnoser) pods(ctx context.Context, ns, selector, uid string) ([]*corev1.Pod, error) {
	list, err := g.kc.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	var out []*corev1.Pod
	for i := range list.Items {
		p := &list.Items[i]
		if uid != "" && !ownedByUID(p.OwnerReferences, uid) {
			continue // another workload's pods with the same labels
		}
		out = append(out, p)
		if g.seen[p.UID] {
			continue // behind two Services of an Ingress
		}
		g.seen[p.UID] = true
		g.d.Total++
		if !podHealthy(p) || len(unhealthyDevices(p)) > 0 {
			g.unhealthy = append(g.unhealthy, p)
		}
	}
	return out, nil
}

type diagnoser struct {
	kc        kubernetes.Interface
	o         DiagnoseOptions
	d         *Diagnosis
	seen      map[types.UID]bool // pods counted already
	unhealthy []*corev1.Pod
}

func (g *diagnoser) add(fs ...Finding) { g.d.Findings = append(g.d.Findings, fs...) }

func (g *diagnoser) note(n string) {
	if !slices.Contains(g.d.Notes, n) {
		g.d.Notes = append(g.d.Notes, n)
	}
}

// mayRead reports whether the caller lets the diagnosis read a type besides
// the object and its pods, and notes it when not.
func (g *diagnoser) mayRead(group, resource string, namespaced bool) bool {
	if g.o.MayRead == nil || g.o.MayRead(group, resource, namespaced) {
		return true
	}
	g.note(resource + ": not allowed to read them, so some causes cannot be seen")
	return false
}

// unread notes a type the cluster did not let the diagnosis read.
func (g *diagnoser) unread(resource string, err error) {
	if apierrors.IsForbidden(err) {
		g.note(resource + ": not allowed to read them, so some causes cannot be seen")
	} else {
		g.note(resource + ": " + err.Error())
	}
}

func hasProblem(fs []Finding) bool {
	return slices.ContainsFunc(fs, func(f Finding) bool { return f.Severity != "info" })
}

func ownedByUID(refs []metav1.OwnerReference, uid string) bool {
	return slices.ContainsFunc(refs, func(r metav1.OwnerReference) bool { return string(r.UID) == uid })
}

// podHealthy reports whether a pod needs no diagnosis: it ran to the end, or
// it runs with every container ready.
func podHealthy(p *corev1.Pod) bool {
	if p.DeletionTimestamp != nil {
		return false
	}
	switch p.Status.Phase {
	case corev1.PodSucceeded:
		return true
	case corev1.PodRunning:
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady {
				return c.Status == corev1.ConditionTrue
			}
		}
	}
	return false
}

// ---- workloads

// workload adds the findings of a workload's own status and events, and
// returns the selector of its pods and the UID that owns them ("" for a
// Deployment, whose ReplicaSets own them).
func (g *diagnoser) workload(ctx context.Context, kind, ns, name string) (selector, uid string, err error) {
	var sel *metav1.LabelSelector
	var objUID string
	add := func(f Finding) { g.d.Findings = append(g.d.Findings, f) }
	apps := g.kc.AppsV1()
	switch kind {
	case "Deployment":
		w, err := apps.Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		sel, objUID = w.Spec.Selector, ""
		for _, c := range w.Status.Conditions {
			switch {
			case c.Type == appsv1.DeploymentProgressing && c.Status == corev1.ConditionFalse:
				add(finding("rollout-stuck", "error", "The rollout is stuck", c.Message,
					"Look at the newest ReplicaSet's pods below; roll back from the History tab if the new version is broken.", nil, c.Reason))
			case c.Type == appsv1.DeploymentReplicaFailure && c.Status == corev1.ConditionTrue:
				add(replicaFailure(c.Reason, c.Message))
			}
		}
		// pods that cannot be created show only on the ReplicaSet
		if rss, err := apps.ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: selectorString(w.Spec.Selector)}); err == nil {
			for _, rs := range rss.Items {
				if ownedByUID(rs.OwnerReferences, string(w.UID)) && rs.Spec.Replicas != nil && *rs.Spec.Replicas > 0 {
					for _, c := range rs.Status.Conditions {
						if c.Type == appsv1.ReplicaSetReplicaFailure && c.Status == corev1.ConditionTrue {
							add(replicaFailure(c.Reason, c.Message))
						}
					}
					g.failedCreate(ctx, ns, string(rs.UID))
				}
			}
		}
	case "StatefulSet":
		w, err := apps.StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		sel, objUID = w.Spec.Selector, string(w.UID)
	case "DaemonSet":
		w, err := apps.DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		sel, objUID = w.Spec.Selector, string(w.UID)
		if w.Status.NumberMisscheduled > 0 {
			add(finding("daemonset-misscheduled", "warning", "Pods run on nodes they should not",
				fmt.Sprintf("%d pods run where the node selector or tolerations no longer allow them", w.Status.NumberMisscheduled), "", nil))
		}
	case "ReplicaSet":
		w, err := apps.ReplicaSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		sel, objUID = w.Spec.Selector, string(w.UID)
		for _, c := range w.Status.Conditions {
			if c.Type == appsv1.ReplicaSetReplicaFailure && c.Status == corev1.ConditionTrue {
				add(replicaFailure(c.Reason, c.Message))
			}
		}
	case "Job":
		w, err := g.kc.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		sel, objUID = w.Spec.Selector, string(w.UID)
		if f, ok := jobFailed(w); ok {
			add(f)
		}
	default:
		return "", "", fmt.Errorf("%s cannot be diagnosed; diagnose one of: %s", kind, strings.Join(DiagnoseKinds, ", "))
	}
	if objUID != "" {
		g.failedCreate(ctx, ns, objUID)
	}
	return selectorString(sel), objUID, nil
}

// jobFailed explains a Job that failed.
func jobFailed(j *batchv1.Job) (Finding, bool) {
	for _, c := range j.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue {
			hint := "The failed pods below show why they failed."
			if c.Reason == "DeadlineExceeded" {
				hint = "The Job ran longer than spec.activeDeadlineSeconds."
			}
			return finding("job-failed", "error", "The Job failed", c.Message, hint, map[string]string{"reason": c.Reason}, c.Reason), true
		}
	}
	return Finding{}, false
}

// failedCreate adds the pods an owner could not create (quota, admission).
func (g *diagnoser) failedCreate(ctx context.Context, ns, uid string) {
	evs, err := g.events(ctx, ns, uid)
	if err != nil {
		return
	}
	for _, e := range evs {
		if e.Reason == "FailedCreate" {
			code, title := "pod-create-failed", "Pods cannot be created"
			hint := "An admission webhook or policy refuses them; its message says which."
			if strings.Contains(e.Message, "exceeded quota") || strings.Contains(e.Message, "forbidden: exceeded") {
				code, title, hint = "quota-exceeded", "A ResourceQuota stops new pods", "Raise the quota, lower the requests, or remove pods that use it."
			}
			g.d.Findings = append(g.d.Findings, finding(code, "error", title, e.Message, hint, nil))
			return
		}
	}
}

func replicaFailure(reason, msg string) Finding {
	if strings.Contains(msg, "exceeded quota") {
		return finding("quota-exceeded", "error", "A ResourceQuota stops new pods", msg, "Raise the quota, lower the requests, or remove pods that use it.", nil)
	}
	return finding("pod-create-failed", "error", "Pods cannot be created", msg, "An admission webhook or policy refuses them; its message says which.", nil, reason)
}

func selectorString(s *metav1.LabelSelector) string {
	if s == nil {
		return ""
	}
	sel, err := metav1.LabelSelectorAsSelector(s)
	if err != nil {
		return labels.Nothing().String()
	}
	return sel.String()
}

func finding(code, severity, title, detail, hint string, params map[string]string, evidence ...string) Finding {
	var ev []string
	for _, e := range evidence {
		if e = strings.TrimSpace(e); e != "" {
			ev = append(ev, e)
		}
	}
	return Finding{Code: code, Severity: severity, Title: title, Detail: detail, Hint: hint, Params: params, Evidence: ev}
}

// ---- pods

func (g *diagnoser) events(ctx context.Context, ns, uid string) ([]corev1.Event, error) {
	l, err := g.kc.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("involvedObject.uid", uid).String()})
	if err != nil {
		return nil, err
	}
	evs := l.Items
	slices.SortFunc(evs, func(a, b corev1.Event) int { return lastSeen(b).Compare(lastSeen(a)) })
	return evs, nil
}

func lastSeen(e corev1.Event) time.Time {
	for _, t := range []time.Time{e.LastTimestamp.Time, e.EventTime.Time, e.FirstTimestamp.Time} {
		if !t.IsZero() {
			return t
		}
	}
	return e.CreationTimestamp.Time
}

// eventsWith returns the messages of the events of a reason, newest first.
func eventsWith(evs []corev1.Event, reasons ...string) []string {
	var out []string
	for _, e := range evs {
		if slices.Contains(reasons, e.Reason) && !slices.Contains(out, e.Message) {
			out = append(out, e.Message)
		}
	}
	return out
}

func (g *diagnoser) pod(ctx context.Context, p *corev1.Pod) PodDiagnosis {
	pd := PodDiagnosis{Name: p.Name, Status: podPhaseReason(p), Node: p.Spec.NodeName, Findings: []Finding{}}
	add := func(f Finding) { pd.Findings = append(pd.Findings, f) }
	evs, err := g.events(ctx, p.Namespace, string(p.UID))
	if err != nil {
		g.unread("events", err)
	}

	if p.DeletionTimestamp != nil {
		grace := int64(30)
		if p.DeletionGracePeriodSeconds != nil {
			grace = *p.DeletionGracePeriodSeconds
		}
		if g.o.Now.Sub(p.DeletionTimestamp.Time) > time.Duration(grace+30)*time.Second {
			detail := "the pod was deleted " + age(g.o.Now, p.DeletionTimestamp.Time) + " ago and is still there"
			hint := "Its node may be gone or not responding."
			if len(p.Finalizers) > 0 {
				hint = "A finalizer holds it: the controller that owns the finalizer has not removed it."
			}
			add(finding("stuck-terminating", "error", "The pod is stuck terminating", detail, hint,
				map[string]string{"finalizers": strings.Join(p.Finalizers, ", ")}, finalizersEvidence(p.Finalizers)...))
		}
	}
	if p.Status.Reason == "Evicted" || p.Status.Reason == "Preempting" {
		add(finding("evicted", "error", "The pod was evicted", p.Status.Message, "The node ran short of a resource (its message says which); the controller starts a replacement elsewhere.", nil))
	}

	if p.Status.Phase == corev1.PodPending && p.Spec.NodeName == "" {
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
				for _, f := range g.unschedulable(ctx, p, c.Message, evs) {
					add(f)
				}
			}
		}
	}

	statuses := append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...)
	initNames := map[string]bool{}
	for _, c := range p.Spec.InitContainers {
		initNames[c.Name] = true
	}
	for _, cs := range statuses {
		for _, f := range g.container(ctx, p, cs, initNames[cs.Name], evs) {
			f.Container = cs.Name
			add(f)
		}
	}

	// a ready pod may be on a device that has failed: nothing moves it away
	byContainer := map[string][]string{}
	for _, d := range unhealthyDevices(p) {
		byContainer[d[0]] = append(byContainer[d[0]], d[1])
	}
	for _, cs := range p.Status.ContainerStatuses {
		if ds := byContainer[cs.Name]; len(ds) > 0 {
			f := finding("device-unhealthy", "error", "A device it uses is reported unhealthy", "Kubernetes leaves the pod on it",
				"Keep new pods off the device (its driver may taint it; a DeviceTaintRule or cordoning the node does too), then delete the pod so that its controller makes another.",
				map[string]string{"container": cs.Name}, limit(ds, maxListed)...)
			f.Container = cs.Name
			add(f)
		}
	}

	// running, but not ready: the readiness probe
	if p.Status.Phase == corev1.PodRunning && !podHealthy(p) && !hasProblem(pd.Findings) {
		if msgs := probeFailures(evs, "Readiness"); len(msgs) > 0 {
			add(finding("readiness-failing", "warning", "The readiness probe fails", "the pod gets no traffic from Services until it passes",
				"Check that the probe's port and path match what the application serves, and that it has time to start.", nil, limit(msgs, 3)...))
		}
	}

	if p.Spec.NodeName != "" && !podHealthy(p) {
		for _, f := range g.node(ctx, p.Spec.NodeName) {
			add(f)
		}
	}
	if len(pd.Findings) == 0 {
		if podHealthy(p) {
			add(finding("healthy", "info", "Nothing wrong was found", "the pod is running and ready", "", nil))
		} else {
			add(finding("unknown", "warning", "No known cause was found", "status: "+pd.Status, "Read its events and logs.", nil, limit(eventMessages(evs, corev1.EventTypeWarning), 5)...))
		}
	}
	return pd
}

func finalizersEvidence(fs []string) []string {
	if len(fs) == 0 {
		return nil
	}
	return []string{"finalizers: " + strings.Join(fs, ", ")}
}

func eventMessages(evs []corev1.Event, typ string) []string {
	var out []string
	for _, e := range evs {
		if e.Type == typ && !slices.Contains(out, e.Reason+": "+e.Message) {
			out = append(out, e.Reason+": "+e.Message)
		}
	}
	return out
}

func limit(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func age(now, t time.Time) string { return now.Sub(t).Round(time.Second).String() }

// podPhaseReason is the status kubectl shows for a pod, roughly.
func podPhaseReason(p *corev1.Pod) string {
	if p.DeletionTimestamp != nil {
		return "Terminating"
	}
	if p.Status.Reason != "" {
		return p.Status.Reason
	}
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "PodInitializing" {
			return w.Reason
		}
		if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
			return t.Reason
		}
	}
	return string(p.Status.Phase)
}

// ---- scheduling

// schedulerReason splits "0/3 nodes are available: 1 Insufficient cpu, 2
// node(s) had untolerated taint {k: v}. preemption: ..." into its reasons.
var schedulerReason = regexp.MustCompile(`(\d+) ([^,]+?)(?:,|\.\s|\.$|$)`)

func (g *diagnoser) unschedulable(ctx context.Context, p *corev1.Pod, msg string, evs []corev1.Event) []Finding {
	var out []Finding
	main, _, _ := strings.Cut(msg, " preemption:")
	_, reasons, ok := strings.Cut(main, "available: ")
	if !ok {
		reasons = main
	}
	insufficient := map[string]bool{}
	seen := map[string]bool{}
	for _, m := range schedulerReason.FindAllStringSubmatch(reasons, -1) {
		r := strings.TrimSpace(m[2])
		switch {
		case strings.HasPrefix(r, "Insufficient "):
			insufficient[strings.TrimPrefix(r, "Insufficient ")] = true
		case strings.Contains(r, "untolerated taint"):
			if !seen["taint"] {
				seen["taint"] = true
				out = append(out, finding("untolerated-taint", "warning", "Nodes have taints the pod does not tolerate",
					m[1]+" "+r, "Add a toleration for the taint, or schedule on nodes without it.", nil))
			}
		case strings.Contains(r, "node affinity") || strings.Contains(r, "node selector") || strings.Contains(r, "affinity/selector"):
			if !seen["affinity"] {
				seen["affinity"] = true
				out = append(out, finding("node-affinity", "warning", "No node matches the pod's node selector or affinity",
					m[1]+" "+r, "Compare spec.nodeSelector and spec.affinity with the labels of the nodes.", nil, nodeSelectorEvidence(p)...))
			}
		case strings.Contains(r, "unbound immediate PersistentVolumeClaims") || strings.Contains(r, "unbound PersistentVolumeClaims"):
			seen["pvc"] = true
		case strings.Contains(r, "volume node affinity conflict"):
			out = append(out, finding("volume-zone", "warning", "Its volumes are on nodes it cannot use",
				m[1]+" "+r, "A volume bound in one zone can only be mounted there; the pod must run in that zone.", nil))
		case strings.Contains(r, "were unschedulable"):
			out = append([]Finding{finding("node-cordoned", "warning", "Nodes are cordoned", m[1]+" "+r,
				"Cordoned nodes take no new pods, for maintenance as a rule; uncordon them when it is over.", nil, g.cordoned(ctx)...)}, out...)
		case strings.Contains(r, "Too many pods"):
			insufficient["pods"] = true
		case strings.Contains(r, "cannot allocate all claims"):
			seen["devices"] = true
		}
	}
	if seen["devices"] {
		out = append([]Finding{finding("devices-unavailable", "error", "No node has the devices its ResourceClaims ask for", main,
			"The devices are in use, are not of the kind asked for, or are tainted; wait for pods that hold them to finish, repair tainted ones, or add nodes.", nil, g.devicesFree(ctx)...)}, out...)
	}
	if len(insufficient) > 0 {
		var names []string
		for n := range insufficient {
			names = append(names, n)
		}
		slices.Sort(names)
		req, _ := PodResources(*p)
		var ev []string
		for _, n := range names {
			if q, ok := req[corev1.ResourceName(n)]; ok {
				ev = append(ev, fmt.Sprintf("requests %s: %s", n, q.String()))
			}
		}
		hint := "Lower the requests, or add capacity: no node has enough left for them."
		if slices.ContainsFunc(names, func(n string) bool { return isGPU(corev1.ResourceName(n)) }) {
			if free := g.gpuFree(ctx); free != "" {
				ev = append(ev, "GPUs free on ready nodes: "+free)
			}
			hint = "No node has enough free GPUs of this kind; wait for pods that hold them to finish, or add nodes."
		}
		out = append([]Finding{finding("insufficient-resources", "error", "No node has enough "+strings.Join(names, ", "),
			main, hint, map[string]string{"resources": strings.Join(names, ", ")}, ev...)}, out...)
	}
	if seen["pvc"] || strings.Contains(msg, "unbound") {
		out = append(out, g.claims(ctx, p)...)
	}
	// gang scheduling: Volcano and the coscheduling plugin say so in events
	for _, m := range eventsWith(evs, "FailedScheduling", "Unschedulable") {
		if strings.Contains(strings.ToLower(m), "podgroup") || strings.Contains(strings.ToLower(m), "pod group") {
			out = append(out, finding("gang-not-ready", "warning", "Its pod group cannot start together",
				"gang scheduling places all pods of the group at once, or none", "Every pod of the group must fit at the same time; look at the group's other pods and the queue.", nil, m))
			break
		}
	}
	if len(out) == 0 {
		out = append(out, finding("unschedulable", "error", "The pod cannot be scheduled", msg, "", nil))
	}
	return out
}

// cordoned names the nodes that take no new pods.
func (g *diagnoser) cordoned(ctx context.Context) []string {
	if !g.mayRead("", "nodes", false) {
		return nil
	}
	l, err := g.kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		g.unread("nodes", err)
		return nil
	}
	var names []string
	for _, n := range l.Items {
		if n.Spec.Unschedulable {
			names = append(names, n.Name)
		}
	}
	if len(names) == 0 {
		return []string{"no node is cordoned any more; the scheduler has not tried the pod again since"}
	}
	return []string{"cordoned: " + listed(names)}
}

func nodeSelectorEvidence(p *corev1.Pod) []string {
	var ev []string
	for k, v := range p.Spec.NodeSelector {
		ev = append(ev, "nodeSelector "+k+"="+v)
	}
	slices.Sort(ev)
	return ev
}

// gpuFree sums the free GPUs by resource on ready, schedulable nodes.
func (g *diagnoser) gpuFree(ctx context.Context) string {
	// a pod pending for extended resources does not wait on DRA
	v, err := GPUs(ctx, g.kc, 20000, func(string, string, bool) bool { return false })
	if err != nil {
		return ""
	}
	var parts []string
	for _, r := range v.Resources {
		parts = append(parts, fmt.Sprintf("%s %d of %d", r.Name, r.Free, r.Allocatable))
	}
	return strings.Join(parts, ", ")
}

// devicesFree says how many GPUs of DRA drivers are left, and which are tainted.
func (g *diagnoser) devicesFree(ctx context.Context) []string {
	withDRA, withRules := draReadable(g.mayRead)
	if !withDRA {
		return nil
	}
	v, err := GPUs(ctx, g.kc, 20000, func(_, resource string, _ bool) bool { return withRules || resource != "devicetaintrules" })
	if err != nil {
		g.unread("pods", err)
		return nil
	}
	var ev, tainted []string
	for _, r := range v.Resources {
		if r.DRA {
			ev = append(ev, fmt.Sprintf("free on ready nodes: %s %d of %d", r.Name, r.Free, r.Allocatable))
		}
	}
	for _, t := range v.Tainted {
		if t.Blocked && !t.Allocated {
			tainted = append(tainted, fmt.Sprintf("%s on %s (%s)", t.Device, cmp.Or(t.Node, "several nodes"), t.Taints[slices.IndexFunc(t.Taints, DeviceTaint.blocks)]))
		}
	}
	if len(tainted) > 0 {
		ev = append(ev, "tainted: "+listed(tainted))
	}
	return ev
}

// claims finds the pod's claims that are not bound, and why.
func (g *diagnoser) claims(ctx context.Context, p *corev1.Pod) []Finding {
	var out []Finding
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		name := v.PersistentVolumeClaim.ClaimName
		pvc, err := g.kc.CoreV1().PersistentVolumeClaims(p.Namespace).Get(ctx, name, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			out = append(out, finding("pvc-missing", "error", "A PersistentVolumeClaim it mounts does not exist", "claim "+name,
				"Create the claim, or fix spec.volumes.", map[string]string{"name": name}))
		case err != nil:
			continue
		default:
			out = append(out, g.claim(ctx, pvc)...)
		}
	}
	return out
}

// ---- containers

var (
	pullNotFound = regexp.MustCompile(`(?i)not found|manifest unknown|no such manifest|repository does not exist|name unknown`)
	// status codes as words: digests and tags in the same message are full of digits
	pullAuth    = regexp.MustCompile(`(?i)unauthorized|authentication required|access denied|denied|forbidden|\b40[13]\b`)
	pullTLS     = regexp.MustCompile(`(?i)x509|certificate`)
	pullNetwork = regexp.MustCompile(`(?i)timeout|timed out|no such host|connection refused|connection reset|dial tcp|network is unreachable|i/o|: eof\b`)
	pullLimit   = regexp.MustCompile(`(?i)toomanyrequests|rate limit|\b429\b`)
	configMiss  = regexp.MustCompile(`(configmap|secret) "([^"]+)" not found`)
	configKey   = regexp.MustCompile(`couldn't find key (\S+) in (ConfigMap|Secret) ([^/\s]+)/(\S+)`)
	errorLine   = regexp.MustCompile(`(?i)\b(\w*error|\w*exception|fatal|panic|traceback|failed|refused|denied|cannot|can't|not found|no such)\b`)
)

func (g *diagnoser) container(ctx context.Context, p *corev1.Pod, cs corev1.ContainerStatus, init bool, evs []corev1.Event) []Finding {
	var out []Finding
	params := map[string]string{"container": cs.Name}
	if w := cs.State.Waiting; w != nil {
		switch w.Reason {
		case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull":
			out = append(out, g.imagePull(ctx, p, cs, w, evs))
		case "CreateContainerConfigError":
			out = append(out, configError(w.Message, params))
		case "CreateContainerError", "RunContainerError", "StartError":
			out = append(out, finding("container-start-failed", "error", "The container cannot be started", w.Message,
				"The runtime refused the container: often a missing command or a mount it cannot make.", params))
		case "ContainerCreating":
			if msgs := eventsWith(evs, "FailedMount", "FailedAttachVolume", "FailedCreatePodSandBox"); len(msgs) > 0 {
				out = append(out, finding("volume-mount", "error", "Its volumes cannot be mounted", "the pod waits in ContainerCreating",
					"The messages say which volume; a missing Secret or ConfigMap, or a volume still attached elsewhere, are the usual causes.", nil, limit(msgs, 3)...))
			}
		}
	}
	last := cs.LastTerminationState.Terminated
	if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
		last = t
	}
	crashing := cs.State.Waiting != nil && cs.State.Waiting.Reason == "CrashLoopBackOff"
	if last != nil && (crashing || cs.RestartCount > 0 || cs.State.Terminated != nil) && last.ExitCode != 0 {
		out = append(out, g.exited(ctx, p, cs, last, crashing, evs)...)
	}
	if init && cs.State.Running != nil && p.Status.Phase == corev1.PodPending {
		if g.o.Now.Sub(cs.State.Running.StartedAt.Time) > 5*time.Minute {
			out = append(out, finding("init-running", "warning", "An init container has been running for a long time",
				"init container "+cs.Name+" started "+age(g.o.Now, cs.State.Running.StartedAt.Time)+" ago; the app containers wait for it",
				"Read its logs: it usually waits for something (a service, a migration) that is not there.", params, g.logLines(ctx, p, cs.Name, false)...))
		}
	}
	return out
}

func (g *diagnoser) imagePull(ctx context.Context, p *corev1.Pod, cs corev1.ContainerStatus, w *corev1.ContainerStateWaiting, evs []corev1.Event) Finding {
	params := map[string]string{"image": cs.Image}
	msgs := eventsWith(evs, "Failed")
	text := w.Message + " " + strings.Join(msgs, " ")
	ev := limit(msgs, 2)
	switch {
	case w.Reason == "InvalidImageName":
		return finding("image-invalid", "error", "The image name is not valid", cs.Image, "Fix the image reference.", params, w.Message)
	case w.Reason == "ErrImageNeverPull":
		return finding("image-never-pull", "error", "The image is not on the node and may not be pulled", cs.Image,
			"imagePullPolicy is Never: load the image onto the node, or change the policy.", params)
	case pullLimit.MatchString(text):
		return finding("image-rate-limited", "error", "The registry limits pulls", cs.Image,
			"Authenticate to the registry, or use a mirror.", params, ev...)
	case pullTLS.MatchString(text):
		return finding("image-registry-tls", "error", "The registry's certificate is not trusted", cs.Image,
			"Add the registry's CA to the nodes' container runtime, or fix its certificate.", params, ev...)
	// Docker Hub says "repository does not exist or may require authorization" for both
	case pullNotFound.MatchString(text) && (!pullAuth.MatchString(text) || strings.Contains(text, "may require authorization")):
		return finding("image-not-found", "error", "The image or its tag does not exist", cs.Image,
			"Check the name and tag in the registry; a private image can also look missing without credentials.", params, ev...)
	case pullAuth.MatchString(text):
		f := finding("image-registry-auth", "error", "The registry refuses the pull", cs.Image,
			"Give the pod an imagePullSecret with credentials for this registry.", params, ev...)
		for _, s := range p.Spec.ImagePullSecrets {
			_, err := g.kc.CoreV1().Secrets(p.Namespace).Get(ctx, s.Name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				f.Evidence = append(f.Evidence, "imagePullSecret "+s.Name+" does not exist")
				f.Hint = "Its imagePullSecret " + s.Name + " does not exist: create it."
			}
		}
		if len(p.Spec.ImagePullSecrets) == 0 {
			f.Evidence = append(f.Evidence, "the pod has no imagePullSecrets")
		}
		return f
	case pullNetwork.MatchString(text):
		return finding("image-registry-network", "error", "The node cannot reach the registry", cs.Image,
			"Check the nodes' DNS, proxy and firewall for the registry's address.", params, ev...)
	}
	return finding("image-pull", "error", "The image cannot be pulled", cs.Image, "", params, append([]string{w.Message}, ev...)...)
}

func configError(msg string, params map[string]string) Finding {
	if m := configKey.FindStringSubmatch(msg); m != nil {
		params["key"], params["kind"], params["name"] = m[1], m[2], m[4]
		return finding("config-key-missing", "error", m[2]+" "+m[4]+" has no key "+m[1], msg,
			"Add the key, or fix the reference in env or volumes.", params)
	}
	if m := configMiss.FindStringSubmatch(msg); m != nil {
		kind := map[string]string{"configmap": "ConfigMap", "secret": "Secret"}[m[1]]
		params["kind"], params["name"] = kind, m[2]
		return finding("config-missing", "error", kind+" "+m[2]+" does not exist", msg,
			"Create it, or fix the reference in env or volumes.", params)
	}
	return finding("config-error", "error", "The container's configuration is not valid", msg, "", params)
}

// exited explains a container that ended with an error.
func (g *diagnoser) exited(ctx context.Context, p *corev1.Pod, cs corev1.ContainerStatus, t *corev1.ContainerStateTerminated, crashing bool, evs []corev1.Event) []Finding {
	params := map[string]string{"container": cs.Name, "code": strconv.Itoa(int(t.ExitCode)), "restarts": strconv.Itoa(int(cs.RestartCount))}
	detail := fmt.Sprintf("exit code %d (%s), restarted %d times", t.ExitCode, t.Reason, cs.RestartCount)
	logs := g.logLines(ctx, p, cs.Name, cs.State.Terminated == nil)
	sev := "error"
	if !crashing && cs.State.Running != nil {
		sev = "warning" // it crashed before, and runs now
	}
	if t.Reason == "OOMKilled" {
		limit := containerLimit(p, cs.Name, corev1.ResourceMemory)
		ev := []string{"memory limit: " + orNone(limit)}
		hint := "Raise the memory limit, or find what makes it grow."
		if g.o.MemoryPeak != nil {
			if peak, ok := g.o.MemoryPeak(ctx, p.Namespace, p.Name, cs.Name); ok {
				ev = append(ev, "highest memory use in Prometheus: "+resource.NewQuantity(int64(peak), resource.BinarySI).String())
			}
		}
		params["limit"] = orNone(limit)
		return []Finding{finding("oom-killed", sev, "It ran out of memory (OOMKilled)", detail, hint, params, ev...)}
	}
	var out []Finding
	liveness := probeFailures(evs, "Liveness")
	killed := eventsWith(evs, "Killing")
	switch {
	case len(liveness) > 0 && (t.ExitCode == 137 || t.ExitCode == 143 || len(killed) > 0):
		out = append(out, finding("liveness-failing", sev, "The liveness probe kills it", detail,
			"The probe fails, so the kubelet restarts the container. Check the probe's port, path and timeouts, and give a slow start an initialDelaySeconds or a startupProbe.",
			params, limit(liveness, 3)...))
	case t.ExitCode == 126 || t.ExitCode == 127:
		out = append(out, finding("command-not-found", sev, "Its command cannot be run", detail,
			"Exit code 127 means the command was not found, 126 that it is not executable: check command, args and the image.", params, t.Message))
	case t.ExitCode == 139:
		out = append(out, finding("segfault", sev, "It crashed with a segmentation fault", detail, "", params))
	case t.ExitCode == 137:
		out = append(out, finding("killed", sev, "It was killed (SIGKILL)", detail,
			"Something outside it killed the process: the kubelet after a failed probe or a slow stop, or the node's OOM killer.", params))
	default:
		out = append(out, finding("app-exited", sev, "The application exits with an error", detail,
			"Its logs from the last run (below) usually say why.", params))
	}
	out[0].Evidence = append(out[0].Evidence, logs...)
	return out
}

// probeFailures returns the messages of failed probes of a kind (Liveness,
// Readiness, Startup).
func probeFailures(evs []corev1.Event, kind string) []string {
	var out []string
	for _, m := range eventsWith(evs, "Unhealthy") {
		if strings.HasPrefix(m, kind+" probe") {
			out = append(out, m)
		}
	}
	return out
}

// logLines returns the end of a container's log, of its last run when
// previous: the lines that look like errors, else the last lines.
func (g *diagnoser) logLines(ctx context.Context, p *corev1.Pod, container string, previous bool) []string {
	tail := int64(logTail)
	rc, err := g.kc.CoreV1().Pods(p.Namespace).GetLogs(p.Name, &corev1.PodLogOptions{Container: container, Previous: previous, TailLines: &tail}).Stream(ctx)
	if err != nil {
		if apierrors.IsForbidden(err) {
			g.note("logs: not allowed to read them")
		}
		return nil
	}
	defer rc.Close()
	return pickLogLines(io.LimitReader(rc, 8<<20)) // cuts the end off, so well above logTail long lines
}

// pickLogLines returns the lines of a log worth showing: those that look like
// errors and how it ends, else the last ones.
func pickLogLines(r io.Reader) []string {
	var lines, errs []string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		if len(l) > 400 {
			l = l[:400] + "…"
		}
		if l == "" {
			continue
		}
		lines = append(lines, l)
		if errorLine.MatchString(l) {
			errs = append(errs, l)
		}
	}
	pick := lines
	if len(errs) > 0 {
		pick = errs
		if end := lines[len(lines)-1]; errs[len(errs)-1] != end {
			pick = append(errs, end)
		}
	}
	if len(pick) > logEvidence {
		pick = pick[len(pick)-logEvidence:]
	}
	out := make([]string, len(pick))
	for i, l := range pick {
		out[i] = "log: " + l
	}
	return out
}

func containerLimit(p *corev1.Pod, name string, r corev1.ResourceName) string {
	for _, c := range append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...) {
		if c.Name == name {
			if q, ok := c.Resources.Limits[r]; ok {
				return q.String()
			}
		}
	}
	return ""
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// ---- node

func (g *diagnoser) node(ctx context.Context, name string) []Finding {
	n, err := g.kc.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil
	}
	var out []Finding
	params := map[string]string{"node": name}
	for _, c := range n.Status.Conditions {
		switch {
		case c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue:
			out = append(out, finding("node-not-ready", "error", "Its node is not ready", "node "+name+": "+c.Message,
				"The kubelet on the node does not report; pods there do not start or update.", params, c.Reason))
		case (c.Type == corev1.NodeMemoryPressure || c.Type == corev1.NodeDiskPressure || c.Type == corev1.NodePIDPressure) && c.Status == corev1.ConditionTrue:
			params["pressure"] = string(c.Type)
			out = append(out, finding("node-pressure", "warning", "Its node is short of a resource ("+string(c.Type)+")", "node "+name+": "+c.Message,
				"The kubelet evicts pods while the pressure lasts.", params))
		}
	}
	return out
}
