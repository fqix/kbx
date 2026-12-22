package kube

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/cluster"
)

// Cordon marks a node unschedulable (or schedulable again with on=false).
func Cordon(ctx context.Context, cl *cluster.Clients, node string, on bool, o WriteOptions) (Change, error) {
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"unschedulable": on}})
	if _, err := cl.Kube.CoreV1().Nodes().Patch(ctx, node, types.StrategicMergePatchType, patch, metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}); err != nil {
		return Change{}, err
	}
	action := "cordoned"
	if !on {
		action = "uncordoned"
	}
	return Change{Kind: "Node", Name: node, Action: action, DryRun: o.DryRun, Diff: fmt.Sprintf("+spec.unschedulable: %v\n", on)}, nil
}

// DrainOptions tunes Drain like kubectl drain's flags.
type DrainOptions struct {
	Force          bool          `json:"force"`            // also delete pods no controller would recreate
	DeleteEmptyDir bool          `json:"delete_empty_dir"` // also evict pods with emptyDir data, which is lost
	Timeout        time.Duration `json:"-"`
}

const mirrorAnnotation = "kubernetes.io/config.mirror"

// Drain cordons a node and evicts its pods through the Eviction API, so
// PodDisruptionBudgets are respected: blocked evictions are retried until
// the timeout. DaemonSet pods and static (mirror) pods stay, like kubectl
// drain --ignore-daemonsets. progress gets one line per step.
func Drain(ctx context.Context, cl *cluster.Clients, node string, d DrainOptions, o WriteOptions, progress func(string)) (Change, error) {
	if d.Timeout <= 0 {
		d.Timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, d.Timeout)
	defer cancel()
	if _, err := Cordon(ctx, cl, node, true, o); err != nil {
		return Change{}, fmt.Errorf("cordon: %w", err)
	}
	progress("cordoned " + node)
	pods, err := cl.Kube.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("spec.nodeName", node).String()})
	if err != nil {
		return Change{}, fmt.Errorf("list pods: %w", err)
	}
	var evict []corev1.Pod
	var blocked []string
	for _, p := range pods.Items {
		switch reason := drainSkip(p, d); {
		case reason == "skip":
		case reason != "":
			blocked = append(blocked, fmt.Sprintf("%s/%s (%s)", p.Namespace, p.Name, reason))
		default:
			evict = append(evict, p)
		}
	}
	if len(blocked) > 0 {
		return Change{}, fmt.Errorf("the node is cordoned but not drained; these pods need a flag: %s", strings.Join(blocked, ", "))
	}
	var lines []string
	for _, p := range evict {
		if err := evictPod(ctx, cl, p, o, progress); err != nil {
			return Change{}, err
		}
		lines = append(lines, fmt.Sprintf("-pod %s/%s\n", p.Namespace, p.Name))
	}
	if !o.DryRun {
		for _, p := range evict {
			if err := waitGone(ctx, cl, p, progress); err != nil {
				return Change{}, err
			}
		}
	}
	progress(fmt.Sprintf("drained %s: %d pods evicted", node, len(evict)))
	return Change{Kind: "Node", Name: node, Action: "drained", DryRun: o.DryRun, Diff: "+spec.unschedulable: true\n" + strings.Join(lines, "")}, nil
}

// drainSkip says what to do with a pod: "" evicts it, "skip" leaves it, any
// other text is why it needs a flag: every flag it needs, so that a drain is
// not refused again for the next one.
func drainSkip(p corev1.Pod, d DrainOptions) string {
	if _, ok := p.Annotations[mirrorAnnotation]; ok {
		return "skip"
	}
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return "" // finished: evicting it just removes it
	}
	ctrl := metav1.GetControllerOf(&p)
	if ctrl != nil && ctrl.Kind == "DaemonSet" {
		return "skip"
	}
	var needs []string
	if ctrl == nil && !d.Force {
		needs = append(needs, "not managed by a controller: use force")
	}
	if !d.DeleteEmptyDir && slices.ContainsFunc(p.Spec.Volumes, func(v corev1.Volume) bool { return v.EmptyDir != nil }) {
		needs = append(needs, "has emptyDir data: allow deleting it")
	}
	return strings.Join(needs, "; ")
}

func evictPod(ctx context.Context, cl *cluster.Clients, p corev1.Pod, o WriteOptions, progress func(string)) error {
	ev := &policyv1.Eviction{Name: p.Name, Namespace: p.Namespace, DeleteOptions: &metav1.DeleteOptions{DryRun: o.dryRun()}}
	for {
		err := cl.Kube.PolicyV1().Evictions(p.Namespace).Evict(ctx, ev)
		switch {
		case err == nil || apierrors.IsNotFound(err):
			progress(fmt.Sprintf("evicted %s/%s", p.Namespace, p.Name))
			return nil
		case apierrors.IsTooManyRequests(err): // a PodDisruptionBudget does not allow it yet
			progress(fmt.Sprintf("waiting: a disruption budget blocks evicting %s/%s", p.Namespace, p.Name))
		default:
			return fmt.Errorf("evict %s/%s: %w", p.Namespace, p.Name, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("evict %s/%s: %w (a disruption budget kept blocking it)", p.Namespace, p.Name, ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}
}

func waitGone(ctx context.Context, cl *cluster.Clients, p corev1.Pod, progress func(string)) error {
	for {
		cur, err := cl.Kube.CoreV1().Pods(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || (err == nil && cur.UID != p.UID) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pod %s/%s is still terminating: %w", p.Namespace, p.Name, ctx.Err())
		case <-time.After(2 * time.Second):
			progress(fmt.Sprintf("waiting for %s/%s to terminate", p.Namespace, p.Name))
		}
	}
}

// TriggerCronJob runs a CronJob now: a Job from its template, owned by it,
// like kubectl create job --from=cronjob/<name>.
func TriggerCronJob(ctx context.Context, cl *cluster.Clients, ns, name string, o WriteOptions) (Change, error) {
	cj, err := cl.Kube.BatchV1().CronJobs(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return Change{}, err
	}
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	jobName := fmt.Sprintf("%s-manual-%s", name, hex.EncodeToString(suffix))
	if len(jobName) > 63 {
		jobName = jobName[len(jobName)-63:]
		jobName = strings.TrimLeft(jobName, "-")
	}
	ann := map[string]string{"cronjob.kubernetes.io/instantiate": "manual"}
	maps.Copy(ann, cj.Spec.JobTemplate.Annotations)
	job := &batchv1.Job{
		Name: jobName, Namespace: ns, Labels: cj.Spec.JobTemplate.Labels, Annotations: ann,
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(cj, batchv1.SchemeGroupVersion.WithKind("CronJob"))},
		Spec:            cj.Spec.JobTemplate.Spec,
	}
	if _, err := cl.Kube.BatchV1().Jobs(ns).Create(ctx, job, metav1.CreateOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}); err != nil {
		return Change{}, err
	}
	return Change{Kind: "Job", Namespace: ns, Name: jobName, Action: "created", DryRun: o.DryRun, Diff: "+job " + jobName + " from cronjob " + name + "\n"}, nil
}

// SuspendCronJob suspends a CronJob, or resumes it with on=false.
func SuspendCronJob(ctx context.Context, cl *cluster.Clients, ns, name string, on bool, o WriteOptions) (Change, error) {
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"suspend": on}})
	if _, err := cl.Kube.BatchV1().CronJobs(ns).Patch(ctx, name, types.StrategicMergePatchType, patch, metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}); err != nil {
		return Change{}, err
	}
	action := "suspended"
	if !on {
		action = "resumed"
	}
	return Change{Kind: "CronJob", Namespace: ns, Name: name, Action: action, DryRun: o.DryRun, Diff: fmt.Sprintf("+spec.suspend: %v\n", on)}, nil
}
