// Package intercept puts theseus-relay in front of the pods of a Service, or
// creates a Service for it, and undoes that. The Service's selector is the
// only thing that it changes of what was in the cluster before.
package intercept

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/relay"
)

const (
	// endingAnnotation is on the ServiceAccount of a relay that a user
	// removes, so that nobody points the Service to it again meanwhile.
	endingAnnotation = "theseus.fqix.io/ending"
	// userAnnotation tells who created the relay.
	userAnnotation = "theseus.fqix.io/created-by"
	// previewAnnotation is on the ServiceAccount of a relay with a Service of its own.
	previewAnnotation = "theseus.fqix.io/preview"

	fieldManager = "theseus"
)

// settle is how long the relay stays when the Service does not point to it any
// more, until every node sends new connections to the pods. Shorter in tests.
var settle = 3 * time.Second

// Port is a port of a Service.
type Port struct {
	Name   string `json:"name,omitempty"`
	Port   int    `json:"port"`
	Target int    `json:"target"` // the pods' port number
	UDP    bool   `json:"udp,omitempty"`
}

// Codes of a Warning.
const (
	WarnGitOps        = "gitops"         // Argo CD or Flux may put the selector back
	WarnNetworkPolicy = "network-policy" // may keep requests from the relay, or the relay from the pods
	WarnServiceMesh   = "service-mesh"
	WarnAffinity      = "session-affinity" // the pods see the relay as the only client
)

// Warning is what may go wrong with a Service that can be taken over.
type Warning struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"` // e.g. the name of the policy
}

// Plan is what taking over a Service comes to.
type Plan struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Preview   bool   `json:"preview"` // the Service does not exist yet
	Ports     []Port `json:"ports"`
	// Joins says that there is a relay already, which others may be using.
	Joins bool `json:"joins"`
	// Restores says that the relay can put the Service back by itself. The
	// user may not be allowed to give it the permission.
	Restores bool      `json:"restores"`
	Warnings []Warning `json:"warnings,omitempty"`

	// Created says that Create made the relay, and did not find another's.
	Created bool `json:"-"`

	complete bool            // the relay's objects are all there
	service  *corev1.Service // with the selector for the pods; nil for a preview
}

// names of the objects of a Service's relay.
func relayName(service string) string  { return shorten(service, "-theseus-relay") }
func originName(service string) string { return shorten(service, "-theseus-origin") }

// shorten keeps a name within the 63 characters that a Service's may have.
func shorten(service, suffix string) string {
	if len(service)+len(suffix) <= 63 {
		return service + suffix
	}
	sum := sha256.Sum256([]byte(service))
	hash := "-" + hex.EncodeToString(sum[:4])
	return strings.TrimRight(service[:63-len(suffix)-len(hash)], "-") + hash + suffix
}

// Check finds out whether a Service can be taken over, and what to tell the user first.
func Check(ctx context.Context, kc kubernetes.Interface, namespace, name string) (*Plan, error) {
	svc, err := kc.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	p := &Plan{Namespace: namespace, Service: name, service: svc}
	sa, err := account(ctx, kc, namespace, name)
	if err != nil {
		return nil, err
	}
	if p.Joins = sa != nil; p.Joins {
		if sa.Annotations[previewAnnotation] != "" {
			return nil, fmt.Errorf("service %s only leads to somebody's computer; there is nothing to take over", name)
		}
	}
	if relay.Mixed(name, svc.Spec.Selector) {
		delete(svc.Spec.Selector, relay.Label)
	}
	if maps.Equal(svc.Spec.Selector, relay.Selector(name)) {
		var selector map[string]string
		if err := json.Unmarshal([]byte(svc.Annotations[relay.SelectorAnnotation]), &selector); err != nil {
			return nil, fmt.Errorf("service %s points to a relay, but its own selector is not known; restore it by hand", name)
		}
		svc.Spec.Selector = selector
	}
	switch {
	case svc.Labels[relay.Label] != "":
		return nil, fmt.Errorf("service %s was created by Theseus", name)
	case svc.Spec.Type == corev1.ServiceTypeExternalName:
		return nil, fmt.Errorf("service %s is an ExternalName, which has no pods", name)
	case svc.Spec.ClusterIP == corev1.ClusterIPNone:
		return nil, fmt.Errorf("service %s is headless: programs find its pods by DNS, so they cannot be replaced", name)
	case len(svc.Spec.Selector) == 0:
		return nil, fmt.Errorf("service %s has no selector", name)
	case svc.Spec.ExternalTrafficPolicy == corev1.ServiceExternalTrafficPolicyLocal,
		svc.Spec.InternalTrafficPolicy != nil && *svc.Spec.InternalTrafficPolicy == corev1.ServiceInternalTrafficPolicyLocal:
		return nil, fmt.Errorf("service %s only sends requests to pods on the node where they arrive (its traffic policy is Local), and the relay runs on one node", name)
	}
	pods, err := kc.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String()})
	if err != nil {
		return nil, fmt.Errorf("list the pods of service %s: %w", name, err)
	}
	if p.Ports, err = portsOf(svc, pods.Items); err != nil {
		return nil, err
	}
	if p.Joins {
		d, err := kc.AppsV1().Deployments(namespace).Get(ctx, relayName(name), metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		if p.complete = err == nil; p.complete {
			p.Restores = restores(d.Spec.Template.Spec)
			if err := p.covered(d.Spec.Template.Spec.Containers[0].Ports); err != nil {
				return nil, err
			}
		}
	}
	if !p.complete {
		if p.Restores, err = mayGrant(ctx, kc, p); err != nil {
			return nil, err
		}
	}
	p.Warnings = warnings(ctx, kc, svc, pods.Items)
	return p, nil
}

// New plans a Service that leads only to the user's computer.
func New(ctx context.Context, kc kubernetes.Interface, namespace, name string, ports []Port) (*Plan, error) {
	if len(ports) == 0 {
		return nil, errors.New("no port is given")
	}
	_, err := kc.CoreV1().Services(namespace).Get(ctx, name, metav1.GetOptions{})
	if err == nil {
		return nil, fmt.Errorf("service %s exists already", name)
	}
	if !apierrors.IsNotFound(err) {
		return nil, err
	}
	p := &Plan{Namespace: namespace, Service: name, Preview: true}
	for _, port := range ports { // the relay is the only pod, so its ports can be the Service's
		p.Ports = append(p.Ports, Port{Name: port.Name, Port: port.Port, Target: port.Port, UDP: port.UDP})
	}
	p.Restores, err = mayGrant(ctx, kc, p)
	return p, err
}

// portsOf resolves the ports of a Service to those of its pods.
func portsOf(svc *corev1.Service, pods []corev1.Pod) ([]Port, error) {
	var out []Port
	for _, sp := range svc.Spec.Ports {
		if sp.Protocol == corev1.ProtocolSCTP {
			return nil, fmt.Errorf("port %d of service %s is %s, which the relay cannot pass on", sp.Port, svc.Name, sp.Protocol)
		}
		p := Port{Name: sp.Name, Port: int(sp.Port), Target: sp.TargetPort.IntValue(), UDP: sp.Protocol == corev1.ProtocolUDP}
		if sp.TargetPort.Type == intstr.String {
			p.Target = 0
			for _, pod := range pods {
				n := namedPort(&pod, sp.TargetPort.StrVal, p.UDP)
				if n == 0 {
					continue // as in the cluster, it gets no connections
				}
				if p.Target != 0 && p.Target != n {
					return nil, fmt.Errorf("port %q of service %s is %d in some pods and %d in others", sp.TargetPort.StrVal, svc.Name, p.Target, n)
				}
				p.Target = n
			}
			if p.Target == 0 {
				return nil, fmt.Errorf("no pod of service %s has the port %q", svc.Name, sp.TargetPort.StrVal)
			}
		} else if p.Target == 0 {
			p.Target = p.Port
		}
		out = append(out, p)
	}
	return out, nil
}

// Relayed is the port as the relay knows it.
func (p Port) Relayed() relay.Port { return relay.Port{Number: p.Target, UDP: p.UDP} }

func (p Port) protocol() corev1.Protocol {
	if p.UDP {
		return corev1.ProtocolUDP
	}
	return corev1.ProtocolTCP
}

func namedPort(pod *corev1.Pod, name string, udp bool) int {
	for _, c := range slices.Concat(pod.Spec.Containers, pod.Spec.InitContainers) { // a sidecar is an init container
		for _, p := range c.Ports {
			if p.Name == name && (p.Protocol == corev1.ProtocolUDP) == udp {
				return int(p.ContainerPort)
			}
		}
	}
	return 0
}

// covered checks that a relay that is there has all ports of the Service,
// which may have changed since.
func (p *Plan) covered(relayed []corev1.ContainerPort) error {
	for i, port := range p.Ports {
		name := ""
		if t := p.service.Spec.Ports[i].TargetPort; t.Type == intstr.String {
			name = t.StrVal
		}
		if !slices.ContainsFunc(relayed, func(c corev1.ContainerPort) bool {
			return int(c.ContainerPort) == port.Target && (c.Protocol == corev1.ProtocolUDP) == port.UDP && (name == "" || c.Name == name)
		}) {
			return fmt.Errorf("the ports of service %s have changed since its relay was created; restore the service first", p.Service)
		}
	}
	return nil
}

// Restores reports whether a relay's pod may put the Service back by itself.
func Restores(pod *corev1.Pod) bool { return restores(pod.Spec) }

func restores(s corev1.PodSpec) bool {
	return s.AutomountServiceAccountToken != nil && *s.AutomountServiceAccountToken
}

// mayGrant finds out whether the user may give the relay the permission to
// put the Service back. Kubernetes lets nobody grant what they may not do.
func mayGrant(ctx context.Context, kc kubernetes.Interface, p *Plan) (bool, error) {
	allowed := func(verb, group, resource, name string) (bool, error) {
		r, err := kc.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authv1.ResourceAttributes{Namespace: p.Namespace, Verb: verb, Group: group, Resource: resource, Name: name}}}, metav1.CreateOptions{})
		if err != nil {
			return false, fmt.Errorf("check your permissions: %w", err)
		}
		return r.Status.Allowed, nil
	}
	for _, r := range []string{"roles", "rolebindings"} {
		if ok, err := allowed("create", rbacv1.GroupName, r, ""); !ok || err != nil {
			return false, err
		}
	}
	for _, rule := range rules(p) {
		for _, verb := range rule.Verbs {
			if ok, err := allowed(verb, rule.APIGroups[0], rule.Resources[0], rule.ResourceNames[0]); !ok || err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// warnings looks for what may get in the way. What cannot be read is left out.
func warnings(ctx context.Context, kc kubernetes.Interface, svc *corev1.Service, pods []corev1.Pod) []Warning {
	var out []Warning
	switch {
	case svc.Annotations["argocd.argoproj.io/tracking-id"] != "" || svc.Labels["argocd.argoproj.io/instance"] != "":
		out = append(out, Warning{WarnGitOps, "Argo CD"})
	case svc.Labels["kustomize.toolkit.fluxcd.io/name"] != "" || svc.Labels["helm.toolkit.fluxcd.io/name"] != "":
		out = append(out, Warning{WarnGitOps, "Flux"})
	}
	if l, err := kc.NetworkingV1().NetworkPolicies(svc.Namespace).List(ctx, metav1.ListOptions{}); err == nil && len(l.Items) > 0 {
		var names []string
		for _, n := range l.Items {
			names = append(names, n.Name)
		}
		out = append(out, Warning{WarnNetworkPolicy, strings.Join(names, ", ")})
	}
	for _, pod := range pods {
		if i := slices.IndexFunc(slices.Concat(pod.Spec.Containers, pod.Spec.InitContainers), func(c corev1.Container) bool {
			return c.Name == "istio-proxy" || c.Name == "linkerd-proxy"
		}); i >= 0 {
			out = append(out, Warning{Code: WarnServiceMesh})
			break
		}
	}
	if svc.Spec.SessionAffinity == corev1.ServiceAffinityClientIP {
		out = append(out, Warning{Code: WarnAffinity})
	}
	return out
}

// account returns the ServiceAccount of a Service's relay, or nil if there is none.
func account(ctx context.Context, kc kubernetes.Interface, namespace, service string) (*corev1.ServiceAccount, error) {
	sa, err := kc.CoreV1().ServiceAccounts(namespace).Get(ctx, relayName(service), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sa.Labels[relay.Label] != service {
		return nil, fmt.Errorf("service account %s exists, and was not created by Theseus", sa.Name)
	}
	return sa, nil
}

// ErrEnded says that a relay is gone or being removed.
var ErrEnded = errors.New("the relay was removed")

// Take points a Service to its relay, which must be ready and must have
// accepted this user. It may be called again: a relay that had to stop has
// given the Service back to the pods.
func Take(ctx context.Context, kc kubernetes.Interface, namespace, service string) error {
	// in this order: whoever removes the relay marks its account first and
	// changes the Service then, so either the mark is seen or the patch fails
	svc, err := kc.CoreV1().Services(namespace).Get(ctx, service, metav1.GetOptions{})
	if err != nil {
		return err
	}
	sa, err := account(ctx, kc, namespace, service)
	if err != nil {
		return err
	}
	if sa == nil || sa.DeletionTimestamp != nil || sa.Annotations[endingAnnotation] != "" {
		return ErrEnded
	}
	if maps.Equal(svc.Spec.Selector, relay.Selector(service)) {
		return nil
	}
	origin, err := kc.CoreV1().Services(namespace).Get(ctx, originName(service), metav1.GetOptions{})
	if err != nil {
		return err
	}
	if !maps.Equal(origin.Spec.Selector, svc.Spec.Selector) {
		return fmt.Errorf("%w: its selector is %s now", relay.ErrChanged, labels.Set(svc.Spec.Selector))
	}
	original, err := json.Marshal(svc.Spec.Selector)
	if err != nil {
		return err
	}
	annotations := map[string]string{relay.SelectorAnnotation: string(original)}
	for k, v := range svc.Annotations {
		if k != relay.SelectorAnnotation {
			annotations[k] = v
		}
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/resourceVersion", "value": svc.ResourceVersion},
		{"op": "add", "path": "/metadata/annotations", "value": annotations},
		{"op": "replace", "path": "/spec/selector", "value": relay.Selector(service)},
	})
	if err != nil {
		return err
	}
	_, err = kc.CoreV1().Services(namespace).Patch(ctx, service, types.JSONPatchType, patch, metav1.PatchOptions{FieldManager: fieldManager})
	return err
}

// Look tells whether a Service still points to its relay and the relay is
// meant to stay. It returns ErrEnded or relay.ErrChanged if not.
func Look(ctx context.Context, kc kubernetes.Interface, namespace, service string) error {
	sa, err := account(ctx, kc, namespace, service)
	if err != nil {
		return err
	}
	if sa == nil || sa.DeletionTimestamp != nil || sa.Annotations[endingAnnotation] != "" {
		return ErrEnded
	}
	svc, err := kc.CoreV1().Services(namespace).Get(ctx, service, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if !maps.Equal(svc.Spec.Selector, relay.Selector(service)) {
		return relay.ErrChanged
	}
	return nil
}

// Repair takes the relay out of a selector that something else has added to
// (relay.Mixed), for relays that may not do it themselves.
func Repair(ctx context.Context, kc kubernetes.Interface, namespace, service string) error {
	svc, err := kc.CoreV1().Services(namespace).Get(ctx, service, metav1.GetOptions{})
	if err != nil || !relay.Mixed(service, svc.Spec.Selector) {
		return err
	}
	_, err = restoreSelector(ctx, kc, namespace, service)
	return err
}

// Restore gives a Service back to its pods and removes its relay, whoever is
// connected to it. A Service that Theseus created is deleted.
func Restore(ctx context.Context, kc kubernetes.Interface, namespace, service string) error {
	sa, err := account(ctx, kc, namespace, service)
	if err != nil {
		return err
	}
	if sa != nil {
		mark := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:"true"}}}`, endingAnnotation)
		if _, err := kc.CoreV1().ServiceAccounts(namespace).Patch(ctx, sa.Name, types.MergePatchType, mark, metav1.PatchOptions{FieldManager: fieldManager}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	restored := false
	if sa == nil || sa.Annotations[previewAnnotation] == "" {
		if restored, err = restoreSelector(ctx, kc, namespace, service); err != nil {
			if sa != nil { // the relay has to go on
				uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				unmark := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:null}}}`, endingAnnotation)
				_, uerr := kc.CoreV1().ServiceAccounts(namespace).Patch(uctx, sa.Name, types.MergePatchType, unmark, metav1.PatchOptions{FieldManager: fieldManager})
				err = errors.Join(err, uerr)
			}
			return err
		}
	}
	if sa == nil {
		return nil
	}
	if restored {
		select {
		case <-ctx.Done(): // the Service is fine, what is left can be removed later
			return ctx.Err()
		case <-time.After(settle):
		}
	}
	err = kc.CoreV1().ServiceAccounts(namespace).Delete(ctx, sa.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &sa.UID}})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// restoreSelector reports whether it had to change the Service.
func restoreSelector(ctx context.Context, kc kubernetes.Interface, namespace, service string) (bool, error) {
	svc, err := kc.CoreV1().Services(namespace).Get(ctx, service, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	patch, err := relay.RestorePatch(service, svc.Spec.Selector, svc.Annotations)
	if errors.Is(err, relay.ErrChanged) {
		return false, nil // it has been restored, or changed by someone else
	}
	if err != nil {
		return false, err
	}
	_, err = kc.CoreV1().Services(namespace).Patch(ctx, service, types.JSONPatchType, patch, metav1.PatchOptions{FieldManager: fieldManager})
	return err == nil, err
}

// Taken is a Service that has a relay, or that points to one that is gone.
type Taken struct {
	Namespace string    `json:"namespace"`
	Service   string    `json:"service"`
	Preview   bool      `json:"preview"`
	CreatedBy string    `json:"created_by,omitempty"`
	Created   time.Time `json:"created"`
	// Active says that the Service points to the relay.
	Active bool `json:"active"`
	// Broken says that nothing answers, as the Service points to a relay that
	// is gone, or to pods that would have to be the relay's and its own.
	Broken bool `json:"broken"`
}

// List returns the Services with a relay in a namespace, or in all of them with "".
func List(ctx context.Context, kc kubernetes.Interface, namespace string) ([]Taken, error) {
	sas, err := kc.CoreV1().ServiceAccounts(namespace).List(ctx, metav1.ListOptions{LabelSelector: relay.Label})
	if err != nil {
		return nil, err
	}
	svcs, err := kc.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	type key struct{ namespace, service string }
	active, mixed := map[key]bool{}, map[key]bool{}
	for _, s := range svcs.Items {
		if maps.Equal(s.Spec.Selector, relay.Selector(s.Name)) {
			active[key{s.Namespace, s.Name}] = true
		}
		if relay.Mixed(s.Name, s.Spec.Selector) {
			active[key{s.Namespace, s.Name}], mixed[key{s.Namespace, s.Name}] = true, true
		}
	}
	out := []Taken{}
	for _, sa := range sas.Items {
		k := key{sa.Namespace, sa.Labels[relay.Label]}
		out = append(out, Taken{Namespace: k.namespace, Service: k.service, Preview: sa.Annotations[previewAnnotation] != "",
			CreatedBy: sa.Annotations[userAnnotation], Created: sa.CreationTimestamp.Time, Active: active[k], Broken: mixed[k]})
		delete(active, k)
	}
	for k := range active {
		out = append(out, Taken{Namespace: k.namespace, Service: k.service, Active: true, Broken: true})
	}
	slices.SortFunc(out, func(a, b Taken) int {
		return strings.Compare(a.Namespace+"/"+a.Service, b.Namespace+"/"+b.Service)
	})
	return out, nil
}
