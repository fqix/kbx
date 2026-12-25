package service

import (
	"context"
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
	"strconv"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/model"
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
	addrs  *devnet.Addresses // of all sessions
	failed string            // why the last one ended by itself
	emit   *time.Timer
	watch  func(cluster string) // see WatchDevNetwork

	intercepts interceptor
	emitTaken  *time.Timer // guarded by mu
}

// devSession is a connected cluster network.
type devSession struct {
	settings DevNetwork
	name     string // the connection's
	network  *devnet.Network
	cancel   context.CancelFunc
	done     chan struct{} // closed when everything is undone
	on       bool          // false while starting
	iface    string
	skipped  []string
	proxy    bool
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
}

// DevConnection is a connection from a program on this computer to the cluster.
type DevConnection struct {
	Target  string `json:"target"`
	Pod     string `json:"pod"`
	Started string `json:"started"` // RFC 3339
}

// DevFailure is a connection that did not reach the cluster.
type DevFailure struct {
	Target string `json:"target"`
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
	return &DevService{core: c, browse: b, supported: runtime.GOOS == "darwin", socket: tunctl.Socket, elevate: elevate, check: checkDevNetwork}
}

// WatchDevNetwork calls f with the name of the connection whose network is
// connected, or "", whenever that may have changed.
func WatchDevNetwork(s *DevService, f func(cluster string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watch = f
}

// Status returns the state of the cluster network and of the background service.
func (s *DevService) Status() DevStatus {
	st := DevStatus{Supported: s.supported, State: "off", Service: s.serviceState(), Connections: []DevConnection{}, Failures: []DevFailure{}}
	s.mu.Lock()
	defer s.mu.Unlock()
	st.Error = s.failed
	d := s.cur
	if d == nil {
		return st
	}
	st.State, st.Settings = "starting", &d.settings
	if d.on {
		st.State, st.Interface, st.Skipped, st.SystemProxy = "on", d.iface, d.skipped, d.proxy
	}
	for _, c := range d.network.Connections() {
		st.Connections = append(st.Connections, DevConnection{Target: c.Target, Pod: c.Pod, Started: c.Started.UTC().Format(time.RFC3339)})
	}
	for _, f := range d.network.Errors() {
		st.Failures = append(st.Failures, DevFailure{Target: f.Target, Error: f.Error, Time: f.Time.UTC().Format(time.RFC3339)})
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
// system asks the user for an administrator's password.
func (s *DevService) InstallService(ctx context.Context) error {
	return s.runService(ctx, "install", "--uid", strconv.Itoa(os.Getuid()))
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
	s.stop()
	defer s.changed()
	return s.elevate(ctx, p, args...)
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

// Start connects a cluster's network to this computer, in place of the one
// that may be connected, and keeps the settings for the next time. Being
// stopped meanwhile is not an error.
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
	if err := s.core.update(func(cfg *store.Config) error {
		cfg.DevNetworks = append(slices.DeleteFunc(cfg.DevNetworks, func(x DevNetwork) bool { return x.ConnID == d.ConnID }), d)
		return nil
	}); err != nil {
		return err
	}
	s.change.Lock()
	defer s.change.Unlock()
	s.stop()
	return s.start(ctx, d, cidr, networks)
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

// start is Start with s.change held and nothing connected.
func (s *DevService) start(ctx context.Context, d DevNetwork, cidr netip.Prefix, networks []netip.Prefix) (err error) {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	conn, ok := cfg.Connection(d.ConnID)
	if !ok {
		return errNotFound
	}
	hosts, err := devHosts(ctx, conn, append([]netip.Prefix{cidr}, networks...))
	if err != nil {
		return err
	}
	if s.addrs == nil || s.addrs.CIDR != cidr {
		s.addrs = devnet.NewAddresses(cidr)
	}
	lc := s.browse.live(d.ConnID)
	sctx, cancel := context.WithCancel(lc.ctx)
	ses := &devSession{settings: d, name: conn.Name, cancel: cancel, done: make(chan struct{})}
	ses.network = devnet.New(devnet.Options{
		Namespace: d.Namespace, PublicNamespaces: d.PublicNamespaces, Addresses: s.addrs, Scope: d.ConnID, Hosts: hosts,
		Upstream: devnet.SystemDNS, OnChange: s.changedSoon,
		Cluster: func(ctx context.Context) (devnet.Cluster, error) {
			if sctx.Err() != nil { // or it would connect again
				return nil, errDisconnected
			}
			// each time: the connection may be production by now
			if err := s.browse.checkWritable(d.ConnID); err != nil {
				return nil, err
			}
			cl, err := s.browse.clients(ctx, d.ConnID)
			if err != nil {
				return nil, err
			}
			return devCluster{cl}, nil
		}})

	s.browse.mu.Lock()
	if lc.ctx.Err() != nil {
		s.browse.mu.Unlock()
		cancel()
		return errDisconnected
	}
	lc.cleanups.Add(1) // Disconnect and quitting wait until the interface is gone
	s.browse.mu.Unlock()
	s.mu.Lock()
	s.cur, s.failed = ses, ""
	s.mu.Unlock()
	s.changed()

	var undo []func()
	end := func(why error) {
		cancel()
		for _, f := range slices.Backward(undo) {
			f()
		}
		s.mu.Lock()
		s.cur = nil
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

	tctx, stopTimeout := context.WithTimeout(ctx, 3*time.Minute) // as long as a login may take
	defer stopTimeout()
	defer context.AfterFunc(sctx, stopTimeout)()
	zones, err := ses.network.Zones(tctx)
	if err != nil {
		return err
	}
	pc, l, err := listenDNS()
	if err != nil {
		return fmt.Errorf("listen for DNS queries: %w", err)
	}
	undo = append(undo, func() { pc.Close(); l.Close() })
	go ses.network.ServeDNS(pc)
	go ses.network.ServeDNSOverTCP(l)
	tun, skipped, err := tunctl.Start(s.socket, tunctl.Config{CIDR: cidr, Routes: networks, Zones: zones, DNSPort: pc.LocalAddr().(*net.UDPAddr).Port},
		func(dst netip.AddrPort, c net.Conn) { _ = ses.network.Connect(sctx, dst, c) })
	if err != nil {
		return err
	}
	undo = append(undo, tun.Close)
	if err := s.check(tctx); err != nil {
		return err
	}
	proxy := systemProxy()
	s.mu.Lock()
	ses.on, ses.iface, ses.skipped, ses.proxy = true, tun.Interface, skipped, proxy
	s.mu.Unlock()
	s.changed()
	go func() { end(s.keep(sctx, ses, tun, zones)) }()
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
)

// keep looks after a session until it ends, and returns why when it was not asked to.
func (s *DevService) keep(ctx context.Context, ses *devSession, tun *tunctl.Session, zones []string) error {
	check, refresh := time.NewTicker(devCheckEvery), time.NewTicker(devZonesEvery)
	defer check.Stop()
	defer refresh.Stop()
	found := make(chan []string, 1)
	finding := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tun.Done():
			return errors.New("the background service stopped")
		case <-check.C:
			if err := s.browse.checkWritable(ses.settings.ConnID); err != nil {
				return err
			}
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
		case now := <-found:
			finding = false
			if now == nil || slices.Equal(now, zones) {
				continue
			}
			skipped, err := tun.SetZones(now)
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
	s.mu.Lock()
	watch, name := s.watch, ""
	if s.cur != nil && s.cur.on {
		name = s.cur.name
	}
	s.mu.Unlock()
	if watch != nil {
		watch(name)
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

// devHosts returns the names of what Theseus itself connects to for a
// connection: the API server, or the proxy or SSH host before it. None may be in a
// network that is taken over, as Theseus could not reach it any more.
func devHosts(ctx context.Context, c *model.Connection, networks []netip.Prefix) ([]string, error) {
	var hosts []string
	add := func(server string) error {
		u, err := url.Parse(server)
		if err != nil {
			return fmt.Errorf("parse %s: %w", server, err)
		}
		hosts = append(hosts, strings.ToLower(u.Hostname()))
		return nil
	}
	switch {
	case c.Mode == model.ModeSSHTunnel && c.SSH != nil:
		// an alias in the user's ssh configuration is not found below, and left out
		hosts = append(hosts, strings.ToLower(c.SSH.Host[strings.LastIndex(c.SSH.Host, "@")+1:]))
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
	for _, h := range hosts {
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", h)
		if err != nil {
			continue
		}
		for _, a := range addrs {
			for _, n := range networks {
				if n.Contains(a.Unmap()) {
					return nil, fmt.Errorf("Theseus needs %s (%s) to reach the cluster, so the network %s cannot be taken over", h, a.Unmap(), n)
				}
			}
		}
	}
	return hosts, nil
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
