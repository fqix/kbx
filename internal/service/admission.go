package service

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// admissionGroup is the API group of admission policies and webhooks.
const admissionGroup = "admissionregistration.k8s.io"

// admissionPolicies maps the kinds of admission policies and their bindings
// to the resources of the other side.
var admissionPolicies = map[string]string{
	"ValidatingAdmissionPolicy":        "validatingadmissionpolicybindings." + admissionGroup,
	"MutatingAdmissionPolicy":          "mutatingadmissionpolicybindings." + admissionGroup,
	"ValidatingAdmissionPolicyBinding": "validatingadmissionpolicies." + admissionGroup,
	"MutatingAdmissionPolicyBinding":   "mutatingadmissionpolicies." + admissionGroup,
}

// admissionRelated adds the objects related to an admission policy (its
// bindings) or binding (its policy and the parameters its paramRef selects).
// Other objects have none.
func (q *relatedQuery) admissionRelated(ctx context.Context, obj *unstructured.Unstructured) {
	gk := obj.GroupVersionKind().GroupKind()
	other := admissionPolicies[gk.Kind]
	if gk.Group != admissionGroup || other == "" {
		return
	}
	switch gk.Kind {
	case "ValidatingAdmissionPolicy", "MutatingAdmissionPolicy":
		q.addMatching(ctx, gk.Kind+"Bindings", other, "", true, func(o *unstructured.Unstructured) bool {
			p, _, _ := unstructured.NestedString(o.Object, "spec", "policyName")
			return p == obj.GetName()
		})
	default:
		policy, _, _ := unstructured.NestedString(obj.Object, "spec", "policyName")
		if policy == "" {
			return
		}
		q.addRefs(ctx, gk.Kind[:len(gk.Kind)-len("Binding")], other, map[types.NamespacedName]bool{{Name: policy}: true})
		q.addParams(ctx, obj, other, policy)
	}
}

// addParams adds the parameter objects a binding's paramRef selects, of the
// paramKind of its policy. A policy that is gone, has no paramKind or names a
// kind the cluster lacks adds nothing.
func (q *relatedQuery) addParams(ctx context.Context, binding *unstructured.Unstructured, policies, policy string) {
	ref, ok, _ := unstructured.NestedMap(binding.Object, "spec", "paramRef")
	if !ok {
		return
	}
	r, ok := q.installed(policies)
	if !ok {
		return
	}
	p, err := q.cl.Dynamic.Resource(r.GVR).Get(ctx, policy, metav1.GetOptions{})
	if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
		return
	}
	if err != nil {
		q.err = fmt.Errorf("get policy %s: %w", policy, err)
		return
	}
	apiVersion, _, _ := unstructured.NestedString(p.Object, "spec", "paramKind", "apiVersion")
	kind, _, _ := unstructured.NestedString(p.Object, "spec", "paramKind", "kind")
	gv, err := schema.ParseGroupVersion(apiVersion)
	if kind == "" || err != nil {
		return
	}
	mapping, err := q.cl.Mapper.RESTMapping(gv.WithKind(kind).GroupKind(), gv.Version)
	if meta.IsNoMatchError(err) {
		return
	}
	if err != nil {
		q.err = fmt.Errorf("resolve %s: %w", kind, err)
		return
	}
	resource := mapping.Resource.Resource
	if gv.Group != "" {
		resource += "." + gv.Version + "." + gv.Group
	}
	ns, labelSel, fieldSel, err := paramSelectors(ref, mapping.Scope.Name() == meta.RESTScopeNameNamespace)
	if err != nil {
		q.err = err
		return
	}
	q.add(ctx, "Params", resource, ns, labelSel, fieldSel, nil)
	if apierrors.IsForbidden(q.err) {
		q.err = nil
	}
}

// paramSelectors reads a binding's paramRef: the namespace to look in ("" for
// all) and the selectors of the parameter objects. A namespaced parameter
// without a namespace is looked up in the namespace of each request, so it
// may be in any.
func paramSelectors(ref map[string]any, namespaced bool) (ns, labelSel, fieldSel string, err error) {
	if namespaced {
		ns, _, _ = unstructured.NestedString(ref, "namespace")
	}
	if name, _, _ := unstructured.NestedString(ref, "name"); name != "" {
		return ns, "", fields.OneTermEqualSelector("metadata.name", name).String(), nil
	}
	// an empty selector matches every object of the kind
	labelSel, err = selectorAt(&unstructured.Unstructured{Object: ref}, "selector")
	return ns, labelSel, "", err
}
