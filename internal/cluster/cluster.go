// Package cluster turns connection configs into client-go clients: direct mode talks to the API server, remote modes go through kbx-agent.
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

	"github.com/fqix/kbx/internal/agent"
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

// RemoteContext builds the agent config for a remote-mode connection.
func RemoteContext(c *model.Connection, sg SecretGetter, readOnly bool) (agent.ContextConfig, error) {
	if c.Remote == nil {
		return agent.ContextConfig{}, fmt.Errorf("connection %s has no remote cluster config", c.Name)
	}
	cc := agent.ContextConfig{ID: c.ID, Source: c.Remote.CredSource, ReadOnly: readOnly || c.Production}
	switch c.Remote.CredSource {
	case model.CredRemoteKubeconfig:
		cc.Context, cc.Kubeconfig = c.Remote.Context, c.Remote.KubeconfigPath
	case model.CredKbx:
		a := c.Cluster
		if a == nil || a.Server == "" {
			return cc, fmt.Errorf("connection %s has no cluster server", c.Name)
		}
		cc.Server, cc.CAData, cc.TLSServerName, cc.Insecure = a.Server, a.CAData, a.TLSServerName, a.InsecureSkipTLS
		switch a.Auth.Type {
		case model.AuthToken:
			tok, err := sg.GetSecret(a.Auth.TokenRef)
			if err != nil {
				return cc, fmt.Errorf("read token: %w", err)
			}
			cc.Token = string(tok)
		case model.AuthClientCert:
			key, err := sg.GetSecret(a.Auth.KeyRef)
			if err != nil {
				return cc, fmt.Errorf("read client key: %w", err)
			}
			cc.CertData, cc.KeyData = a.Auth.CertData, key
		case model.AuthExec:
			return cc, errors.New("exec plugins are not supported for kbx-held credentials in remote modes; use the remote kubeconfig")
		default:
			return cc, fmt.Errorf("unknown auth type %q", a.Auth.Type)
		}
	default:
		return cc, fmt.Errorf("unknown credential source %q", c.Remote.CredSource)
	}
	return cc, nil
}

// RemoteRestConfig returns the rest.Config that reaches a connection through the agent.
func RemoteRestConfig(connID string, rt http.RoundTripper) *rest.Config {
	return &rest.Config{Host: "http://kbx-agent" + agent.PathPrefix + connID, Transport: rt}
}

// Options configures a Factory.
type Options struct {
	Secrets       SecretGetter
	Dist          *remote.Dist                 // required for remote modes
	Interactive   bool                         // true for the GUI, false for kbx-mcp
	ReadOnly      func(*model.Connection) bool // connections it returns true for are read-only at the agent; nil means only production connections are
	PreferMCPAuth bool                         // use MCPAuth instead of Auth when a connection has one (kbx-mcp)
	LauncherEnv   []string                     // extra environment for ssh, e.g. askpass (GUI)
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
	remote *remote.Client // the session used in remote modes
	connID string         // the connection, as the agent knows it in remote modes
}

// Warm makes sure the remote session is up (installing the agent if needed); it does nothing in direct mode.
// It lets callers set up the session with a longer timeout than a single request gets.
func (cl *Clients) Warm(ctx context.Context) error {
	switch {
	case cl.remote != nil:
		return cl.remote.Ensure(ctx)
	case cl.tunnel != nil:
		return cl.tunnel.Ensure(ctx)
	}
	return nil
}

// connTracker dials for direct-mode clients and remembers their open connections, to close them all.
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

// Factory caches clients per connection; remote connections on the same host share one session.
type Factory struct {
	opts    Options
	mu      sync.Mutex
	cfg     *store.Config
	clients map[string]cachedClients
	remotes map[string]*remoteEntry
	retired []*remote.Tunnel // of connections that changed, see remote.Tunnel.Retire
}

type cachedClients struct {
	hash    string
	clients *Clients
}

type remoteEntry struct {
	hash   string
	client *remote.Client
}

// NewFactory creates a Factory.
func NewFactory(cfg *store.Config, opts Options) *Factory {
	return &Factory{opts: opts, cfg: cfg, clients: map[string]cachedClients{}, remotes: map[string]*remoteEntry{}}
}

// Update switches to a new config; changed connections are rebuilt on the
// next Get, and those no longer in the config are dropped.
func (f *Factory) Update(cfg *store.Config) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg = cfg
	live := map[string]bool{}
	hosts := map[string]bool{}
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		live[c.ID] = true
		if l, err := remote.NewLauncher(c, f.opts.Interactive, f.opts.LauncherEnv); err == nil {
			hosts[l.Key()] = true
		}
	}
	for id, cached := range f.clients {
		if !live[id] {
			f.retire(cached.clients)
			delete(f.clients, id)
		}
	}
	for key, e := range f.remotes {
		if !hosts[key] {
			go e.client.Close()
			delete(f.remotes, key)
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
	var (
		rc     *rest.Config
		rt     *remote.Client
		conns  *connTracker
		tunnel *remote.Tunnel
		hash   string
		err    error
	)
	if c.IsRemote() {
		rt, hash, err = f.remoteTransport(c)
		if err != nil {
			return nil, err
		}
		rc = RemoteRestConfig(c.ID, rt)
	} else {
		c = f.effective(c)
		hash = hashOf(c.Mode, c.Cluster, c.SSH) // not the name or notes: a new tunnel may ask for a password
		if cached, ok := f.clients[id]; ok && cached.hash == hash {
			return cached.clients, nil
		}
		if rc, err = DirectConfig(c, f.opts.Secrets, f.opts.Interactive); err != nil {
			return nil, err
		}
		conns = newConnTracker()
		rc.Dial = conns.dial
		if c.Mode == model.ModeSSHTunnel {
			if tunnel, err = f.openTunnel(c, rc); err != nil {
				return nil, err
			}
		}
	}
	if cached, ok := f.clients[id]; ok && cached.hash == hash {
		return cached.clients, nil
	}
	cl, err := newClients(rc)
	if err != nil {
		if tunnel != nil {
			tunnel.Close()
		}
		return nil, err
	}
	cl.conns, cl.tunnel, cl.remote, cl.connID = conns, tunnel, rt, c.ID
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
			f.opts.Progress(l.Key(), step)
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

// remoteTransport returns the session for the connection's remote host, rebuilding it when any connection on that host changes.
func (f *Factory) remoteTransport(c *model.Connection) (*remote.Client, string, error) {
	if f.opts.Dist == nil {
		return nil, "", errors.New("no agent packages configured; remote modes are unavailable")
	}
	l, err := remote.NewLauncher(c, f.opts.Interactive, f.opts.LauncherEnv)
	if err != nil {
		return nil, "", err
	}
	key := l.Key()
	var sc agent.SessionConfig
	for i := range f.cfg.Connections {
		other := &f.cfg.Connections[i]
		if !other.IsRemote() {
			continue
		}
		ol, err := remote.NewLauncher(other, f.opts.Interactive, f.opts.LauncherEnv)
		if err != nil || ol.Key() != key {
			continue
		}
		cc, err := RemoteContext(f.effective(other), f.opts.Secrets, f.readOnly(other))
		if err != nil {
			if other.ID == c.ID {
				return nil, "", err
			}
			continue // a broken config for another connection on the host does not affect this one
		}
		sc.Contexts = append(sc.Contexts, cc)
	}
	hash := hashOf(sc, key)
	if e, ok := f.remotes[key]; ok {
		if e.hash == hash {
			return e.client, hash, nil
		}
		go e.client.Close()
	}
	progress := func(step string) {
		if f.opts.Progress != nil {
			f.opts.Progress(key, step)
		}
	}
	client := remote.NewClient(l, f.opts.Dist, sc, progress)
	f.remotes[key] = &remoteEntry{hash: hash, client: client}
	return client, hash, nil
}

// Disconnect forgets the clients of a connection, so that the next Get starts
// afresh, and returns what closes their network connections: the caller may
// still have something to finish. A remote session that another connection on
// the host uses stays open.
func (f *Factory) Disconnect(id string) (closeConns func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cached, ok := f.clients[id]
	if !ok {
		return func() {}
	}
	delete(f.clients, id)
	cl := cached.clients
	if cl.remote == nil {
		return func() {
			cl.conns.close()
			if cl.tunnel != nil {
				cl.tunnel.Close()
			}
		}
	}
	for _, other := range f.clients {
		if other.clients.remote == cl.remote {
			return func() {}
		}
	}
	for key, e := range f.remotes {
		if e.client == cl.remote {
			delete(f.remotes, key)
		}
	}
	return func() { _ = cl.remote.Disconnect() }
}

// Close closes all remote sessions and tunnels.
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
	for _, e := range f.remotes {
		e.client.Close()
	}
	f.remotes = map[string]*remoteEntry{}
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

func (f *Factory) readOnly(c *model.Connection) bool {
	return f.opts.ReadOnly != nil && f.opts.ReadOnly(c)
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
