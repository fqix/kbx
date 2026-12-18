package service

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/fqix/kbx/internal/askpass"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/policy"
	"github.com/fqix/kbx/internal/store"
)

// MCPService reads and writes the kbx-mcp permissions.
type MCPService struct {
	core    *Core
	install sync.Mutex // held while kbx-mcp is replaced, so that Status reports the result
}

// NewMCPService creates an MCPService.
func NewMCPService(c *Core) *MCPService { return &MCPService{core: c} }

// MCPSettings is the MCP page's data.
type MCPSettings struct {
	Policy               model.MCPPolicy `json:"policy"`
	Connections          []ConnRef       `json:"connections"`
	AllTools             []string        `json:"all_tools"`
	WriteTools           []string        `json:"write_tools"` // the subset of AllTools that changes clusters
	DefaultClusterScoped []string        `json:"default_cluster_scoped"`
}

// ConnRef identifies a connection on the MCP and AI chat pages.
type ConnRef struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Alias      string `json:"alias,omitempty"`
	Env        string `json:"env"`
	Production bool   `json:"production"`
	Mode       string `json:"mode"`
}

// Settings returns the current policy and the connections it can refer to.
func (s *MCPService) Settings() (MCPSettings, error) {
	cfg, err := s.core.load()
	if err != nil {
		return MCPSettings{}, err
	}
	return MCPSettings{Policy: cfg.MCP, Connections: connRefs(cfg), AllTools: policy.AllTools, WriteTools: policy.WriteTools, DefaultClusterScoped: policy.DefaultClusterScoped}, nil
}

func connRefs(cfg *store.Config) []ConnRef {
	var out []ConnRef
	for _, c := range cfg.Connections {
		out = append(out, ConnRef{ID: c.ID, Name: c.Name, Alias: c.Alias, Env: c.Env, Production: c.Production, Mode: c.Mode})
	}
	return out
}

// SaveSettings validates and stores the policy.
func (s *MCPService) SaveSettings(p model.MCPPolicy) error {
	if p.Mode != "" && p.Mode != model.MCPReadOnly && p.Mode != model.MCPReadWrite {
		return fmt.Errorf("unknown mode %q", p.Mode)
	}
	for _, t := range p.AllowedTools {
		if !slices.Contains(policy.AllTools, t) {
			return fmt.Errorf("unknown tool %q", t)
		}
	}
	cleanConnPolicies(p.Connections)
	return s.core.update(func(cfg *store.Config) error {
		for _, id := range p.AllowedConnections {
			if findIndex(cfg, id) < 0 {
				return fmt.Errorf("unknown connection %q", id)
			}
		}
		for id := range p.Connections {
			if findIndex(cfg, id) < 0 {
				delete(p.Connections, id)
			}
		}
		cfg.MCP = p
		return nil
	})
}

// cleanConnPolicies tidies the lists the user typed, in place.
func cleanConnPolicies(m map[string]model.ConnPolicy) {
	for id, cp := range m {
		cp.Namespaces = cleanList(cp.Namespaces)
		cp.DeniedResources = cleanList(cp.DeniedResources)
		if cp.ClusterScoped != nil {
			cp.ClusterScoped = cleanList(cp.ClusterScoped)
		}
		m[id] = cp
	}
}

func cleanList(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// MCPStatus describes the local kbx-mcp installation.
type MCPStatus struct {
	Path           string `json:"path"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	VersionMatches bool   `json:"version_matches"`
	AgentDir       string `json:"agent_dir"`
	AgentsFound    bool   `json:"agents_found"`
	// Clients are the AI agents kbx-mcp can be registered with.
	Clients    []MCPClient `json:"clients"`
	Error      string      `json:"error,omitempty"`
	AppVersion string      `json:"app_version"`
	// CanInstall is true when this app ships kbx-mcp, so Install works.
	CanInstall bool `json:"can_install"`
}

// Status checks ~/.kbx/bin/kbx-mcp and the agent packages; it changes nothing.
func (s *MCPService) Status() MCPStatus {
	s.install.Lock()
	defer s.install.Unlock()
	return s.statusLocked()
}

func (s *MCPService) statusLocked() MCPStatus {
	st := MCPStatus{
		Path:        filepath.Join(s.core.opts.Home, ".kbx", "bin", exeName("kbx-mcp")),
		AgentDir:    filepath.Join(s.core.opts.Home, ".kbx", "agent"),
		AgentsFound: s.core.opts.Dist != nil,
		AppVersion:  s.core.opts.Version,
		CanInstall:  s.core.bundledMCP() != "",
	}
	if s.core.opts.Dist != nil {
		st.AgentDir = s.core.opts.Dist.Dir
	}
	st.Clients = mcpClients(st.Path, runtime.GOOS)
	if _, err := os.Stat(st.Path); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			st.Error = err.Error()
		}
		return st
	}
	st.Installed = true
	out, err := s.core.run(st.Path, "version")
	if err != nil {
		st.Error = "kbx-mcp version failed: " + err.Error()
		return st
	}
	st.Version = strings.TrimSpace(string(out))
	st.VersionMatches = st.Version == s.core.opts.Version
	return st
}

// AskpassService receives the user's answers to ssh prompts.
type AskpassService struct{ broker *askpass.Broker }

// NewAskpassService creates an AskpassService.
func NewAskpassService(b *askpass.Broker) *AskpassService { return &AskpassService{broker: b} }

// AskpassEvent is emitted when ssh asks something.
type AskpassEvent struct {
	ID     string `json:"id"`
	Prompt string `json:"prompt"`
	Kind   string `json:"kind"`
}

// Answer answers a pending prompt; ok=false cancels it.
func (s *AskpassService) Answer(id, answer string, ok bool) error {
	return s.broker.Answer(id, answer, ok)
}
