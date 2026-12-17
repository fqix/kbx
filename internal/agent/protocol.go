// Package agent is kbx-agent, which runs on the remote host: it serves HTTP/2 (h2c)
// over the SSH session's stdin/stdout, reverse-proxies /k8s/<connection ID>/... to the API server
// and runs exec and port-forward for the local side (see stream.go).
//
// The local side (internal/remote) also uses the protocol types in this package.
package agent

import (
	"io"
	"net"
	"sync"
	"time"
)

// ProtocolVersion is the version of the protocol between the local side and the agent.
// Version 2 added the exec and port-forward endpoints.
const ProtocolVersion = 2

// Line prefixes printed by the agent during bootstrap.
const (
	ReadyPrefix    = "KBX_AGENT_READY"
	ErrorPrefix    = "KBX_AGENT_ERROR"
	ContextsPrefix = "KBX_CONTEXTS"
)

// PathPrefix is the proxy path prefix; full paths are /k8s/<connection ID>/<API path>.
const PathPrefix = "/k8s/"

// SessionConfig is the first JSON line the agent reads from stdin after it starts.
type SessionConfig struct {
	Protocol int             `json:"protocol"`
	Contexts []ContextConfig `json:"contexts"`
}

// ContextConfig describes how the agent reaches one cluster.
type ContextConfig struct {
	ID       string `json:"id"`
	Source   string `json:"source"` // remote_kubeconfig | kbx
	ReadOnly bool   `json:"read_only"`

	// Source=remote_kubeconfig
	Context    string `json:"context,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`

	// Source=kbx: credentials are kept only in the agent's memory
	Server        string `json:"server,omitempty"`
	CAData        []byte `json:"ca_data,omitempty"`
	TLSServerName string `json:"tls_server_name,omitempty"`
	Insecure      bool   `json:"insecure,omitempty"`
	Token         string `json:"token,omitempty"`
	CertData      []byte `json:"cert_data,omitempty"`
	KeyData       []byte `json:"key_data,omitempty"`
}

// ContextInfo is a remote kubeconfig context listed by `kbx-agent contexts`, without credentials.
type ContextInfo struct {
	Name      string `json:"name"`
	Cluster   string `json:"cluster"`
	Server    string `json:"server"`
	Namespace string `json:"namespace,omitempty"`
	Current   bool   `json:"current,omitempty"`
}

// NewStreamConn wraps a reader and a writer as a net.Conn for http2.
// Deadlines are not supported (Set*Deadline are no-ops); closeFn is called at most once.
func NewStreamConn(r io.Reader, w io.Writer, closeFn func() error) net.Conn {
	return &streamConn{r: r, w: w, closeFn: closeFn}
}

type streamConn struct {
	r       io.Reader
	w       io.Writer
	closeFn func() error
	once    sync.Once
	err     error
}

func (c *streamConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c *streamConn) Write(p []byte) (int, error) { return c.w.Write(p) }

func (c *streamConn) Close() error {
	c.once.Do(func() {
		if c.closeFn != nil {
			c.err = c.closeFn()
		}
	})
	return c.err
}

func (c *streamConn) LocalAddr() net.Addr              { return stdioAddr{} }
func (c *streamConn) RemoteAddr() net.Addr             { return stdioAddr{} }
func (c *streamConn) SetDeadline(time.Time) error      { return nil }
func (c *streamConn) SetReadDeadline(time.Time) error  { return nil }
func (c *streamConn) SetWriteDeadline(time.Time) error { return nil }

type stdioAddr struct{}

func (stdioAddr) Network() string { return "stdio" }
func (stdioAddr) String() string  { return "stdio" }
