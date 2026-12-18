package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/fqix/kbx/internal/agent"
	"github.com/fqix/kbx/internal/cluster"
)

// Local tools (helm, the kubectl terminal) reach a connection through a proxy
// kbx runs on 127.0.0.1: one per connection, on a random port, over TLS with
// a certificate made for this kbx process (client-go sends credentials only
// over TLS), answering only requests with its random token. The kubeconfig handed to the tools holds
// that token, never the real credentials, and lives only while kbx runs.
// Requests go through the connection's own clients, so direct, ssh-remote
// and tsh-remote connections all work; production connections are read-only
// here as everywhere. Over a remote agent, protocol upgrades (kubectl exec,
// port-forward) cannot pass and are refused with an explanation.

type localProxy struct {
	connID     string
	srv        *http.Server
	addr       string
	token      string
	caPEM      []byte
	kubeconfig string // file path
}

// toolKubeconfig returns a kubeconfig for local tools that points at the
// connection's local proxy, starting the proxy on first use.
func (s *BrowseService) toolKubeconfig(ctx context.Context, connID string) (string, error) {
	cfg, err := s.core.load()
	if err != nil {
		return "", err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return "", fmt.Errorf("connection %s not found", connID)
	}
	lc := s.live(connID)
	if _, err := s.clients(ctx, connID); err != nil { // fail here rather than on the tool's first request
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lc.ctx.Err() != nil {
		return "", errDisconnected
	}
	if p, ok := s.proxies[connID]; ok {
		return p.kubeconfig, writeToolKubeconfig(p, c.Name, c.DefaultNamespace)
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		return "", err
	}
	certPEM, keyPEM, err := s.proxyCert()
	if err != nil {
		return "", err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return "", err
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		return "", fmt.Errorf("start the local proxy: %w", err)
	}
	dir, err := s.toolDir()
	if err != nil {
		ln.Close()
		return "", err
	}
	p := &localProxy{connID: connID, addr: ln.Addr().String(), token: hex.EncodeToString(tok), caPEM: certPEM, kubeconfig: filepath.Join(dir, safeFileName(connID)+".kubeconfig")}
	p.srv = &http.Server{Handler: s.proxyHandler(p), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	if err := writeToolKubeconfig(p, c.Name, c.DefaultNamespace); err != nil {
		p.srv.Close()
		return "", err
	}
	if s.proxies == nil {
		s.proxies = map[string]*localProxy{}
	}
	s.proxies[connID] = p
	return p.kubeconfig, nil
}

// toolDir is a private folder for the tool kubeconfigs of this kbx process.
func (s *BrowseService) toolDir() (string, error) {
	if s.tmpDir != "" {
		return s.tmpDir, nil
	}
	dir, err := os.MkdirTemp("", "kbx-tools-")
	if err != nil {
		return "", err
	}
	s.tmpDir = dir
	return dir, nil
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeFileName(s string) string { return unsafeChars.ReplaceAllString(s, "_") }

// writeToolKubeconfig writes (again: the name or namespace may have changed)
// the kubeconfig of a proxy, readable only by the user.
func writeToolKubeconfig(p *localProxy, name, namespace string) error {
	ctxName := safeFileName(name)
	if ctxName == "" {
		ctxName = "kbx"
	}
	kc := clientcmdapi.NewConfig()
	kc.Clusters[ctxName] = &clientcmdapi.Cluster{Server: "https://" + p.addr, CertificateAuthorityData: p.caPEM}
	kc.AuthInfos[ctxName] = &clientcmdapi.AuthInfo{Token: p.token}
	kc.Contexts[ctxName] = &clientcmdapi.Context{Cluster: ctxName, AuthInfo: ctxName, Namespace: namespace}
	kc.CurrentContext = ctxName
	b, err := clientcmd.Write(*kc)
	if err != nil {
		return err
	}
	return os.WriteFile(p.kubeconfig, b, 0o600)
}

// proxyCert returns this process's self-signed certificate for 127.0.0.1,
// making it on first use; it is its own CA, trusted only by the tool
// kubeconfigs.
func (s *BrowseService) proxyCert() (certPEM, keyPEM []byte, err error) {
	if s.proxyCertPEM != nil {
		return s.proxyCertPEM, s.proxyKeyPEM, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "kbx local proxy"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour), // one process, however long it runs
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	s.proxyCertPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	s.proxyKeyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
	return s.proxyCertPEM, s.proxyKeyPEM, nil
}

// proxyHandler checks the token and forwards to the connection.
func (s *BrowseService) proxyHandler(p *localProxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(p.token)) != 1 {
			writeProxyStatus(w, http.StatusUnauthorized, "Unauthorized", "kbx local proxy: wrong or missing token")
			return
		}
		r.Header.Del("Authorization")
		cfg, err := s.core.load()
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "KbxError", err.Error())
			return
		}
		c, ok := cfg.Connection(p.connID)
		if !ok {
			writeProxyStatus(w, http.StatusNotFound, "KbxUnknownContext", "the connection was deleted")
			return
		}
		if c.Production {
			if reason := agent.ReadOnlyViolation(r, r.URL.Path); reason != "" {
				writeProxyStatus(w, http.StatusForbidden, "KbxReadOnly", c.Name+" is marked production, which is read-only: "+reason)
				return
			}
		}
		cl, err := s.clients(r.Context(), p.connID)
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "KbxError", err.Error())
			return
		}
		upgrade := r.Header.Get("Upgrade") != ""
		if upgrade && cl.Config.Transport != nil {
			writeProxyStatus(w, http.StatusNotImplemented, "KbxNoUpgrade",
				"exec, attach and port-forward cannot pass through a remote kbx-agent from local tools; use the Shell and Forward buttons in kbx")
			return
		}
		target, rt, err := upstreamFor(cl, upgrade)
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "KbxError", err.Error())
			return
		}
		rp := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(target)
				pr.Out.Header.Del("Authorization") // the transport adds the connection's credentials
			},
			Transport:     rt,
			FlushInterval: -1, // watches and log follows
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				writeProxyStatus(w, http.StatusBadGateway, "KbxUpstreamError", err.Error())
			},
		}
		rp.ServeHTTP(w, r)
	})
}

// upstreamFor returns the API server URL of a connection and the transport to
// it: the one its clients share. Upgrades need HTTP/1.1 to the API server, so
// they get a transport that offers only that.
func upstreamFor(cl *cluster.Clients, upgrade bool) (*url.URL, http.RoundTripper, error) {
	host := cl.Config.Host
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	target, err := url.Parse(host)
	if err != nil {
		return nil, nil, err
	}
	if !upgrade {
		return target, cl.HTTP.Transport, nil
	}
	c := rest.CopyConfig(cl.Config)
	c.TLSClientConfig.NextProtos = []string{"http/1.1"}
	rt, err := rest.TransportFor(c)
	return target, rt, err
}

func writeProxyStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","message":%q,"reason":%q,"code":%d}`, msg, reason, code)
}

// stopProxies stops the local proxies and removes their kubeconfigs.
func (s *BrowseService) stopProxies() {
	s.mu.Lock()
	ps := s.proxies
	s.proxies = nil
	dir := s.tmpDir
	s.tmpDir = ""
	s.mu.Unlock()
	for _, p := range ps {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = p.srv.Shutdown(ctx)
		cancel()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

var errNoTool = errors.New("not found")

// findTool finds a command line tool: on PATH, else where package managers
// put it (a GUI app started from the Finder gets a minimal PATH).
func findTool(home, name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), "/snap/bin", "/usr/bin"} {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w on PATH or in the usual folders; install it first", name, errNoTool)
}
