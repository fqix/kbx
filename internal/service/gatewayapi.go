package service

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/kube"
)

// gatewayGroup is the API group of the Gateway API.
const gatewayGroup = "gateway.networking.k8s.io"

// gatewayRoutes are the route types of the Gateway API, titled as in the
// details panel.
var gatewayRoutes = []struct{ title, resource string }{
	{"HTTPRoutes", "httproutes." + gatewayGroup},
	{"GRPCRoutes", "grpcroutes." + gatewayGroup},
	{"TLSRoutes", "tlsroutes." + gatewayGroup},
	{"TCPRoutes", "tcproutes." + gatewayGroup},
	{"UDPRoutes", "udproutes." + gatewayGroup},
}

// gatewayRelated adds the objects related to a Gateway API object: the
// Gateways of a GatewayClass; the class, ListenerSets and routes of a Gateway;
// the Gateway and routes of a ListenerSet; the parents and backend Services of
// a route; the Services a BackendTLSPolicy applies to. Other objects have none.
func (q *relatedQuery) gatewayRelated(ctx context.Context, obj *unstructured.Unstructured) {
	ns := obj.GetNamespace()
	self := types.NamespacedName{Namespace: ns, Name: obj.GetName()}
	gk := obj.GroupVersionKind().GroupKind()
	if gk.Group != gatewayGroup {
		return
	}
	switch gk.Kind {
	case "GatewayClass":
		q.addMatching(ctx, "Gateways", "gateways."+gatewayGroup, "", true, func(o *unstructured.Unstructured) bool {
			c, _, _ := unstructured.NestedString(o.Object, "spec", "gatewayClassName")
			return c == self.Name
		})
	case "Gateway":
		if c, _, _ := unstructured.NestedString(obj.Object, "spec", "gatewayClassName"); c != "" {
			q.addRefs(ctx, "GatewayClass", "gatewayclasses."+gatewayGroup, map[types.NamespacedName]bool{{Name: c}: true})
		}
		from, _, _ := unstructured.NestedString(obj.Object, "spec", "allowedListeners", "namespaces", "from")
		if lns, ok := attachNamespace(from, "None", ns); ok {
			q.addMatching(ctx, "ListenerSets", "listenersets."+gatewayGroup, lns, false, func(o *unstructured.Unstructured) bool {
				ref, _, _ := unstructured.NestedMap(o.Object, "spec", "parentRef")
				return objectRefs([]any{ref}, o.GetNamespace(), gatewayGroup, "Gateway", gatewayGroup, "Gateway")[self]
			})
		}
		q.addRoutes(ctx, obj, "Gateway")
	case "ListenerSet":
		ref, _, _ := unstructured.NestedMap(obj.Object, "spec", "parentRef")
		q.addRefs(ctx, "Gateways", "gateways."+gatewayGroup, objectRefs([]any{ref}, ns, gatewayGroup, "Gateway", gatewayGroup, "Gateway"))
		q.addRoutes(ctx, obj, "ListenerSet")
	case "HTTPRoute", "GRPCRoute", "TLSRoute", "TCPRoute", "UDPRoute":
		parents, _, _ := unstructured.NestedSlice(obj.Object, "spec", "parentRefs")
		q.addRefs(ctx, "Gateways", "gateways."+gatewayGroup, objectRefs(parents, ns, gatewayGroup, "Gateway", gatewayGroup, "Gateway"))
		q.addRefs(ctx, "ListenerSets", "listenersets."+gatewayGroup, objectRefs(parents, ns, gatewayGroup, "Gateway", gatewayGroup, "ListenerSet"))
		q.addRefs(ctx, "Services", "services", objectRefs(routeBackends(obj), ns, "", "Service", "", "Service"))
	case "BackendTLSPolicy":
		targets, _, _ := unstructured.NestedSlice(obj.Object, "spec", "targetRefs")
		q.addRefs(ctx, "Services", "services", objectRefs(targets, ns, "", "Service", "", "Service"))
	}
}

// addRoutes adds the routes of each type whose parentRefs name parent, a
// Gateway or ListenerSet, looking where its listeners allow routes from.
func (q *relatedQuery) addRoutes(ctx context.Context, parent *unstructured.Unstructured, kind string) {
	self := types.NamespacedName{Namespace: parent.GetNamespace(), Name: parent.GetName()}
	ns := routeNamespace(parent)
	for _, rt := range gatewayRoutes {
		q.addMatching(ctx, rt.title, rt.resource, ns, false, func(o *unstructured.Unstructured) bool {
			refs, _, _ := unstructured.NestedSlice(o.Object, "spec", "parentRefs")
			return objectRefs(refs, o.GetNamespace(), gatewayGroup, "Gateway", gatewayGroup, kind)[self]
		})
	}
}

// routeNamespace is where routes may attach to the listeners of a Gateway or
// ListenerSet: its own namespace, unless a listener allows others ("" then).
func routeNamespace(parent *unstructured.Unstructured) string {
	listeners, _, _ := unstructured.NestedSlice(parent.Object, "spec", "listeners")
	for _, l := range listeners {
		m, _ := l.(map[string]any)
		from, _, _ := unstructured.NestedString(m, "allowedRoutes", "namespaces", "from")
		if ns, _ := attachNamespace(from, "Same", parent.GetNamespace()); ns == "" {
			return ""
		}
	}
	return parent.GetNamespace()
}

// attachNamespace reads a Gateway API "from" field (All, Selector, Same or
// None, def when empty): the namespace to look in, "" for all, and false
// when nothing may attach.
func attachNamespace(from, def, own string) (string, bool) {
	if from == "" {
		from = def
	}
	switch from {
	case "None":
		return "", false
	case "Same":
		return own, true
	}
	return "", true
}

// routeBackends returns the backendRefs of every rule of a route.
func routeBackends(route *unstructured.Unstructured) []any {
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	var refs []any
	for _, r := range rules {
		m, _ := r.(map[string]any)
		b, _, _ := unstructured.NestedSlice(m, "backendRefs")
		refs = append(refs, b...)
	}
	return refs
}

// objectRefs reads Gateway API object references (parentRefs, backendRefs,
// targetRefs) and returns those to objects of group and kind. A reference
// without a group or kind has defGroup or defKind; one without a namespace is
// in ns.
func objectRefs(refs []any, ns, defGroup, defKind, group, kind string) map[types.NamespacedName]bool {
	out := map[types.NamespacedName]bool{}
	for _, r := range refs {
		m, _ := r.(map[string]any)
		if m == nil {
			continue
		}
		g, ok, _ := unstructured.NestedString(m, "group")
		if !ok {
			g = defGroup
		}
		k, _, _ := unstructured.NestedString(m, "kind")
		if k == "" {
			k = defKind
		}
		name, _, _ := unstructured.NestedString(m, "name")
		if g != group || k != kind || name == "" {
			continue
		}
		refNS, _, _ := unstructured.NestedString(m, "namespace")
		if refNS == "" {
			refNS = ns
		}
		out[types.NamespacedName{Namespace: refNS, Name: name}] = true
	}
	return out
}

// installed resolves resource, or reports false when the cluster does not
// serve it: types it lacks are left out of related objects rather than
// failing them.
func (q *relatedQuery) installed(resource string) (kube.Resource, bool) {
	if q.err != nil {
		return kube.Resource{}, false
	}
	r, err := kube.Resolve(q.cl, resource)
	if err != nil {
		if !meta.IsNoMatchError(err) {
			q.err = err
		}
		return kube.Resource{}, false
	}
	return r, true
}

// addRefs adds the objects of resource that refs name, if any; it looks in
// their namespace when they share one.
func (q *relatedQuery) addRefs(ctx context.Context, title, resource string, refs map[types.NamespacedName]bool) {
	if len(refs) == 0 {
		return
	}
	if _, ok := q.installed(resource); !ok {
		return
	}
	ns, first := "", true
	for r := range refs {
		if first {
			ns, first = r.Namespace, false
		} else if r.Namespace != ns {
			ns = ""
			break
		}
	}
	q.addAllowed(ctx, title, resource, ns, refs)
}

// addMatching adds the objects of resource in ns ("" for all) that match
// returns true for. The server selects custom resources by name and
// namespace only, so it reads them whole first. Unless always, it adds
// nothing when none matches.
func (q *relatedQuery) addMatching(ctx context.Context, title, resource, ns string, always bool, match func(*unstructured.Unstructured) bool) {
	r, ok := q.installed(resource)
	if !ok {
		return
	}
	list, err := q.cl.Dynamic.Resource(r.GVR).Namespace(ns).List(ctx, metav1.ListOptions{})
	if apierrors.IsForbidden(err) {
		return
	}
	if err != nil {
		q.err = fmt.Errorf("list %s: %w", strings.ToLower(title), err)
		return
	}
	refs := map[types.NamespacedName]bool{}
	for i := range list.Items {
		if o := &list.Items[i]; match(o) {
			refs[types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}] = true
		}
	}
	if len(refs) == 0 && !always {
		return
	}
	q.addAllowed(ctx, title, resource, ns, refs)
}

// addAllowed adds the objects of resource in ns that refs name. A type the
// user may not list is left out rather than failing the other groups: a role
// can allow some route types and not others.
func (q *relatedQuery) addAllowed(ctx context.Context, title, resource, ns string, refs map[types.NamespacedName]bool) {
	if q.err != nil {
		return
	}
	q.add(ctx, title, resource, ns, "", "", func(m metav1.ObjectMeta) bool {
		return refs[types.NamespacedName{Namespace: m.Namespace, Name: m.Name}]
	})
	if apierrors.IsForbidden(q.err) {
		q.err = nil
	}
}
