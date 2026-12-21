package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/cluster"
)

// Revision is one entry of a workload's rollout history, as `kubectl rollout
// history` shows it: a ReplicaSet of a Deployment, or a ControllerRevision of a
// StatefulSet or DaemonSet.
type Revision struct {
	Revision    int64     `json:"revision"`
	Name        string    `json:"name"` // of the ReplicaSet or ControllerRevision
	Created     time.Time `json:"created"`
	Images      []string  `json:"images"`
	ChangeCause string    `json:"change_cause,omitempty"` // kubernetes.io/change-cause
	Current     bool      `json:"current"`                // the revision the workload runs, or rolls out, now
	Replicas    *int32    `json:"replicas,omitempty"`     // Deployments only: the ReplicaSet's desired pods
	Ready       *int32    `json:"ready,omitempty"`        // Deployments only: its ready pods

	template corev1.PodTemplateSpec
}

const (
	revisionAnnotation    = "deployment.kubernetes.io/revision"
	changeCauseAnnotation = "kubernetes.io/change-cause"
)

// rollbackAnnotationsToSkip are the Deployment annotations a rollback keeps,
// instead of taking them from the ReplicaSet (kubectl's annotationsToSkip).
var rollbackAnnotationsToSkip = map[string]bool{
	corev1.LastAppliedConfigAnnotation:          true,
	revisionAnnotation:                          true,
	"deployment.kubernetes.io/revision-history": true,
	"deployment.kubernetes.io/desired-replicas": true,
	"deployment.kubernetes.io/max-replicas":     true,
	"deprecated.deployment.rollback.to":         true,
}

// Rollable reports whether a kind has a rollout history.
func Rollable(r Resource) bool {
	return r.GVK.Group == "apps" && (r.GVK.Kind == "Deployment" || r.GVK.Kind == "StatefulSet" || r.GVK.Kind == "DaemonSet")
}

// HistoryResource is the resource a kind keeps its history in, for policy checks.
func HistoryResource(r Resource) string {
	if r.GVK.Kind == "Deployment" {
		return "replicasets"
	}
	return "controllerrevisions"
}

// History lists a Deployment's, StatefulSet's or DaemonSet's revisions, oldest first.
func History(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string) ([]Revision, error) {
	h, err := loadHistory(ctx, cl, r, ns, name)
	if err != nil {
		return nil, err
	}
	return h.revisions, nil
}

// RevisionYAML returns the pod template of one revision as YAML.
func RevisionYAML(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, revision int64) (string, error) {
	h, err := loadHistory(ctx, cl, r, ns, name)
	if err != nil {
		return "", err
	}
	rev, err := h.find(revision)
	if err != nil {
		return "", err
	}
	return templateYAML(&rev.template)
}

// RevisionDiff returns the difference between the pod templates of two revisions.
func RevisionDiff(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, from, to int64) (string, error) {
	h, err := loadHistory(ctx, cl, r, ns, name)
	if err != nil {
		return "", err
	}
	a, err := h.find(from)
	if err != nil {
		return "", err
	}
	b, err := h.find(to)
	if err != nil {
		return "", err
	}
	return templateDiff(&a.template, &b.template, fmt.Sprintf("revision %d", from), fmt.Sprintf("revision %d", to))
}

// Rollback puts a revision's pod template back, like `kubectl rollout undo
// --to-revision`: revision 0 means the one before the current. It refuses a
// paused Deployment, and changes nothing when the revision is already current.
// Only the pod template changes, not the replicas.
func Rollback(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, revision int64, o WriteOptions) (Change, error) {
	if !Rollable(r) {
		return Change{}, fmt.Errorf("%s has no rollout history; use a Deployment, StatefulSet or DaemonSet", r.GVK.Kind)
	}
	if revision < 0 {
		return Change{}, fmt.Errorf("invalid revision %d", revision)
	}
	if err := o.check(r, ns); err != nil {
		return Change{}, err
	}
	h, err := loadHistory(ctx, cl, r, ns, name)
	if err != nil {
		return Change{}, err
	}
	if h.paused {
		return Change{}, fmt.Errorf("Deployment %s is paused; resume it before rolling it back", name)
	}
	target, err := h.target(revision)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Kind: r.GVK.Kind, Namespace: ns, Name: name, DryRun: o.DryRun}
	if sameTemplate(&target.template, &h.current) {
		ch.Action = "unchanged"
		return ch, nil
	}
	diff, err := templateDiff(&h.current, &target.template, "current", fmt.Sprintf("revision %d", target.Revision))
	if err != nil {
		return Change{}, err
	}
	pt, patch, err := h.rollbackPatch(target)
	if err != nil {
		return Change{}, err
	}
	opts := metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}
	apps := cl.Kube.AppsV1()
	switch r.GVK.Kind {
	case "Deployment":
		_, err = apps.Deployments(ns).Patch(ctx, name, pt, patch, opts)
	case "StatefulSet":
		_, err = apps.StatefulSets(ns).Patch(ctx, name, pt, patch, opts)
	default:
		_, err = apps.DaemonSets(ns).Patch(ctx, name, pt, patch, opts)
	}
	if err != nil {
		return Change{}, fmt.Errorf("roll back to revision %d: %w", target.Revision, err)
	}
	ch.Action = fmt.Sprintf("rolled back to revision %d", target.Revision)
	ch.Diff = diff
	return ch, nil
}

// history is what Rollback needs of a workload and its revisions.
type history struct {
	kind        string
	current     corev1.PodTemplateSpec // the workload's spec.template
	paused      bool
	annotations map[string]string // the Deployment's
	revisions   []Revision        // oldest first
	raw         map[int64][]byte  // ControllerRevision data, by revision
	rsMeta      map[int64]map[string]string
}

func loadHistory(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string) (*history, error) {
	if !Rollable(r) {
		return nil, fmt.Errorf("%s has no rollout history; use a Deployment, StatefulSet or DaemonSet", r.GVK.Kind)
	}
	apps := cl.Kube.AppsV1()
	switch r.GVK.Kind {
	case "Deployment":
		d, err := apps.Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		sel, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
		if err != nil {
			return nil, err
		}
		list, err := apps.ReplicaSets(ns).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
		if err != nil {
			return nil, err
		}
		return deploymentHistory(d, list.Items), nil
	case "StatefulSet":
		s, err := apps.StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		sel, err := metav1.LabelSelectorAsSelector(s.Spec.Selector)
		if err != nil {
			return nil, err
		}
		list, err := apps.ControllerRevisions(ns).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
		if err != nil {
			return nil, err
		}
		return controllerHistory("StatefulSet", s, s.Spec.Template, list.Items), nil
	default:
		ds, err := apps.DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		sel, err := metav1.LabelSelectorAsSelector(ds.Spec.Selector)
		if err != nil {
			return nil, err
		}
		list, err := apps.ControllerRevisions(ns).List(ctx, metav1.ListOptions{LabelSelector: sel.String()})
		if err != nil {
			return nil, err
		}
		return controllerHistory("DaemonSet", ds, ds.Spec.Template, list.Items), nil
	}
}

func deploymentHistory(d *appsv1.Deployment, rss []appsv1.ReplicaSet) *history {
	h := &history{kind: "Deployment", current: d.Spec.Template, paused: d.Spec.Paused, annotations: d.Annotations, rsMeta: map[int64]map[string]string{}}
	for i := range rss {
		rs := &rss[i]
		if !metav1.IsControlledBy(rs, d) {
			continue
		}
		v, err := strconv.ParseInt(rs.Annotations[revisionAnnotation], 10, 64)
		if err != nil {
			continue // kubectl skips these too
		}
		h.revisions = append(h.revisions, Revision{
			Revision: v, Name: rs.Name, Created: rs.CreationTimestamp.Time, Images: images(&rs.Spec.Template),
			ChangeCause: rs.Annotations[changeCauseAnnotation], Replicas: rs.Spec.Replicas, Ready: new(rs.Status.ReadyReplicas),
			template: rs.Spec.Template,
		})
		h.rsMeta[v] = rs.Annotations
	}
	h.finish()
	return h
}

func controllerHistory(kind string, owner metav1.Object, current corev1.PodTemplateSpec, crs []appsv1.ControllerRevision) *history {
	h := &history{kind: kind, current: current, raw: map[int64][]byte{}}
	for i := range crs {
		cr := &crs[i]
		if !metav1.IsControlledBy(cr, owner) {
			continue
		}
		var data struct {
			Spec struct {
				Template corev1.PodTemplateSpec `json:"template"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(cr.Data.Raw, &data); err != nil {
			continue
		}
		h.revisions = append(h.revisions, Revision{
			Revision: cr.Revision, Name: cr.Name, Created: cr.CreationTimestamp.Time, Images: images(&data.Spec.Template),
			ChangeCause: cr.Annotations[changeCauseAnnotation], template: data.Spec.Template,
		})
		h.raw[cr.Revision] = cr.Data.Raw
	}
	h.finish()
	return h
}

// finish sorts the revisions and marks the current one: the controllers give
// the revision they roll out the highest number, also when it repeats an
// older one (a rollback renumbers it).
func (h *history) finish() {
	slices.SortFunc(h.revisions, func(a, b Revision) int { return cmp.Compare(a.Revision, b.Revision) })
	if n := len(h.revisions); n > 0 {
		h.revisions[n-1].Current = true
	}
}

func (h *history) find(revision int64) (*Revision, error) {
	for i := range h.revisions {
		if h.revisions[i].Revision == revision {
			return &h.revisions[i], nil
		}
	}
	return nil, fmt.Errorf("revision %d not found", revision)
}

// target resolves revision 0 to the one before the current.
func (h *history) target(revision int64) (*Revision, error) {
	if revision != 0 {
		return h.find(revision)
	}
	if len(h.revisions) < 2 {
		return nil, errors.New("there is no earlier revision to roll back to")
	}
	return &h.revisions[len(h.revisions)-2], nil
}

// rollbackPatch is what kubectl sends: for a Deployment a JSON patch that
// replaces the pod template (without the ReplicaSet's pod-template-hash label)
// and the annotations; otherwise the ControllerRevision's own patch.
func (h *history) rollbackPatch(rev *Revision) (types.PatchType, []byte, error) {
	if h.kind != "Deployment" {
		return types.StrategicMergePatchType, h.raw[rev.Revision], nil
	}
	tmpl := rev.template.DeepCopy()
	delete(tmpl.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	annotations := map[string]string{}
	for k, v := range h.annotations {
		if rollbackAnnotationsToSkip[k] {
			annotations[k] = v
		}
	}
	for k, v := range h.rsMeta[rev.Revision] {
		if !rollbackAnnotationsToSkip[k] {
			annotations[k] = v
		}
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "replace", "path": "/spec/template", "value": tmpl},
		{"op": "replace", "path": "/metadata/annotations", "value": annotations},
	})
	return types.JSONPatchType, patch, err
}

// sameTemplate compares pod templates, ignoring the pod-template-hash label
// ReplicaSets add (kubectl's equalIgnoreHash).
func sameTemplate(a, b *corev1.PodTemplateSpec) bool {
	return equality.Semantic.DeepEqual(withoutHash(a), withoutHash(b))
}

func withoutHash(t *corev1.PodTemplateSpec) *corev1.PodTemplateSpec {
	c := t.DeepCopy()
	delete(c.Labels, appsv1.DefaultDeploymentUniqueLabelKey)
	if len(c.Labels) == 0 {
		c.Labels = nil
	}
	return c
}

func images(t *corev1.PodTemplateSpec) []string {
	var out []string
	for _, c := range t.Spec.InitContainers {
		out = append(out, c.Image)
	}
	for _, c := range t.Spec.Containers {
		out = append(out, c.Image)
	}
	return out
}

// templateYAML renders a pod template without the pod-template-hash label and
// the empty creationTimestamp a typed template carries.
func templateYAML(t *corev1.PodTemplateSpec) (string, error) {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(withoutHash(t))
	if err != nil {
		return "", err
	}
	if md, ok := m["metadata"].(map[string]any); ok {
		delete(md, "creationTimestamp")
		if len(md) == 0 {
			delete(m, "metadata")
		}
	}
	b, err := yaml.Marshal(m)
	return string(b), err
}

func templateDiff(a, b *corev1.PodTemplateSpec, from, to string) (string, error) {
	x, err := templateYAML(a)
	if err != nil {
		return "", err
	}
	y, err := templateYAML(b)
	if err != nil {
		return "", err
	}
	d := UnifiedDiff(x, y, 3)
	if d == "" {
		return "", nil
	}
	return fmt.Sprintf("--- spec.template (%s)\n+++ spec.template (%s)\n", from, to) + d, nil
}
