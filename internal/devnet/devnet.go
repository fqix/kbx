// Package devnet lets programs on this computer reach a cluster by the names
// used inside it: it answers DNS queries for Services and pods with virtual
// addresses, and carries the connections to those addresses to pods over the
// API server's port forwarding. Bringing the queries and connections here is
// the work of theseus-tun.
package devnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"

	"golang.org/x/net/publicsuffix"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/kube"
)

const (
	clusterDomain = "cluster.local"
	// CheckName is a name that the cluster does not have. A Network answers it
	// with an address where every port sends CheckReply, so that Theseus can
	// find out whether queries and connections arrive.
	CheckName  = "theseus-check.svc." + clusterDomain
	CheckReply = "theseus"
)

// DefaultCIDR is where the virtual addresses come from. It is reserved for
// benchmarks (RFC 2544), so no real network uses it.
var DefaultCIDR = netip.MustParsePrefix("198.19.0.0/16")

// Cluster is the access to the cluster that a Network needs.
type Cluster interface {
	Kube() kubernetes.Interface
	// PortForward is as kstream.Forwarder's Forward.
	PortForward(ctx context.Context, pod kstream.Pod, port int, conn io.ReadWriteCloser) error
}

// Options configures a Network.
type Options struct {
	// Cluster is asked each time, as the connection may have been edited or
	// its session started again.
	Cluster   func(context.Context) (Cluster, error)
	Namespace string // whose Services are known by their bare names
	// PublicNamespaces are namespaces with the name of a public top-level
	// domain, such as dev and app, that the user wants to be known all the
	// same. Otherwise a Service in the cluster could pass for a public site.
	// Users who may not list the namespaces name others that they use here too.
	PublicNamespaces []string
	Addresses        *Addresses // of their own if not set
	Scope            string     // tells the cluster from others that use the same Addresses
	// Upstream answers a DNS query that is not for the cluster, over network,
	// which is "udp" or "tcp".
	Upstream func(ctx context.Context, network string, query []byte) ([]byte, error)
	// Relay carries a connection to an address in the cluster, by "tcp" or
	// "udp", that port forwarding cannot: conn is as for Connect. Without it,
	// such connections fail.
	Relay func(ctx context.Context, network, addr string, conn io.ReadWriteCloser) error
	// Hosts are the names of the cluster's server and what is on the way to
	// it. They are never looked up in the cluster, which cannot be asked
	// before they are found.
	Hosts []string
	// SearchDomain says that the system completes the bare names of the
	// Namespace's Services (see tunctl.Config), so that Zones leaves them out.
	SearchDomain bool
	OnChange     func() // called when Connections or Errors have changed
}

// Network is the use of one cluster from this computer.
type Network struct {
	opts Options
	// cache has the Services and pods of the namespaces in use, owners what
	// has a pod's or Service's own address.
	cache  memo[string, contents]
	owners memo[netip.Addr, owner]
	// podOnly are ports of pods that refused port forwarding, which comes
	// from the pod itself: their programs listen on the pod's address only.
	podOnly map[string]time.Time
	turn    atomic.Uint32

	mu         sync.Mutex
	namespaces map[string]bool // that exist, as far as known
	conns      map[*Connection]struct{}
	errors     []Failure // the latest first
}

// target is what a virtual address stands for: a Service, or with a hostname
// a pod of the headless Service that is its subdomain.
type target struct{ namespace, service, hostname string }

func (t target) String() string {
	s := t.service + "." + t.namespace
	if t.hostname != "" {
		s = t.hostname + "." + s
	}
	return s
}

// Connection is a connection that is being carried.
type Connection struct {
	Target  string    `json:"target"` // e.g. order.dev:8080
	UDP     bool      `json:"udp,omitempty"`
	Pod     string    `json:"pod"` // empty when Options.Relay carries it
	Started time.Time `json:"started"`
}

// Failure is a connection that could not be carried.
type Failure struct {
	Target string    `json:"target"`
	UDP    bool      `json:"udp,omitempty"`
	Error  string    `json:"error"`
	Time   time.Time `json:"time"`
}

const maxErrors = 10

// New creates a Network.
func New(o Options) *Network {
	if o.Addresses == nil {
		o.Addresses = NewAddresses(DefaultCIDR)
	}
	n := &Network{opts: o, namespaces: map[string]bool{}, podOnly: map[string]time.Time{}, conns: map[*Connection]struct{}{}}
	n.cache.load, n.owners.load = n.list, n.findOwner
	return n
}

// Addresses hands out virtual addresses. Networks that follow one another
// should share one: programs remember addresses for a while, and must not
// reach another Service with one that they got before.
type Addresses struct {
	CIDR    netip.Prefix
	mu      sync.Mutex
	addrs   map[scoped]netip.Addr
	targets map[netip.Addr]scoped
	next    netip.Addr
}

type scoped struct {
	scope string
	target
}

// NewAddresses returns the addresses of an IPv4 network.
func NewAddresses(cidr netip.Prefix) *Addresses {
	first := cidr.Masked().Addr()
	for range 10 { // the first ones are for the interface and for CheckName
		first = first.Next()
	}
	return &Addresses{CIDR: cidr.Masked(), addrs: map[scoped]netip.Addr{}, targets: map[netip.Addr]scoped{}, next: first}
}

// of returns the virtual address of a target, which it keeps.
func (a *Addresses) of(t scoped) (netip.Addr, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if addr, ok := a.addrs[t]; ok {
		return addr, nil
	}
	addr := a.next
	if !a.CIDR.Contains(addr) {
		return addr, errors.New("all virtual addresses are in use")
	}
	a.next = addr.Next()
	a.addrs[t], a.targets[addr] = addr, t
	return addr, nil
}

func (a *Addresses) target(addr netip.Addr) (scoped, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.targets[addr]
	return t, ok
}

// check is the address of CheckName. The one before is the interface's own.
func (a *Addresses) check() netip.Addr { return a.CIDR.Addr().Next().Next() }

// Zones returns the DNS domains whose names Answer knows: the queries for
// them have to come here. It changes as namespaces and Services come and go.
func (n *Network) Zones(ctx context.Context) ([]string, error) {
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return nil, err
	}
	names := n.inUse()
	l, err := cl.Kube().CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for _, ns := range l.Items {
			names = append(names, ns.Name)
		}
	case !apierrors.IsForbidden(err): // many users may only see their own namespaces
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	inNamespace, err := n.namespace(ctx, n.opts.Namespace, cacheFor)
	if err != nil {
		return nil, err
	}
	zones := []string{clusterDomain, "svc"}
	known := map[string]bool{}
	for _, ns := range names {
		if known[ns] || !n.wanted(ns) {
			continue
		}
		known[ns] = true
		zones = append(zones, ns)
	}
	if !n.opts.SearchDomain {
		for name := range inNamespace.services {
			zones = append(zones, name)
		}
	}
	n.mu.Lock()
	n.namespaces = known
	n.mu.Unlock()
	slices.Sort(zones)
	return slices.Compact(zones), nil
}

// inUse returns the namespaces that the user has chosen by name.
func (n *Network) inUse() []string {
	return append([]string{n.opts.Namespace}, n.opts.PublicNamespaces...)
}

// wanted reports whether names such as order.<namespace> are the cluster's.
func (n *Network) wanted(namespace string) bool {
	return namespace == n.opts.Namespace || slices.Contains(n.opts.PublicNamespaces, namespace) || !PublicDomain(namespace)
}

// PublicDomain reports whether a namespace has the name of a public top-level domain.
func PublicDomain(namespace string) bool {
	_, icann := publicsuffix.PublicSuffix(namespace)
	return icann
}

// lookup returns the virtual address of a name in the cluster. mine tells
// that a name that was not found cannot be anyone else's.
func (n *Network) lookup(ctx context.Context, name string) (addr netip.Addr, found, mine bool, err error) {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if name == CheckName {
		return n.opts.Addresses.check(), true, true, nil
	}
	if slices.Contains(n.opts.Hosts, name) {
		return addr, false, false, nil
	}
	short, full := strings.CutSuffix(name, "."+clusterDomain)
	if full || strings.HasSuffix(name, ".svc") {
		mine = true
		if short, full = strings.CutSuffix(short, ".svc"); !full {
			return addr, false, true, nil // such as a pod's address with dashes
		}
	}
	if name == clusterDomain || name == "svc" {
		return addr, false, true, nil
	}
	var t target
	switch p := strings.Split(short, "."); len(p) {
	case 1:
		if mine { // the namespace is missing
			return addr, false, true, nil
		}
		mine = true
		t = target{namespace: n.opts.Namespace, service: p[0]}
	case 2:
		t = target{namespace: p[1], service: p[0]}
	case 3:
		t = target{namespace: p[2], service: p[1], hostname: p[0]}
	default:
		return addr, false, mine, nil
	}
	if !mine {
		n.mu.Lock()
		ok := n.namespaces[t.namespace]
		n.mu.Unlock()
		if !ok {
			return addr, false, false, nil
		}
	}
	in, err := n.namespace(ctx, t.namespace, cacheFor)
	if err == nil && !in.has(t) { // it may be new
		in, err = n.namespace(ctx, t.namespace, cacheMissFor)
	}
	if err != nil || !in.has(t) {
		return addr, false, mine, err
	}
	addr, err = n.opts.Addresses.of(scoped{n.opts.Scope, t})
	return addr, err == nil, mine, err
}

// Connect carries a connection that a program on this computer opened to an
// address, a virtual one or that of a pod or Service, until it ends. It
// closes conn. Why it failed is kept for Errors. The network is "tcp", or
// "udp" for packets, which conn carries as packets.Conn does.
func (n *Network) Connect(ctx context.Context, network string, dst netip.AddrPort, conn io.ReadWriteCloser) error {
	defer conn.Close()
	udp := network == "udp"
	if dst.Addr() == n.opts.Addresses.check() {
		if udp {
			return nil
		}
		_, err := io.WriteString(conn, CheckReply)
		return err
	}
	t, virtual := n.opts.Addresses.target(dst.Addr())
	name := dst.String()
	if virtual {
		name = fmt.Sprintf("%s:%d", t, dst.Port())
	}
	var err error
	if virtual && t.scope != n.opts.Scope {
		err = errors.New("the program still uses the address that this name had in another cluster")
	} else if !virtual && n.opts.Addresses.CIDR.Contains(dst.Addr()) {
		err = errors.New("no name has this address; the program may have kept it from before Theseus was started")
	} else {
		err = n.connect(ctx, udp, dst, t.target, name, conn)
	}
	if err == nil || ctx.Err() != nil {
		return err
	}
	n.mu.Lock()
	n.errors = slices.Insert(n.errors, 0, Failure{Target: name, UDP: udp, Error: err.Error(), Time: time.Now()})
	n.errors = n.errors[:min(len(n.errors), maxErrors)]
	n.mu.Unlock()
	n.changed()
	return err
}

func (n *Network) connect(ctx context.Context, udp bool, dst netip.AddrPort, t target, name string, conn io.ReadWriteCloser) error {
	addr, err := n.relayed(ctx, udp, dst, t)
	if err != nil {
		return err
	}
	if addr != "" {
		return n.relay(ctx, udp, addr, name, conn)
	}
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return err
	}
	turn := int(n.turn.Add(1) - 1)
	pick := func(maxAge time.Duration) (*corev1.Pod, int, error) {
		if t.namespace == "" {
			return n.byIP(ctx, dst, turn, maxAge)
		}
		in, err := n.namespace(ctx, t.namespace, maxAge)
		if err != nil {
			return nil, 0, err
		}
		return in.pick(t, int(dst.Port()), turn)
	}
	pod, port, err := pick(cacheFor)
	if err != nil {
		if pod, port, err = pick(cacheMissFor); err != nil {
			return err
		}
	}
	if n.isPodOnly(pod, port) {
		err := n.relay(ctx, false, net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(port)), name, conn)
		if err != nil { // the relay is not to be had, or the program did not run yet the last time
			n.setPodOnly(pod, port, false)
		}
		return err
	}
	err = n.carry(ctx, cl, pod, port, name, conn)
	if _, ok := errors.AsType[*kstream.ConnectError](err); !ok || ctx.Err() != nil {
		if err != nil && n.opts.Relay != nil && strings.Contains(err.Error(), "connection refused") {
			// what the program sent is lost, but it works when it tries again
			n.setPodOnly(pod, port, true)
		}
		return err
	}
	// the pod may be gone since it was listed
	again, port, perr := pick(0)
	if perr != nil || again.UID == pod.UID {
		return err
	}
	return n.carry(ctx, cl, again, port, name, conn)
}

// relayed returns the address in the cluster for what port forwarding cannot
// carry: UDP, a Service without pods, and an address that no pod has. It
// returns "" for the rest.
func (n *Network) relayed(ctx context.Context, udp bool, dst netip.AddrPort, t target) (string, error) {
	if t.namespace == "" {
		if udp {
			return dst.String(), nil
		}
		o, err := n.owner(ctx, dst.Addr(), cacheFor)
		if err != nil || o.pod != nil || n.opts.Relay == nil {
			return "", err
		}
		if o == (owner{}) {
			return dst.String(), nil
		}
		t = o.service
	}
	in, err := n.namespace(ctx, t.namespace, cacheFor)
	if err != nil {
		return "", err
	}
	svc := in.services[t.service]
	if svc == nil {
		if p := in.host(t); udp && p != nil { // a pod with a subdomain that no Service has
			return net.JoinHostPort(p.Status.PodIP, strconv.Itoa(int(dst.Port()))), nil
		}
		if udp {
			return "", fmt.Errorf("service %s is gone", t.service)
		}
		return "", nil // which says so
	}
	if !udp && (len(svc.Spec.Selector) > 0 || t.hostname != "" || n.opts.Relay == nil) {
		return "", nil
	}
	port := int(dst.Port())
	// the pods of a headless Service have all their ports, and one with an external name has no list
	if svc.Spec.ClusterIP != corev1.ClusterIPNone && svc.Spec.Type != corev1.ServiceTypeExternalName &&
		!slices.ContainsFunc(svc.Spec.Ports, func(p corev1.ServicePort) bool {
			return int(p.Port) == port && (p.Protocol == corev1.ProtocolUDP) == udp
		}) {
		return "", fmt.Errorf("service %s has no port %d for %s", svc.Name, port, map[bool]string{true: "UDP", false: "TCP"}[udp])
	}
	// by its name, for the cluster to choose the pod; with a dot at the end,
	// as the pod's search domains would be tried first
	return net.JoinHostPort(t.String()+".svc."+clusterDomain+".", strconv.Itoa(port)), nil
}

func (n *Network) relay(ctx context.Context, udp bool, addr, name string, conn io.ReadWriteCloser) error {
	if n.opts.Relay == nil {
		return errors.New("port forwarding only carries TCP")
	}
	defer n.track(&Connection{Target: name, UDP: udp, Started: time.Now()})()
	return n.opts.Relay(ctx, map[bool]string{true: "udp", false: "tcp"}[udp], addr, conn)
}

func portKey(p *corev1.Pod, port int) string { return string(p.UID) + ":" + strconv.Itoa(port) }

func (n *Network) setPodOnly(p *corev1.Pod, port int, on bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if on {
		n.podOnly[portKey(p, port)] = time.Now()
	} else {
		delete(n.podOnly, portKey(p, port))
	}
}

func (n *Network) isPodOnly(p *corev1.Pod, port int) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return time.Since(n.podOnly[portKey(p, port)]) < podOnlyFor
}

func (n *Network) carry(ctx context.Context, cl Cluster, pod *corev1.Pod, port int, name string, conn io.ReadWriteCloser) error {
	defer n.track(&Connection{Target: name, Pod: pod.Name, Started: time.Now()})()
	return cl.PortForward(ctx, kstream.Pod{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}, port, conn)
}

// track lists a connection until the function that it returns is called.
func (n *Network) track(c *Connection) func() {
	n.mu.Lock()
	n.conns[c] = struct{}{}
	n.mu.Unlock()
	n.changed()
	return func() {
		n.mu.Lock()
		delete(n.conns, c)
		n.mu.Unlock()
		n.changed()
	}
}

func (n *Network) changed() {
	if n.opts.OnChange != nil {
		n.opts.OnChange()
	}
}

// Connections returns the connections being carried, the oldest first.
func (n *Network) Connections() []Connection {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := make([]Connection, 0, len(n.conns))
	for c := range n.conns {
		l = append(l, *c)
	}
	slices.SortFunc(l, func(a, b Connection) int { return a.Started.Compare(b.Started) })
	return l
}

// Errors returns the latest connections that failed, the last one first.
func (n *Network) Errors() []Failure {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.errors)
}

// owner is what has an address in the cluster: a pod, a Service, or nothing.
type owner struct {
	pod     *corev1.Pod
	service target
}

// byIP finds the pod behind a pod's or a Service's own address.
func (n *Network) byIP(ctx context.Context, dst netip.AddrPort, turn int, maxAge time.Duration) (*corev1.Pod, int, error) {
	o, err := n.owner(ctx, dst.Addr(), maxAge)
	switch {
	case err != nil:
		return nil, 0, err
	case o.pod != nil:
		return o.pod, int(dst.Port()), nil
	case o.service != (target{}):
		in, err := n.namespace(ctx, o.service.namespace, maxAge)
		if err != nil {
			return nil, 0, err
		}
		return in.pick(o.service, int(dst.Port()), turn)
	}
	return nil, 0, fmt.Errorf("no running pod or service has the address %s", dst.Addr())
}

func (n *Network) owner(ctx context.Context, addr netip.Addr, maxAge time.Duration) (owner, error) {
	return n.owners.get(ctx, addr, func(o owner) time.Duration {
		if maxAge > 0 && o != (owner{}) {
			// addresses rarely move, and when a pod is gone, connecting to it fails
			return ownerFor
		}
		return maxAge
	})
}

// findOwner asks the cluster what has an address. Users who may not look in
// the whole cluster find what is in the namespaces that they have chosen.
func (n *Network) findOwner(ctx context.Context, addr netip.Addr) (owner, error) {
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return owner{}, err
	}
	kc, ip := cl.Kube(), addr.String()
	// everywhere calls list for all namespaces, or else for each that was chosen
	everywhere := func(list func(namespace string) error) error {
		err := list("")
		if !apierrors.IsForbidden(err) {
			return err
		}
		for i, ns := range n.inUse() {
			if err := list(ns); err != nil && (i == 0 || !apierrors.IsForbidden(err)) {
				return err
			}
		}
		return nil
	}
	var o owner
	podOpts := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("status.podIP", ip).String()}
	err = everywhere(func(ns string) error {
		l, err := kc.CoreV1().Pods(ns).List(ctx, podOpts)
		if err == nil && o.pod == nil {
			o.pod = podWithIP(l.Items, ip)
		}
		return err
	})
	if err != nil {
		return owner{}, fmt.Errorf("find the pod with address %s: %w", ip, err)
	}
	if o.pod != nil {
		return o, nil
	}
	svcOpts := metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("spec.clusterIP", ip).String()}
	err = everywhere(func(ns string) error {
		l, err := kc.CoreV1().Services(ns).List(ctx, svcOpts)
		if apierrors.IsBadRequest(err) { // older servers cannot select by it
			svcOpts = metav1.ListOptions{}
			l, err = kc.CoreV1().Services(ns).List(ctx, svcOpts)
		}
		if err != nil {
			return err
		}
		for _, s := range l.Items {
			if s.Spec.ClusterIP == ip {
				o.service = target{namespace: s.Namespace, service: s.Name}
			}
		}
		return nil
	})
	if err != nil {
		return owner{}, fmt.Errorf("find the service with address %s: %w", ip, err)
	}
	return o, nil
}

// podWithIP finds a running pod by its address. A pod on the host's network
// has the node's, which others share.
func podWithIP(pods []corev1.Pod, ip string) *corev1.Pod {
	for i := range pods {
		if p := &pods[i]; p.Status.PodIP == ip && p.Status.Phase == corev1.PodRunning && !p.Spec.HostNetwork {
			return p
		}
	}
	return nil
}

const (
	// cacheFor is how long the Services and pods of a namespace are used
	// before they are listed again. They are not watched: client-go's
	// informers never finish their first list through Teleport, which drops
	// the bookmark that ends it.
	cacheFor = 5 * time.Second
	// cacheMissFor is the same when something was not among them.
	cacheMissFor = time.Second
	// podOnlyFor is how long a port is not tried by port forwarding.
	podOnlyFor = 5 * time.Minute
	// ownerFor is how long the owner of an address is.
	ownerFor = time.Minute
	// listTimeout is how long listing may take. It can include a login that
	// waits for the user, so it goes on when a DNS query has given up:
	// a login that is cut short counts as failed, and is not tried again for a while.
	listTimeout = 3 * time.Minute
)

// contents are the Services and pods of a namespace, not to be changed.
type contents struct {
	services map[string]*corev1.Service
	pods     []corev1.Pod
}

// namespace returns the Services and pods of a namespace as they were at most maxAge ago.
func (n *Network) namespace(ctx context.Context, name string, maxAge time.Duration) (contents, error) {
	return n.cache.get(ctx, name, func(contents) time.Duration { return maxAge })
}

// list loads the Services and pods of a namespace.
func (n *Network) list(ctx context.Context, namespace string) (contents, error) {
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return contents{}, err
	}
	var svcs *corev1.ServiceList
	var pods *corev1.PodList
	var serr, perr error
	var wg sync.WaitGroup
	wg.Go(func() { svcs, serr = cl.Kube().CoreV1().Services(namespace).List(ctx, metav1.ListOptions{}) })
	wg.Go(func() { pods, perr = cl.Kube().CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{}) })
	wg.Wait()
	if err := errors.Join(serr, perr); err != nil {
		return contents{}, fmt.Errorf("list services and pods in %s: %w", namespace, err)
	}
	out := contents{pods: pods.Items, services: make(map[string]*corev1.Service, len(svcs.Items))}
	for i := range svcs.Items {
		out.services[svcs.Items[i].Name] = &svcs.Items[i]
	}
	return out, nil
}

func (c contents) has(t target) bool {
	if t.hostname != "" {
		return c.host(t) != nil
	}
	return c.services[t.service] != nil
}

// host finds a pod by its own DNS name, as those of a StatefulSet have one.
func (c contents) host(t target) *corev1.Pod {
	for i := range c.pods {
		if p := &c.pods[i]; p.Spec.Hostname == t.hostname && p.Spec.Subdomain == t.service {
			return p
		}
	}
	return nil
}

// pick chooses the pod and its port for a connection to a target's port.
func (c contents) pick(t target, port, turn int) (*corev1.Pod, int, error) {
	if t.hostname != "" {
		p := c.host(t)
		if p == nil || p.Status.Phase != corev1.PodRunning {
			return nil, 0, fmt.Errorf("pod %s does not run", t.hostname)
		}
		return p, port, nil
	}
	svc := c.services[t.service]
	if svc == nil {
		return nil, 0, fmt.Errorf("service %s is gone", t.service)
	}
	selector := labels.SelectorFromSet(svc.Spec.Selector)
	var pods []corev1.Pod
	for _, p := range c.pods {
		if len(svc.Spec.Selector) > 0 && selector.Matches(labels.Set(p.Labels)) {
			pods = append(pods, p)
		}
	}
	sp, err := kube.ServicePortOf(svc, port)
	if err != nil {
		// the name of a headless Service is that of its pods, with all their ports
		if p := kube.PickPod(pods, turn); p != nil && svc.Spec.ClusterIP == corev1.ClusterIPNone {
			return p, port, nil
		}
		return nil, 0, err
	}
	return kube.ServicePod(svc, sp, pods, turn)
}
