package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/access"
	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/tunctl"
)

// EventDevNetwork says that DevService's Status changed.
const EventDevNetwork = "theseus:devnetwork"

// DevNetworkEvent is emitted with EventDevNetwork.
type DevNetworkEvent struct{}

// DevNetwork is how to connect a cluster's network to this computer; see model.DevNetwork.
type DevNetwork = model.DevNetwork

// DevService is for developing on this computer against a cluster. It sends
// requests to Services to this computer (intercept.go), and connects the
// computer to the network of a cluster, for one
// cluster at a time: its programs then reach Services by name. The names and
// connections are handled here (internal/devnet); theseus-tun, a background
// service with root's permissions, brings them here.
type DevService struct {
	core   *Core
	browse *BrowseService

	supported bool
	socket    string
	elevate   func(ctx context.Context, program string, args ...string) error // runs a program as root
	check     func(context.Context) error                                     // whether queries and connections arrive

	change sync.Mutex // held while starting or stopping
	mu     sync.Mutex
	cur    *devSession
	next   *devPlan // that is checked before it takes the place of cur
	left   []devLeft
	addrs  *devnet.Addresses // of the sessions, also those before
	failed string            // why the last one ended by itself
	emit   *time.Timer
	watch  func() // see WatchDev

	intercepts interceptor
}

// devSession is a connected cluster network.
type devSession struct {
	settings DevNetwork
	name     string // the connection's
	network  *devnet.Network
	access   *access.Access
	cancel   context.CancelFunc
	done     chan struct{} // closed when everything is undone, or in DevService.left
	on       bool          // false while starting
	iface    string
	skipped  []string
	proxy    bool
	addrs    *devnet.Addresses
	routes   []netip.Prefix // that go to the cluster
	auto     bool           // find the cluster's networks, and take them over besides routes
	hosts    []devHost
	found    devFound
	networks []DevRoute // taken over
	leftOut  []DevLeftOut
	missing  []DevPermission
}

// devFound are the cluster's networks as far as they were found.
type devFound struct {
	networks []devnet.ClusterNetwork
	leftOut  []devnet.LeftOut
}

// devPlan is a cluster network that can be connected, as far as is known
// without changing anything on this computer.
type devPlan struct {
	devSession
	conn  *liveConn
	ctx   context.Context // ends with the session
	zones []string
}

// devLeft is what could not be cleaned up after a session.
type devLeft struct {
	connID, name string
	namespace    string // of the relay's pod; empty if it is on this computer
	since        time.Time
	err          error
}

// DevStatus is the state of the cluster network.
type DevStatus struct {
	Supported bool `json:"supported"` // on this operating system
	// Service is "ready", "missing", "outdated" (this version of Theseus
	// needs another), or "unavailable" when it is missing and this copy of
	// Theseus has none to install.
	Service     string          `json:"service"`
	State       string          `json:"state"` // off, starting or on
	Settings    *DevNetwork     `json:"settings,omitempty"`
	Interface   string          `json:"interface,omitempty"`
	Skipped     []string        `json:"skipped,omitempty"`      // domains that were left out, as others use them
	SystemProxy bool            `json:"system_proxy,omitempty"` // programs that use it do not get here
	Connections []DevConnection `json:"connections"`
	Failures    []DevFailure    `json:"failures"`        // the latest first
	Error       string          `json:"error,omitempty"` // why it went off by itself
	// Next is the network that is checked, to replace the one that is on.
	Next *DevNetwork `json:"next,omitempty"`
	// Relay is the pod for what port forwarding cannot carry, such as UDP.
	Relay access.Status `json:"relay"`
	// Left is what is still there of earlier networks; see CleanUp.
	Left []DevLeft `json:"left"`
	// Networks are the cluster's own networks that are taken over, and
	// LeftOut why others are not.
	Networks []DevRoute   `json:"networks"`
	LeftOut  []DevLeftOut `json:"left_out"`
	// Missing are the permissions without which some connections fail.
	Missing []DevPermission `json:"missing"`
}

// DevRoute is a network of the cluster whose addresses programs on this computer can use.
type DevRoute struct {
	Network string `json:"network"`
	// Kind is "pods", "services", "pod" for the addresses of single pods, or
	// "" for a network that the user has given.
	Kind string `json:"kind"`
}

// DevLeftOut is why addresses in the cluster are not taken over.
type DevLeftOut struct {
	Network  string `json:"network,omitempty"` // empty if it is not known
	Services bool   `json:"services"`          // rather than pods
	Reason   string `json:"reason"`            // see devnet.LeftOut
	Detail   string `json:"detail,omitempty"`
}

// DevPermission is a permission that the user does not have in a namespace.
type DevPermission struct {
	Verb      string `json:"verb"`
	Resource  string `json:"resource"` // such as pods/portforward
	Namespace string `json:"namespace"`
}

// DevLeft is something that could not be cleaned up.
type DevLeft struct {
	ConnID string `json:"conn_id"`
	Name   string `json:"name"` // the connection's
	Error  string `json:"error"`
}

// DevConnection is a connection from a program on this computer to the cluster.
type DevConnection struct {
	Target  string `json:"target"`
	UDP     bool   `json:"udp,omitempty"`
	Pod     string `json:"pod"`     // empty when it goes through the relay
	Started string `json:"started"` // RFC 3339
}

// DevFailure is a connection that did not reach the cluster.
type DevFailure struct {
	Target string `json:"target"`
	UDP    bool   `json:"udp,omitempty"`
	Error  string `json:"error"`
	Time   string `json:"time"` // RFC 3339
}

// DevOptions are the choices for a connection.
type DevOptions struct {
	Settings DevNetwork `json:"settings"` // those of the last time, or the defaults
	// Namespaces is empty when the user may not list them.
	Namespaces []string `json:"namespaces"`
	// Public are the namespaces with the name of a public domain, which are
	// left out unless the user picks them.
	Public []string `json:"public"`
}

// NewDevService creates a DevService. It ends the cluster network when its
// connection is disconnected and when b shuts down.
func NewDevService(c *Core, b *BrowseService) *DevService {
	return &DevService{core: c, browse: b, supported: slices.Contains([]string{"darwin", "linux", "windows"}, runtime.GOOS), socket: tunctl.Socket, elevate: elevate, check: checkDevNetwork}
}

// WatchDev calls f whenever Status or Intercepts may have changed.
func WatchDev(s *DevService, f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watch = f
}

// networkConnection is the ID and name of the connection whose network is
// connected, or empty.
func (s *DevService) networkConnection() (id, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil && s.cur.on {
		return s.cur.settings.ConnID, s.cur.name
	}
	return "", ""
}

// DevSummary is what the tray shows.
type DevSummary struct {
	Network  string // the name of the connection whose network is connected, or ""
	Clusters []DevCluster
	Sent     []string // the intercepts, such as "order · my requests (dev)"
}

// DevCluster is a connection whose network can be connected without choosing anything.
type DevCluster struct {
	ID, Name  string
	Connected bool
}

// SummarizeDev returns what the tray shows.
func SummarizeDev(s *DevService) DevSummary {
	var out DevSummary
	var id string
	id, out.Network = s.networkConnection()
	cfg, err := s.core.load()
	if err != nil {
		return out
	}
	names := map[string]string{}
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		names[c.ID] = cmp.Or(c.Alias, c.Name)
		// with the settings of the last time
		if s.supported && !c.ReadOnly() && slices.ContainsFunc(cfg.DevNetworks, func(d DevNetwork) bool { return d.ConnID == c.ID }) {
			out.Clusters = append(out.Clusters, DevCluster{ID: c.ID, Name: names[c.ID], Connected: c.ID == id})
		}
	}
	for _, v := range s.Intercepts() {
		if v.State == "ended" {
			continue
		}
		what := map[string]string{InterceptHeader: "my requests", InterceptAll: "all requests", InterceptPreview: "exposed"}[v.Kind]
		out.Sent = append(out.Sent, fmt.Sprintf("%s · %s (%s)", v.Service, what, names[v.ConnID]))
	}
	return out
}

// SwitchDevNetwork connects a connection's network with the settings of the last time.
func SwitchDevNetwork(ctx context.Context, s *DevService, connID string) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(cfg.DevNetworks, func(d DevNetwork) bool { return d.ConnID == connID })
	if i < 0 {
		return errNotFound
	}
	return s.Start(ctx, cfg.DevNetworks[i])
}

// Status returns the state of the cluster network and of the background service.
func (s *DevService) Status() DevStatus {
	st := DevStatus{Supported: s.supported, State: "off", Service: s.serviceState(), Connections: []DevConnection{}, Failures: []DevFailure{},
		Relay: access.Status{State: access.Off}, Left: []DevLeft{}, Networks: []DevRoute{}, LeftOut: []DevLeftOut{}, Missing: []DevPermission{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Error = s.failed
	for _, l := range s.left {
		st.Left = append(st.Left, DevLeft{ConnID: l.connID, Name: l.name, Error: l.err.Error()})
	}
	d := s.cur
	if d == nil {
		if s.next != nil {
			st.State, st.Settings = "starting", &s.next.settings
		}
		return st
	}
	if s.next != nil {
		st.Next = &s.next.settings
	}
	st.Relay = d.access.Status()
	st.State, st.Settings = "starting", &d.settings
	if d.on {
		st.State, st.Interface, st.Skipped, st.SystemProxy = "on", d.iface, d.skipped, d.proxy
		st.Networks = append(st.Networks, d.networks...)
		st.LeftOut = append(st.LeftOut, d.leftOut...)
		st.Missing = append(st.Missing, d.missing...)
	}
	for _, c := range d.network.Connections() {
		st.Connections = append(st.Connections, DevConnection{Target: c.Target, UDP: c.UDP, Pod: c.Pod, Started: c.Started.UTC().Format(time.RFC3339)})
	}
	for _, f := range d.network.Errors() {
		st.Failures = append(st.Failures, DevFailure{Target: f.Target, UDP: f.UDP, Error: f.Error, Time: f.Time.UTC().Format(time.RFC3339)})
	}
	return st
}

func (s *DevService) serviceState() string {
	r, err := tunctl.Status(s.socket)
	switch {
	case err == nil && r.Version == tunctl.Version:
		return "ready"
	case s.program() == "":
		return "unavailable"
	case err == nil:
		return "outdated"
	}
	return "missing"
}

// program is the theseus-tun that this copy of Theseus comes with, or "".
func (s *DevService) program() string {
	if s.core.opts.BundleDir == "" {
		return ""
	}
	p := filepath.Join(s.core.opts.BundleDir, exeName("theseus-tun"))
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return p
}

// InstallService installs the background service or replaces an older one. The
// system asks the user for an administrator's password; the error is
// "cancelled" if they do not give it.
func (s *DevService) InstallService(ctx context.Context) error {
	user, err := tunUser()
	if err != nil {
		return err
	}
	return s.runService(ctx, append([]string{"install"}, user...)...)
}

// UninstallService removes the background service without a trace. The system
// asks the user for an administrator's password.
func (s *DevService) UninstallService(ctx context.Context) error {
	return s.runService(ctx, "uninstall")
}

func (s *DevService) runService(ctx context.Context, args ...string) error {
	p := s.program()
	if p == "" {
		return errors.New("this copy of Theseus comes without theseus-tun")
	}
	s.change.Lock()
	defer s.change.Unlock()
	defer s.changed()
	// the network stays connected until the user has typed the password, as they may cancel
	if err := s.elevate(ctx, p, args...); err != nil {
		return err
	}
	s.stop() // the service has taken everything away already
	s.mu.Lock()
	s.failed = "" // that it ended was asked for
	s.mu.Unlock()
	return nil
}

// Options returns what can be chosen for a connection.
func (s *DevService) Options(ctx context.Context, connID string) (DevOptions, error) {
	if err := s.browse.checkWritable(connID); err != nil {
		return DevOptions{}, err
	}
	cfg, err := s.core.load()
	if err != nil {
		return DevOptions{}, err
	}
	o := DevOptions{Settings: DevNetwork{ConnID: connID}, Namespaces: []string{}, Public: []string{}}
	if i := slices.IndexFunc(cfg.DevNetworks, func(d DevNetwork) bool { return d.ConnID == connID }); i >= 0 {
		o.Settings = cfg.DevNetworks[i]
	}
	names, err := s.browse.Namespaces(ctx, connID)
	if apierrors.IsForbidden(err) {
		return o, nil
	}
	if err != nil {
		return o, err
	}
	o.Namespaces = names
	for _, ns := range names {
		if devnet.PublicDomain(ns) {
			o.Public = append(o.Public, ns)
		}
	}
	return o, nil
}

// Start connects a cluster's network to this computer, and keeps the settings
// for the next time. One that is connected goes on until the new one was
// found to be reachable, and stays if it is not. It is then cleaned up before
// the new one is connected: two are never there at once, and if the old one
// leaves something behind, the new one is not connected until Start is called
// again. Being stopped meanwhile is not an error.
func (s *DevService) Start(ctx context.Context, d DevNetwork) error {
	if err := s.browse.checkWritable(d.ConnID); err != nil {
		return err
	}
	if d.Namespace == "" {
		return errors.New("choose a namespace")
	}
	cidr, networks, err := devPrefixes(d)
	if err != nil {
		return err
	}
	switch s.serviceState() {
	case "ready":
	case "outdated":
		return errors.New("the background service is from another version of Theseus; update it first")
	default:
		return errors.New("the background service is not installed or does not run")
	}
	s.change.Lock()
	defer s.change.Unlock()
	defer s.changed()
	if err := s.stopIfInTheWay(ctx, d.ConnID); err != nil {
		return err
	}
	p, err := s.prepare(ctx, d, cidr, networks)
	if err != nil {
		if p != nil && p.ctx.Err() != nil {
			return nil
		}
		return err
	}
	if err := s.core.update(func(cfg *store.Config) error {
		cfg.DevNetworks = append(slices.DeleteFunc(cfg.DevNetworks, func(x DevNetwork) bool { return x.ConnID == d.ConnID }), d)
		return nil
	}); err != nil {
		p.cancel()
		return err
	}
	known := s.leftovers()
	s.stop()
	err = s.cleanUp(ctx)
	for _, l := range s.leftovers() {
		// the user has seen one in the cluster before; it must not keep them from working
		if l.namespace == "" || !slices.ContainsFunc(known, func(k devLeft) bool { return k.connID == l.connID && k.namespace == l.namespace }) {
			p.cancel()
			return fmt.Errorf("the network of the last cluster was disconnected, but not everything was cleaned up, so the new one was not connected: %w", err)
		}
	}
	return s.start(ctx, p)
}

// stopIfInTheWay disconnects the current network if it has taken over the
// address of another connection's cluster, which can then not be checked first.
func (s *DevService) stopIfInTheWay(ctx context.Context, connID string) error {
	s.mu.Lock()
	cur := s.cur
	s.mu.Unlock()
	if cur == nil || cur.settings.ConnID == connID {
		return nil
	}
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	if c, ok := cfg.Connection(connID); ok {
		hosts, err := devHosts(ctx, c)
		s.mu.Lock()
		routes := cur.routes
		s.mu.Unlock()
		if err != nil || needed(hosts, routes) != nil {
			s.stop()
		}
	}
	return nil
}

func (s *DevService) leftovers() []devLeft {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.left)
}

// CleanUp tries again to remove what earlier networks have left behind.
func (s *DevService) CleanUp(ctx context.Context) error {
	s.change.Lock()
	defer s.change.Unlock()
	defer s.changed()
	return s.cleanUp(ctx)
}

// cleanUp is CleanUp with s.change held.
func (s *DevService) cleanUp(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	s.mu.Lock()
	cur := s.cur
	s.mu.Unlock()
	before := s.leftovers()
	var left []devLeft
	var errs []error
	for _, l := range before {
		if _, ok := cfg.Connection(l.connID); l.namespace != "" && (!ok || time.Since(l.since) > access.Lifetime) {
			continue // nothing can be done about it, or it has ended by now
		}
		if cur != nil && (l.namespace == "" || cur.settings.ConnID == l.connID && cur.settings.Namespace == l.namespace) {
			continue // what is there now is in use, and took the place of what was left
		}
		if l.namespace == "" {
			l.err = s.checkGone()
		} else if cl, err := s.browse.clients(ctx, l.connID); err != nil {
			l.err = fmt.Errorf("a pod of theseus-relay may still run in %s, for 10 minutes at most: %w", l.namespace, err)
		} else {
			l.err = access.Remove(ctx, cl.Kube, l.namespace, accessID(l.connID))
		}
		if l.err != nil {
			left = append(left, l)
			errs = append(errs, l.err)
		}
	}
	s.mu.Lock()
	s.left = append(left, s.left[len(before):]...) // a network may have ended meanwhile, which only adds
	s.mu.Unlock()
	return errors.Join(errs...)
}

// checkGone returns an error if the background service still has an interface.
func (s *DevService) checkGone() error {
	if r, err := tunctl.Status(s.socket); err == nil && r.Interface != "" {
		return fmt.Errorf("the background service still has the network interface %s", r.Interface)
	}
	return nil // without the service, there is no interface either
}

// accessID tells the relay's pods of this Theseus and connection from others'.
func accessID(connID string) string {
	sum := sha256.Sum256([]byte(connID))
	return hex.EncodeToString(sum[:8])
}

func devPrefixes(d DevNetwork) (cidr netip.Prefix, networks []netip.Prefix, err error) {
	parse := func(v string) (netip.Prefix, error) {
		p, err := netip.ParsePrefix(strings.TrimSpace(v))
		if err != nil || !p.Addr().Is4() {
			return p, fmt.Errorf("%q is not an IPv4 network such as 10.244.0.0/16", v)
		}
		return p.Masked(), nil
	}
	cidr = devnet.DefaultCIDR
	if d.CIDR != "" {
		if cidr, err = parse(d.CIDR); err != nil {
			return cidr, nil, err
		}
	}
	for _, v := range d.Networks {
		p, err := parse(v)
		if err != nil {
			return cidr, nil, err
		}
		if p.Overlaps(cidr) {
			return cidr, nil, fmt.Errorf("the network %s overlaps with the virtual addresses in %s", p, cidr)
		}
		networks = append(networks, p)
	}
	return cidr, networks, nil
}

// devCluster is what the network uses of a connection's clients.
type devCluster struct{ *cluster.Clients }

func (c devCluster) Kube() kubernetes.Interface { return c.Clients.Kube }

// prepare finds out whether a network can be connected, with s.change held.
// It changes nothing on this computer. With an error, it returns the plan as
// well if that was stopped.
func (s *DevService) prepare(ctx context.Context, d DevNetwork, cidr netip.Prefix, networks []netip.Prefix) (*devPlan, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	conn, ok := cfg.Connection(d.ConnID)
	if !ok {
		return nil, errNotFound
	}
	hosts, err := devHosts(ctx, conn)
	if err != nil {
		return nil, err
	}
	routes := append([]netip.Prefix{cidr}, networks...)
	if err := needed(hosts, routes); err != nil {
		return nil, err
	}
	var names []string // not to be looked up in the cluster
	for _, h := range hosts {
		names = append(names, h.name)
	}
	addrs := s.addrs
	if addrs == nil || addrs.CIDR != cidr {
		addrs = devnet.NewAddresses(cidr)
	}
	lc := s.browse.live(d.ConnID)
	sctx, cancel := context.WithCancel(lc.ctx)
	p := &devPlan{conn: lc, ctx: sctx,
		devSession: devSession{settings: d, name: conn.Name, cancel: cancel, done: make(chan struct{}),
			addrs: addrs, routes: routes, hosts: hosts, auto: !d.ManualNetworks && len(networks) == 0}}
	for _, n := range networks {
		p.networks = append(p.networks, DevRoute{Network: n.String()})
	}
	clients := func(ctx context.Context) (devCluster, error) {
		if sctx.Err() != nil { // or it would connect again
			return devCluster{}, errDisconnected
		}
		// each time: the connection may be production by now
		if err := s.browse.checkWritable(d.ConnID); err != nil {
			return devCluster{}, err
		}
		cl, err := s.browse.clients(ctx, d.ConnID)
		return devCluster{cl}, err
	}
	p.access = access.New(access.Options{Namespace: d.Namespace, Image: s.core.relayImage(cfg.App), User: localUser(), ID: accessID(d.ConnID), OnChange: s.changedSoon,
		Cluster: func(ctx context.Context) (access.Cluster, error) { return clients(ctx) }})
	p.network = devnet.New(devnet.Options{
		Namespace: d.Namespace, PublicNamespaces: d.PublicNamespaces, Addresses: addrs, Scope: d.ConnID, Hosts: names,
		SearchDomain: runtime.GOOS != "darwin", Upstream: devnet.SystemDNS, OnChange: s.changedSoon,
		Cluster: func(ctx context.Context) (devnet.Cluster, error) { return clients(ctx) },
		Relay: func(ctx context.Context, network, addr string, conn io.ReadWriteCloser) error {
			if err := s.browse.checkWritable(d.ConnID); err != nil {
				return err
			}
			return p.access.Carry(ctx, network, addr, conn)
		}})

	s.mu.Lock()
	s.next = p
	if s.cur == nil {
		s.failed = ""
	}
	s.mu.Unlock()
	s.changed()
	defer func() {
		s.mu.Lock()
		s.next = nil
		s.mu.Unlock()
	}()
	tctx, stopTimeout := context.WithTimeout(ctx, 3*time.Minute) // as long as a login may take
	defer stopTimeout()
	defer context.AfterFunc(sctx, stopTimeout)()
	if p.zones, err = p.network.Zones(tctx); err != nil {
		if sctx.Err() == nil {
			cancel()
			return nil, err
		}
		return p, err
	}
	// neither of these keeps the network from being connected
	fctx, stopFinding := context.WithTimeout(tctx, devFindTimeout)
	defer stopFinding()
	var wg sync.WaitGroup
	wg.Go(func() { p.missing = devMissing(fctx, clients, append([]string{d.Namespace}, d.PublicNamespaces...)) })
	if p.auto {
		if p.found, err = p.find(fctx); err != nil {
			p.found.leftOut = []devnet.LeftOut{{Reason: devnet.LeftFailed, Detail: err.Error()}}
		}
	}
	wg.Wait()
	if sctx.Err() != nil {
		return p, sctx.Err()
	}
	return p, nil
}

// devMissing returns which permissions the user lacks in namespaces, of those
// that connections need. The cluster not saying so is taken for a yes.
func devMissing(ctx context.Context, clients func(context.Context) (devCluster, error), namespaces []string) []DevPermission {
	cl, err := clients(ctx)
	if err != nil {
		return nil
	}
	var asked []DevPermission
	for i, ns := range namespaces {
		asked = append(asked, DevPermission{"create", "pods/portforward", ns})
		if i == 0 { // where the relay's pod goes
			asked = append(asked, DevPermission{"create", "pods", ns}, DevPermission{"delete", "pods", ns})
		}
	}
	denied := make([]bool, len(asked))
	var wg sync.WaitGroup
	for i, p := range asked {
		wg.Go(func() {
			resource, sub, _ := strings.Cut(p.Resource, "/")
			r, err := cl.Kube().AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authv1.SelfSubjectAccessReview{Spec: authv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authv1.ResourceAttributes{Namespace: p.Namespace, Verb: p.Verb, Resource: resource, Subresource: sub}}}, metav1.CreateOptions{})
			denied[i] = err == nil && !r.Status.Allowed
		})
	}
	wg.Wait()
	var out []DevPermission
	for i, p := range asked {
		if denied[i] {
			out = append(out, p)
		}
	}
	return out
}

// find looks for the cluster's networks, and adds them to those found before.
// Those that this computer needs for something else are left out.
func (ses *devSession) find(ctx context.Context) (devFound, error) {
	hosts := slices.Clone(ses.hosts)
	for _, a := range devnet.DNSServers() { // they follow the network the computer is in
		hosts = append(hosts, devHost{addrs: []netip.Addr{a}})
	}
	refuse := func(p netip.Prefix) (reason, detail string) {
		if p.Overlaps(ses.addrs.CIDR) {
			return devnet.LeftUsed, ses.addrs.CIDR.String()
		}
		for _, h := range hosts {
			for _, a := range h.addrs {
				if p.Contains(a) {
					return devnet.LeftNeeded, a.String()
				}
			}
		}
		return "", ""
	}
	networks, left, err := ses.network.Networks(ctx, refuse)
	if err != nil {
		return devFound{}, err
	}
	before := slices.DeleteFunc(slices.Clone(ses.found.networks), func(n devnet.ClusterNetwork) bool {
		reason, _ := refuse(n.Prefix)
		return reason != ""
	})
	return devFound{devnet.Merge(before, networks), left}, nil
}

// takeOver has the background service take the networks over that were found,
// but for those that something else on the computer uses.
func (s *DevService) takeOver(ctx context.Context, ses *devSession, tun *tunctl.Session, f devFound) {
	var want []netip.Prefix
	for _, n := range f.networks {
		want = append(want, n.Prefix)
	}
	skipped, err := tun.SetRoutes(ctx, want)
	if ctx.Err() != nil {
		return // the session ends
	}
	routes := []netip.Prefix{ses.addrs.CIDR}
	var networks []DevRoute
	var left []DevLeftOut
	for _, l := range f.leftOut {
		left = append(left, DevLeftOut(l))
	}
	if err != nil {
		left = append(left, DevLeftOut{Reason: devnet.LeftFailed, Detail: err.Error()})
	}
	for _, n := range f.networks {
		i := slices.IndexFunc(skipped, func(r tunctl.SkippedRoute) bool { return r.Network == n.Prefix })
		switch {
		case err != nil:
		case i < 0:
			routes = append(routes, n.Prefix)
			networks = append(networks, DevRoute{Network: n.Prefix.String(), Kind: map[bool]string{true: "services", false: "pods"}[n.Services]})
			if n.Exact {
				networks[len(networks)-1].Kind = "pod"
			}
		case skipped[i].Used.IsValid():
			left = append(left, DevLeftOut{Network: n.Prefix.String(), Services: n.Services, Reason: devnet.LeftUsed, Detail: skipped[i].Used.String()})
		default:
			left = append(left, DevLeftOut{Network: n.Prefix.String(), Services: n.Services, Reason: devnet.LeftFailed, Detail: skipped[i].Error})
		}
	}
	s.mu.Lock()
	ses.found, ses.routes, ses.networks, ses.leftOut = f, routes, networks, left
	s.mu.Unlock()
}

// start connects a network that was prepared, with s.change held and nothing connected.
func (s *DevService) start(ctx context.Context, p *devPlan) (err error) {
	ses, sctx, lc := &p.devSession, p.ctx, p.conn
	s.browse.mu.Lock()
	if lc.ctx.Err() != nil {
		s.browse.mu.Unlock()
		p.cancel()
		return errDisconnected
	}
	lc.cleanups.Add(1) // Disconnect and quitting wait until the interface is gone
	s.browse.mu.Unlock()
	s.addrs = ses.addrs
	s.mu.Lock()
	s.cur, s.failed = ses, ""
	s.mu.Unlock()
	s.changed()

	started := false // the background service had an interface for this session
	var undo []func()
	end := func(why error) {
		ses.cancel()
		for _, f := range slices.Backward(undo) {
			f()
		}
		var left []devLeft
		if err := s.checkGone(); started && err != nil {
			left = append(left, devLeft{connID: ses.settings.ConnID, name: ses.name, since: time.Now(), err: err})
		}
		if err := ses.access.Close(); err != nil {
			left = append(left, devLeft{connID: ses.settings.ConnID, name: ses.name, namespace: ses.settings.Namespace, since: time.Now(), err: err})
		}
		s.mu.Lock()
		s.cur = nil
		s.left = append(s.left, left...)
		if why != nil {
			s.failed = why.Error()
		}
		s.mu.Unlock()
		lc.cleanups.Done()
		close(ses.done)
		s.changed()
	}
	defer func() {
		if err != nil {
			stopped := sctx.Err() != nil
			end(nil) // the caller gets the error
			if stopped {
				err = nil
			}
		}
	}()

	if err := sctx.Err(); err != nil {
		return err
	}
	pc, l, err := listenDNS()
	if err != nil {
		return fmt.Errorf("listen for DNS queries: %w", err)
	}
	undo = append(undo, func() { pc.Close(); l.Close() })
	go ses.network.ServeDNS(pc)
	go ses.network.ServeDNSOverTCP(l)
	tun, skipped, err := tunctl.Start(sctx, s.socket, tunctl.Config{CIDR: p.routes[0], Routes: p.routes[1:], Zones: p.zones, DNSPort: pc.LocalAddr().(*net.UDPAddr).Port,
		Search: ses.settings.Namespace + ".svc.cluster.local"},
		func(o tunctl.Open, c net.Conn) { _ = ses.network.Connect(sctx, o.Network(), o.Dst, c) })
	if err != nil {
		return err
	}
	started = true
	undo = append(undo, tun.Close)
	tctx, stopTimeout := context.WithTimeout(ctx, time.Minute)
	defer stopTimeout()
	defer context.AfterFunc(sctx, stopTimeout)()
	if err := s.check(tctx); err != nil {
		return err
	}
	if ses.auto {
		s.takeOver(sctx, ses, tun, ses.found)
		if err := sctx.Err(); err != nil {
			return err
		}
	}
	proxy := systemProxy()
	s.mu.Lock()
	ses.on, ses.iface, ses.skipped, ses.proxy = true, tun.Interface, skipped, proxy
	s.mu.Unlock()
	s.changed()
	go func() { end(s.keep(sctx, ses, tun, p.zones)) }()
	return nil
}

// listenDNS listens on the same port for DNS over UDP and TCP.
func listenDNS() (pc net.PacketConn, l net.Listener, err error) {
	for range 10 { // the port may be taken for one of them
		if pc, err = net.ListenPacket("udp4", "127.0.0.1:0"); err != nil {
			return nil, nil, err
		}
		if l, err = net.Listen("tcp4", pc.LocalAddr().String()); err == nil {
			return pc, l, nil
		}
		pc.Close()
	}
	return nil, nil, err
}

const (
	devCheckEvery = 2 * time.Second  // whether the connection became read-only
	devZonesEvery = 15 * time.Second // new namespaces and Services
	// devNetworksEvery is for new networks of the cluster, and for what else
	// on this computer has begun to use them, such as a VPN.
	devNetworksEvery = 2 * time.Minute
	devPodsEvery     = 30 * time.Second // the same if it is the addresses of single pods
	devFindTimeout   = 20 * time.Second
)

// findAgainAfter is how long the networks that were found are good for.
func (f devFound) findAgainAfter() time.Duration {
	single := slices.ContainsFunc(f.networks, func(n devnet.ClusterNetwork) bool { return n.Exact }) || // or there may be some soon
		slices.ContainsFunc(f.leftOut, func(l devnet.LeftOut) bool { return l.Reason != devnet.LeftNodes })
	if single {
		return devPodsEvery
	}
	return devNetworksEvery
}

// keep looks after a session until it ends, and returns why when it was not asked to.
func (s *DevService) keep(asked context.Context, ses *devSession, tun *tunctl.Session, zones []string) error {
	// on its own, as the background service can take minutes over routes and zones
	ctx, readOnly := context.WithCancelCause(asked)
	defer readOnly(nil)
	go func() {
		check := time.NewTicker(devCheckEvery)
		defer check.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-check.C:
				if err := s.browse.checkWritable(ses.settings.ConnID); err != nil {
					readOnly(err)
					return
				}
			}
		}
	}()
	ended := func() error {
		if asked.Err() != nil {
			return nil
		}
		return context.Cause(ctx)
	}
	refresh := time.NewTicker(devZonesEvery)
	defer refresh.Stop()
	found := make(chan []string, 1)
	finding := false
	networks := make(chan *devFound, 1)
	again := time.NewTimer(ses.found.findAgainAfter())
	defer again.Stop()
	if !ses.auto {
		again.Stop()
	}
	for {
		select {
		case <-ctx.Done():
			return ended()
		case <-tun.Done():
			if ctx.Err() != nil { // which is why it is gone
				return ended()
			}
			if err := tun.Err(); err != nil {
				return err
			}
			return errors.New("the background service stopped")
		case <-refresh.C:
			if finding {
				continue
			}
			finding = true
			go func() { // it may wait for a login
				rctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
				defer cancel()
				now, err := ses.network.Zones(rctx)
				if err != nil {
					now = nil // the cluster may be back the next time
				}
				found <- now
			}()
		case <-again.C:
			go func() {
				rctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
				defer cancel()
				f, err := ses.find(rctx)
				if err != nil {
					networks <- nil
					return
				}
				networks <- &f
			}()
		case f := <-networks:
			if f == nil { // the cluster does not answer, but other routes may have changed, and be why
				f = &ses.found
			}
			s.takeOver(ctx, ses, tun, *f)
			s.changed()
			again.Reset(ses.found.findAgainAfter())
		case now := <-found:
			finding = false
			if now == nil || slices.Equal(now, zones) {
				continue
			}
			skipped, err := tun.SetZones(ctx, now)
			if err != nil {
				continue // tun.Done tells when it is gone
			}
			zones = now
			s.mu.Lock()
			ses.skipped = skipped
			s.mu.Unlock()
			s.changed()
		}
	}
}

// Stop disconnects the cluster's network.
func (s *DevService) Stop() {
	s.mu.Lock()
	if s.cur != nil {
		s.cur.cancel() // also one that is starting, which holds s.change
	}
	if s.next != nil {
		s.next.cancel()
	}
	s.mu.Unlock()
	s.change.Lock()
	defer s.change.Unlock()
	s.stop()
	s.mu.Lock()
	s.failed = ""
	s.mu.Unlock()
	s.changed()
}

// stop is Stop with s.change held.
func (s *DevService) stop() {
	s.mu.Lock()
	ses := s.cur
	s.mu.Unlock()
	if ses != nil {
		ses.cancel()
		<-ses.done
	}
}

func (s *DevService) changed() {
	s.core.opts.Emit(EventDevNetwork, DevNetworkEvent{})
	s.watched()
}

func (s *DevService) watched() {
	s.mu.Lock()
	watch := s.watch
	s.mu.Unlock()
	if watch != nil {
		watch()
	}
}

// changedSoon tells the frontend of connections, of which there can be hundreds in a second.
func (s *DevService) changedSoon() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.emit == nil {
		s.emit = time.AfterFunc(500*time.Millisecond, func() {
			s.mu.Lock()
			s.emit = nil
			s.mu.Unlock()
			s.core.opts.Emit(EventDevNetwork, DevNetworkEvent{})
		})
	}
}

// devHost is something that Theseus itself connects to.
type devHost struct {
	name  string
	addrs []netip.Addr // IPv4
}

// devHosts returns what Theseus itself connects to for a connection: the API
// server, or the proxy or SSH host before it.
func devHosts(ctx context.Context, c *model.Connection) ([]devHost, error) {
	var names []string
	add := func(server string) error {
		u, err := url.Parse(server)
		if err != nil {
			return fmt.Errorf("parse %s: %w", server, err)
		}
		names = append(names, u.Hostname())
		return nil
	}
	switch {
	case c.Mode == model.ModeSSHTunnel && c.SSH != nil:
		names = append(names, c.SSH.Host[strings.LastIndex(c.SSH.Host, "@")+1:])
		// it can be an alias in the user's ssh configuration
		gctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		names = append(names, (&remote.SSHLauncher{Target: *c.SSH}).Reaches(gctx)...)
		cancel()
	case c.Cluster != nil:
		if err := add(c.Cluster.Server); err != nil {
			return nil, err
		}
		if c.Cluster.ProxyURL != "" {
			if err := add(c.Cluster.ProxyURL); err != nil {
				return nil, err
			}
		}
	}
	var hosts []devHost
	for _, n := range names {
		h := devHost{name: strings.ToLower(n)}
		if slices.ContainsFunc(hosts, func(x devHost) bool { return x.name == h.name }) {
			continue
		}
		if addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", n); err == nil {
			for _, a := range addrs {
				h.addrs = append(h.addrs, a.Unmap())
			}
		}
		hosts = append(hosts, h)
	}
	return hosts, nil
}

// needed returns an error if a host is in a network that is to be taken over,
// as Theseus could not reach it any more.
func needed(hosts []devHost, networks []netip.Prefix) error {
	for _, h := range hosts {
		for _, a := range h.addrs {
			for _, n := range networks {
				if n.Contains(a) {
					return fmt.Errorf("Theseus needs %s (%s) to reach the cluster, so the network %s cannot be taken over", h.name, a, n)
				}
			}
		}
	}
	return nil
}

// checkDevNetwork finds out, as other programs would, whether queries for the
// cluster's names and connections to it arrive at Theseus.
func checkDevNetwork(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var addrs []netip.Addr
	for { // the system takes a moment to see the new DNS settings
		var err error
		if addrs, err = net.DefaultResolver.LookupNetIP(ctx, "ip4", devnet.CheckName); err == nil && len(addrs) > 0 {
			break
		}
		select {
		case <-ctx.Done():
			return errors.New("this computer does not ask Theseus for the cluster's names: another program, such as a VPN or a proxy, may handle all DNS queries")
		case <-time.After(300 * time.Millisecond):
		}
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", netip.AddrPortFrom(addrs[0].Unmap(), 80).String())
	if err == nil {
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		b, _ := io.ReadAll(io.LimitReader(c, 100))
		if string(b) == devnet.CheckReply {
			return nil
		}
	}
	return errors.New("connections to the cluster do not arrive at Theseus: another program, such as a VPN or a proxy, may take them")
}
