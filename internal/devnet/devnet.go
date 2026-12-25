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
	"net/netip"
	"slices"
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
	PublicNamespaces []string
	Addresses        *Addresses // of their own if not set
	Scope            string     // tells the cluster from others that use the same Addresses
	// Upstream answers a DNS query that is not for the cluster, over network,
	// which is "udp" or "tcp".
	Upstream func(ctx context.Context, network string, query []byte) ([]byte, error)
	// Hosts are the names of the cluster's server and what is on the way to
	// it. They are never looked up in the cluster, which cannot be asked
	// before they are found.
	Hosts    []string
	OnChange func() // called when Connections or Errors have changed
}

// Network is the use of one cluster from this computer.
type Network struct {
	opts  Options
	cache cache
	turn  atomic.Uint32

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
	Pod     string    `json:"pod"`
	Started time.Time `json:"started"`
}

// Failure is a connection that could not be carried.
type Failure struct {
	Target string    `json:"target"`
	Error  string    `json:"error"`
	Time   time.Time `json:"time"`
}

const maxErrors = 10

// New creates a Network.
func New(o Options) *Network {
	if o.Addresses == nil {
		o.Addresses = NewAddresses(DefaultCIDR)
	}
	return &Network{opts: o, cache: cache{cluster: o.Cluster}, namespaces: map[string]bool{}, conns: map[*Connection]struct{}{}}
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
	names := append([]string{n.opts.Namespace}, n.opts.PublicNamespaces...)
	l, err := cl.Kube().CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	switch {
	case err == nil:
		for _, ns := range l.Items {
			names = append(names, ns.Name)
		}
	case !apierrors.IsForbidden(err): // many users may only see their own namespaces
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	inNamespace, err := n.cache.get(ctx, n.opts.Namespace, cacheFor)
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
	for name := range inNamespace.services {
		zones = append(zones, name)
	}
	n.mu.Lock()
	n.namespaces = known
	n.mu.Unlock()
	slices.Sort(zones)
	return slices.Compact(zones), nil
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
	in, err := n.cache.get(ctx, t.namespace, cacheFor)
	if err == nil && !in.has(t) { // it may be new
		in, err = n.cache.get(ctx, t.namespace, cacheMissFor)
	}
	if err != nil || !in.has(t) {
		return addr, false, mine, err
	}
	addr, err = n.opts.Addresses.of(scoped{n.opts.Scope, t})
	return addr, err == nil, mine, err
}

// Connect carries a connection that a program on this computer opened to an
// address, a virtual one or that of a pod or Service, until it ends. It
// closes conn. Why it failed is kept for Errors.
func (n *Network) Connect(ctx context.Context, dst netip.AddrPort, conn io.ReadWriteCloser) error {
	defer conn.Close()
	if dst.Addr() == n.opts.Addresses.check() {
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
	} else {
		err = n.connect(ctx, dst, t.target, name, conn)
	}
	if err == nil || ctx.Err() != nil {
		return err
	}
	n.mu.Lock()
	n.errors = slices.Insert(n.errors, 0, Failure{Target: name, Error: err.Error(), Time: time.Now()})
	n.errors = n.errors[:min(len(n.errors), maxErrors)]
	n.mu.Unlock()
	n.changed()
	return err
}

func (n *Network) connect(ctx context.Context, dst netip.AddrPort, t target, name string, conn io.ReadWriteCloser) error {
	cl, err := n.opts.Cluster(ctx)
	if err != nil {
		return err
	}
	turn := int(n.turn.Add(1) - 1)
	pick := func(maxAge time.Duration) (*corev1.Pod, int, error) {
		if t.namespace == "" {
			return n.byIP(ctx, cl.Kube(), dst, turn, maxAge)
		}
		in, err := n.cache.get(ctx, t.namespace, maxAge)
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
	err = n.carry(ctx, cl, pod, port, name, conn)
	if _, ok := errors.AsType[*kstream.ConnectError](err); !ok || ctx.Err() != nil {
		return err
	}
	// the pod may be gone since it was listed
	again, port, perr := pick(0)
	if perr != nil || again.UID == pod.UID {
		return err
	}
	return n.carry(ctx, cl, again, port, name, conn)
}

func (n *Network) carry(ctx context.Context, cl Cluster, pod *corev1.Pod, port int, name string, conn io.ReadWriteCloser) error {
	c := &Connection{Target: name, Pod: pod.Name, Started: time.Now()}
	n.mu.Lock()
	n.conns[c] = struct{}{}
	n.mu.Unlock()
	n.changed()
	defer func() {
		n.mu.Lock()
		delete(n.conns, c)
		n.mu.Unlock()
		n.changed()
	}()
	return cl.PortForward(ctx, kstream.Pod{Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}, port, conn)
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

// byIP finds the pod behind a pod's or a Service's own address.
func (n *Network) byIP(ctx context.Context, kc kubernetes.Interface, dst netip.AddrPort, turn int, maxAge time.Duration) (*corev1.Pod, int, error) {
	ip := dst.Addr().String()
	pods, err := kc.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("status.podIP", ip).String()})
	if apierrors.IsForbidden(err) { // many users may only see their own namespaces
		return n.byIPInNamespace(ctx, dst, turn, maxAge)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("find the pod with address %s: %w", ip, err)
	}
	if p := podWithIP(pods.Items, ip); p != nil {
		return p, int(dst.Port()), nil
	}
	svcs, err := kc.CoreV1().Services("").List(ctx, metav1.ListOptions{FieldSelector: fields.OneTermEqualSelector("spec.clusterIP", ip).String()})
	if apierrors.IsBadRequest(err) { // older servers cannot select by it
		svcs, err = kc.CoreV1().Services("").List(ctx, metav1.ListOptions{})
	}
	if apierrors.IsForbidden(err) {
		return n.byIPInNamespace(ctx, dst, turn, maxAge)
	}
	if err != nil {
		return nil, 0, fmt.Errorf("find the service with address %s: %w", ip, err)
	}
	for _, s := range svcs.Items {
		if s.Spec.ClusterIP != ip {
			continue
		}
		in, err := n.cache.get(ctx, s.Namespace, maxAge)
		if err != nil {
			return nil, 0, err
		}
		return in.pick(target{namespace: s.Namespace, service: s.Name}, int(dst.Port()), turn)
	}
	return nil, 0, fmt.Errorf("no running pod or service has the address %s", ip)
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

// byIPInNamespace is byIP for users who may not list the whole cluster: it
// looks in the current namespace only.
func (n *Network) byIPInNamespace(ctx context.Context, dst netip.AddrPort, turn int, maxAge time.Duration) (*corev1.Pod, int, error) {
	in, err := n.cache.get(ctx, n.opts.Namespace, maxAge)
	if err != nil {
		return nil, 0, err
	}
	ip := dst.Addr().String()
	if p := podWithIP(in.pods, ip); p != nil {
		return p, int(dst.Port()), nil
	}
	for _, s := range in.services {
		if s.Spec.ClusterIP == ip {
			return in.pick(target{namespace: s.Namespace, service: s.Name}, int(dst.Port()), turn)
		}
	}
	return nil, 0, fmt.Errorf("no running pod or service in %s has the address %s, and you may not look in the whole cluster", n.opts.Namespace, ip)
}

const (
	// cacheFor is how long the Services and pods of a namespace are used
	// before they are listed again. They are not watched: client-go's
	// informers never finish their first list through Teleport, which drops
	// the bookmark that ends it.
	cacheFor = 5 * time.Second
	// cacheMissFor is the same when something was not among them.
	cacheMissFor = time.Second
	// listTimeout is how long listing may take. It can include a login that
	// waits for the user, so it goes on when a DNS query has given up:
	// a login that is cut short counts as failed, and is not tried again for a while.
	listTimeout = 3 * time.Minute
)

// cache holds the Services and pods of the namespaces in use.
type cache struct {
	cluster func(context.Context) (Cluster, error)
	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	contents
	at      time.Time // when the listing began
	listing *listing  // nil when none runs
}

// listing is one request for the contents, which all wait for that need them.
type listing struct {
	done chan struct{}
	contents
	err error
}

// contents are the Services and pods of a namespace, not to be changed.
type contents struct {
	services map[string]*corev1.Service
	pods     []corev1.Pod
}

// get returns the Services and pods of a namespace as they were at most maxAge ago.
func (c *cache) get(ctx context.Context, namespace string, maxAge time.Duration) (contents, error) {
	c.mu.Lock()
	e := c.entries[namespace]
	if e == nil {
		if c.entries == nil {
			c.entries = map[string]*entry{}
		}
		e = &entry{}
		c.entries[namespace] = e
	}
	if !e.at.IsZero() && time.Since(e.at) < maxAge {
		defer c.mu.Unlock()
		return e.contents, nil
	}
	l := e.listing
	if l == nil {
		l = &listing{done: make(chan struct{})}
		e.listing = l
		go func() {
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), listTimeout)
			defer cancel()
			at := time.Now()
			l.contents, l.err = c.list(lctx, namespace)
			c.mu.Lock()
			if l.err == nil {
				e.contents, e.at = l.contents, at
			}
			e.listing = nil
			c.mu.Unlock()
			close(l.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-l.done:
		return l.contents, l.err
	case <-ctx.Done():
		return contents{}, ctx.Err()
	}
}

func (c *cache) list(ctx context.Context, namespace string) (contents, error) {
	cl, err := c.cluster(ctx)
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
