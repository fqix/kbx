package kube

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	maxListed   = 10 // names a finding lists as evidence
	maxServices = 10 // Services of an Ingress that are diagnosed down to their pods
)

// service explains why a Service reaches no pod.
func (g *diagnoser) service(ctx context.Context, svc *corev1.Service) error {
	name := svc.Name
	params := func(kv ...string) map[string]string {
		m := map[string]string{"name": name}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	if svc.Spec.Type == corev1.ServiceTypeExternalName {
		g.add(finding("service-external-name", "info", "Service "+name+" is only a DNS alias of "+svc.Spec.ExternalName, "type ExternalName has no pods or ports behind it",
			"Check that the name resolves in the cluster and answers there.", params("host", svc.Spec.ExternalName)))
		return nil
	}
	if svc.Spec.Type == corev1.ServiceTypeLoadBalancer && len(svc.Status.LoadBalancer.Ingress) == 0 {
		evs, err := g.events(ctx, svc.Namespace, string(svc.UID))
		if err != nil {
			g.unread("events", err)
		}
		g.add(finding("service-lb-pending", "warning", "Service "+name+" has no load balancer address", "type LoadBalancer, status.loadBalancer is empty",
			"Something has to provide load balancers: the cloud's controller, or MetalLB and the like on your own machines.", params(), limit(eventMessages(evs, corev1.EventTypeWarning), 3)...))
	}
	ready, total, known := g.endpoints(ctx, svc)
	if len(svc.Spec.Selector) == 0 {
		if known && total == 0 {
			g.add(finding("service-no-selector", "warning", "Service "+name+" has no selector and no endpoints", "nothing adds endpoints to a Service without a selector",
				"Add a selector, or an EndpointSlice with the addresses it stands for.", params()))
		}
		return nil
	}
	selector := labels.SelectorFromSet(svc.Spec.Selector)
	pods, err := g.pods(ctx, svc.Namespace, selector.String(), "")
	if err != nil {
		return err
	}
	if len(pods) == 0 {
		g.noPods(ctx, svc, selector)
		return nil
	}
	if !known {
		for _, p := range pods {
			if p.Status.Phase == corev1.PodRunning && podHealthy(p) {
				ready++
			}
		}
	}
	if ready == 0 {
		g.add(finding("service-not-ready", "error", "Service "+name+" has no ready pod", fmt.Sprintf("pods with %s: %d, none of them a ready endpoint", selector, len(pods)),
			"Traffic only goes to ready pods; the pods below show why they are not.", params()))
	}
	g.servicePorts(svc, pods, params)
	return nil
}

// endpoints counts the endpoints of a Service; known is false when the
// EndpointSlices cannot be read.
func (g *diagnoser) endpoints(ctx context.Context, svc *corev1.Service) (ready, total int, known bool) {
	if !g.mayRead("discovery.k8s.io", "endpointslices", true) {
		return 0, 0, false
	}
	l, err := g.kc.DiscoveryV1().EndpointSlices(svc.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.Set{discoveryv1.LabelServiceName: svc.Name}.String()})
	if err != nil {
		g.unread("endpointslices", err)
		return 0, 0, false
	}
	for _, s := range l.Items {
		for _, e := range s.Endpoints {
			total++
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				ready++
			}
		}
	}
	return ready, total, true
}

// noPods explains a selector that finds nothing: the workload it means has no
// replicas, or the labels differ.
func (g *diagnoser) noPods(ctx context.Context, svc *corev1.Service, selector labels.Selector) {
	params := map[string]string{"name": svc.Name}
	var ev []string
	type workload struct {
		kind, name string
		labels     map[string]string
		replicas   *int32
	}
	var ws []workload
	if g.mayRead("apps", "deployments", true) {
		if l, err := g.kc.AppsV1().Deployments(svc.Namespace).List(ctx, metav1.ListOptions{}); err != nil {
			g.unread("deployments", err)
		} else {
			for _, w := range l.Items {
				ws = append(ws, workload{"Deployment", w.Name, w.Spec.Template.Labels, w.Spec.Replicas})
			}
		}
	}
	if g.mayRead("apps", "statefulsets", true) {
		if l, err := g.kc.AppsV1().StatefulSets(svc.Namespace).List(ctx, metav1.ListOptions{}); err != nil {
			g.unread("statefulsets", err)
		} else {
			for _, w := range l.Items {
				ws = append(ws, workload{"StatefulSet", w.Name, w.Spec.Template.Labels, w.Spec.Replicas})
			}
		}
	}
	for _, w := range ws {
		if !selector.Matches(labels.Set(w.labels)) {
			continue
		}
		if w.replicas != nil && *w.replicas == 0 {
			params["kind"], params["workload"] = w.kind, w.name
			g.add(finding("service-scaled-to-zero", "error", "Service "+svc.Name+" has no pods: "+w.kind+" "+w.name+" is scaled to 0", "it selects "+selector.String(),
				"Scale the workload up.", params))
			return
		}
		ev = append(ev, w.kind+" "+w.name+" makes pods with these labels, but has none now; diagnose it")
	}
	if len(ev) == 0 {
		ev = g.otherLabels(ctx, svc)
	}
	g.add(finding("service-no-pods", "error", "Service "+svc.Name+" selects no pods", "no pod of the namespace has the labels "+selector.String(),
		"Compare the Service's spec.selector with the labels of the pods.", params, limit(ev, maxListed)...))
}

// otherLabels lists the values the pods of the namespace have for the labels
// of a selector: a typo shows there.
func (g *diagnoser) otherLabels(ctx context.Context, svc *corev1.Service) []string {
	l, err := g.kc.CoreV1().Pods(svc.Namespace).List(ctx, metav1.ListOptions{Limit: 500})
	if err != nil {
		return nil
	}
	if len(l.Items) == 0 {
		return []string{"the namespace has no pods"}
	}
	var ev []string
	for _, k := range slices.Sorted(maps.Keys(svc.Spec.Selector)) {
		values := map[string]bool{}
		for _, p := range l.Items {
			if v, ok := p.Labels[k]; ok {
				values[v] = true
			}
		}
		if len(values) == 0 {
			ev = append(ev, "no pod has the label "+k)
			continue
		}
		ev = append(ev, "pods have "+k+": "+listed(slices.Sorted(maps.Keys(values))))
	}
	return ev
}

func listed(s []string) string {
	if len(s) > maxListed {
		return strings.Join(s[:maxListed], ", ") + fmt.Sprintf(" and %d more", len(s)-maxListed)
	}
	return strings.Join(s, ", ")
}

// servicePorts checks the target ports against those the containers declare.
// A name that no container declares leaves the port without endpoints, though
// the endpoints look ready; a number works undeclared too.
func (g *diagnoser) servicePorts(svc *corev1.Service, pods []*corev1.Pod, params func(...string) map[string]string) {
	var declared []corev1.ContainerPort
	var names []string
	for _, p := range pods {
		cs := slices.Clone(p.Spec.Containers)
		for _, c := range p.Spec.InitContainers {
			if c.RestartPolicy != nil && *c.RestartPolicy == corev1.ContainerRestartPolicyAlways { // a sidecar
				cs = append(cs, c)
			}
		}
		for _, c := range cs {
			for _, cp := range c.Ports {
				cp.Protocol = cmp.Or(cp.Protocol, corev1.ProtocolTCP)
				declared = append(declared, cp)
				if n := strings.TrimSpace(fmt.Sprintf("%s %d/%s", cp.Name, cp.ContainerPort, cp.Protocol)); !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
		}
	}
	ev := "the containers declare no ports"
	if len(names) > 0 {
		ev = "ports the containers declare: " + listed(names)
	}
	if svc.Spec.ClusterIP == corev1.ClusterIPNone {
		return // a headless Service only gives the pods' addresses
	}
	for _, sp := range svc.Spec.Ports {
		proto := cmp.Or(sp.Protocol, corev1.ProtocolTCP)
		if sp.TargetPort.Type == intstr.String {
			want := sp.TargetPort.StrVal
			if !slices.ContainsFunc(declared, func(cp corev1.ContainerPort) bool { return cp.Name == want && cp.Protocol == proto }) {
				g.add(finding("service-port-name", "error", fmt.Sprintf("Port %d of Service %s leads nowhere", sp.Port, svc.Name),
					fmt.Sprintf("its targetPort is %q (%s), and no container of its pods has a port of that name", want, proto),
					"Name the container's port like the targetPort, or use the port's number.", params("port", strconv.Itoa(int(sp.Port)), "target", want), ev))
			}
			continue
		}
		target := cmp.Or(sp.TargetPort.IntVal, sp.Port)
		if len(declared) > 0 && !slices.ContainsFunc(declared, func(cp corev1.ContainerPort) bool { return cp.ContainerPort == target && cp.Protocol == proto }) {
			g.add(finding("service-port-undeclared", "info", fmt.Sprintf("Port %d of Service %s goes to a port its containers do not declare", sp.Port, svc.Name),
				fmt.Sprintf("targetPort %d (%s)", target, proto), "Declaring ports is optional, so this may be right; if connections are refused, check which port the application listens on.",
				params("port", strconv.Itoa(int(sp.Port)), "target", strconv.Itoa(int(target))), ev))
		}
	}
}

// ---- Ingress

// ingress explains why an Ingress does not lead to pods: no controller takes
// it, or what it refers to is missing; then its Services.
func (g *diagnoser) ingress(ctx context.Context, ing *networkingv1.Ingress) error {
	g.ingressController(ctx, ing)

	for _, name := range ingressSecrets(ing) {
		if !g.mayRead("", "secrets", true) {
			break
		}
		_, err := g.kc.CoreV1().Secrets(ing.Namespace).Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			g.add(finding("ingress-tls-missing", "error", "TLS Secret "+name+" does not exist", "in spec.tls",
				"Create the Secret; controllers serve their own certificate, or nothing, without it. With cert-manager, look at the Certificate.", map[string]string{"name": name}))
		} else if err != nil {
			g.unread("secrets", err)
		}
	}

	backends := ingressBackends(ing)
	if len(backends) == 0 {
		return nil
	}
	l, err := g.kc.CoreV1().Services(ing.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		g.unread("services", err)
		return nil
	}
	services := map[string]*corev1.Service{}
	for i := range l.Items {
		services[l.Items[i].Name] = &l.Items[i]
	}
	checked, ports, diagnosed := map[string]bool{}, map[string]bool{}, 0
	for _, b := range backends {
		svc := services[b.Name]
		if !checked[b.Name] {
			checked[b.Name] = true
			if svc == nil {
				g.add(finding("ingress-service-missing", "error", "Service "+b.Name+" does not exist", "a backend of the Ingress",
					"Create the Service in the Ingress's namespace, or fix the backend.", map[string]string{"name": b.Name}))
			} else if diagnosed++; diagnosed <= maxServices {
				if err := g.service(ctx, svc); err != nil {
					return err
				}
			}
		}
		port := b.Port.Name
		if port == "" {
			port = strconv.Itoa(int(b.Port.Number))
		}
		if svc == nil || svc.Spec.Type == corev1.ServiceTypeExternalName || ports[b.Name+":"+port] {
			continue
		}
		ports[b.Name+":"+port] = true
		var have []string
		found := false
		for _, sp := range svc.Spec.Ports {
			found = found || (b.Port.Name != "" && sp.Name == b.Port.Name) || (b.Port.Name == "" && sp.Port == b.Port.Number)
			have = append(have, strings.TrimSpace(fmt.Sprintf("%s %d", sp.Name, sp.Port)))
		}
		if !found {
			g.add(finding("ingress-port-missing", "error", "Service "+b.Name+" has no port "+port, "a backend of the Ingress uses it",
				"Use a port of the Service (spec.ports[].port or its name), not the container's.", map[string]string{"name": b.Name, "port": port}, "ports of the Service: "+listed(have)))
		}
	}
	if diagnosed > maxServices {
		g.note(fmt.Sprintf("%d more Services were not diagnosed", diagnosed-maxServices))
	}
	return nil
}

// ingressController checks that a controller has taken an Ingress.
func (g *diagnoser) ingressController(ctx context.Context, ing *networkingv1.Ingress) {
	if len(ing.Status.LoadBalancer.Ingress) > 0 {
		return // one has
	}
	class := ""
	if ing.Spec.IngressClassName != nil {
		class = *ing.Spec.IngressClassName
	}
	old := ing.Annotations["kubernetes.io/ingress.class"] // names no object
	if old == "" && g.mayRead("networking.k8s.io", "ingressclasses", false) {
		l, err := g.kc.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
		if err != nil {
			g.unread("ingressclasses", err)
		} else {
			var names []string
			for _, c := range l.Items {
				names = append(names, c.Name)
			}
			ev := "the cluster has no IngressClass: is an ingress controller installed?"
			if len(names) > 0 {
				ev = "ingress classes: " + listed(names)
			}
			switch {
			case class == "":
				g.add(finding("ingress-no-class", "warning", "The Ingress names no class", "spec.ingressClassName is not set, and there was no default class when it was created",
					"Set spec.ingressClassName: most controllers ignore an Ingress without their class.", nil, ev))
				return
			case !slices.Contains(names, class):
				g.add(finding("ingress-class-missing", "error", "IngressClass "+class+" does not exist", "in spec.ingressClassName",
					"Use an existing class, or install the ingress controller that brings it.", map[string]string{"name": class}, ev))
				return
			}
		}
	}
	evs, err := g.events(ctx, ing.Namespace, string(ing.UID))
	if err != nil {
		g.unread("events", err)
	}
	g.add(finding("ingress-no-address", "warning", "The Ingress has no address", "class "+orNone(cmp.Or(class, old))+", status.loadBalancer is empty",
		"Check that the controller of its class runs, and its logs. Some controllers do not report an address even when they serve the Ingress.", nil,
		limit(eventMessages(evs, corev1.EventTypeWarning), 3)...))
}

func ingressBackends(ing *networkingv1.Ingress) []networkingv1.IngressServiceBackend {
	var out []networkingv1.IngressServiceBackend
	if b := ing.Spec.DefaultBackend; b != nil && b.Service != nil {
		out = append(out, *b.Service)
	}
	for _, r := range ing.Spec.Rules {
		if r.HTTP == nil {
			continue
		}
		for _, p := range r.HTTP.Paths {
			if p.Backend.Service != nil {
				out = append(out, *p.Backend.Service)
			}
		}
	}
	return out
}

func ingressSecrets(ing *networkingv1.Ingress) []string {
	var out []string
	for _, t := range ing.Spec.TLS {
		if t.SecretName != "" && !slices.Contains(out, t.SecretName) {
			out = append(out, t.SecretName)
		}
	}
	return out
}
