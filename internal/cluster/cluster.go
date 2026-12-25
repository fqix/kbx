// Package cluster turns connection configs into client-go clients: straight to the API server, through an SSH tunnel, or with kubectl on an SSH host.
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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	resourceclient "k8s.io/client-go/kubernetes/typed/resource/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/connrotation"
	metricsclient "k8s.io/metrics/pkg/client/clientset/versioned"

	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/store"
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
	Secrets     SecretGetter
	Interactive bool     // true for the GUI, false for theseus-mcp
	LauncherEnv []string // extra environment for ssh, e.g. askpass (GUI)
	Progress    func(key, step string)
	LockDir     string // for the connect commands' lock files; empty uses the user's cache folder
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

	conns   *connTracker     // the open connections in direct and ssh-tunnel mode
	tunnel  *remote.Tunnel   // in ssh-tunnel mode
	connect *conncmd.Connect // nil without a connect command
	kubectl *remote.Kubectl  // in ssh-kubectl mode

	forwarder *kstream.Forwarder
}

// HostKubeconfig returns the kubeconfig on the SSH host that an ssh-kubectl
// connection uses, without its credentials.
func (cl *Clients) HostKubeconfig(ctx context.Context) (string, error) {
	if cl.kubectl == nil {
		return "", errors.New("the connection does not use a kubeconfig on an SSH host")
	}
	return cl.kubectl.ConfigView(ctx)
}

// Warm makes sure the connect command has run and the SSH tunnel is up.
// It lets callers wait for them with a longer timeout than a single request gets.
func (cl *Clients) Warm(ctx context.Context) error {
	runs := 0
	if cl.connect != nil {
		var err error
		if runs, err = cl.connect.Ensure(ctx); err != nil {
			return err
		}
	}
	if cl.tunnel == nil {
		return nil
	}
	err := cl.tunnel.Ensure(ctx)
	if cl.connect == nil || !needsLogin(nil, err) {
		return err
	}
	if retry, cerr := cl.connect.Again(ctx, runs); cerr != nil {
		return cerr
	} else if !retry {
		return err
	}
	return cl.tunnel.Ensure(ctx)
}

// needsLogin reports whether a request may have failed for want of a login
// that the connect command could renew.
func needsLogin(resp *http.Response, err error) bool {
	if resp != nil {
		return resp.StatusCode == http.StatusUnauthorized
	}
	if _, ok := errors.AsType[*remote.SSHError](err); ok {
		return true
	}
	// how client-go reports a failed exec plugin; it has no error type for it
	return err != nil && strings.Contains(err.Error(), "getting credentials: ")
}

// loginTransport runs the connect command again when a login seems to have
// expired, and then repeats the request if it only reads.
type loginTransport struct {
	rt      http.RoundTripper
	connect *conncmd.Connect
}

func (t *loginTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || req.Body != nil {
		return t.rt.RoundTrip(req)
	}
	runs, err := t.connect.Ensure(req.Context())
	if err != nil {
		return nil, err
	}
	resp, err := t.rt.RoundTrip(req.Clone(req.Context()))
	if !needsLogin(resp, err) {
		return resp, err
	}
	retry, cerr := t.connect.Again(req.Context(), runs)
	if cerr == nil && !retry {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	if cerr != nil {
		return nil, cerr
	}
	return t.rt.RoundTrip(req.Clone(req.Context()))
}

// WrappedRoundTripper implements k8s.io/apimachinery/pkg/util/net.RoundTripperWrapper.
func (t *loginTransport) WrappedRoundTripper() http.RoundTripper { return t.rt }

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
	hash := hashOf(c.Mode, c.Cluster, c.SSH, c.Kubectl, c.ConnectCommand) // not the name or notes: a new tunnel may ask for a password
	if cached, ok := f.clients[id]; ok && cached.hash == hash {
		return cached.clients, nil
	}
	connect, err := f.connectCommand(c)
	if err != nil {
		return nil, err
	}
	var (
		rc     *rest.Config
		conns  *connTracker
		tunnel *remote.Tunnel
	)
	switch c.Mode {
	case model.ModeDirect, model.ModeSSHTunnel:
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
	case model.ModeSSHKubectl:
		if rc, err = f.kubectlConfig(c); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown mode %q", c.Mode)
	}
	cl, err := newClients(rc, connect)
	if err != nil {
		if tunnel != nil {
			tunnel.Close()
		}
		return nil, err
	}
	cl.conns, cl.tunnel = conns, tunnel
	cl.kubectl, _ = rc.Transport.(*remote.Kubectl)
	if old, ok := f.clients[id]; ok {
		f.retire(old.clients)
	}
	f.clients[id] = cachedClients{hash: hash, clients: cl}
	return cl, nil
}

// connectCommand returns nil when c has none.
func (f *Factory) connectCommand(c *model.Connection) (*conncmd.Connect, error) {
	if c.ConnectCommand == "" {
		return nil, nil
	}
	dir := f.opts.LockDir
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, fmt.Errorf("get user cache directory: %w", err)
		}
		dir = filepath.Join(cache, "theseus")
	}
	name := c.Name
	return conncmd.New(c.ConnectCommand, dir, func(step string) {
		if f.opts.Progress != nil {
			f.opts.Progress(name, step)
		}
	}), nil
}

// kubectlConfig makes the clients use kubectl on c's SSH host.
func (f *Factory) kubectlConfig(c *model.Connection) (*rest.Config, error) {
	if c.SSH == nil || c.SSH.Host == "" {
		return nil, errors.New("ssh-kubectl connection has no host")
	}
	var k *remote.Kubectl
	switch {
	case c.Cluster != nil:
		config, err := kubeconfigFor(c, f.opts.Secrets)
		if err != nil {
			return nil, err
		}
		k = remote.NewKubectlWithConfig(f.launcher(c), config)
	case c.Kubectl != nil && c.Kubectl.Context != "":
		k = remote.NewKubectl(f.launcher(c), *c.Kubectl)
	default:
		return nil, errors.New("ssh-kubectl connection has neither a cluster nor a kubectl context")
	}
	// the host name is never looked up
	return &rest.Config{Host: "http://kubectl", Transport: k}, nil
}

// ErrRemoteExec refuses exec plugins in ssh-kubectl mode: kubectl would run
// their command on the SSH host, where Theseus runs nothing but kubectl get.
var ErrRemoteExec = errors.New("a kubeconfig with an exec plugin cannot be used over ssh-kubectl, as the plugin would run on the SSH host; use a token or client certificate, or leave the kubeconfig empty to use the host's")

// kubeconfigFor writes the cluster and credentials of c as a kubeconfig.
func kubeconfigFor(c *model.Connection, sg SecretGetter) ([]byte, error) {
	if c.Cluster.Auth.Type == model.AuthExec {
		return nil, ErrRemoteExec
	}
	rc, err := DirectConfig(c, sg, false)
	if err != nil {
		return nil, err
	}
	const name = "theseus"
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[name] = &clientcmdapi.Cluster{Server: rc.Host, CertificateAuthorityData: rc.CAData, TLSServerName: rc.ServerName, InsecureSkipTLSVerify: rc.Insecure, ProxyURL: c.Cluster.ProxyURL}
	cfg.AuthInfos[name] = &clientcmdapi.AuthInfo{Token: rc.BearerToken, ClientCertificateData: rc.CertData, ClientKeyData: rc.KeyData}
	cfg.Contexts[name] = &clientcmdapi.Context{Cluster: name, AuthInfo: name}
	cfg.CurrentContext = name
	return clientcmd.Write(*cfg)
}

func (f *Factory) launcher(c *model.Connection) *remote.SSHLauncher {
	return &remote.SSHLauncher{Target: *c.SSH, Interactive: f.opts.Interactive, Env: f.opts.LauncherEnv}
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
	t, err := remote.NewTunnel(f.launcher(c), target, func(step string) {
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
	cl.forwarder.Close()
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
		cl.forwarder.Close()
		if cl.conns != nil {
			cl.conns.close()
		}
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

// clientset reads resource.k8s.io as JSON, the other groups as protobuf where
// the server has it. Teleport filters lists of namespaced objects by the
// user's roles, and answers with an error when it has to send kinds it does
// not know, such as ResourceClaims, as protobuf.
type clientset struct {
	*kubernetes.Clientset
	dra resourceclient.ResourceV1Interface
}

func (c clientset) ResourceV1() resourceclient.ResourceV1Interface { return c.dra }

func newClients(rc *rest.Config, connect *conncmd.Connect) (*Clients, error) {
	if rc.UserAgent == "" {
		rc.UserAgent = rest.DefaultKubernetesUserAgent()
	}
	// one client for all: client-go does not share transports between configs that set Dial
	hc, err := rest.HTTPClientFor(rc)
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	if connect != nil { // outside the credentials, so that it sees a failed exec plugin
		hc.Transport = &loginTransport{rt: hc.Transport, connect: connect}
	}
	kube, err := kubernetes.NewForConfigAndClient(rc, hc)
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	asJSON := rest.CopyConfig(rc)
	asJSON.ContentType, asJSON.AcceptContentTypes = "application/json", "application/json"
	dra, err := resourceclient.NewForConfigAndClient(asJSON, hc)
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
		Kube:      clientset{Clientset: kube, dra: dra},
		Dynamic:   dyn,
		Discovery: disc,
		Mapper:    restmapper.NewDeferredDiscoveryRESTMapper(disc),
		Metrics:   met,
		HTTP:      hc,
		connect:   connect,
		forwarder: kstream.NewForwarder(rc),
	}, nil
}
