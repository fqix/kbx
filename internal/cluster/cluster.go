// Package cluster turns connection configs into client-go clients, straight to the API server or through an SSH tunnel.
package cluster

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/connrotation"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/store"
)

// SecretGetter reads decrypted credentials; *store.Store implements it.
type SecretGetter interface {
	GetSecret(model.SecretRef) ([]byte, error)
}

// DirectConfig builds the rest.Config for a direct-mode connection.
func DirectConfig(c *model.Connection, sg SecretGetter, interactive bool) (*rest.Config, error) {
	a := c.Cluster
	if a == nil || a.Server == "" {
		return nil, fmt.Errorf("connection %s has no cluster server", c.Name)
	}
	rc := &rest.Config{
		Host:       a.Server,
		CAData:     a.CAData,
		ServerName: a.TLSServerName,
		Insecure:   a.InsecureSkipTLS,
	}
	switch a.Auth.Type {
	case model.AuthToken:
		tok, err := sg.GetSecret(a.Auth.TokenRef)
		if err != nil {
			return nil, fmt.Errorf("read token: %w", err)
		}
		rc.BearerToken = string(tok)
	case model.AuthClientCert:
		key, err := sg.GetSecret(a.Auth.KeyRef)
		if err != nil {
			return nil, fmt.Errorf("read client key: %w", err)
		}
		rc.CertData, rc.KeyData = a.Auth.CertData, key
	case model.AuthExec:
		if a.Auth.Exec == nil {
			return nil, fmt.Errorf("connection %s uses exec auth but has no exec config", c.Name)
		}
		rc.ExecProvider = execProvider(a.Auth.Exec, interactive)
	default:
		return nil, fmt.Errorf("unknown auth type %q", a.Auth.Type)
	}
	// Proxy must be set explicitly: when it is nil client-go uses http.ProxyFromEnvironment,
	// and an inherited HTTPS_PROXY would silently reroute requests (see the Proxy field in client-go rest/config.go).
	switch {
	case a.ProxyURL != "":
		u, err := url.Parse(a.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("parse proxy-url: %w", err)
		}
		rc.Proxy = http.ProxyURL(u)
	case a.UseEnvProxy:
		rc.Proxy = http.ProxyFromEnvironment
	default:
		rc.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	}
	return rc, nil
}

func execProvider(e *model.ExecConfig, interactive bool) *clientcmdapi.ExecConfig {
	if e == nil {
		return nil
	}
	ec := &clientcmdapi.ExecConfig{
		Command:         e.Command,
		Args:            e.Args,
		APIVersion:      e.APIVersion,
		InteractiveMode: clientcmdapi.ExecInteractiveMode(e.InteractiveMode),
	}
	for _, v := range e.Env {
		ec.Env = append(ec.Env, clientcmdapi.ExecEnvVar{Name: v.Name, Value: v.Value})
	}
	if !interactive {
		ec.InteractiveMode = clientcmdapi.NeverExecInteractiveMode
	} else if ec.InteractiveMode == "" {
		ec.InteractiveMode = clientcmdapi.IfAvailableExecInteractiveMode
	}
	return ec
}

// Options configures a Factory.
type Options struct {
	Secrets       SecretGetter
	Interactive   bool     // true for the GUI, false for kbx-mcp
	PreferMCPAuth bool     // use MCPAuth instead of Auth when a connection has one (kbx-mcp)
	LauncherEnv   []string // extra environment for ssh, e.g. askpass (GUI)
	Progress      func(key, step string)
}

// Clients holds the clients for one connection.
type Clients struct {
	Config    *rest.Config
	Kube      kubernetes.Interface
	Dynamic   dynamic.Interface
	Discovery discovery.CachedDiscoveryInterface
	Mapper    meta.ResettableRESTMapper
	Metrics   metricsclient.Interface
	HTTP      *http.Client // shared by the clients above, with the connection's credentials

	conns  *connTracker   // the open connections in direct and ssh-tunnel mode
	tunnel *remote.Tunnel // in ssh-tunnel mode
}

// Warm makes sure the SSH tunnel is up; it does nothing in direct mode.
// It lets callers wait for ssh with a longer timeout than a single request gets.
func (cl *Clients) Warm(ctx context.Context) error {
	if cl.tunnel != nil {
		return cl.tunnel.Ensure(ctx)
	}
	return nil
}

// connTracker dials for clients and remembers their open connections, to close them all.
type connTracker struct {
	dialer *connrotation.Dialer
	closed atomic.Bool
}

func newConnTracker() *connTracker {
	// the dialer client-go uses when none is set
	return &connTracker{dialer: connrotation.NewDialer((&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext)}
}

var errDisconnected = errors.New("the connection was closed")

func (t *connTracker) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if t.closed.Load() {
		return nil, errDisconnected
	}
	c, err := t.dialer.DialContext(ctx, network, address)
	if err == nil && t.closed.Load() { // closed while dialing
		c.Close()
		return nil, errDisconnected
	}
	return c, err
}

func (t *connTracker) close() {
	t.closed.Store(true)
	t.dialer.CloseAll()
}

// Factory caches clients per connection.
type Factory struct {
	opts    Options
	mu      sync.Mutex
	cfg     *store.Config
	clients map[string]cachedClients
	retired []*remote.Tunnel // of connections that changed, see remote.Tunnel.Retire
}

type cachedClients struct {
	hash    string
	clients *Clients
}

// NewFactory creates a Factory.
func NewFactory(cfg *store.Config, opts Options) *Factory {
	return &Factory{opts: opts, cfg: cfg, clients: map[string]cachedClients{}}
}

// Update switches to a new config; changed connections are rebuilt on the
// next Get, and those no longer in the config are dropped.
func (f *Factory) Update(cfg *store.Config) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = cfg
	live := map[string]bool{}
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		live[c.ID] = true
	}
	for id, cached := range f.clients {
		if !live[id] {
			f.retire(cached.clients)
			delete(f.clients, id)
		}
	}
}

// Get returns the clients for a connection.
func (f *Factory) Get(id string) (*Clients, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.cfg.Connection(id)
	if !ok {
		return nil, fmt.Errorf("connection %s not found", id)
	}
	c = f.effective(c)
	hash := hashOf(c.Mode, c.Cluster, c.SSH) // not the name or notes: a new tunnel may ask for a password
	if cached, ok := f.clients[id]; ok && cached.hash == hash {
		return cached.clients, nil
	}
	if c.Mode != model.ModeDirect && c.Mode != model.ModeSSHTunnel {
		return nil, fmt.Errorf("unknown mode %q", c.Mode)
	}
	rc, err := DirectConfig(c, f.opts.Secrets, f.opts.Interactive)
	if err != nil {
		return nil, err
	}
	conns := newConnTracker()
	rc.Dial = conns.dial
	var tunnel *remote.Tunnel
	if c.Mode == model.ModeSSHTunnel {
		if tunnel, err = f.openTunnel(c, rc); err != nil {
			return nil, err
		}
	}
	cl, err := newClients(rc)
	if err != nil {
		if tunnel != nil {
			tunnel.Close()
		}
		return nil, err
	}
	cl.conns, cl.tunnel = conns, tunnel
	if old, ok := f.clients[id]; ok {
		f.retire(old.clients)
	}
	f.clients[id] = cachedClients{hash: hash, clients: cl}
	return cl, nil
}

// openTunnel makes rc reach the API server through c's SSH host.
func (f *Factory) openTunnel(c *model.Connection, rc *rest.Config) (*remote.Tunnel, error) {
	if c.SSH == nil || c.SSH.Host == "" {
		return nil, errors.New("ssh-tunnel connection has no host")
	}
	target, err := tunnelTarget(c.Cluster.Server)
	if err != nil {
		return nil, err
	}
	l := &remote.SSHLauncher{Target: *c.SSH, Interactive: f.opts.Interactive, Env: f.opts.LauncherEnv}
	t, err := remote.NewTunnel(l, target, func(step string) {
		if f.opts.Progress != nil {
			f.opts.Progress(c.SSH.Host, step)
		}
	})
	if err != nil {
		return nil, err
	}
	rc.Proxy = http.ProxyURL(t.ProxyURL())
	rc.Wrap(func(rt http.RoundTripper) http.RoundTripper { return &tunnelTransport{rt: rt, tunnel: t} })
	return t, nil
}

// tunnelTarget is the host:port of an API server URL; the tunnel only carries TLS.
func tunnelTarget(server string) (string, error) {
	u, err := url.Parse(server)
	if err != nil {
		return "", fmt.Errorf("parse the cluster server: %w", err)
	}
	if u.Scheme != "https" || u.Hostname() == "" {
		return "", fmt.Errorf("an SSH tunnel needs an https:// cluster server, not %q", server)
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

// tunnelTransport adds to errors why the SSH host could not reach the API server.
type tunnelTransport struct {
	rt     http.RoundTripper
	tunnel *remote.Tunnel
}

func (t *tunnelTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.rt.RoundTrip(req)
	if err != nil && req.Context().Err() == nil {
		if msg := t.tunnel.OpenError(); msg != "" {
			err = fmt.Errorf("%w (the SSH host cannot reach the cluster server: %s)", err, msg)
		}
	}
	return resp, err
}

// WrappedRoundTripper implements k8s.io/apimachinery/pkg/util/net.RoundTripperWrapper.
func (t *tunnelTransport) WrappedRoundTripper() http.RoundTripper { return t.rt }

// retire lets go of clients whose connection changed or was deleted. Called with f.mu held.
func (f *Factory) retire(cl *Clients) {
	if cl.tunnel != nil {
		f.retired = append(f.retired, cl.tunnel)
		go cl.tunnel.Retire()
	}
}

// Disconnect forgets the clients of a connection, so that the next Get starts
// afresh, and returns what closes their network connections: the caller may
// still have something to finish.
func (f *Factory) Disconnect(id string) (closeConns func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cached, ok := f.clients[id]
	if !ok {
		return func() {}
	}
	delete(f.clients, id)
	cl := cached.clients
	return func() {
		cl.conns.close()
		if cl.tunnel != nil {
			cl.tunnel.Close()
		}
	}
}

// Close closes all SSH tunnels.
func (f *Factory) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	tunnels := f.retired
	for _, cached := range f.clients {
		if t := cached.clients.tunnel; t != nil {
			tunnels = append(tunnels, t)
		}
	}
	var wg sync.WaitGroup
	for _, t := range tunnels {
		wg.Go(t.Close)
	}
	wg.Wait()
	f.retired = nil
	f.clients = map[string]cachedClients{}
}

// ServerVersion requests /version to test a connection.
func ServerVersion(ctx context.Context, cl *Clients) (*version.Info, error) {
	body, err := cl.Kube.Discovery().RESTClient().Get().AbsPath("/version").Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	var info version.Info
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("parse version info: %w", err)
	}
	return &info, nil
}

func hashOf(v ...any) string {
	data, _ := json.Marshal(v)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

// effective returns the connection config to use: with PreferMCPAuth, MCPAuth replaces Auth when set.
func (f *Factory) effective(c *model.Connection) *model.Connection {
	if !f.opts.PreferMCPAuth || c.MCPAuth == nil || c.Cluster == nil {
		return c
	}
	cp := *c
	access := *c.Cluster
	access.Auth = *c.MCPAuth
	cp.Cluster = &access
	return &cp
}

func newClients(rc *rest.Config) (*Clients, error) {
	if rc.UserAgent == "" {
		rc.UserAgent = rest.DefaultKubernetesUserAgent()
	}
	// one client for all: client-go does not share transports between configs that set Dial
	hc, err := rest.HTTPClientFor(rc)
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	kube, err := kubernetes.NewForConfigAndClient(rc, hc)
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	dyn, err := dynamic.NewForConfigAndClient(dynamic.ConfigFor(rc), hc)
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}
	met, err := metricsclient.NewForConfigAndClient(rc, hc)
	if err != nil {
		return nil, fmt.Errorf("create metrics client: %w", err)
	}
	disc := memory.NewMemCacheClient(kube.Discovery())
	return &Clients{
		Config:    rc,
		Kube:      kube,
		Dynamic:   dyn,
		Discovery: disc,
		Mapper:    restmapper.NewDeferredDiscoveryRESTMapper(disc),
		Metrics:   met,
		HTTP:      hc,
	}, nil
}
