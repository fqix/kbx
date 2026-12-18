// Package mcpserver implements the kbx-mcp tools (design doc §8).
//
// Every call reloads config.json, so permission changes made in the GUI apply
// immediately; only the tool list is fixed when the client connects.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/policy"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/store"
)

// Error codes beyond those in package policy (design doc §8.4).
const (
	CodeSSHFailed       = "KBX_SSH_FAILED"
	CodeTshLogin        = "KBX_TSH_LOGIN_REQUIRED"
	CodeTshFailed       = "KBX_TSH_FAILED"
	CodeAgentInstall    = "KBX_AGENT_INSTALL_FAILED"
	CodeKeyringAccess   = "KBX_KEYRING_ACCESS_FAILED"
	CodeClusterError    = "KBX_CLUSTER_ERROR"
	defaultTimeout      = 15 * time.Second
	maxTimeout          = 60 * time.Second
	sessionSetupTimeout = 120 * time.Second
	defaultLimit        = 100
	maxLimit            = 1000
)

// ConfigLoader loads the current config; *store.Store implements it.
type ConfigLoader interface {
	LoadConfig() (*store.Config, error)
}

// Options configures a Server.
type Options struct {
	Config  ConfigLoader
	Secrets cluster.SecretGetter
	Dist    *remote.Dist // nil: remote modes are unavailable
	Logger  *log.Logger
	Client  policy.Client // who uses the tools; the zero value means MCP clients

	// Set when the tools run inside the GUI, where ssh and tsh can ask the user.
	Interactive bool
	LauncherEnv []string
}

// Server holds the state shared by all tool calls.
type Server struct {
	opts Options

	mu      sync.Mutex
	pol     *policy.Policy
	factory *cluster.Factory
}

// New creates a Server.
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = log.New(nopWriter{}, "", 0)
	}
	if opts.Client == (policy.Client{}) {
		opts.Client = policy.MCPClient
	}
	s := &Server{opts: opts, pol: policy.NewFor(model.MCPPolicy{}, opts.Client)}
	s.factory = cluster.NewFactory(&store.Config{}, cluster.Options{
		Secrets:       opts.Secrets,
		Dist:          opts.Dist,
		Interactive:   opts.Interactive,
		LauncherEnv:   opts.LauncherEnv,
		PreferMCPAuth: true,
		ReadOnly: func(c *model.Connection) bool {
			// called with s.mu held, from factory.Get
			return s.pol.ConnectionReadOnly(c)
		},
		Progress: func(key, step string) { opts.Logger.Printf("%s: %s", key, step) },
	})
	return s
}

// Close closes all remote sessions.
func (s *Server) Close() { s.factory.Close() }

// Disconnect closes the network connections of one connection; the next call that uses it opens them again.
func (s *Server) Disconnect(connID string) { s.factory.Disconnect(connID)() }

// MCPServer builds the MCP server, registering the tools the current policy
// enables.
func (s *Server) MCPServer(version string) (*mcp.Server, error) {
	cfg, err := s.opts.Config.LoadConfig()
	if err != nil {
		return nil, err
	}
	enabled := map[string]bool{}
	for _, t := range policy.NewFor(cfg.MCP, s.opts.Client).Tools() {
		enabled[t] = true
	}
	instructions := "Read-only access to the Kubernetes clusters configured in kbx. "
	for _, t := range policy.WriteTools {
		if enabled[t] {
			instructions = "Access to the Kubernetes clusters configured in kbx. Write tools are enabled, but only connections " +
				"marked READ-ONLY = no in kbx_list_connections accept writes; preview a change with dry_run when the effect is not obvious. "
			break
		}
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "kbx", Version: version}, &mcp.ServerOptions{
		Instructions: instructions +
			"Start with kbx_list_connections; pass its connection name to the other tools. " +
			"Use kbx_api_resources to find resource names and kbx_explain for field meanings instead of guessing. " +
			"Results are capped; when a result says it is incomplete, narrow the query.",
	})
	registerTools(srv, s, enabled)
	registerInsightTools(srv, s, enabled)
	registerWriteTools(srv, s, enabled)
	return srv, nil
}

// call is the per-call context for a tool that targets one connection.
type call struct {
	ctx  context.Context
	conn *model.Connection
	pol  *policy.Policy
	cl   *cluster.Clients
}

// begin loads the config, checks the tool and connection against the policy,
// makes sure a remote session is up, and returns a context bounded by the
// tool timeout. The caller must call the returned cancel func.
func (s *Server) begin(ctx context.Context, tool, connName string, timeoutSecs int) (*call, context.CancelFunc, error) {
	cfg, pol, err := s.loadPolicy(tool)
	if err != nil {
		return nil, nil, err
	}
	conn, err := findConnection(cfg, connName)
	if err != nil {
		return nil, nil, err
	}
	if err := pol.CheckConnection(conn); err != nil {
		return nil, nil, err
	}
	// refuse writes to read-only connections before contacting the cluster
	if slices.Contains(policy.WriteTools, tool) && pol.ConnectionReadOnly(conn) {
		return nil, nil, pol.CheckWrite(conn, policy.Resource{}, "")
	}
	s.mu.Lock()
	s.pol = pol
	s.factory.Update(cfg)
	cl, err := s.factory.Get(conn.ID)
	s.mu.Unlock()
	if err != nil {
		return nil, nil, mapError(err)
	}
	// Session setup (including the agent install) gets its own, longer timeout.
	wctx, wcancel := context.WithTimeout(ctx, sessionSetupTimeout)
	err = cl.Warm(wctx)
	wcancel()
	if err != nil {
		return nil, nil, mapError(err)
	}
	timeout := defaultTimeout
	if timeoutSecs > 0 {
		timeout = min(time.Duration(timeoutSecs)*time.Second, maxTimeout)
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	return &call{ctx: tctx, conn: conn, pol: pol, cl: cl}, cancel, nil
}

func (s *Server) loadPolicy(tool string) (*store.Config, *policy.Policy, error) {
	cfg, err := s.opts.Config.LoadConfig()
	if err != nil {
		return nil, nil, fmt.Errorf("load kbx config: %w", err)
	}
	pol := policy.NewFor(cfg.MCP, s.opts.Client)
	if err := pol.CheckTool(tool); err != nil {
		return nil, nil, err
	}
	return cfg, pol, nil
}

// findConnection looks a connection up by name, then by ID.
func findConnection(cfg *store.Config, name string) (*model.Connection, error) {
	if name == "" {
		return nil, &policy.Error{Code: policy.CodeDenied, Msg: "connection is required; call kbx_list_connections first"}
	}
	var match *model.Connection
	var ids []string
	for i := range cfg.Connections {
		if cfg.Connections[i].Name == name {
			match = &cfg.Connections[i]
			ids = append(ids, match.ID)
		}
	}
	if len(ids) > 1 {
		return nil, &policy.Error{Code: policy.CodeDenied, Msg: fmt.Sprintf("connection name %q is ambiguous; pass one of these IDs instead: %s", name, strings.Join(ids, ", "))}
	}
	if match != nil {
		return match, nil
	}
	if c, ok := cfg.Connection(name); ok {
		return c, nil
	}
	return nil, &policy.Error{Code: policy.CodeDenied, Msg: fmt.Sprintf("unknown connection %q; call kbx_list_connections", name)}
}

// mapError turns internal errors into coded errors for the MCP client.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*policy.Error](err); ok {
		return err
	}
	if se, ok := errors.AsType[*remote.SessionError](err); ok {
		code := CodeSSHFailed
		switch {
		case strings.HasPrefix(se.Stage, "install agent"):
			code = CodeAgentInstall
		case se.Kind == "tsh" && tshLoginExpired(se.Stderr):
			code = CodeTshLogin
		case se.Kind == "tsh":
			code = CodeTshFailed
		}
		return coded(code, se.Error())
	}
	if errors.Is(err, secret.ErrKeyringAccess) {
		return coded(CodeKeyringAccess, err.Error()+" (unlock the keyring, or open kbx once so it can create the master key)")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return coded(CodeClusterError, "timed out; raise timeout_secs (max 60) or narrow the query")
	}
	var st apierrors.APIStatus
	if errors.As(err, &st) {
		s := st.Status()
		if s.Reason == "KbxReadOnly" {
			return coded(policy.CodeReadOnly, s.Message)
		}
		return coded(CodeClusterError, fmt.Sprintf("%s (%d %s)", s.Message, s.Code, s.Reason))
	}
	return coded(CodeClusterError, err.Error())
}

// tshLoginExpired guesses from tsh stderr whether the login has expired. It
// matches only tsh's own wording, so that e.g. an expired server certificate
// is not mistaken for it; not verified against every Teleport version.
func tshLoginExpired(stderr string) bool {
	s := strings.ToLower(stderr)
	for _, m := range []string{"active profile expired", "session has expired", "not logged in", "--relogin"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func coded(code, msg string) error { return &policy.Error{Code: code, Msg: msg} }

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
