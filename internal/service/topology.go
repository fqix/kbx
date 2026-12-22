package service

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kube"
)

// Topology is how traffic reaches pods through a Gateway or an Ingress: a
// graph from the class through listeners or hosts and routes to Services
// and their pods. Read-only, so it works on every connection.
type Topology struct {
	Nodes    []TopologyNode `json:"nodes"`
	Edges    []TopologyEdge `json:"edges"`
	Warnings []string       `json:"warnings,omitempty"` // parts left out, such as types the user may not list
}

// TopologyNode is an object, or a part of one (a listener, a host), or the
// pods of a Service that are not shown.
type TopologyNode struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`               // Gateway, Listener, HTTPRoute, Host, Service, Pod, More...
	Resource  string `json:"resource,omitempty"` // to open it; "" for parts and for kinds Theseus does not resolve
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Detail    string `json:"detail,omitempty"` // ports, protocol, ready pods...
	Status    string `json:"status,omitempty"` // ok, warning, error or missing (referenced but not found); "" if unknown
}

// TopologyEdge links two nodes; Label is what selects the way, such as a
// path, a port or a weight.
type TopologyEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Label string `json:"label,omitempty"`
}

// maxTopologyPods are the pods shown for each Service; the others are
// counted in one node.
const maxTopologyPods = 5

// Topology returns the traffic graph of a Gateway or an Ingress.
func (s *BrowseService) Topology(ctx context.Context, ref ObjectRef) (Topology, error) {
	cl, r, ri, err := s.object(ctx, ref)
	if err != nil {
		return Topology{}, err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return Topology{}, err
	}
	g := newTopoGraph(&dynamicFetch{cl: cl, lists: map[string][]unstructured.Unstructured{}, denied: map[string]bool{}})
	switch r.GVK.GroupKind().String() {
	case "Gateway." + gatewayGroup:
		err = g.gateway(ctx, obj)
	case "Ingress.networking.k8s.io":
		err = g.ingress(ctx, obj)
	default:
		err = g.generic(ctx, topoObject{obj, ref.Resource})
	}
	if err != nil {
		return Topology{}, err
	}
	return g.t, nil
}

// topoFetch reads objects for a topology. list reports installed false for a
// type the cluster does not serve; a type the user may not list is empty,
// with a warning.
type topoFetch interface {
	list(ctx context.Context, resource, ns string) (items []unstructured.Unstructured, installed bool, err error)
	// resourceFor names the resource of a kind as kube.Resolve takes it
	// ("deployments.apps"); false when the cluster does not serve it.
	resourceFor(gvk schema.GroupVersionKind) (resource string, namespaced, ok bool)
	// refused reports whether the user may not list resource in ns: what is
	// not found there may still exist.
	refused(resource, ns string) bool
}

type dynamicFetch struct {
	cl     *cluster.Clients
	lists  map[string][]unstructured.Unstructured
	denied map[string]bool // lists the user may not read, by key
	warn   func(string)
}

func (f *dynamicFetch) refused(resource, ns string) bool { return f.denied[resource+"/"+ns] }

func (f *dynamicFetch) list(ctx context.Context, resource, ns string) ([]unstructured.Unstructured, bool, error) {
	key := resource + "/" + ns
	if l, ok := f.lists[key]; ok {
		return l, true, nil
	}
	r, err := kube.Resolve(f.cl, resource)
	if meta.IsNoMatchError(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	l, err := f.cl.Dynamic.Resource(r.GVR).Namespace(ns).List(ctx, metav1.ListOptions{})
	if apierrors.IsForbidden(err) {
		where := "all namespaces"
		if ns != "" {
			where = "namespace " + ns
		}
		f.warn(fmt.Sprintf("%s in %s: not allowed to list", resource, where))
		f.lists[key] = nil
		f.denied[key] = true
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("list %s: %w", resource, err)
	}
	f.lists[key] = l.Items
	return l.Items, true, nil
}

func (f *dynamicFetch) resourceFor(gvk schema.GroupVersionKind) (resource string, namespaced, ok bool) {
	m, err := f.cl.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return "", false, false
	}
	return strings.TrimSuffix(m.Resource.Resource+"."+m.Resource.Group, "."), m.Scope.Name() == meta.RESTScopeNameNamespace, true
}

// topoGraph builds a Topology, each node once.
type topoGraph struct {
	f     topoFetch
	t     Topology
	nodes map[string]int
	edges map[[2]string]int
}

func newTopoGraph(f topoFetch) *topoGraph {
	g := &topoGraph{f: f, t: Topology{Nodes: []TopologyNode{}, Edges: []TopologyEdge{}}, nodes: map[string]int{}, edges: map[[2]string]int{}}
	if d, ok := f.(*dynamicFetch); ok {
		d.warn = func(w string) { g.t.Warnings = append(g.t.Warnings, w) }
	}
	return g
}

func nodeID(kind, ns, name string) string { return kind + "/" + ns + "/" + name }

// node adds n unless it is there, and returns its ID.
func (g *topoGraph) node(n TopologyNode) string {
	if _, ok := g.nodes[n.ID]; !ok {
		g.nodes[n.ID] = len(g.t.Nodes)
		g.t.Nodes = append(g.t.Nodes, n)
	}
	return n.ID
}

// edge links two nodes, once: labels of the same link are joined, and one the
// other way around is left out (a static pod runs on the Node that owns it).
func (g *topoGraph) edge(from, to, label string) {
	k := [2]string{from, to}
	if i, ok := g.edges[k]; ok {
		e := &g.t.Edges[i]
		if label != "" && !slices.Contains(strings.Split(e.Label, ", "), label) {
			e.Label = strings.TrimPrefix(e.Label+", "+label, ", ")
		}
		return
	}
	if _, ok := g.edges[[2]string{to, from}]; ok {
		return
	}
	g.edges[k] = len(g.t.Edges)
	g.t.Edges = append(g.t.Edges, TopologyEdge{From: from, To: to, Label: label})
}

// unknown is the status of an object not found where the user may not look:
// it may well exist.
func (g *topoGraph) unknown(resource, ns string, n TopologyNode) TopologyNode {
	if n.Status == "missing" && g.f.refused(resource, ns) {
		n.Status = ""
	}
	return n
}

// find returns the object of resource named ns/name, or nil.
func (g *topoGraph) find(ctx context.Context, resource, ns, name string) (*unstructured.Unstructured, bool, error) {
	items, installed, err := g.f.list(ctx, resource, ns)
	if err != nil || !installed {
		return nil, installed, err
	}
	for i := range items {
		if items[i].GetName() == name && items[i].GetNamespace() == ns {
			return &items[i], true, nil
		}
	}
	return nil, true, nil
}

// objectNode is the node of an object, or a missing one where obj is nil.
func objectNode(kind, resource, ns, name string, obj *unstructured.Unstructured, status func(*unstructured.Unstructured) string) TopologyNode {
	n := TopologyNode{ID: nodeID(kind, ns, name), Kind: kind, Resource: resource, Namespace: ns, Name: name, Status: "missing"}
	if obj != nil {
		n.Status = ""
		if status != nil {
			n.Status = status(obj)
		}
	}
	return n
}

// conditionStatus is ok when the conditions of types are all True, error
// when one is False, "" when they are not reported.
func conditionStatus(conds []any, types ...string) string {
	seen := 0
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if !slices.Contains(types, fmt.Sprint(m["type"])) {
			continue
		}
		seen++
		if m["status"] == "False" {
			return "error"
		}
		if m["status"] != "True" {
			return "warning"
		}
	}
	if seen == 0 {
		return ""
	}
	return "ok"
}

func objectConditions(obj *unstructured.Unstructured, types ...string) string {
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	return conditionStatus(conds, types...)
}

// ---- Gateway

// routeProtocols are the listener protocols each route type attaches to.
var routeProtocols = map[string][]string{
	"HTTPRoute": {"HTTP", "HTTPS"},
	"GRPCRoute": {"HTTP", "HTTPS"},
	"TLSRoute":  {"TLS"},
	"TCPRoute":  {"TCP"},
	"UDPRoute":  {"UDP"},
}

type gatewayListener struct {
	id, name, protocol string
	port               int64
}

// gateway builds GatewayClass -> Gateway -> listeners -> routes -> Services -> pods.
// Routes attached through ListenerSets are not followed.
func (g *topoGraph) gateway(ctx context.Context, gw *unstructured.Unstructured) error {
	ns, name := gw.GetNamespace(), gw.GetName()
	gwID := g.node(TopologyNode{ID: nodeID("Gateway", ns, name), Kind: "Gateway", Resource: "gateways." + gatewayGroup, Namespace: ns, Name: name,
		Status: objectConditions(gw, "Accepted", "Programmed"), Detail: gatewayAddresses(gw)})
	if class, _, _ := unstructured.NestedString(gw.Object, "spec", "gatewayClassName"); class != "" {
		obj, _, err := g.find(ctx, "gatewayclasses."+gatewayGroup, "", class)
		if err != nil {
			return err
		}
		n := g.unknown("gatewayclasses."+gatewayGroup, "", objectNode("GatewayClass", "gatewayclasses."+gatewayGroup, "", class, obj, func(o *unstructured.Unstructured) string { return objectConditions(o, "Accepted") }))
		if obj != nil {
			n.Detail, _, _ = unstructured.NestedString(obj.Object, "spec", "controllerName")
		}
		g.edge(g.node(n), gwID, "")
	}

	// listeners, with what their status says
	listenerStatus := map[string]map[string]any{}
	sts, _, _ := unstructured.NestedSlice(gw.Object, "status", "listeners")
	for _, s := range sts {
		m, _ := s.(map[string]any)
		listenerStatus[fmt.Sprint(m["name"])] = m
	}
	var listeners []gatewayListener
	specs, _, _ := unstructured.NestedSlice(gw.Object, "spec", "listeners")
	for _, l := range specs {
		m, _ := l.(map[string]any)
		ln := gatewayListener{name: fmt.Sprint(m["name"]), protocol: fmt.Sprint(m["protocol"])}
		ln.port, _, _ = unstructured.NestedInt64(m, "port")
		ln.id = nodeID("Listener", ns, name+"/"+ln.name)
		detail := fmt.Sprintf("%s :%d", ln.protocol, ln.port)
		if h, _, _ := unstructured.NestedString(m, "hostname"); h != "" {
			detail += " " + h
		}
		status := ""
		if st := listenerStatus[ln.name]; st != nil {
			conds, _, _ := unstructured.NestedSlice(st, "conditions")
			status = conditionStatus(conds, "Accepted", "Programmed", "ResolvedRefs")
			if n, ok, _ := unstructured.NestedInt64(st, "attachedRoutes"); ok {
				detail += fmt.Sprintf(" (%d routes)", n)
			}
		}
		g.node(TopologyNode{ID: ln.id, Kind: "Listener", Namespace: ns, Name: ln.name, Detail: detail, Status: status})
		g.edge(gwID, ln.id, "")
		listeners = append(listeners, ln)
	}

	// routes whose parentRefs name this Gateway, from where its listeners allow
	routeNS := routeNamespace(gw)
	for _, rt := range gatewayRoutes {
		items, installed, err := g.f.list(ctx, rt.resource, routeNS)
		if err != nil {
			return err
		}
		if !installed {
			continue
		}
		for i := range items {
			if err := g.gatewayRoute(ctx, &items[i], rt.resource, gw, listeners); err != nil {
				return err
			}
		}
	}
	return nil
}

// gatewayRoute adds a route if it names the Gateway, linked from the
// listeners it attaches to, and its backends.
func (g *topoGraph) gatewayRoute(ctx context.Context, route *unstructured.Unstructured, resource string, gw *unstructured.Unstructured, listeners []gatewayListener) error {
	kind := route.GetKind()
	rns := route.GetNamespace()
	parents, _, _ := unstructured.NestedSlice(route.Object, "spec", "parentRefs")
	var from []string
	for _, p := range parents {
		m, _ := p.(map[string]any)
		if !objectRefs([]any{m}, rns, gatewayGroup, "Gateway", gatewayGroup, "Gateway")[gwRef(gw)] {
			continue
		}
		section, _, _ := unstructured.NestedString(m, "sectionName")
		port, hasPort, _ := unstructured.NestedInt64(m, "port")
		for _, l := range listeners {
			if section != "" && l.name != section || hasPort && l.port != port {
				continue
			}
			if section == "" && !slices.Contains(routeProtocols[kind], l.protocol) {
				continue // a route attaches only to listeners of its protocol
			}
			from = append(from, l.id)
		}
		if len(listeners) == 0 {
			from = append(from, nodeID("Gateway", gw.GetNamespace(), gw.GetName()))
		}
	}
	if len(from) == 0 {
		return nil
	}
	n := TopologyNode{ID: nodeID(kind, rns, route.GetName()), Kind: kind, Resource: resource, Namespace: rns, Name: route.GetName(),
		Status: routeStatus(route, gw)}
	if hosts, _, _ := unstructured.NestedStringSlice(route.Object, "spec", "hostnames"); len(hosts) > 0 {
		n.Detail = strings.Join(hosts, ", ")
	}
	id := g.node(n)
	for _, f := range from {
		g.edge(f, id, "")
	}
	rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
	for _, r := range rules {
		rule, _ := r.(map[string]any)
		match := ruleMatch(kind, rule)
		backends, _, _ := unstructured.NestedSlice(rule, "backendRefs")
		for _, b := range backends {
			ref, _ := b.(map[string]any)
			if err := g.backendRef(ctx, id, rns, ref, match, len(backends) > 1); err != nil {
				return err
			}
		}
	}
	return nil
}

func gwRef(gw *unstructured.Unstructured) types.NamespacedName {
	return types.NamespacedName{Namespace: gw.GetNamespace(), Name: gw.GetName()}
}

// routeStatus reads the route's status for this Gateway: Accepted and
// ResolvedRefs.
func routeStatus(route, gw *unstructured.Unstructured) string {
	parents, _, _ := unstructured.NestedSlice(route.Object, "status", "parents")
	for _, p := range parents {
		m, _ := p.(map[string]any)
		ref, _ := m["parentRef"].(map[string]any)
		if objectRefs([]any{ref}, route.GetNamespace(), gatewayGroup, "Gateway", gatewayGroup, "Gateway")[gwRef(gw)] {
			conds, _, _ := unstructured.NestedSlice(m, "conditions")
			return conditionStatus(conds, "Accepted", "ResolvedRefs")
		}
	}
	return ""
}

// ruleMatch is what selects a rule of a route, for the edge to its backends:
// the paths of an HTTPRoute, the services and methods of a GRPCRoute.
func ruleMatch(kind string, rule map[string]any) string {
	matches, _, _ := unstructured.NestedSlice(rule, "matches")
	var parts []string
	for _, mm := range matches {
		m, _ := mm.(map[string]any)
		switch kind {
		case "HTTPRoute":
			if v, ok, _ := unstructured.NestedString(m, "path", "value"); ok {
				parts = append(parts, v)
			}
		case "GRPCRoute":
			svc, _, _ := unstructured.NestedString(m, "method", "service")
			method, _, _ := unstructured.NestedString(m, "method", "method")
			if svc != "" || method != "" {
				parts = append(parts, strings.Trim(svc+"/"+method, "/"))
			}
		}
	}
	if len(parts) == 0 && kind == "HTTPRoute" {
		return "/"
	}
	return strings.Join(parts, " ")
}

// backendRef adds a backend of a route: a Service with its pods, or another
// kind as it is named. The weight is shown where a rule splits traffic: the
// API server sets 1 on every backend.
func (g *topoGraph) backendRef(ctx context.Context, from, ns string, ref map[string]any, match string, split bool) error {
	group, _, _ := unstructured.NestedString(ref, "group")
	kind, _, _ := unstructured.NestedString(ref, "kind")
	name, _, _ := unstructured.NestedString(ref, "name")
	if kind == "" {
		kind = "Service"
	}
	if refNS, _, _ := unstructured.NestedString(ref, "namespace"); refNS != "" {
		ns = refNS
	}
	label := match
	if port, ok, _ := unstructured.NestedInt64(ref, "port"); ok {
		label = strings.TrimSpace(label + " :" + strconv.FormatInt(port, 10))
	}
	if w, ok, _ := unstructured.NestedInt64(ref, "weight"); ok && split {
		label = strings.TrimSpace(fmt.Sprintf("%s w=%d", label, w))
	}
	if group != "" || kind != "Service" {
		g.edge(from, g.node(TopologyNode{ID: nodeID(kind, ns, name), Kind: kind, Namespace: ns, Name: name}), label)
		return nil
	}
	id, err := g.service(ctx, ns, name)
	if err != nil {
		return err
	}
	g.edge(from, id, label)
	return nil
}

func gatewayAddresses(gw *unstructured.Unstructured) string {
	addrs, _, _ := unstructured.NestedSlice(gw.Object, "status", "addresses")
	var out []string
	for _, a := range addrs {
		m, _ := a.(map[string]any)
		out = append(out, fmt.Sprint(m["value"]))
	}
	return strings.Join(out, ", ")
}

// ---- Services and pods

// service adds a Service and its pods; a Service that is not there is
// missing.
func (g *topoGraph) service(ctx context.Context, ns, name string) (string, error) {
	id := nodeID("Service", ns, name)
	if _, ok := g.nodes[id]; ok {
		return id, nil
	}
	svc, _, err := g.find(ctx, "services", ns, name)
	if err != nil {
		return "", err
	}
	n := g.unknown("services", ns, objectNode("Service", "services", ns, name, svc, nil))
	if svc == nil {
		return g.node(n), nil
	}
	typ, _, _ := unstructured.NestedString(svc.Object, "spec", "type")
	ports, _, _ := unstructured.NestedSlice(svc.Object, "spec", "ports")
	var ps []string
	for _, p := range ports {
		m, _ := p.(map[string]any)
		ps = append(ps, fmt.Sprintf("%v", m["port"]))
	}
	n.Detail = strings.TrimSpace(typ + " " + strings.Join(ps, ","))
	sel, _, _ := unstructured.NestedStringMap(svc.Object, "spec", "selector")
	if len(sel) == 0 { // its endpoints are kept by hand
		return g.node(n), nil
	}
	pods, _, err := g.f.list(ctx, "pods", ns)
	if err != nil {
		return "", err
	}
	selector := labels.SelectorFromSet(sel)
	var matched []*unstructured.Unstructured
	for i := range pods {
		if selector.Matches(labels.Set(pods[i].GetLabels())) {
			matched = append(matched, &pods[i])
		}
	}
	slices.SortFunc(matched, func(a, b *unstructured.Unstructured) int { return strings.Compare(a.GetName(), b.GetName()) })
	ready := 0
	for _, p := range matched {
		if podStatusOf(p) == "ok" {
			ready++
		}
	}
	if ready < len(matched) || len(matched) == 0 {
		n.Status = "warning"
	} else {
		n.Status = "ok"
	}
	n.Detail = strings.TrimSpace(fmt.Sprintf("%s, %d/%d ready", n.Detail, ready, len(matched)))
	id = g.node(n)
	for i, p := range matched {
		if i == maxTopologyPods {
			more := g.node(TopologyNode{ID: "More/" + id, Kind: "More", Namespace: ns, Name: fmt.Sprintf("+%d", len(matched)-maxTopologyPods)})
			g.edge(id, more, "")
			break
		}
		g.edge(id, g.node(TopologyNode{ID: nodeID("Pod", ns, p.GetName()), Kind: "Pod", Resource: "pods", Namespace: ns, Name: p.GetName(), Status: podStatusOf(p)}), "")
	}
	return id, nil
}

// podStatusOf is ok for a ready pod, warning while it is pending or not
// ready, error when it failed.
func podStatusOf(p *unstructured.Unstructured) string {
	phase, _, _ := unstructured.NestedString(p.Object, "status", "phase")
	switch phase {
	case "Failed":
		return "error"
	case "Succeeded":
		return ""
	}
	if objectConditions(p, "Ready") == "ok" {
		return "ok"
	}
	return "warning"
}

// ---- Ingress

// ingress builds IngressClass -> Ingress -> hosts -> Services -> pods, with
// the TLS Secrets of hosts.
func (g *topoGraph) ingress(ctx context.Context, ing *unstructured.Unstructured) error {
	ns, name := ing.GetNamespace(), ing.GetName()
	n := TopologyNode{ID: nodeID("Ingress", ns, name), Kind: "Ingress", Resource: "ingresses.networking.k8s.io", Namespace: ns, Name: name}
	lbs, _, _ := unstructured.NestedSlice(ing.Object, "status", "loadBalancer", "ingress")
	var addrs []string
	for _, lb := range lbs {
		m, _ := lb.(map[string]any)
		ip, _, _ := unstructured.NestedString(m, "ip")
		host, _, _ := unstructured.NestedString(m, "hostname")
		addrs = append(addrs, cmp.Or(ip, host))
	}
	n.Detail = strings.Join(addrs, ", ")
	ingID := g.node(n)

	class, _, _ := unstructured.NestedString(ing.Object, "spec", "ingressClassName")
	if class == "" {
		class = ing.GetAnnotations()["kubernetes.io/ingress.class"]
	}
	if class != "" {
		obj, _, err := g.find(ctx, "ingressclasses.networking.k8s.io", "", class)
		if err != nil {
			return err
		}
		cn := g.unknown("ingressclasses.networking.k8s.io", "", objectNode("IngressClass", "ingressclasses.networking.k8s.io", "", class, obj, nil))
		if obj != nil {
			cn.Detail, _, _ = unstructured.NestedString(obj.Object, "spec", "controller")
		}
		g.edge(g.node(cn), ingID, "")
	}

	tls, _, _ := unstructured.NestedSlice(ing.Object, "spec", "tls")
	secretOf := map[string]string{}
	for _, t := range tls {
		m, _ := t.(map[string]any)
		secret, _, _ := unstructured.NestedString(m, "secretName")
		hosts, _, _ := unstructured.NestedStringSlice(m, "hosts")
		for _, h := range hosts {
			secretOf[h] = secret
		}
	}
	if b, ok, _ := unstructured.NestedMap(ing.Object, "spec", "defaultBackend"); ok {
		if err := g.ingressBackend(ctx, ingID, ns, b, "default"); err != nil {
			return err
		}
	}
	rules, _, _ := unstructured.NestedSlice(ing.Object, "spec", "rules")
	for _, r := range rules {
		rule, _ := r.(map[string]any)
		host, _, _ := unstructured.NestedString(rule, "host")
		shown := host
		if shown == "" {
			shown = "*"
		}
		hostID := g.node(TopologyNode{ID: nodeID("Host", ns, name+"/"+shown), Kind: "Host", Namespace: ns, Name: shown})
		g.edge(ingID, hostID, "")
		if secret := secretOf[host]; secret != "" {
			g.edge(hostID, g.node(TopologyNode{ID: nodeID("Secret", ns, secret), Kind: "Secret", Resource: "secrets", Namespace: ns, Name: secret, Detail: "TLS"}), "TLS")
		}
		paths, _, _ := unstructured.NestedSlice(rule, "http", "paths")
		for _, p := range paths {
			m, _ := p.(map[string]any)
			path, _, _ := unstructured.NestedString(m, "path")
			if path == "" {
				path = "/"
			}
			b, _, _ := unstructured.NestedMap(m, "backend")
			if err := g.ingressBackend(ctx, hostID, ns, b, path); err != nil {
				return err
			}
		}
	}
	return nil
}

// ingressBackend adds the Service (or resource) of an Ingress backend.
func (g *topoGraph) ingressBackend(ctx context.Context, from, ns string, b map[string]any, label string) error {
	if svc, ok, _ := unstructured.NestedMap(b, "service"); ok {
		name, _, _ := unstructured.NestedString(svc, "name")
		if num, ok, _ := unstructured.NestedInt64(svc, "port", "number"); ok {
			label += " :" + strconv.FormatInt(num, 10)
		} else if pn, _, _ := unstructured.NestedString(svc, "port", "name"); pn != "" {
			label += " :" + pn
		}
		id, err := g.service(ctx, ns, name)
		if err != nil {
			return err
		}
		g.edge(from, id, label)
		return nil
	}
	if res, ok, _ := unstructured.NestedMap(b, "resource"); ok {
		kind, _, _ := unstructured.NestedString(res, "kind")
		name, _, _ := unstructured.NestedString(res, "name")
		g.edge(from, g.node(TopologyNode{ID: nodeID(kind, ns, name), Kind: kind, Namespace: ns, Name: name}), label)
	}
	return nil
}
