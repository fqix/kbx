// Package localproxy lets local tools (helm, kubectl) use a connection of any
// mode without its credentials.
package localproxy

import (
	"bytes"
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
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/model"
)

// Local tools (helm, the kubectl terminal) reach a connection through a proxy
// Theseus runs on 127.0.0.1: one per connection, on a random port, over TLS with
// a certificate made for this Theseus process (client-go sends credentials only
// over TLS), answering only requests with its random token. The kubeconfig handed to the tools holds
// that token, never the real credentials, and lives only while Theseus runs.
// Requests go through the connection's own clients, so every connection mode
// works; read-only connections are read-only here as everywhere.

type proxy struct {
	connID     string
	srv        *http.Server
	addr       string
	token      string
	service    string // a token for the services in the cluster only
	caPEM      []byte
	kubeconfig string // file path
}

// Manager runs the proxies of a process.
type Manager struct {
	// Connection returns the current settings of a connection.
	Connection func(connID string) (*model.Connection, error)
	// Clients returns the clients of a connection, connecting it if needed.
	Clients func(ctx context.Context, connID string) (*cluster.Clients, error)

	mu              sync.Mutex
	proxies         map[string]*proxy
	dir             string // of the kubeconfigs
	certPEM, keyPEM []byte // the proxies' certificate, made once per process
}

// Kubeconfig returns the path of a kubeconfig for local tools that points at
// the connection's proxy, starting the proxy on first use. Get the clients of
// the connection first, to fail before a tool's first request does.
func (m *Manager) Kubeconfig(connID string) (string, error) {
	c, err := m.Connection(connID)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.proxies[connID]; ok {
		return p.kubeconfig, writeKubeconfig(p, c.Name, c.DefaultNamespace)
	}
	tok := make([]byte, 64) // two tokens
	if _, err := rand.Read(tok); err != nil {
		return "", err
	}
	certPEM, keyPEM, err := m.cert()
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
	dir, err := m.toolDir()
	if err != nil {
		ln.Close()
		return "", err
	}
	p := &proxy{connID: connID, addr: ln.Addr().String(), token: hex.EncodeToString(tok[:32]), service: hex.EncodeToString(tok[32:]), caPEM: certPEM, kubeconfig: filepath.Join(dir, safeFileName(connID)+".kubeconfig")}
	p.srv = &http.Server{Handler: m.handler(p), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	if err := writeKubeconfig(p, c.Name, c.DefaultNamespace); err != nil {
		p.srv.Close()
		return "", err
	}
	if m.proxies == nil {
		m.proxies = map[string]*proxy{}
	}
	m.proxies[connID] = p
	return p.kubeconfig, nil
}

// ServiceToken returns a second token of the connection's proxy, once
// Kubeconfig has started it. It only reaches services, through the service
// proxy of the API server, and never gets a redirect: a client that talks to a
// service would follow one to the rest of the API, with the token.
func (m *Manager) ServiceToken(connID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.proxies[connID]; ok {
		return p.service
	}
	return ""
}

var serviceProxy = regexp.MustCompile(`^/api/v1/namespaces/[a-z0-9-]+/services/[a-z0-9.:-]+/proxy/`)

// toolDir is a private folder for the kubeconfigs of this process.
func (m *Manager) toolDir() (string, error) {
	if m.dir != "" {
		return m.dir, nil
	}
	dir, err := os.MkdirTemp("", "theseus-tools-")
	if err != nil {
		return "", err
	}
	m.dir = dir
	return dir, nil
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeFileName(s string) string { return unsafeChars.ReplaceAllString(s, "_") }

// writeKubeconfig writes (again: the name or namespace may have changed)
// the kubeconfig of a proxy, readable only by the user.
func writeKubeconfig(p *proxy, name, namespace string) error {
	ctxName := safeFileName(name)
	if ctxName == "" {
		ctxName = "theseus"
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
	if old, err := os.ReadFile(p.kubeconfig); err == nil && bytes.Equal(old, b) {
		return nil // a tool may be reading it
	}
	return os.WriteFile(p.kubeconfig, b, 0o600)
}

// cert returns this process's self-signed certificate for 127.0.0.1,
// making it on first use; it is its own CA, trusted only by the tool
// kubeconfigs.
func (m *Manager) cert() (certPEM, keyPEM []byte, err error) {
	if m.certPEM != nil {
		return m.certPEM, m.keyPEM, nil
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
		Subject:               pkix.Name{CommonName: "Theseus local proxy"},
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
	m.certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	m.keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
	return m.certPEM, m.keyPEM, nil
}

// handler checks the token and forwards to the connection.
func (m *Manager) handler(p *proxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		toService := subtle.ConstantTimeCompare([]byte(got), []byte(p.service)) == 1
		if !toService && subtle.ConstantTimeCompare([]byte(got), []byte(p.token)) != 1 {
			writeProxyStatus(w, http.StatusUnauthorized, "Unauthorized", "Theseus local proxy: wrong or missing token")
			return
		}
		r.Header.Del("Authorization")
		if toService && (!serviceProxy.MatchString(r.URL.Path) || slices.Contains(strings.Split(r.URL.Path, "/"), "..")) {
			writeProxyStatus(w, http.StatusForbidden, "Forbidden", "Theseus local proxy: this token only reaches services")
			return
		}
		c, err := m.Connection(p.connID)
		if errors.Is(err, ErrNoConnection) {
			writeProxyStatus(w, http.StatusNotFound, "TheseusUnknownContext", "the connection was deleted")
			return
		}
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "TheseusError", err.Error())
			return
		}
		if c.ReadOnly() {
			if reason := readOnlyViolation(r, r.URL.Path); reason != "" {
				writeProxyStatus(w, http.StatusForbidden, "TheseusReadOnly", ReadOnlyError(c).Error()+" ("+reason+")")
				return
			}
		}
		cl, err := m.Clients(r.Context(), p.connID)
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "TheseusError", err.Error())
			return
		}
		upgrade := r.Header.Get("Upgrade") != ""
		target, rt, err := upstreamFor(cl, upgrade)
		if err != nil {
			writeProxyStatus(w, http.StatusBadGateway, "TheseusError", err.Error())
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
				writeProxyStatus(w, http.StatusBadGateway, "TheseusUpstreamError", err.Error())
			},
		}
		if toService {
			rp.ModifyResponse = func(resp *http.Response) error { resp.Header.Del("Location"); return nil }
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

// Stop stops the proxy of a connection, if it has one.
func (m *Manager) Stop(connID string) {
	m.mu.Lock()
	p := m.proxies[connID]
	delete(m.proxies, connID)
	m.mu.Unlock()
	if p != nil {
		_ = p.srv.Close()
		_ = os.Remove(p.kubeconfig)
	}
}

// Close stops the proxies and removes their kubeconfigs.
func (m *Manager) Close() {
	m.mu.Lock()
	ps, dir := m.proxies, m.dir
	m.proxies, m.dir = nil, ""
	m.mu.Unlock()
	for _, p := range ps {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = p.srv.Shutdown(ctx)
		cancel()
	}
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// ErrNoConnection is what Manager.Connection returns for one that was deleted.
var ErrNoConnection = errors.New("connection not found")
