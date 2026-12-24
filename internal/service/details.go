package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/sanitize"
)

// Object returns an object for the details panel: without managedFields and
// the last-applied annotation, with Secret values masked.
func (s *BrowseService) Object(ctx context.Context, ref ObjectRef) (map[string]any, error) {
	_, _, ri, err := s.object(ctx, ref)
	if err != nil {
		return nil, err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	sanitize.Object(obj, false)
	return obj.Object, nil
}

// SecretValue is one value of a Secret.
type SecretValue struct {
	Text   string `json:"text"`   // Base64 if it is binary
	Binary bool   `json:"binary"` // no text
}

// SecretValue returns a value of a Secret unmasked, for the user who asked to
// see or copy it.
func (s *BrowseService) SecretValue(ctx context.Context, ref ObjectRef, key string) (SecretValue, error) {
	_, _, ri, err := s.object(ctx, ref)
	if err != nil {
		return SecretValue{}, err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return SecretValue{}, err
	}
	return secretValue(obj, key)
}

func secretValue(obj *unstructured.Unstructured, key string) (SecretValue, error) {
	if !sanitize.IsSecret(obj.GetAPIVersion(), obj.GetKind()) {
		return SecretValue{}, fmt.Errorf("%s %s is not a Secret", obj.GetKind(), obj.GetName())
	}
	enc, ok, err := unstructured.NestedString(obj.Object, "data", key)
	if err != nil || !ok {
		return SecretValue{}, fmt.Errorf("Secret %s has no key %q any more", obj.GetName(), key)
	}
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return SecretValue{}, fmt.Errorf("decode %q: %w", key, err)
	}
	if !utf8.Valid(b) {
		return SecretValue{Text: enc, Binary: true}, nil
	}
	return SecretValue{Text: string(b)}, nil
}

// RelatedGroup is a list of objects related to the one in the details panel,
// such as the pods of a Deployment or of a Node.
type RelatedGroup struct {
	Title    string    `json:"title"`
	Resource string    `json:"resource"` // to open a row
	Table    TableView `json:"table"`
}

// Related lists the objects related to one: the pods (and ReplicaSets or Jobs)
// of a workload, the pods behind a Service, selected by a
// PodDisruptionBudget or NetworkPolicy, on a Node or using a
// PersistentVolumeClaim, ResourceClaim or ResourceClaimTemplate, the
// ResourceSlices of a Node and the ResourceClaims of a Pod, the objects
// linked by Gateway API references (see gatewayRelated), and the bindings,
// policy and parameters of admission policies (see admissionRelated). Kinds
// without related objects return none.
func (s *BrowseService) Related(ctx context.Context, ref ObjectRef) ([]RelatedGroup, error) {
	cl, r, ri, err := s.object(ctx, ref)
	if err != nil {
		return nil, err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	ns, uid := obj.GetNamespace(), obj.GetUID()
	q := relatedQuery{s: s, cl: cl}
	switch r.GVK.GroupKind().String() {
	case "Deployment.apps", "ReplicaSet.apps", "StatefulSet.apps", "DaemonSet.apps", "Job.batch", "ReplicationController":
		sel, keep, err := workloadPods(obj)
		if err != nil {
			return nil, err
		}
		if r.GVK.Kind == "Deployment" {
			q.add(ctx, "ReplicaSets", "replicasets.v1.apps", ns, sel, "", ownedBy(uid))
		}
		q.add(ctx, "Pods", "pods", ns, sel, "", keep)
	case "PodDisruptionBudget.policy", "NetworkPolicy.networking.k8s.io":
		field := "selector"
		if r.GVK.Kind == "NetworkPolicy" {
			field = "podSelector"
		}
		// an empty selector selects every pod in the namespace; a PDB without one selects none
		if _, ok, _ := unstructured.NestedMap(obj.Object, "spec", field); ok {
			sel, err := selectorAt(obj, "spec", field)
			if err != nil {
				return nil, err
			}
			q.add(ctx, "Pods", "pods", ns, sel, "", nil)
		}
	case "CronJob.batch":
		q.add(ctx, "Jobs", "jobs.v1.batch", ns, "", "", ownedBy(uid))
	case "Service":
		sel, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "selector")
		if len(sel) > 0 { // a Service without a selector has its endpoints managed by hand
			q.add(ctx, "Pods", "pods", ns, labels.SelectorFromSet(sel).String(), "", nil)
		}
	case "Node":
		q.add(ctx, "Pods", "pods", "", "", fields.OneTermEqualSelector("spec.nodeName", obj.GetName()).String(), nil)
		if _, err := kube.Resolve(cl, resourceSlices); err == nil { // a cluster with DRA
			q.add(ctx, "Resource Slices", resourceSlices, "", "", fields.OneTermEqualSelector("spec.nodeName", obj.GetName()).String(), nil)
			// most nodes have no devices of DRA drivers: an empty group would only be noise
			if n := len(q.groups); q.err == nil && q.groups[n-1].Resource == resourceSlices && len(q.groups[n-1].Table.Rows) == 0 {
				q.groups = q.groups[:n-1]
			}
		}
	case "Pod":
		var p corev1.Pod
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &p); err != nil {
			return nil, fmt.Errorf("read pod: %w", err)
		}
		if names := podResourceClaims(p); len(names) > 0 {
			q.add(ctx, "Resource Claims", "resourceclaims.resource.k8s.io", ns, "", "", func(m metav1.ObjectMeta) bool { return names[m.Name] })
		}
	case "ResourceClaim.resource.k8s.io", "ResourceClaimTemplate.resource.k8s.io":
		pods, err := cl.Kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("list pods: %w", err)
		}
		names := map[string]bool{}
		for _, p := range pods.Items {
			if r.GVK.Kind == "ResourceClaim" && podResourceClaims(p)[obj.GetName()] || r.GVK.Kind == "ResourceClaimTemplate" && usesClaimTemplate(p, obj.GetName()) {
				names[p.Name] = true
			}
		}
		if len(names) > 0 {
			q.add(ctx, "Pods", "pods", ns, "", "", func(m metav1.ObjectMeta) bool { return names[m.Name] })
		}
	case "PersistentVolumeClaim":
		names, err := podsUsingClaim(ctx, cl, ns, obj.GetName())
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			q.add(ctx, "Pods", "pods", ns, "", "", func(m metav1.ObjectMeta) bool { return names[m.Name] })
		}
	default:
		q.gatewayRelated(ctx, obj)
		q.admissionRelated(ctx, obj)
	}
	return q.groups, q.err
}

const resourceSlices = "resourceslices.resource.k8s.io"

// podResourceClaims returns the names of the ResourceClaims a pod uses: named
// in its spec, or made for it from a template.
func podResourceClaims(p corev1.Pod) map[string]bool {
	names := map[string]bool{}
	for _, c := range p.Spec.ResourceClaims {
		if c.ResourceClaimName != nil {
			names[*c.ResourceClaimName] = true
		}
	}
	for _, s := range p.Status.ResourceClaimStatuses {
		if s.ResourceClaimName != nil {
			names[*s.ResourceClaimName] = true
		}
	}
	return names
}

// usesClaimTemplate reports whether a pod has claims made from a template.
func usesClaimTemplate(p corev1.Pod, template string) bool {
	for _, c := range p.Spec.ResourceClaims {
		if c.ResourceClaimTemplateName != nil && *c.ResourceClaimTemplateName == template {
			return true
		}
	}
	return false
}

// workloadPods tells which pods belong to a workload: those that match the
// label selector and that keep, unless it is nil, accepts.
func workloadPods(obj *unstructured.Unstructured) (selector string, keep func(metav1.ObjectMeta) bool, err error) {
	switch obj.GroupVersionKind().GroupKind().String() {
	case "Deployment.apps": // its ReplicaSets own the pods
		selector, err = selectorAt(obj, "spec", "selector")
		return selector, nil, err
	case "ReplicaSet.apps", "StatefulSet.apps", "DaemonSet.apps", "Job.batch":
		selector, err = selectorAt(obj, "spec", "selector")
		return selector, ownedBy(obj.GetUID()), err
	case "ReplicationController":
		sel, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "selector")
		return labels.SelectorFromSet(sel).String(), ownedBy(obj.GetUID()), nil
	}
	return "", nil, fmt.Errorf("%s is not a workload with pods of its own", obj.GetKind())
}

// relatedQuery collects related groups; the first error stops it.
type relatedQuery struct {
	s      *BrowseService
	cl     *cluster.Clients
	groups []RelatedGroup
	err    error
}

func (q *relatedQuery) add(ctx context.Context, title, resource, ns, labelSel, fieldSel string, keep func(metav1.ObjectMeta) bool) {
	if q.err != nil {
		return
	}
	r, err := kube.Resolve(q.cl, resource)
	if err != nil {
		q.err = err
		return
	}
	tbl, err := kube.FetchTable(ctx, q.cl, r, ns, "", kube.ListOptions{Limit: maxRows, LabelSelector: labelSel, FieldSelector: fieldSel})
	if err != nil {
		q.err = fmt.Errorf("list %s: %w", strings.ToLower(title), err)
		return
	}
	q.groups = append(q.groups, RelatedGroup{Title: title, Resource: resource, Table: tableView(tbl, r, keep, ExtraColumns{})})
}

// ownedBy keeps objects with a controller owner reference to uid.
func ownedBy(uid types.UID) func(metav1.ObjectMeta) bool {
	return func(m metav1.ObjectMeta) bool {
		for _, o := range m.OwnerReferences {
			if o.UID == uid {
				return true
			}
		}
		return false
	}
}

// selectorAt returns the metav1.LabelSelector at path as a label selector
// string; a missing or empty one selects everything ("").
func selectorAt(obj *unstructured.Unstructured, path ...string) (string, error) {
	raw, ok, _ := unstructured.NestedMap(obj.Object, path...)
	if !ok {
		return "", nil
	}
	var ls metav1.LabelSelector
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &ls); err != nil {
		return "", fmt.Errorf("read %s: %w", strings.Join(path, "."), err)
	}
	sel, err := metav1.LabelSelectorAsSelector(&ls)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", strings.Join(path, "."), err)
	}
	return sel.String(), nil
}

// podsUsingClaim returns the names of the pods in ns that mount the claim.
func podsUsingClaim(ctx context.Context, cl *cluster.Clients, ns, claim string) (map[string]bool, error) {
	pods, err := cl.Kube.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list pods: %w", err)
	}
	names := map[string]bool{}
	for _, p := range pods.Items {
		if usesClaim(p, claim) {
			names[p.Name] = true
		}
	}
	return names, nil
}

func usesClaim(p corev1.Pod, claim string) bool {
	for _, v := range p.Spec.Volumes {
		if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == claim {
			return true
		}
		// generic ephemeral volumes get a claim named <pod>-<volume>
		if v.Ephemeral != nil && p.Name+"-"+v.Name == claim {
			return true
		}
	}
	return false
}
