// Package mcpserver implements the theseus-mcp tools (design doc §8).
//
// Every call reloads config.json, so permission changes made in the GUI apply
// immediately; only the tool list is fixed when the client connects.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/localproxy"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/store"
)

// Error codes beyond those in package policy (design doc §8.4).
const (
	CodeSSHFailed       = "THESEUS_SSH_FAILED"
	CodeConnectCommand  = "THESEUS_CONNECT_COMMAND_FAILED"
	CodeKeyringAccess   = "THESEUS_KEYRING_ACCESS_FAILED"
	CodeClusterError    = "THESEUS_CLUSTER_ERROR"
	CodeNotConfirmed    = "THESEUS_NOT_CONFIRMED"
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
	Logger  *log.Logger
	Client  policy.Client // who uses the tools; the zero value means MCP clients
	Home    string        // where to look for helm besides PATH; default the user's home

	// The caller has the user confirm each change itself, from a dry run.
	ConfirmsWrites bool

	// Set when the tools run inside the GUI, where ssh can ask the user.
	Interactive bool
	LauncherEnv []string
}

// Server holds the state shared by all tool calls.
type Server struct {
	opts Options

	mu      sync.Mutex
	factory *cluster.Factory
	proxy   localproxy.Manager // for helm

	askedMu sync.Mutex
	asked   map[string]asked // questions to the user, by token
}

// New creates a Server.
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = log.New(nopWriter{}, "", 0)
	}
	if opts.Client == (policy.Client{}) {
		opts.Client = policy.MCPClient
	}
	if opts.Home == "" {
		opts.Home, _ = os.UserHomeDir()
	}
	s := &Server{opts: opts}
	s.factory = cluster.NewFactory(&store.Config{}, cluster.Options{
		Secrets:     opts.Secrets,
		Interactive: opts.Interactive,
		LauncherEnv: opts.LauncherEnv,
		Progress:    func(key, step string) { opts.Logger.Printf("%s: %s", key, step) },
	})
	s.proxy = localproxy.Manager{Connection: s.connection, Clients: s.clients}
	return s
}

// Close closes all SSH tunnels.
func (s *Server) Close() {
	s.proxy.Close()
	s.factory.Close()
}

// Disconnect closes the network connections of one connection; the next call that uses it opens them again.
func (s *Server) Disconnect(connID string) {
	s.proxy.Stop(connID)
	s.factory.Disconnect(connID)()
}

// MCPServer builds the MCP server, registering the tools the current policy
// enables.
func (s *Server) MCPServer(version string) (*mcp.Server, error) {
	cfg, err := s.opts.Config.LoadConfig()
	if err != nil {
		return nil, err
	}
	enabled := s.enabledTools(cfg)
	srv := mcp.NewServer(&mcp.Implementation{Name: "theseus", Version: version}, &mcp.ServerOptions{
		Instructions: "Access to the Kubernetes clusters configured in Theseus, read-only unless write tools are offered: they work only on connections " +
			"marked READ-ONLY = no in theseus_list_connections; preview a change with dry_run when the effect is not obvious. " +
			"Start with theseus_list_connections; pass its connection name to the other tools. " +
			"Use theseus_api_resources to find resource names and theseus_explain for field meanings instead of guessing. " +
			"Results are capped; when a result says it is incomplete, narrow the query.",
	})
	s.register(srv, enabled)
	return srv, nil
}

func (s *Server) enabledTools(cfg *store.Config) map[string]bool {
	enabled := map[string]bool{}
	for _, t := range policy.NewFor(cfg.MCP, s.opts.Client).Tools() {
		enabled[t] = true
	}
	return enabled
}

func (s *Server) register(srv *mcp.Server, enabled map[string]bool) {
	registerTools(srv, s, enabled)
	registerInsightTools(srv, s, enabled)
	registerQueryTools(srv, s, enabled)
	registerNodeTools(srv, s, enabled)
	registerHealth(srv, s, enabled)
	registerWriteTools(srv, s, enabled)
	registerPlatformTools(srv, s, enabled)
}

// FollowTools offers and withdraws tools as the user enables and disables them
// in Theseus, until ctx is done. Clients are told that the list has changed;
// one that does not follow that sees the change when it connects again.
func (s *Server) FollowTools(ctx context.Context, srv *mcp.Server, every time.Duration) {
	cfg, err := s.opts.Config.LoadConfig()
	if err != nil {
		cfg = &store.Config{}
	}
	offered := s.enabledTools(cfg)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		cfg, err := s.opts.Config.LoadConfig()
		if err != nil {
			continue // calls report it
		}
		now := s.enabledTools(cfg)
		added := map[string]bool{}
		var gone []string
		for t := range now {
			if !offered[t] {
				added[t] = true
			}
		}
		for t := range offered {
			if !now[t] {
				gone = append(gone, t)
			}
		}
		if len(added) > 0 {
			s.register(srv, added)
		}
		if len(gone) > 0 {
			srv.RemoveTools(gone...)
			if offered["theseus_health"] && !now["theseus_health"] {
				srv.RemovePrompts(healthPromptName)
			}
		}
		offered = now
	}
}

// call is the per-call context for a tool that targets one connection.
type call struct {
	ctx  context.Context
	conn *model.Connection
	pol  *policy.Policy
	cl   *cluster.Clients
}

// begin loads the config, checks the tool and connection against the policy,
// makes sure the connection is ready (connect command, SSH tunnel), and returns a context bounded by the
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
	if policy.IsWrite(tool) && pol.ConnectionReadOnly(conn) {
		return nil, nil, pol.CheckWrite(conn, policy.Resource{}, "")
	}
	s.mu.Lock()
	s.factory.Update(cfg)
	cl, err := s.factory.Get(conn.ID)
	s.mu.Unlock()
	if err != nil {
		return nil, nil, mapError(err)
	}
	// ssh and the connect command get their own, longer timeout.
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
		return nil, nil, fmt.Errorf("load Theseus config: %w", err)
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
		return nil, &policy.Error{Code: policy.CodeDenied, Msg: "connection is required; call theseus_list_connections first"}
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
	return nil, &policy.Error{Code: policy.CodeDenied, Msg: fmt.Sprintf("unknown connection %q; call theseus_list_connections", name)}
}

// mapError turns internal errors into coded errors for the MCP client.
func mapError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*policy.Error](err); ok {
		return err
	}
	if se, ok := errors.AsType[*remote.SSHError](err); ok {
		return coded(CodeSSHFailed, se.Error())
	}
	if ce, ok := errors.AsType[*conncmd.Error](err); ok {
		return coded(CodeConnectCommand, ce.Error()+"\n(do not retry: the user has to look into it, e.g. by testing the connection in Theseus)")
	}
	if errors.Is(err, secret.ErrKeyringAccess) {
		return coded(CodeKeyringAccess, err.Error()+" (unlock the keyring, or open Theseus once so it can create the master key)")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return coded(CodeClusterError, "timed out; raise timeout_secs (max 60) or narrow the query")
	}
	var st apierrors.APIStatus
	if errors.As(err, &st) {
		s := st.Status()
		return coded(CodeClusterError, fmt.Sprintf("%s (%d %s)", s.Message, s.Code, s.Reason))
	}
	return coded(CodeClusterError, err.Error())
}

func coded(code, msg string) error { return &policy.Error{Code: code, Msg: msg} }

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }
