package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/sanitize"
)

// Change describes the effect of a write on one object.
type Change struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Action    string `json:"action"` // created, configured, unchanged, scaled, restarted, deleted
	DryRun    bool   `json:"dry_run"`
	Diff      string `json:"diff,omitempty"`
}

// WriteOptions applies to all writes.
type WriteOptions struct {
	DryRun       bool
	FieldManager string // e.g. "theseus" or "theseus-mcp"
	// ShowSecrets keeps Secret values in diffs; they are masked otherwise.
	ShowSecrets bool
	// Force takes over fields another manager owns (server-side apply conflicts).
	Force bool
	// Check vets each target before it is written (MCP policy); nil allows all.
	Check func(r Resource, namespace string) error
}

func (o WriteOptions) dryRun() []string {
	if o.DryRun {
		return []string{metav1.DryRunAll}
	}
	return nil
}

func (o WriteOptions) check(r Resource, ns string) error {
	if o.Check == nil {
		return nil
	}
	return o.Check(r, ns)
}

func client(cl *cluster.Clients, r Resource, ns string) dynamic.ResourceInterface {
	if r.Namespaced {
		return cl.Dynamic.Resource(r.GVR).Namespace(ns)
	}
	return cl.Dynamic.Resource(r.GVR)
}

// Apply server-side applies every object in a YAML or JSON manifest (several
// documents allowed). Objects without a namespace go to defaultNS. Every
// object is resolved and checked before the first one is written, so a
// policy denial changes nothing; an API error can still stop it midway.
func Apply(ctx context.Context, cl *cluster.Clients, manifest, defaultNS string, o WriteOptions) ([]Change, error) {
	objs, err := decodeManifest(manifest)
	if err != nil {
		return nil, err
	}
	if len(objs) == 0 {
		return nil, errors.New("the manifest contains no objects")
	}
	if defaultNS == "" {
		defaultNS = "default"
	}
	type target struct {
		obj *unstructured.Unstructured
		r   Resource
		ns  string
	}
	targets := make([]target, 0, len(objs))
	for _, obj := range objs {
		gvk := obj.GroupVersionKind()
		if sanitize.IsSecret(obj.GetAPIVersion(), obj.GetKind()) && sanitize.HasMaskedValues(obj.Object) {
			return nil, fmt.Errorf("Secret %s has masked values (***(N bytes)); put in the real values", obj.GetName())
		}
		mapping, err := cl.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
		if err != nil {
			cl.Mapper.Reset() // a CRD may have just been created
			if mapping, err = cl.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version); err != nil {
				return nil, fmt.Errorf("%s %s: %w", gvk.Kind, obj.GetName(), err)
			}
		}
		r := Resource{GVR: mapping.Resource, GVK: gvk, Namespaced: mapping.Scope.Name() == "namespace"}
		ns := ""
		if r.Namespaced {
			ns = obj.GetNamespace()
			if ns == "" {
				ns = defaultNS
				obj.SetNamespace(ns)
			}
		}
		if err := o.check(r, ns); err != nil {
			return nil, err
		}
		targets = append(targets, target{obj, r, ns})
	}
	var changes []Change
	for _, t := range targets {
		obj, r, ns, gvk := t.obj, t.r, t.ns, t.obj.GroupVersionKind()
		ri := client(cl, r, ns)
		before, err := ri.Get(ctx, obj.GetName(), metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			before, err = nil, nil
		}
		if err != nil {
			return changes, err
		}
		after, err := ri.Apply(ctx, obj.GetName(), obj, metav1.ApplyOptions{FieldManager: o.FieldManager, Force: o.Force, DryRun: o.dryRun()})
		if err != nil {
			return changes, fmt.Errorf("%s %s: %w", gvk.Kind, obj.GetName(), err)
		}
		diff, err := ObjectDiff(before, after, o.ShowSecrets)
		if err != nil {
			return changes, err
		}
		action := "configured"
		switch {
		case before == nil:
			action = "created"
		case diff == "":
			action = "unchanged"
		}
		changes = append(changes, Change{Kind: gvk.Kind, Namespace: ns, Name: obj.GetName(), Action: action, DryRun: o.DryRun, Diff: diff})
	}
	return changes, nil
}

// ManifestKinds returns the resource of each object in a manifest, as
// Resolve takes it (the lowercase kind and its group).
func ManifestKinds(manifest string) ([]string, error) {
	objs, err := decodeManifest(manifest)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(objs))
	for i, o := range objs {
		out[i] = KindResource(o.GetAPIVersion(), o.GetKind())
	}
	return out, nil
}

func decodeManifest(manifest string) ([]*unstructured.Unstructured, error) {
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewBufferString(manifest), 4096)
	var objs []*unstructured.Unstructured
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				return objs, nil
			}
			return nil, fmt.Errorf("parse manifest: %w", err)
		}
		if len(m) == 0 {
			continue // empty document
		}
		obj := &unstructured.Unstructured{Object: m}
		if obj.GetKind() == "" || obj.GetAPIVersion() == "" || obj.GetName() == "" {
			return nil, fmt.Errorf("every object needs apiVersion, kind and metadata.name")
		}
		if obj.IsList() {
			return nil, fmt.Errorf("%s: lists are not supported; put each object in its own document", obj.GetKind())
		}
		objs = append(objs, obj)
	}
}

// ObjectDiff diffs two versions of an object, ignoring fields the server
// changes on every write.
func ObjectDiff(before, after *unstructured.Unstructured, showSecrets bool) (string, error) {
	a, err := diffYAML(before, showSecrets)
	if err != nil {
		return "", err
	}
	b, err := diffYAML(after, showSecrets)
	if err != nil {
		return "", err
	}
	return UnifiedDiff(a, b, 3), nil
}

func diffYAML(obj *unstructured.Unstructured, showSecrets bool) (string, error) {
	if obj == nil {
		return "", nil
	}
	obj = obj.DeepCopy()
	sanitize.Object(obj, showSecrets)
	for _, f := range []string{"resourceVersion", "generation", "uid", "creationTimestamp"} {
		unstructured.RemoveNestedField(obj.Object, "metadata", f)
	}
	unstructured.RemoveNestedField(obj.Object, "status")
	b, err := yaml.Marshal(obj.Object)
	if err != nil {
		return "", fmt.Errorf("render yaml: %w", err)
	}
	return string(b), nil
}

// Scale sets the replicas of an object through its scale subresource.
func Scale(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, replicas int32, o WriteOptions) (Change, error) {
	if err := o.check(r, ns); err != nil {
		return Change{}, err
	}
	if replicas < 0 {
		return Change{}, errors.New("replicas must not be negative")
	}
	ri := client(cl, r, ns)
	cur, err := ri.Get(ctx, name, metav1.GetOptions{}, "scale")
	if err != nil {
		if _, gerr := ri.Get(ctx, name, metav1.GetOptions{}); gerr != nil {
			return Change{}, gerr // missing object, no access: say so plainly
		}
		return Change{}, fmt.Errorf("%s %s cannot be scaled (no scale subresource): %w", r.GVK.Kind, name, err)
	}
	old, _, _ := unstructured.NestedInt64(cur.Object, "spec", "replicas")
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"replicas": replicas}})
	if _, err := ri.Patch(ctx, name, types.MergePatchType, patch, metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}, "scale"); err != nil {
		return Change{}, err
	}
	return Change{
		Kind: r.GVK.Kind, Namespace: ns, Name: name, Action: "scaled", DryRun: o.DryRun,
		Diff: fmt.Sprintf("-spec.replicas: %d\n+spec.replicas: %d\n", old, replicas),
	}, nil
}

// restartable kinds have a pod template whose annotation change rolls them.
var restartable = map[schema.GroupKind]bool{
	{Group: "apps", Kind: "Deployment"}:  true,
	{Group: "apps", Kind: "StatefulSet"}: true,
	{Group: "apps", Kind: "DaemonSet"}:   true,
}

// Restart triggers a rolling restart, like `kubectl rollout restart`.
func Restart(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, o WriteOptions) (Change, error) {
	if !restartable[r.GVK.GroupKind()] {
		return Change{}, fmt.Errorf("%s cannot be restarted; use a Deployment, StatefulSet or DaemonSet", r.GVK.Kind)
	}
	if err := o.check(r, ns); err != nil {
		return Change{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
		"annotations": map[string]any{"kubectl.kubernetes.io/restartedAt": now},
	}}}})
	if _, err := client(cl, r, ns).Patch(ctx, name, types.StrategicMergePatchType, patch, metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()}); err != nil {
		return Change{}, err
	}
	return Change{Kind: r.GVK.Kind, Namespace: ns, Name: name, Action: "restarted", DryRun: o.DryRun,
		Diff: "+spec.template.metadata.annotations[kubectl.kubernetes.io/restartedAt]: " + now + "\n"}, nil
}

// Delete deletes one object; dependents are removed in the background.
func Delete(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, o WriteOptions) (Change, error) {
	if err := o.check(r, ns); err != nil {
		return Change{}, err
	}
	bg := metav1.DeletePropagationBackground
	if err := client(cl, r, ns).Delete(ctx, name, metav1.DeleteOptions{PropagationPolicy: &bg, DryRun: o.dryRun()}); err != nil {
		return Change{}, err
	}
	return Change{Kind: r.GVK.Kind, Namespace: ns, Name: name, Action: "deleted", DryRun: o.DryRun}, nil
}

// Edit changes an object by the difference between the YAML a user was shown
// (original) and their edit of it, like `kubectl edit`: only the fields the
// user changed are sent, as a JSON merge patch, so status updates and fields
// the view hides (managedFields, last-applied-configuration) are kept, and a
// concurrent change to other fields does not conflict.
func Edit(ctx context.Context, cl *cluster.Clients, r Resource, ns string, original, edited *unstructured.Unstructured, o WriteOptions) (Change, error) {
	if err := o.check(r, ns); err != nil {
		return Change{}, err
	}
	ri := client(cl, r, ns)
	name := original.GetName()
	ch := Change{Kind: original.GetKind(), Namespace: ns, Name: name, Action: "unchanged", DryRun: o.DryRun}
	// An edit that removes the annotations block, or leaves its key bare, clears
	// the annotations the user was shown one by one: a null for the whole map
	// would also drop the ones the view hides. A bare key counts even when none
	// was shown, as the only annotation may be a hidden one.
	if meta, ok := edited.Object["metadata"].(map[string]any); ok && meta["annotations"] == nil {
		shown, _, _ := unstructured.NestedMap(original.Object, "metadata", "annotations")
		if _, bare := meta["annotations"]; bare || shown != nil {
			edited = edited.DeepCopy()
			edited.Object["metadata"].(map[string]any)["annotations"] = map[string]any{}
		}
	}
	patch := MergePatch(original.Object, edited.Object)
	if len(patch) == 0 {
		return ch, nil
	}
	body, err := json.Marshal(patch)
	if err != nil {
		return Change{}, err
	}
	before, err := ri.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return Change{}, err
	}
	after, err := ri.Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{FieldManager: o.FieldManager, DryRun: o.dryRun()})
	if err != nil {
		return Change{}, err
	}
	if ch.Diff, err = ObjectDiff(before, after, o.ShowSecrets); err != nil {
		return Change{}, err
	}
	if ch.Diff != "" {
		ch.Action = "configured"
	}
	return ch, nil
}

// MergePatch returns the JSON merge patch (RFC 7386) that turns a into b:
// changed and added keys with their new values, removed keys as null; lists
// are replaced whole. It is empty when a and b are equal.
func MergePatch(a, b map[string]any) map[string]any {
	patch := map[string]any{}
	for k, bv := range b {
		av, ok := a[k]
		if !ok {
			patch[k] = bv
			continue
		}
		am, aIsMap := av.(map[string]any)
		bm, bIsMap := bv.(map[string]any)
		if aIsMap && bIsMap {
			if sub := MergePatch(am, bm); len(sub) > 0 {
				patch[k] = sub
			}
			continue
		}
		if !reflect.DeepEqual(av, bv) {
			patch[k] = bv
		}
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			patch[k] = nil
		}
	}
	return patch
}

// DecodeObject parses a single YAML or JSON object.
func DecodeObject(manifest string) (*unstructured.Unstructured, error) {
	objs, err := decodeManifest(manifest)
	if err != nil {
		return nil, err
	}
	if len(objs) != 1 {
		return nil, fmt.Errorf("expected one object, found %d", len(objs))
	}
	return objs[0], nil
}
