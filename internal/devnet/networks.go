package devnet

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/tunctl"
)

// ClusterNetwork is a network that the addresses of a cluster's pods or Services are from.
type ClusterNetwork struct {
	Prefix   netip.Prefix
	Services bool // rather than pods
	// Exact says that every address in it is that of a pod that runs now, as
	// the network that they are from is not known or not to be taken over.
	Exact bool
}

// Why addresses of a cluster are left out; see LeftOut.
const (
	LeftNodes     = "nodes"     // the network also has the node with the address in Detail
	LeftNeeded    = "needed"    // Theseus or this computer needs the address in Detail
	LeftUsed      = "used"      // there is a route to the network in Detail
	LeftUnusable  = "unusable"  // it cannot be taken over for the reason in Detail
	LeftUnknown   = "unknown"   // the cluster does not say which network its pods are in
	LeftForbidden = "forbidden" // the user may not see it: only what they see of the cluster is taken over
	LeftTooMany   = "too_many"  // there are more than are taken over
	LeftFailed    = "failed"    // with the error in Detail
)

// LeftOut is why some addresses of a cluster are not taken over.
type LeftOut struct {
	Network  string // empty if it is not known
	Services bool   // rather than pods
	Reason   string
	Detail   string
}

const (
	// maxPods is how many pods are looked at to find out where their addresses are from.
	maxPods = 500
	// maxNetworks is how many pod networks are taken over. Nodes have one
	// each, but those next to one another count as one.
	maxNetworks = 64
	// maxExact is how many pods' own addresses are.
	maxExact = 128
)

// Networks finds the networks of the cluster's pods and Services. It is
// careful, as this computer cannot reach anything else in them any more: a
// network counts only if the cluster says that it is for pods or Services, and
// pods really have addresses in it. In some clusters, pods share a network
// with other machines, which nobody can tell from outside. Of such pods, and
// those of users who may only see some namespaces, just their own addresses
// are returned. refuse returns why a network cannot be taken over, one of the
// reasons above, or "".
//
// What the user may not see is no error, but the cluster not answering is.
func (n *Network) Networks(ctx context.Context, refuse func(netip.Prefix) (reason, detail string)) ([]ClusterNetwork, []LeftOut, error) {
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return nil, nil, err
	}
	f := &finder{kc: cl.Kube(), namespaces: n.inUse()}
	var nodes []corev1.Node
	var errs [3]error
	var wg sync.WaitGroup
	wg.Go(func() { errs[0] = f.readFlags(ctx) })
	wg.Go(func() { errs[1] = f.readPods(ctx) })
	wg.Go(func() {
		// from the API server's cache, as there can be thousands
		l, err := f.kc.CoreV1().Nodes().List(ctx, metav1.ListOptions{ResourceVersion: "0"})
		if errs[2] = f.unseen(err, &f.nodesHidden); err == nil {
			nodes = l.Items
		}
	})
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, nil, fmt.Errorf("find the cluster's networks: %w", err)
		}
	}
	for _, node := range nodes {
		for _, a := range node.Status.Addresses {
			if ip, err := netip.ParseAddr(a.Address); err == nil {
				f.nodes = append(f.nodes, ip)
			}
		}
		f.nodeNetworks = append(f.nodeNetworks, prefixes(append(node.Spec.PodCIDRs, node.Spec.PodCIDR))...)
	}
	f.refuse = func(p netip.Prefix) (reason, detail string) {
		if err := tunctl.ValidateNetwork(p); err != nil {
			return LeftUnusable, err.Error()
		}
		for _, l := range [][]netip.Addr{f.nodes, f.hosts} {
			if i := slices.IndexFunc(l, p.Contains); i >= 0 {
				return LeftNodes, l[i].String()
			}
		}
		return refuse(p)
	}

	pods, exact, leftPods, err := f.podNetworks(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("find the pods' networks: %w", err)
	}
	services, leftServices, err := f.serviceNetworks(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("find the Services' networks: %w", err)
	}
	var out []ClusterNetwork
	for _, p := range pods {
		out = append(out, ClusterNetwork{Prefix: p})
	}
	for _, p := range services {
		out = append(out, ClusterNetwork{Prefix: p, Services: true})
	}
	for _, p := range exact {
		out = append(out, ClusterNetwork{Prefix: p, Exact: true})
	}
	return out, append(leftPods, leftServices...), nil
}

// finder has what Networks learns about a cluster.
type finder struct {
	kc         kubernetes.Interface
	namespaces []string // that the user has chosen
	refuse     func(netip.Prefix) (reason, detail string)

	flags        map[string][]netip.Prefix // of the control plane, where it runs in pods
	pods         []netip.Addr              // the addresses of some pods
	podsHidden   bool                      // the user may not see those of all namespaces
	hosts        []netip.Addr              // the nodes that these pods are on
	nodes        []netip.Addr
	nodeNetworks []netip.Prefix // that the nodes have been given for their pods
	nodesHidden  bool
}

// unseen returns err unless it says that something is not there or not for
// the user, which hidden is then set for.
func (f *finder) unseen(err error, hidden *bool) error {
	if apierrors.IsForbidden(err) || apierrors.IsNotFound(err) || apierrors.IsMethodNotSupported(err) {
		*hidden = true
		return nil
	}
	return err
}

// readFlags reads the networks that the control plane was started with.
// Clusters made with kubeadm, kind and the like show it as pods.
func (f *finder) readFlags(ctx context.Context) error {
	var hidden bool
	l, err := f.kc.CoreV1().Pods(metav1.NamespaceSystem).List(ctx, metav1.ListOptions{LabelSelector: "component in (kube-apiserver, kube-controller-manager)"})
	if err != nil {
		return f.unseen(err, &hidden)
	}
	f.flags = map[string][]netip.Prefix{}
	for _, p := range l.Items {
		for _, c := range p.Spec.Containers {
			for _, arg := range slices.Concat(c.Command, c.Args) {
				if name, v, ok := strings.Cut(arg, "="); ok && (name == "--cluster-cidr" || name == "--service-cluster-ip-range") {
					f.flags[name] = append(f.flags[name], prefixes(strings.Split(v, ","))...)
				}
			}
		}
	}
	return nil
}

func (f *finder) readPods(ctx context.Context) (err error) {
	f.pods, err = f.podsIn(ctx, "")
	if apierrors.IsForbidden(err) {
		f.podsHidden = true
		f.pods, err = f.podsChosen(ctx)
	}
	return err
}

// podsChosen returns the addresses of the pods in the namespaces that the user has chosen.
func (f *finder) podsChosen(ctx context.Context) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, ns := range f.namespaces {
		l, err := f.podsIn(ctx, ns)
		var hidden bool
		if err = f.unseen(err, &hidden); err != nil {
			return nil, err
		}
		out = append(out, l...)
	}
	return out, nil
}

// podsIn returns the addresses of pods in a namespace, or "" for all, that
// are not the node's, and remembers the nodes.
func (f *finder) podsIn(ctx context.Context, namespace string) ([]netip.Addr, error) {
	l, err := f.kc.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{Limit: maxPods, FieldSelector: "status.phase=Running"})
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, p := range l.Items {
		if ip, err := netip.ParseAddr(p.Status.HostIP); err == nil && !slices.Contains(f.hosts, ip) {
			f.hosts = append(f.hosts, ip)
		}
		if ip, err := netip.ParseAddr(p.Status.PodIP); err == nil && ip.Is4() && !p.Spec.HostNetwork {
			out = append(out, ip)
		}
	}
	return out, nil
}

// podNetworks asks one source after the other until every pod that was looked
// at is in a network. exact are the addresses of those that are in none.
func (f *finder) podNetworks(ctx context.Context) (found, exact []netip.Prefix, left []LeftOut, err error) {
	rest := f.pods // that are in no network yet
	if len(rest) == 0 && f.podsHidden {
		return nil, nil, []LeftOut{{Reason: LeftForbidden}}, nil
	}
	drop := func(p netip.Prefix) (dropped bool) {
		n := len(rest)
		rest = slices.DeleteFunc(slices.Clone(rest), p.Contains)
		return len(rest) < n
	}
	var refused []LeftOut
	for _, source := range []func(context.Context) ([]netip.Prefix, error){
		func(context.Context) ([]netip.Prefix, error) { return f.flags["--cluster-cidr"], nil },
		func(context.Context) ([]netip.Prefix, error) { return f.nodeNetworks, nil },
		f.calico, f.cilium,
	} {
		if len(rest) == 0 {
			break
		}
		networks, err := source(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		networks = aggregate(networks)
		if !slices.ContainsFunc(networks, func(p netip.Prefix) bool { return slices.ContainsFunc(rest, p.Contains) }) {
			continue // the cluster's network plugin does not use them
		}
		for _, p := range networks {
			if reason, detail := f.refuse(p); reason != "" {
				refused = append(refused, LeftOut{Network: p.String(), Reason: reason, Detail: detail})
				continue
			}
			found = append(found, p)
			drop(p)
		}
	}
	found = aggregate(found)
	if len(found) > maxNetworks {
		slices.SortStableFunc(found, func(a, b netip.Prefix) int { return a.Bits() - b.Bits() })
		found = found[:maxNetworks]
		left = append(left, LeftOut{Reason: LeftTooMany})
	}
	if len(rest) == 0 {
		return found, nil, left, nil
	}

	alone := rest
	if !f.podsHidden { // the pods that were looked at may not be those that the user needs
		chosen, err := f.podsChosen(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		alone = slices.Concat(chosen, rest)
	}
	seen := map[netip.Addr]bool{}
	alone = slices.DeleteFunc(slices.Clone(alone), func(ip netip.Addr) bool {
		p, again := netip.PrefixFrom(ip, 32), seen[ip]
		seen[ip] = true
		if again || slices.ContainsFunc(found, func(n netip.Prefix) bool { return n.Contains(ip) }) {
			return true
		}
		reason, _ := f.refuse(p)
		return reason != ""
	})
	tooMany := len(alone) > maxExact
	for _, ip := range alone[:min(len(alone), maxExact)] {
		exact = append(exact, netip.PrefixFrom(ip, 32))
	}
	for _, l := range slices.Backward(refused) { // the later ones are more exact
		if drop(netip.MustParsePrefix(l.Network)) {
			left = append(left, l)
		}
	}
	if len(rest) > 0 {
		reason := LeftUnknown
		if f.nodesHidden {
			reason = LeftForbidden
		}
		left = append(left, LeftOut{Reason: reason})
	}
	if tooMany {
		left = append(left, LeftOut{Reason: LeftTooMany})
	}
	return found, aggregate(exact), left, nil
}

// calico returns the networks that Calico takes the addresses of pods from.
func (f *finder) calico(ctx context.Context) ([]netip.Prefix, error) {
	var l struct {
		Items []struct {
			Spec struct {
				CIDR string `json:"cidr"`
			} `json:"spec"`
		} `json:"items"`
	}
	err := f.get(ctx, "/apis/crd.projectcalico.org/v1/ippools", &l)
	var out []string
	for _, p := range l.Items {
		out = append(out, p.Spec.CIDR)
	}
	return prefixes(out), err
}

// cilium returns the networks that Cilium has given the nodes for their pods.
func (f *finder) cilium(ctx context.Context) ([]netip.Prefix, error) {
	var l struct {
		Items []struct {
			Spec struct {
				IPAM struct {
					PodCIDRs []string `json:"podCIDRs"`
				} `json:"ipam"`
			} `json:"spec"`
		} `json:"items"`
	}
	err := f.get(ctx, "/apis/cilium.io/v2/ciliumnodes", &l)
	var out []string
	for _, n := range l.Items {
		out = append(out, n.Spec.IPAM.PodCIDRs...)
	}
	return prefixes(out), err
}

// get reads what client-go has no types for. It leaves v empty if the user may not see it.
func (f *finder) get(ctx context.Context, path string, v any) error {
	b, err := f.kc.CoreV1().RESTClient().Get().AbsPath(path).DoRaw(ctx)
	if err != nil {
		var hidden bool
		return f.unseen(err, &hidden)
	}
	return json.Unmarshal(b, v)
}

func (f *finder) serviceNetworks(ctx context.Context) (found []netip.Prefix, left []LeftOut, err error) {
	var networks []netip.Prefix
	var hidden bool
	if l, err := f.kc.NetworkingV1().ServiceCIDRs().List(ctx, metav1.ListOptions{}); err == nil { // since Kubernetes 1.33
		for _, c := range l.Items {
			networks = append(networks, prefixes(c.Spec.CIDRs)...)
		}
	} else if err := f.unseen(err, &hidden); err != nil {
		return nil, nil, err
	}
	if len(networks) == 0 {
		networks = f.flags["--service-cluster-ip-range"]
	}
	if len(networks) == 0 {
		var all bool
		if networks, all, err = f.servicesSeen(ctx); err != nil {
			return nil, nil, err
		}
		if !all {
			left = append(left, LeftOut{Services: true, Reason: LeftForbidden})
		}
	}
	for _, p := range aggregate(networks) {
		if reason, detail := f.refuse(p); reason != "" {
			left = append(left, LeftOut{Network: p.String(), Services: true, Reason: reason, Detail: detail})
		} else {
			found = append(found, p)
		}
	}
	return found, left, nil
}

// servicesSeen returns the smallest network that has the addresses of all
// Services that the user may see, and whether these are all there are. The
// addresses are all from one network, so it cannot be larger than that, but
// new Services may be outside of it.
func (f *finder) servicesSeen(ctx context.Context) (networks []netip.Prefix, all bool, err error) {
	var hidden bool
	var services []corev1.Service
	l, err := f.kc.CoreV1().Services("").List(ctx, metav1.ListOptions{})
	if err == nil {
		services = l.Items
	} else if err := f.unseen(err, &hidden); err != nil {
		return nil, false, err
	}
	if hidden {
		for _, ns := range f.namespaces {
			l, err := f.kc.CoreV1().Services(ns).List(ctx, metav1.ListOptions{})
			if err == nil {
				services = append(services, l.Items...)
			} else if err := f.unseen(err, &hidden); err != nil {
				return nil, false, err
			}
		}
		// this one has the first address
		s, err := f.kc.CoreV1().Services(metav1.NamespaceDefault).Get(ctx, "kubernetes", metav1.GetOptions{})
		if err == nil {
			services = append(services, *s)
		} else if err := f.unseen(err, &hidden); err != nil {
			return nil, false, err
		}
	}
	var first, last netip.Addr
	for _, s := range services {
		if ip, err := netip.ParseAddr(s.Spec.ClusterIP); err == nil && ip.Is4() {
			if !first.IsValid() || ip.Less(first) {
				first = ip
			}
			if last.Less(ip) {
				last = ip
			}
		}
	}
	if !first.IsValid() {
		return nil, !hidden, nil
	}
	p := netip.PrefixFrom(first, 28).Masked() // no cluster has a smaller one
	for !p.Contains(last) {
		p = netip.PrefixFrom(p.Addr(), p.Bits()-1).Masked()
	}
	return []netip.Prefix{p}, !hidden, nil
}

// prefixes returns the IPv4 networks among l.
func prefixes(l []string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range l {
		if p, err := netip.ParsePrefix(strings.TrimSpace(s)); err == nil && p.Addr().Is4() {
			out = append(out, p.Masked())
		}
	}
	return out
}

// aggregate returns as few networks as possible that have the same addresses
// as those in l, without making any that is too large to be taken over.
func aggregate(l []netip.Prefix) []netip.Prefix {
	l = slices.Clone(l)
	slices.SortFunc(l, func(a, b netip.Prefix) int { return cmp.Or(a.Addr().Compare(b.Addr()), a.Bits()-b.Bits()) })
	var out []netip.Prefix
	for _, p := range l {
		if n := len(out); n > 0 && out[n-1].Overlaps(p) {
			continue // the one before is not smaller
		}
		out = append(out, p)
		for n := len(out); n > 1; n = len(out) {
			a, b := out[n-2], out[n-1]
			both := netip.PrefixFrom(a.Addr(), max(a.Bits()-1, 0)).Masked()
			if a.Bits() != b.Bits() || a.Bits() <= tunctl.MinBits || !both.Contains(b.Addr()) {
				break
			}
			out = append(out[:n-2], both)
		}
	}
	return out
}

// Merge adds the networks in now to those that were found before, so that
// none is given up only because its last pod or Service is gone. The address
// of a pod that is gone is: it may be given to anything else.
func Merge(before, now []ClusterNetwork) []ClusterNetwork {
	var out []ClusterNetwork
	for _, services := range []bool{false, true} {
		var l []netip.Prefix
		for _, c := range slices.Concat(before, now) {
			if c.Services == services && !c.Exact {
				l = append(l, c.Prefix)
			}
		}
		for _, p := range aggregate(l) {
			out = append(out, ClusterNetwork{Prefix: p, Services: services})
		}
	}
	for _, c := range now {
		if c.Exact && !slices.ContainsFunc(out, func(o ClusterNetwork) bool { return o.Prefix.Overlaps(c.Prefix) }) {
			out = append(out, c)
		}
	}
	return out
}

// DNSServers returns the addresses of the servers that SystemDNS asks.
func DNSServers() []netip.Addr {
	servers, _ := systemServers()
	var out []netip.Addr
	for _, s := range servers {
		if a, err := netip.ParseAddr(s); err == nil {
			out = append(out, a)
		}
	}
	return out
}
