package service

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

func TestObjectRefs(t *testing.T) {
	parents := []any{
		map[string]any{"name": "gw"}, // defaults: Gateway in the route's namespace
		map[string]any{"name": "shared", "namespace": "infra", "sectionName": "https"},
		map[string]any{"group": gatewayGroup, "kind": "ListenerSet", "name": "ls"},
		map[string]any{"group": "", "kind": "Service", "name": "mesh"}, // a mesh parent, not a Gateway
		map[string]any{"kind": "Gateway"},                              // no name
		"not a map",
	}
	nn := func(ns, name string) types.NamespacedName { return types.NamespacedName{Namespace: ns, Name: name} }
	got := objectRefs(parents, "apps", gatewayGroup, "Gateway", gatewayGroup, "Gateway")
	if want := map[types.NamespacedName]bool{nn("apps", "gw"): true, nn("infra", "shared"): true}; !reflect.DeepEqual(got, want) {
		t.Errorf("gateways = %v, want %v", got, want)
	}
	got = objectRefs(parents, "apps", gatewayGroup, "Gateway", gatewayGroup, "ListenerSet")
	if want := map[types.NamespacedName]bool{nn("apps", "ls"): true}; !reflect.DeepEqual(got, want) {
		t.Errorf("listener sets = %v, want %v", got, want)
	}

	route := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"rules": []any{
		map[string]any{"backendRefs": []any{
			map[string]any{"name": "web", "port": int64(80)},
			map[string]any{"group": "gateway.envoyproxy.io", "kind": "Backend", "name": "ext"},
		}},
		map[string]any{"matches": []any{}}, // a rule without backends
		map[string]any{"backendRefs": []any{map[string]any{"kind": "Service", "name": "api", "namespace": "other"}}},
	}}}}
	got = objectRefs(routeBackends(route), "apps", "", "Service", "", "Service")
	if want := map[types.NamespacedName]bool{nn("apps", "web"): true, nn("other", "api"): true}; !reflect.DeepEqual(got, want) {
		t.Errorf("services = %v, want %v", got, want)
	}
}

func TestRouteNamespace(t *testing.T) {
	gateway := func(froms ...string) *unstructured.Unstructured {
		var listeners []any
		for _, f := range froms {
			l := map[string]any{"name": "l"}
			if f != "" {
				l["allowedRoutes"] = map[string]any{"namespaces": map[string]any{"from": f}}
			}
			listeners = append(listeners, l)
		}
		o := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"listeners": listeners}}}
		o.SetNamespace("infra")
		return o
	}
	for _, c := range []struct {
		froms []string
		want  string
	}{
		{nil, "infra"},
		{[]string{""}, "infra"}, // Same by default
		{[]string{"Same", ""}, "infra"},
		{[]string{"Same", "All"}, ""},
		{[]string{"Selector"}, ""},
	} {
		if got := routeNamespace(gateway(c.froms...)); got != c.want {
			t.Errorf("routeNamespace(%v) = %q, want %q", c.froms, got, c.want)
		}
	}
	// ListenerSets attach to a Gateway only if it allows them (None by default)
	for _, c := range []struct {
		from, ns string
		ok       bool
	}{{"", "", false}, {"None", "", false}, {"Same", "infra", true}, {"All", "", true}, {"Selector", "", true}} {
		if ns, ok := attachNamespace(c.from, "None", "infra"); ns != c.ns || ok != c.ok {
			t.Errorf("attachNamespace(%q) = %q, %v, want %q, %v", c.from, ns, ok, c.ns, c.ok)
		}
	}
}
