package devnet

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

type onlyKube struct {
	Cluster
	kc kubernetes.Interface
}

func (c onlyKube) Kube() kubernetes.Interface { return c.kc }

// visible is a cluster by the paths that the user may read; everything else
// is forbidden, but for paths without a value, which are not found.
type visible map[string]any

const (
	allPods     = "/api/v1/pods"
	shopPods    = "/api/v1/namespaces/shop/pods"
	backPods    = "/api/v1/namespaces/backend/pods"
	control     = "/api/v1/namespaces/kube-system/pods"
	nodes       = "/api/v1/nodes"
	allServices = "/api/v1/services"
	shopSvcs    = "/api/v1/namespaces/shop/services"
	backSvcs    = "/api/v1/namespaces/backend/services"
	kubernetes1 = "/api/v1/namespaces/default/services/kubernetes"
	cidrs       = "/apis/networking.k8s.io/v1/servicecidrs"
	pools       = "/apis/crd.projectcalico.org/v1/ippools"
	ciliumNodes = "/apis/cilium.io/v2/ciliumnodes"
)

func podsAt(ips ...string) *corev1.PodList {
	l := &corev1.PodList{}
	for i, ip := range ips {
		l.Items = append(l.Items, *pod("x", fmt.Sprint("p", i), "x", ip, func(p *corev1.Pod) { p.Status.HostIP = "10.0.0.4" }))
	}
	// one on the node's network
	l.Items = append(l.Items, *pod("x", "host", "x", "10.0.0.4", func(p *corev1.Pod) { p.Spec.HostNetwork, p.Status.HostIP = true, "10.0.0.4" }))
	return l
}

func servicesAt(ips ...string) *corev1.ServiceList {
	l := &corev1.ServiceList{}
	for _, ip := range ips {
		l.Items = append(l.Items, corev1.Service{Spec: corev1.ServiceSpec{ClusterIP: ip}})
	}
	return l
}

func nodesWith(podCIDRs ...string) *corev1.NodeList {
	l := &corev1.NodeList{}
	for i, c := range podCIDRs {
		n := corev1.Node{Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeHostName, Address: "n"}, {Type: corev1.NodeInternalIP, Address: fmt.Sprintf("10.0.0.%d", i+4)}}}}
		if c != "" {
			n.Spec.PodCIDR, n.Spec.PodCIDRs = c, []string{c, "fd00::/64"}
		}
		l.Items = append(l.Items, n)
	}
	return l
}

func controlPlane(args ...string) *corev1.PodList {
	return &corev1.PodList{Items: []corev1.Pod{{Spec: corev1.PodSpec{Containers: []corev1.Container{{Command: append([]string{"kube-controller-manager"}, args...)}}}}}}
}

func serviceCIDRs(l ...string) *networkingv1.ServiceCIDRList {
	return &networkingv1.ServiceCIDRList{Items: []networkingv1.ServiceCIDR{{Spec: networkingv1.ServiceCIDRSpec{CIDRs: l}}}}
}

func calicoPools(l ...string) any {
	var items []any
	for _, c := range l {
		items = append(items, map[string]any{"spec": map[string]any{"cidr": c}})
	}
	return map[string]any{"items": items}
}

func networksOf(t *testing.T, v visible, public ...string) (*Network, func() (string, error)) {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		o, ok := v[r.URL.Path]
		if o != nil {
			if code, isCode := o.(int); isCode {
				w.WriteHeader(code)
				return
			}
			_ = json.NewEncoder(w).Encode(o)
			return
		}
		code, reason := http.StatusForbidden, metav1.StatusReasonForbidden
		if ok {
			code, reason = http.StatusNotFound, metav1.StatusReasonNotFound
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: "Failure", Reason: reason, Code: int32(code)})
	}))
	t.Cleanup(api.Close)
	kc, err := kubernetes.NewForConfig(&rest.Config{Host: api.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	if err != nil {
		t.Fatal(err)
	}
	n := New(Options{Namespace: "shop", PublicNamespaces: public, Cluster: func(context.Context) (Cluster, error) { return onlyKube{kc: kc}, nil }})
	return n, func() (string, error) {
		found, left, err := n.Networks(context.Background(), func(p netip.Prefix) (string, string) {
			if p.Contains(netip.MustParseAddr("10.50.0.1")) { // the API server
				return LeftNeeded, "10.50.0.1"
			}
			return "", ""
		})
		var out []string
		for _, f := range found {
			s := f.Prefix.String()
			if f.Services {
				s += " svc"
			}
			if f.Exact {
				s += " exact"
			}
			out = append(out, s)
		}
		for _, l := range left {
			s := "left"
			if l.Services {
				s += " svc"
			}
			out = append(out, strings.TrimSpace(s+" "+l.Network+" "+l.Reason))
		}
		return strings.ReplaceAll(strings.Join(out, ", "), "  ", " "), err
	}
}

func TestNetworks(t *testing.T) {
	svc := serviceCIDRs("10.96.0.0/16", "fd01::/108")
	for _, x := range []struct {
		name, want string
		v          visible
		public     []string
	}{
		{"kubeadm", "10.244.0.0/16, 10.96.0.0/12 svc", visible{
			allPods: podsAt("10.244.0.3", "10.244.7.9"), nodes: nodesWith("10.244.0.0/24", "10.244.1.0/24"), cidrs: nil,
			control: controlPlane("--cluster-cidr=10.244.0.0/16,fd00::/56", "--service-cluster-ip-range=10.96.0.0/12")}, nil},
		{"managed, a network for each node", "10.8.0.0/23, 10.8.4.0/24, 10.96.0.0/16 svc", visible{
			allPods: podsAt("10.8.0.3", "10.8.4.9"), nodes: nodesWith("10.8.0.0/24", "10.8.4.0/24", "10.8.1.0/24"), cidrs: svc}, nil},
		{"Calico with a pool of its own", "192.168.0.0/16, 10.96.0.0/16 svc", visible{
			allPods: podsAt("192.168.3.4"), nodes: nodesWith("10.244.0.0/24"), cidrs: svc, control: controlPlane("--cluster-cidr=10.244.0.0/16"),
			pools: calicoPools("192.168.0.0/16", "fd00::/48")}, nil},
		{"Cilium", "10.0.8.0/24, 10.96.0.0/16 svc", visible{
			allPods: podsAt("10.0.8.4"), nodes: nodesWith("10.244.0.0/24"), cidrs: svc, pools: nil,
			ciliumNodes: map[string]any{"items": []any{map[string]any{"spec": map[string]any{"ipam": map[string]any{"podCIDRs": []string{"10.0.8.0/24"}}}}}}}, nil},
		// nobody says where the pods are: the rest of the network can be anyone's
		{"pods in the nodes' network", "10.96.0.0/16 svc, 10.0.0.9/32 exact, 10.0.3.2/31 exact, left unknown", visible{
			allPods: podsAt("10.0.3.2", "10.0.3.3"), shopPods: podsAt("10.0.0.9", "10.0.3.3"), nodes: nodesWith("", ""), cidrs: svc, pools: nil, ciliumNodes: nil}, nil},
		{"a node in the network", "10.0.8.0/24, 10.96.0.0/16 svc", visible{
			allPods: podsAt("10.0.8.4"), nodes: nodesWith("10.0.8.0/24"), cidrs: svc, control: controlPlane("--cluster-cidr=10.0.0.0/12")}, nil},
		{"the API server in the network", "10.96.0.0/16 svc, 10.50.0.9/32 exact, left 10.50.0.0/16 needed", visible{
			allPods: podsAt("10.50.0.1", "10.50.0.9"), nodes: nodesWith(""), cidrs: svc, pools: nil, ciliumNodes: nil, control: controlPlane("--cluster-cidr=10.50.0.0/16")}, nil},
		{"public addresses", "left 11.0.0.0/16 unusable, left svc 11.1.0.0/16 unusable", visible{
			allPods: podsAt("11.0.0.9"), nodes: nodesWith(""), cidrs: serviceCIDRs("11.1.0.0/16"), pools: nil, ciliumNodes: nil, control: controlPlane("--cluster-cidr=11.0.0.0/16")}, nil},
		{"no ServiceCIDR", "10.244.0.0/24, 10.96.0.0/15 svc", visible{
			allPods: podsAt("10.244.0.3"), nodes: nodesWith("10.244.0.0/24"), cidrs: nil, allServices: servicesAt("10.96.0.1", "None", "10.97.3.1", "")}, nil},
		// one or two namespaces are all that these users may see
		{"one namespace", "10.96.0.0/13 svc, 10.244.0.9/32 exact, 10.244.3.4/32 exact, left forbidden, left svc forbidden", visible{
			shopPods: podsAt("10.244.0.9", "10.244.3.4"), shopSvcs: servicesAt("10.96.4.1", "10.103.9.9")}, nil},
		{"one namespace, with the first Service", "10.96.0.0/22 svc, 10.244.0.9/32 exact, left forbidden, left svc forbidden", visible{
			shopPods: podsAt("10.244.0.9"), shopSvcs: servicesAt("10.96.3.1"), kubernetes1: servicesAt("10.96.0.1").Items[0]}, nil},
		{"two namespaces", "10.96.4.0/28 svc, 10.244.0.9/32 exact, 10.244.1.1/32 exact, left forbidden, left svc forbidden", visible{
			shopPods: podsAt("10.244.0.9"), backPods: podsAt("10.244.1.1"), shopSvcs: servicesAt("10.96.4.1"), backSvcs: servicesAt("10.96.4.3")}, []string{"backend", "nope"}},
		{"an empty namespace", "left forbidden, left svc forbidden", visible{shopPods: podsAt(), shopSvcs: servicesAt()}, nil},
		{"nothing", "left forbidden, left svc forbidden", visible{}, nil},
	} {
		t.Run(x.name, func(t *testing.T) {
			_, find := networksOf(t, x.v, x.public...)
			if got, err := find(); err != nil || got != x.want {
				t.Errorf("got  %s (%v)\nwant %s", got, err, x.want)
			}
		})
	}
	for _, path := range []string{allPods, nodes, cidrs, control} {
		v := visible{allPods: podsAt("10.244.0.3"), nodes: nodesWith("10.244.0.0/24"), cidrs: svc}
		v[path] = http.StatusInternalServerError
		if _, find := networksOf(t, v); true {
			if got, err := find(); err == nil {
				t.Errorf("%s fails, but got %s", path, got)
			}
		}
	}
}

func TestTooManyPods(t *testing.T) {
	var ips []string
	for i := range 200 {
		ips = append(ips, fmt.Sprintf("10.0.%d.%d", i, 9))
	}
	_, find := networksOf(t, visible{shopPods: podsAt(ips...)})
	if got, err := find(); err != nil || strings.Count(got, "exact") != maxExact || !strings.Contains(got, "left too_many") {
		t.Errorf("%s %v", got, err)
	}
}

func TestAggregate(t *testing.T) {
	for in, want := range map[string]string{
		"10.0.1.0/24 10.0.0.0/24 10.0.2.0/24":   "10.0.0.0/23 10.0.2.0/24",
		"10.0.1.0/24 10.0.2.0/24":               "10.0.1.0/24 10.0.2.0/24",
		"10.0.0.0/16 10.0.7.0/24 10.0.0.0/16":   "10.0.0.0/16",
		"10.0.0.0/24 10.0.1.0/25 10.0.1.128/25": "10.0.0.0/23",
		"10.0.0.0/12 10.16.0.0/12":              "10.0.0.0/12 10.16.0.0/12", // together they are too large
		"0.0.0.0/0":                             "0.0.0.0/0",
		"":                                      "",
	} {
		var got []string
		for _, p := range aggregate(prefixes(strings.Fields(in))) {
			got = append(got, p.String())
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %s", in, got, want)
		}
	}
}

func TestMerge(t *testing.T) {
	p := func(s string, services, exact bool) ClusterNetwork {
		return ClusterNetwork{Prefix: netip.MustParsePrefix(s), Services: services, Exact: exact}
	}
	got := Merge([]ClusterNetwork{p("10.244.0.0/24", false, false), p("10.96.0.0/20", true, false), p("10.9.0.1/32", false, true)},
		[]ClusterNetwork{p("10.244.1.0/24", false, false), p("10.96.0.0/16", true, false), p("10.9.0.2/32", false, true), p("10.244.0.7/32", false, true)})
	want := []ClusterNetwork{p("10.244.0.0/23", false, false), p("10.96.0.0/16", true, false), p("10.9.0.2/32", false, true)}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// Users who may only see some namespaces reach the addresses in all of those that they have chosen.
func TestByIPInChosenNamespaces(t *testing.T) {
	n, _ := networksOf(t, visible{shopPods: podsAt(), shopSvcs: servicesAt(), backPods: podsAt("10.244.1.1"),
		backSvcs: &corev1.ServiceList{Items: []corev1.Service{*service("backend", "db", func(s *corev1.Service) { s.Spec.ClusterIP = "10.96.0.7" })}}}, "backend")
	if o, err := n.findOwner(context.Background(), netip.MustParseAddr("10.244.1.1")); err != nil || o.pod == nil {
		t.Errorf("pod: %+v %v", o, err)
	}
	if o, err := n.findOwner(context.Background(), netip.MustParseAddr("10.96.0.7")); err != nil || o.service != (target{namespace: "backend", service: "db"}) {
		t.Errorf("service: %+v %v", o, err)
	}
}
