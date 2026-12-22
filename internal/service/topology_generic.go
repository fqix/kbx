package service

import (
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// The topology of any other object follows the references Theseus knows,
// up to topologyDepth steps each way: "down" to what it owns, selects or
// uses, "up" to what owns, selects, routes to or uses it. Edges always point
// down: owner to owned, Service to pod, pod to what it mounts.

const (
	topologyDepth    = 2
	maxTopologyNodes = 150
)

// topoObject is an object of the graph with its resource name.
type topoObject struct {
	obj      *unstructured.Unstructured
	resource string
}

// topoLink is a neighbor: an object found, or one referenced by name that
// may be missing.
type topoLink struct {
	resource, kind, ns, name string
	obj                      *unstructured.Unstructured
	label                    string
}

// generic builds the graph around root.
func (g *topoGraph) generic(ctx context.Context, root topoObject) error {
	rootID := g.objectNode(root)
	type step struct {
		o     topoObject
		id    string
		depth int
	}
	for _, down := range []bool{true, false} {
		queue := []step{{root, rootID, 0}}
		seen := map[string]bool{rootID: true}
		for len(queue) > 0 {
			s := queue[0]
			queue = queue[1:]
			if s.depth == topologyDepth || s.depth > 0 && sharedKinds[s.o.obj.GetKind()] {
				continue
			}
			links, err := g.links(ctx, s.o, down)
			if err != nil {
				return err
			}
			pods := 0
			for _, l := range links {
				if len(g.t.Nodes) >= maxTopologyNodes {
					g.t.Warnings = append(g.t.Warnings, fmt.Sprintf("the graph stops at %d objects", maxTopologyNodes))
					return nil
				}
				if l.kind == "Pod" && down {
					if pods++; pods > maxTopologyPods {
						more := g.node(TopologyNode{ID: "More/" + s.id, Kind: "More", Namespace: l.ns})
						g.t.Nodes[g.nodes[more]].Name = fmt.Sprintf("+%d", pods-maxTopologyPods)
						g.edge(s.id, more, "")
						continue
					}
				}
				id := g.linkNode(l)
				if down {
					g.edge(s.id, id, l.label)
				} else {
					g.edge(id, s.id, l.label)
				}
				if l.obj != nil && !seen[id] {
					seen[id] = true
					queue = append(queue, step{topoObject{l.obj, l.resource}, id, s.depth + 1})
				}
			}
		}
	}
	return nil
}

// objectNode adds the node of an object found.
func (g *topoGraph) objectNode(o topoObject) string {
	kind := o.obj.GetKind()
	n := TopologyNode{ID: nodeID(kind, o.obj.GetNamespace(), o.obj.GetName()), Kind: kind, Resource: o.resource,
		Namespace: o.obj.GetNamespace(), Name: o.obj.GetName(), Status: genericStatus(o.obj)}
	return g.node(n)
}

// linkNode adds the node of a link, missing when it names nothing.
func (g *topoGraph) linkNode(l topoLink) string {
	if l.obj != nil {
		return g.objectNode(topoObject{l.obj, l.resource})
	}
	n := TopologyNode{ID: nodeID(l.kind, l.ns, l.name), Kind: l.kind, Resource: l.resource, Namespace: l.ns, Name: l.name}
	if l.resource != "" {
		n.Status = "missing"
	}
	return g.node(g.unknown(l.resource, l.ns, n))
}

// genericStatus colors the kinds whose health is plain to read.
func genericStatus(o *unstructured.Unstructured) string {
	switch o.GetKind() {
	case "Pod":
		return podStatusOf(o)
	case "Deployment", "StatefulSet", "ReplicaSet", "DaemonSet":
		want, ok, _ := unstructured.NestedInt64(o.Object, "spec", "replicas")
		if !ok {
			want = 1
		}
		ready, _, _ := unstructured.NestedInt64(o.Object, "status", "readyReplicas")
		if o.GetKind() == "DaemonSet" {
			want, _, _ = unstructured.NestedInt64(o.Object, "status", "desiredNumberScheduled")
			ready, _, _ = unstructured.NestedInt64(o.Object, "status", "numberReady")
		}
		if ready >= want {
			return "ok"
		}
		return "warning"
	case "PersistentVolumeClaim", "PersistentVolume":
		phase, _, _ := unstructured.NestedString(o.Object, "status", "phase")
		switch phase {
		case "Bound":
			return "ok"
		case "Lost", "Failed":
			return "error"
		}
		return "warning"
	case "Node":
		return objectConditions(o, "Ready")
	}
	return ""
}

// lookup finds an object referenced by name; obj stays nil when it is not
// there or its type is not served.
func (g *topoGraph) lookup(ctx context.Context, resource, kind, ns, name, label string) (topoLink, error) {
	l := topoLink{resource: resource, kind: kind, ns: ns, name: name, label: label}
	obj, installed, err := g.find(ctx, resource, ns, name)
	if !installed {
		l.resource = ""
	}
	l.obj = obj
	return l, err
}

// listed returns the objects of resource in ns that keep returns true for.
func (g *topoGraph) listed(ctx context.Context, resource, ns, label string, keep func(*unstructured.Unstructured) bool) ([]topoLink, error) {
	items, _, err := g.f.list(ctx, resource, ns)
	if err != nil {
		return nil, err
	}
	var out []topoLink
	for i := range items {
		if keep(&items[i]) {
			o := &items[i]
			out = append(out, topoLink{resource: resource, kind: o.GetKind(), ns: o.GetNamespace(), name: o.GetName(), obj: o, label: label})
		}
	}
	slices.SortFunc(out, func(a, b topoLink) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// sharedKinds are used by many unrelated objects: they are followed only from
// themselves, or a pod's graph would list every pod on its node.
var sharedKinds = map[string]bool{"Node": true, "StorageClass": true, "IngressClass": true, "GatewayClass": true, "Namespace": true}

// ownedChildren are the types each controller owns.
var ownedChildren = map[string][]string{
	"Deployment.apps":       {"replicasets.apps"},
	"ReplicaSet.apps":       {"pods"},
	"StatefulSet.apps":      {"pods", "persistentvolumeclaims"},
	"DaemonSet.apps":        {"pods"},
	"Job.batch":             {"pods"},
	"CronJob.batch":         {"jobs.batch"},
	"ReplicationController": {"pods"},
}

// operatorChildren are looked for among the objects a custom resource owns.
var operatorChildren = []string{"deployments.apps", "statefulsets.apps", "daemonsets.apps", "jobs.batch", "pods", "services", "configmaps", "persistentvolumeclaims"}

// links returns the neighbors of an object, down or up.
func (g *topoGraph) links(ctx context.Context, o topoObject, down bool) ([]topoLink, error) {
	obj := o.obj
	ns := obj.GetNamespace()
	gk := obj.GroupVersionKind().GroupKind()
	var out []topoLink
	add := func(l []topoLink, err error) error {
		out = append(out, l...)
		return err
	}
	one := func(l topoLink, err error) error {
		out = append(out, l)
		return err
	}
	var err error
	if down {
		// what it owns
		children, known := ownedChildren[gk.String()]
		if !known && isCustomGroup(gk.Group) && ns != "" {
			children = operatorChildren
		}
		owned := ownedBy(obj.GetUID())
		for _, c := range children {
			if err = add(g.listed(ctx, c, ns, "", func(o *unstructured.Unstructured) bool {
				return owned(metav1.ObjectMeta{OwnerReferences: o.GetOwnerReferences()})
			})); err != nil {
				return nil, err
			}
		}
		switch gk.String() {
		case "Service":
			if sel, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "selector"); len(sel) > 0 {
				err = add(g.selected(ctx, "pods", ns, labels.SelectorFromSet(sel)))
			}
		case "PodDisruptionBudget.policy", "NetworkPolicy.networking.k8s.io":
			field := "selector"
			if gk.Kind == "NetworkPolicy" {
				field = "podSelector"
			}
			if _, ok, _ := unstructured.NestedMap(obj.Object, "spec", field); ok {
				sel, serr := selectorAt(obj, "spec", field)
				if serr != nil {
					return nil, serr
				}
				s, _ := labels.Parse(sel)
				err = add(g.selected(ctx, "pods", ns, s))
			}
		case "Pod":
			err = add(g.podUses(ctx, obj))
		case "PersistentVolumeClaim":
			if v, _, _ := unstructured.NestedString(obj.Object, "spec", "volumeName"); v != "" {
				if err = one(g.lookup(ctx, "persistentvolumes", "PersistentVolume", "", v, "")); err != nil {
					return nil, err
				}
			}
			err = add(g.storageClass(ctx, obj))
		case "PersistentVolume":
			err = add(g.storageClass(ctx, obj))
		case "HorizontalPodAutoscaler.autoscaling":
			ref, _, _ := unstructured.NestedMap(obj.Object, "spec", "scaleTargetRef")
			api, _, _ := unstructured.NestedString(ref, "apiVersion")
			kind, _, _ := unstructured.NestedString(ref, "kind")
			name, _, _ := unstructured.NestedString(ref, "name")
			if res, _, ok := g.resourceFor(api, kind); ok {
				err = one(g.lookup(ctx, res, kind, ns, name, "scales"))
			}
		case "Ingress.networking.k8s.io":
			for name, label := range ingressServices(obj) {
				if err = one(g.lookup(ctx, "services", "Service", ns, name, label)); err != nil {
					return nil, err
				}
			}
		case "GatewayClass." + gatewayGroup:
			err = add(g.listed(ctx, "gateways."+gatewayGroup, "", "", func(o *unstructured.Unstructured) bool {
				c, _, _ := unstructured.NestedString(o.Object, "spec", "gatewayClassName")
				return c == obj.GetName()
			}))
		case "HTTPRoute." + gatewayGroup, "GRPCRoute." + gatewayGroup, "TLSRoute." + gatewayGroup, "TCPRoute." + gatewayGroup, "UDPRoute." + gatewayGroup:
			for ref := range objectRefs(routeBackends(obj), ns, "", "Service", "", "Service") {
				if err = one(g.lookup(ctx, "services", "Service", ref.Namespace, ref.Name, "")); err != nil {
					return nil, err
				}
			}
		case "Node":
			err = add(g.listed(ctx, "pods", "", "", func(p *unstructured.Unstructured) bool {
				n, _, _ := unstructured.NestedString(p.Object, "spec", "nodeName")
				return n == obj.GetName()
			}))
		}
		if gk.String() == "Gateway."+gatewayGroup {
			for _, rt := range gatewayRoutes {
				if err = add(g.listed(ctx, rt.resource, routeNamespace(obj), "", func(r *unstructured.Unstructured) bool {
					refs, _, _ := unstructured.NestedSlice(r.Object, "spec", "parentRefs")
					return objectRefs(refs, r.GetNamespace(), gatewayGroup, "Gateway", gatewayGroup, "Gateway")[gwRef(obj)]
				})); err != nil {
					return nil, err
				}
			}
		}
		return out, err
	}

	// up: its owners
	for _, ref := range obj.GetOwnerReferences() {
		if res, namespaced, ok := g.resourceFor(ref.APIVersion, ref.Kind); ok {
			ownerNS := ns
			if !namespaced { // such as the Node of a static pod
				ownerNS = ""
			}
			if err = one(g.lookup(ctx, res, ref.Kind, ownerNS, ref.Name, "")); err != nil {
				return nil, err
			}
		}
	}
	switch gk.String() {
	case "Pod":
		err = add(g.listed(ctx, "services", ns, "", func(s *unstructured.Unstructured) bool {
			sel, _, _ := unstructured.NestedStringMap(s.Object, "spec", "selector")
			return len(sel) > 0 && labels.SelectorFromSet(sel).Matches(labels.Set(obj.GetLabels()))
		}))
	case "Deployment.apps", "StatefulSet.apps", "DaemonSet.apps", "ReplicaSet.apps":
		tmpl, _, _ := unstructured.NestedStringMap(obj.Object, "spec", "template", "metadata", "labels")
		if err = add(g.listed(ctx, "services", ns, "", func(s *unstructured.Unstructured) bool {
			sel, _, _ := unstructured.NestedStringMap(s.Object, "spec", "selector")
			return len(sel) > 0 && labels.SelectorFromSet(sel).Matches(labels.Set(tmpl))
		})); err != nil {
			return nil, err
		}
		err = add(g.listed(ctx, "horizontalpodautoscalers.autoscaling", ns, "scales", func(h *unstructured.Unstructured) bool {
			kind, _, _ := unstructured.NestedString(h.Object, "spec", "scaleTargetRef", "kind")
			name, _, _ := unstructured.NestedString(h.Object, "spec", "scaleTargetRef", "name")
			return kind == gk.Kind && name == obj.GetName()
		}))
	case "Service":
		paths := map[string]string{} // that lead to it, by Ingress
		ings, lerr := g.listed(ctx, "ingresses.networking.k8s.io", ns, "", func(i *unstructured.Unstructured) bool {
			p, ok := ingressServices(i)[obj.GetName()]
			paths[i.GetName()] = p
			return ok
		})
		for i := range ings {
			ings[i].label = paths[ings[i].name]
		}
		if err = add(ings, lerr); err != nil {
			return nil, err
		}
		for _, rt := range gatewayRoutes {
			if err = add(g.listed(ctx, rt.resource, ns, "", func(r *unstructured.Unstructured) bool {
				return objectRefs(routeBackends(r), r.GetNamespace(), "", "Service", "", "Service")[gwRef(obj)]
			})); err != nil {
				return nil, err
			}
		}
	case "ConfigMap", "Secret", "PersistentVolumeClaim", "ServiceAccount":
		labelOf := map[string]string{} // how each pod uses it
		pods, lerr := g.listed(ctx, "pods", ns, "", func(p *unstructured.Unstructured) bool {
			uses, _ := g.podUses(ctx, p)
			i := slices.IndexFunc(uses, func(u topoLink) bool { return u.kind == gk.Kind && u.name == obj.GetName() })
			if i >= 0 {
				labelOf[p.GetName()] = uses[i].label
			}
			return i >= 0
		})
		for i := range pods {
			pods[i].label = labelOf[pods[i].name]
		}
		err = add(pods, lerr)
	case "PersistentVolume":
		ref, _, _ := unstructured.NestedMap(obj.Object, "spec", "claimRef")
		if name, _, _ := unstructured.NestedString(ref, "name"); name != "" {
			cns, _, _ := unstructured.NestedString(ref, "namespace")
			err = one(g.lookup(ctx, "persistentvolumeclaims", "PersistentVolumeClaim", cns, name, ""))
		}
	case "Ingress.networking.k8s.io":
		class, _, _ := unstructured.NestedString(obj.Object, "spec", "ingressClassName")
		if class != "" {
			err = one(g.lookup(ctx, "ingressclasses.networking.k8s.io", "IngressClass", "", class, ""))
		}
	case "Gateway." + gatewayGroup:
		if class, _, _ := unstructured.NestedString(obj.Object, "spec", "gatewayClassName"); class != "" {
			err = one(g.lookup(ctx, "gatewayclasses."+gatewayGroup, "GatewayClass", "", class, ""))
		}
	case "HTTPRoute." + gatewayGroup, "GRPCRoute." + gatewayGroup, "TLSRoute." + gatewayGroup, "TCPRoute." + gatewayGroup, "UDPRoute." + gatewayGroup:
		parents, _, _ := unstructured.NestedSlice(obj.Object, "spec", "parentRefs")
		for ref := range objectRefs(parents, ns, gatewayGroup, "Gateway", gatewayGroup, "Gateway") {
			if err = one(g.lookup(ctx, "gateways."+gatewayGroup, "Gateway", ref.Namespace, ref.Name, "")); err != nil {
				return nil, err
			}
		}
	}
	return out, err
}

// selected returns the objects of resource in ns that sel matches.
func (g *topoGraph) selected(ctx context.Context, resource, ns string, sel labels.Selector) ([]topoLink, error) {
	return g.listed(ctx, resource, ns, "", func(o *unstructured.Unstructured) bool { return sel.Matches(labels.Set(o.GetLabels())) })
}

// storageClass is the StorageClass of a claim or volume.
func (g *topoGraph) storageClass(ctx context.Context, obj *unstructured.Unstructured) ([]topoLink, error) {
	sc, _, _ := unstructured.NestedString(obj.Object, "spec", "storageClassName")
	if sc == "" {
		return nil, nil
	}
	l, err := g.lookup(ctx, "storageclasses.storage.k8s.io", "StorageClass", "", sc, "")
	return []topoLink{l}, err
}

// podUses returns what a pod uses: ConfigMaps, Secrets, claims, its
// ServiceAccount and its node, labeled by how.
func (g *topoGraph) podUses(ctx context.Context, obj *unstructured.Unstructured) ([]topoLink, error) {
	var p corev1.Pod
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &p); err != nil {
		return nil, fmt.Errorf("read pod: %w", err)
	}
	type use struct{ resource, kind, name, label string }
	var uses []use
	seen := map[use]bool{}
	add := func(resource, kind, name, label string) {
		if u := (use{resource, kind, name, label}); name != "" && !seen[u] {
			seen[u] = true
			uses = append(uses, u)
		}
	}
	for _, v := range p.Spec.Volumes {
		switch {
		case v.ConfigMap != nil:
			add("configmaps", "ConfigMap", v.ConfigMap.Name, "volume")
		case v.Secret != nil:
			add("secrets", "Secret", v.Secret.SecretName, "volume")
		case v.PersistentVolumeClaim != nil:
			add("persistentvolumeclaims", "PersistentVolumeClaim", v.PersistentVolumeClaim.ClaimName, "volume")
		case v.Projected != nil && !strings.HasPrefix(v.Name, "kube-api-access-"):
			// (that one is the service account token, and kube-root-ca.crt, that the API server adds to every pod)
			for _, s := range v.Projected.Sources {
				if s.ConfigMap != nil {
					add("configmaps", "ConfigMap", s.ConfigMap.Name, "volume")
				}
				if s.Secret != nil {
					add("secrets", "Secret", s.Secret.Name, "volume")
				}
			}
		}
	}
	for _, c := range append(append([]corev1.Container{}, p.Spec.InitContainers...), p.Spec.Containers...) {
		for _, e := range c.EnvFrom {
			if e.ConfigMapRef != nil {
				add("configmaps", "ConfigMap", e.ConfigMapRef.Name, "env")
			}
			if e.SecretRef != nil {
				add("secrets", "Secret", e.SecretRef.Name, "env")
			}
		}
		for _, e := range c.Env {
			if e.ValueFrom != nil && e.ValueFrom.ConfigMapKeyRef != nil {
				add("configmaps", "ConfigMap", e.ValueFrom.ConfigMapKeyRef.Name, "env")
			}
			if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
				add("secrets", "Secret", e.ValueFrom.SecretKeyRef.Name, "env")
			}
		}
	}
	for _, s := range p.Spec.ImagePullSecrets {
		add("secrets", "Secret", s.Name, "image pull")
	}
	add("serviceaccounts", "ServiceAccount", p.Spec.ServiceAccountName, "")
	var out []topoLink
	for _, u := range uses {
		l, err := g.lookup(ctx, u.resource, u.kind, p.Namespace, u.name, u.label)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if p.Spec.NodeName != "" {
		l, err := g.lookup(ctx, "nodes", "Node", "", p.Spec.NodeName, "")
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, nil
}

// ingressServices are the Services of an Ingress's backends, with the paths
// that lead to each.
func ingressServices(ing *unstructured.Unstructured) map[string]string {
	out := map[string]string{}
	addSvc := func(b map[string]any, label string) {
		if name, ok, _ := unstructured.NestedString(b, "service", "name"); ok {
			out[name] = strings.TrimPrefix(out[name]+", "+label, ", ")
		}
	}
	if b, ok, _ := unstructured.NestedMap(ing.Object, "spec", "defaultBackend"); ok {
		addSvc(b, "default")
	}
	rules, _, _ := unstructured.NestedSlice(ing.Object, "spec", "rules")
	for _, r := range rules {
		rule, _ := r.(map[string]any)
		host, _, _ := unstructured.NestedString(rule, "host")
		paths, _, _ := unstructured.NestedSlice(rule, "http", "paths")
		for _, p := range paths {
			m, _ := p.(map[string]any)
			path, _, _ := unstructured.NestedString(m, "path")
			b, _, _ := unstructured.NestedMap(m, "backend")
			addSvc(b, host+cmpString(path, "/"))
		}
	}
	return out
}

func cmpString(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// resourceFor names the resource of a kind, as kube.Resolve takes it.
func (g *topoGraph) resourceFor(apiVersion, kind string) (resource string, namespaced, ok bool) {
	gv, err := schema.ParseGroupVersion(apiVersion)
	if err != nil || kind == "" {
		return "", false, false
	}
	return g.f.resourceFor(gv.WithKind(kind))
}

// isCustomGroup reports whether group is not one of Kubernetes' own: its
// resources come from CRDs or aggregated APIs.
func isCustomGroup(group string) bool {
	return strings.Contains(group, ".") && !strings.HasSuffix(group, ".k8s.io")
}
