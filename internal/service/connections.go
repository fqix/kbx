package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/kubeimport"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/store"
)

// ConnectionService manages connections: list, save, delete, import, test.
type ConnectionService struct{ core *Core }

// NewConnectionService creates a ConnectionService.
func NewConnectionService(c *Core) *ConnectionService { return &ConnectionService{core: c} }

// ConnectionView is a connection as the frontend sees it. Secret refs are kept
// (they are only IDs); the Has* flags say whether a secret is stored.
type ConnectionView struct {
	model.Connection
	HasToken     bool `json:"has_token"`
	HasKey       bool `json:"has_key"`
	HasMCPToken  bool `json:"has_mcp_token"`
	HasMCPKey    bool `json:"has_mcp_key"`
	ExposedToMCP bool `json:"exposed_to_mcp"`
}

// SecretsStatus tells the frontend whether kbx-held credentials can be used.
type SecretsStatus struct {
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
}

// Secrets reports whether the master key could be loaded.
func (s *ConnectionService) Secrets() SecretsStatus {
	if err := s.core.secretsAvailable(); err != nil {
		return SecretsStatus{Error: err.Error()}
	}
	return SecretsStatus{Available: true}
}

// List returns all connections in config order.
func (s *ConnectionService) List() ([]ConnectionView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	out := make([]ConnectionView, 0, len(cfg.Connections))
	for _, c := range cfg.Connections {
		v := ConnectionView{Connection: c, ExposedToMCP: slices.Contains(cfg.MCP.AllowedConnections, c.ID)}
		if a := authOf(&c); a != nil {
			v.HasToken, v.HasKey = a.TokenRef != "", a.KeyRef != ""
		}
		if c.MCPAuth != nil {
			v.HasMCPToken, v.HasMCPKey = c.MCPAuth.TokenRef != "", c.MCPAuth.KeyRef != ""
		}
		out = append(out, v)
	}
	return out, nil
}

// SaveInput is a connection to create (empty ID) or update, plus secrets typed
// by the user. An empty secret keeps the stored one.
type SaveInput struct {
	Connection   model.Connection `json:"connection"`
	Token        string           `json:"token,omitempty"`
	ClientKey    string           `json:"client_key,omitempty"`
	MCPToken     string           `json:"mcp_token,omitempty"`
	MCPClientKey string           `json:"mcp_client_key,omitempty"`
}

// Save creates or updates a connection and returns its ID.
func (s *ConnectionService) Save(in SaveInput) (string, error) {
	c := in.Connection
	c.Name, c.Alias = strings.TrimSpace(c.Name), strings.TrimSpace(c.Alias)
	if err := validate(&c); err != nil {
		return "", err
	}
	var id string
	var obsolete []model.SecretRef
	err := s.core.update(func(cfg *store.Config) error {
		for i := range cfg.Connections {
			if cfg.Connections[i].Name == c.Name && cfg.Connections[i].ID != c.ID {
				return fmt.Errorf("a connection named %q already exists", c.Name)
			}
		}
		var old *model.Connection
		idx := -1
		if c.ID != "" {
			if idx = findIndex(cfg, c.ID); idx < 0 {
				return errNotFound
			}
			old = &cfg.Connections[idx]
		} else {
			c.ID = string(store.NewSecretRef())
		}
		var oldAuth, oldMCP *model.AuthConfig
		if old != nil {
			oldAuth, oldMCP = authOf(old), old.MCPAuth
			c.Synced = old.Synced // only a sync sets it
		} else {
			c.Synced = nil
		}
		obsolete = nil
		if a := authOf(&c); a != nil {
			refs, err := s.core.applySecrets(a, oldAuth, in.Token, in.ClientKey)
			if err != nil {
				return err
			}
			obsolete = append(obsolete, refs...)
		} else if oldAuth != nil {
			obsolete = append(obsolete, oldAuth.TokenRef, oldAuth.KeyRef)
		}
		if c.MCPAuth != nil {
			refs, err := s.core.applySecrets(c.MCPAuth, oldMCP, in.MCPToken, in.MCPClientKey)
			if err != nil {
				return err
			}
			obsolete = append(obsolete, refs...)
		} else if oldMCP != nil {
			obsolete = append(obsolete, oldMCP.TokenRef, oldMCP.KeyRef)
		}
		if idx >= 0 {
			cfg.Connections[idx] = c
		} else {
			cfg.Connections = append(cfg.Connections, c)
		}
		id = c.ID
		return nil
	})
	if err != nil {
		return "", err
	}
	// only once the config no longer refers to them
	s.core.deleteSecrets(obsolete)
	return id, nil
}

// applySecrets stores new secrets for a and carries over the old refs that are
// still in use; it returns the old refs that are no longer needed.
func (c *Core) applySecrets(a, old *model.AuthConfig, token, key string) ([]model.SecretRef, error) {
	var oldTok, oldKey model.SecretRef
	if old != nil {
		oldTok, oldKey = old.TokenRef, old.KeyRef
	}
	a.TokenRef, a.KeyRef = "", ""
	var obsolete []model.SecretRef
	put := func(val string, oldRef model.SecretRef, want bool, label string) (model.SecretRef, error) {
		switch {
		case !want:
			obsolete = append(obsolete, oldRef)
			return "", nil
		case val != "":
			if err := c.secretsAvailable(); err != nil {
				return "", err
			}
			ref := store.NewSecretRef()
			if err := c.opts.Store.PutSecret(ref, []byte(val)); err != nil {
				return "", err
			}
			obsolete = append(obsolete, oldRef)
			return ref, nil
		case oldRef != "":
			return oldRef, nil
		default:
			return "", fmt.Errorf("%s is required", label)
		}
	}
	var err error
	if a.TokenRef, err = put(token, oldTok, a.Type == model.AuthToken, "token"); err != nil {
		return nil, err
	}
	if a.KeyRef, err = put(key, oldKey, a.Type == model.AuthClientCert, "client key"); err != nil {
		return nil, err
	}
	return obsolete, nil
}

func (c *Core) deleteSecrets(refs []model.SecretRef) {
	for _, r := range refs {
		if r != "" {
			_ = c.opts.Store.DeleteSecret(r) // a leftover secret is harmless
		}
	}
}

// validate checks the fields each mode needs.
func validate(c *model.Connection) error {
	if c.Name == "" {
		return errors.New("name is required")
	}
	needCluster := false
	switch c.Mode {
	case model.ModeDirect:
		c.SSH, c.Remote = nil, nil
		needCluster = true
	case model.ModeSSHTunnel:
		c.Remote = nil
		if c.SSH == nil || strings.TrimSpace(c.SSH.Host) == "" {
			return errors.New("ssh host is required")
		}
		needCluster = true
	case model.ModeSSHRemote:
		if c.SSH == nil || strings.TrimSpace(c.SSH.Host) == "" {
			return errors.New("ssh host is required")
		}
		if c.Remote == nil {
			return errors.New("remote cluster settings are required")
		}
		switch c.Remote.CredSource {
		case model.CredRemoteKubeconfig:
			c.Cluster = nil
		case model.CredKbx:
			needCluster = true
		default:
			return fmt.Errorf("unknown credential source %q", c.Remote.CredSource)
		}
	default:
		return fmt.Errorf("unknown mode %q", c.Mode)
	}
	if needCluster {
		if c.Cluster == nil || strings.TrimSpace(c.Cluster.Server) == "" {
			return errors.New("cluster server is required")
		}
		switch c.Cluster.Auth.Type {
		case model.AuthToken, model.AuthClientCert:
		case model.AuthExec:
			if c.IsRemote() {
				return errors.New("exec plugins run on this computer, so they need a direct connection or SSH port forwarding")
			}
			if c.Cluster.Auth.Exec == nil || c.Cluster.Auth.Exec.Command == "" {
				return errors.New("exec command is required")
			}
		default:
			return fmt.Errorf("unknown auth type %q", c.Cluster.Auth.Type)
		}
	}
	if c.SSH != nil {
		c.SSH.ProxyCommand = strings.TrimSpace(c.SSH.ProxyCommand)
	}
	if needCluster && c.Cluster.ProxyURL != "" && !isURL(c.Cluster.ProxyURL, "http", "https", "socks5") {
		return fmt.Errorf("invalid proxy %q: it must start with http://, https:// or socks5://", c.Cluster.ProxyURL)
	}
	if c.MCPAuth != nil && !needCluster {
		return errors.New("MCP credentials need kbx-held cluster settings")
	}
	if c.MCPAuth != nil && c.MCPAuth.Type != model.AuthToken && c.MCPAuth.Type != model.AuthClientCert {
		return errors.New("MCP credentials must be a token or a client certificate")
	}
	return nil
}

// Delete removes a connection, its secrets and its MCP settings.
func (s *ConnectionService) Delete(id string) error {
	var refs []model.SecretRef
	err := s.core.update(func(cfg *store.Config) error {
		idx := findIndex(cfg, id)
		if idx < 0 {
			return errNotFound
		}
		refs = secretRefs(&cfg.Connections[idx])
		cfg.Connections = slices.Delete(cfg.Connections, idx, idx+1)
		cfg.ForgetConnection(id)
		return nil
	})
	if err != nil {
		return err
	}
	// only once the config no longer refers to them
	s.core.deleteSecrets(refs)
	return nil
}

// PickKubeconfig opens a file dialog in ~/.kube and returns the chosen path
// ("" if cancelled).
func (s *ConnectionService) PickKubeconfig() (string, error) {
	if s.core.opts.PickFile == nil {
		return "", errors.New("file dialogs are not available")
	}
	return s.core.opts.PickFile("Choose a kubeconfig", filepath.Join(s.core.opts.Home, ".kube"))
}

// CandidateView is a kubeconfig context offered for import.
type CandidateView struct {
	Context     string   `json:"context"`
	Server      string   `json:"server"`
	AuthType    string   `json:"auth_type"`
	Namespace   string   `json:"namespace"`
	Warnings    []string `json:"warnings"`
	Unsupported string   `json:"unsupported,omitempty"`
	NameTaken   bool     `json:"name_taken"`
}

// ParseKubeconfig lists the contexts of a kubeconfig file without importing.
func (s *ConnectionService) ParseKubeconfig(path string) ([]CandidateView, error) {
	cands, err := kubeimport.ParseFile(path)
	if err != nil {
		return nil, err
	}
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	out := make([]CandidateView, 0, len(cands))
	for _, c := range cands {
		out = append(out, candidateView(cfg, c))
	}
	return out, nil
}

func candidateView(cfg *store.Config, c kubeimport.Candidate) CandidateView {
	v := CandidateView{Context: c.ContextName, Warnings: c.Warnings, Unsupported: c.Unsupported, NameTaken: nameTaken(cfg, c.ContextName)}
	if c.Unsupported == "" {
		v.Server, v.AuthType, v.Namespace = c.Connection.Cluster.Server, c.Connection.Cluster.Auth.Type, c.Connection.DefaultNamespace
	}
	return v
}

// PastedContext is a context of a pasted kubeconfig, ready to become a connection.
type PastedContext struct {
	CandidateView
	Current bool      `json:"current"` // the kubeconfig's current-context
	Input   SaveInput `json:"input"`   // a direct connection, with the credentials from the text
}

// ReadKubeconfig lists the contexts of a kubeconfig given as YAML or JSON text.
// Files it names relatively are looked for in ~/.kube, like in the default kubeconfig.
func (s *ConnectionService) ReadKubeconfig(text string) ([]PastedContext, error) {
	cands, err := kubeimport.Parse([]byte(text), filepath.Join(s.core.opts.Home, ".kube"))
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, errors.New("this kubeconfig has no contexts")
	}
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	out := make([]PastedContext, 0, len(cands))
	for _, c := range cands {
		out = append(out, PastedContext{CandidateView: candidateView(cfg, c), Current: c.Current,
			Input: SaveInput{Connection: c.Connection, Token: string(c.Token), ClientKey: string(c.Key)}})
	}
	return out, nil
}

// Import imports the chosen contexts as direct connections and returns their
// names (made unique with a suffix if needed). aliases, by context, are optional.
func (s *ConnectionService) Import(path string, contexts []string, aliases map[string]string) ([]string, error) {
	cands, err := kubeimport.ParseFile(path)
	if err != nil {
		return nil, err
	}
	var names []string
	err = s.core.update(func(cfg *store.Config) error {
		for _, cand := range cands {
			if !slices.Contains(contexts, cand.ContextName) {
				continue
			}
			if (len(cand.Token) > 0 || len(cand.Key) > 0) && s.core.secretsAvailable() != nil {
				return s.core.secretsAvailable()
			}
			conn, err := cand.Save(s.core.opts.Store)
			if err != nil {
				return err
			}
			conn.Name, conn.Alias = uniqueName(cfg, conn.Name), strings.TrimSpace(aliases[cand.ContextName])
			cfg.Connections = append(cfg.Connections, conn)
			names = append(names, conn.Name)
		}
		return nil
	})
	return names, err
}

func nameTaken(cfg *store.Config, name string) bool {
	return slices.ContainsFunc(cfg.Connections, func(c model.Connection) bool { return c.Name == name })
}

func uniqueName(cfg *store.Config, name string) string {
	if !nameTaken(cfg, name) {
		return name
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s (%d)", name, i); !nameTaken(cfg, n) {
			return n
		}
	}
}

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK       bool    `json:"ok"`
	Version  string  `json:"version,omitempty"`
	Platform string  `json:"platform,omitempty"`
	Error    string  `json:"error,omitempty"`
	Seconds  float64 `json:"seconds"`
}

// Test connects to a saved connection's cluster and asks for its version.
// Progress is emitted as EventProgress with the given op ID; ssh prompts go to
// the askpass dialog.
func (s *ConnectionService) Test(ctx context.Context, op, id string) (TestResult, error) {
	cfg, err := s.core.load()
	if err != nil {
		return TestResult{}, err
	}
	if findIndex(cfg, id) < 0 {
		return TestResult{}, errNotFound
	}
	return s.core.test(ctx, op, cfg, id, s.core.secretGetter()), nil
}

// TestDraft tests a connection from the form before it is saved: secrets typed
// in the form are used, and empty ones fall back to the stored secrets.
func (s *ConnectionService) TestDraft(ctx context.Context, op string, in SaveInput) (TestResult, error) {
	c := in.Connection
	if c.Name == "" {
		c.Name = "draft"
	}
	if err := validate(&c); err != nil {
		return TestResult{Error: err.Error()}, nil
	}
	overlay := map[model.SecretRef][]byte{}
	if a := authOf(&c); a != nil {
		if in.Token != "" {
			a.TokenRef = "draft:token"
			overlay[a.TokenRef] = []byte(in.Token)
		}
		if in.ClientKey != "" {
			a.KeyRef = "draft:key"
			overlay[a.KeyRef] = []byte(in.ClientKey)
		}
		if a.Type == model.AuthToken && a.TokenRef == "" {
			return TestResult{Error: "token is required"}, nil
		}
		if a.Type == model.AuthClientCert && a.KeyRef == "" {
			return TestResult{Error: "client key is required"}, nil
		}
	}
	if c.ID == "" {
		c.ID = "draft"
	}
	getter := secretsFunc(func(ref model.SecretRef) ([]byte, error) {
		if v, ok := overlay[ref]; ok {
			return v, nil
		}
		return s.core.getSecret(ref)
	})
	return s.core.test(ctx, op, &store.Config{Connections: []model.Connection{c}}, c.ID, getter), nil
}

// test asks the cluster of connection id in cfg for its version.
func (c *Core) test(ctx context.Context, op string, cfg *store.Config, id string, secrets cluster.SecretGetter) TestResult {
	progress := c.progress(op)
	f := cluster.NewFactory(cfg, cluster.Options{
		Secrets:     secrets,
		Dist:        c.opts.Dist,
		Interactive: true,
		LauncherEnv: c.opts.LauncherEnv,
		Progress:    func(_, step string) { progress(step) },
	})
	defer f.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	res := TestResult{}
	cl, err := f.Get(id)
	if err == nil {
		progress("requesting /version")
		if err = cl.Warm(ctx); err == nil {
			var info *versionInfo
			if info, err = serverVersion(ctx, cl); err == nil {
				res = TestResult{OK: true, Version: info.GitVersion, Platform: info.Platform}
			}
		}
	}
	if err != nil {
		res.Error = err.Error()
	}
	res.Seconds = time.Since(start).Seconds()
	return res
}

type versionInfo struct{ GitVersion, Platform string }

func serverVersion(ctx context.Context, cl *cluster.Clients) (*versionInfo, error) {
	info, err := cluster.ServerVersion(ctx, cl)
	if err != nil {
		return nil, err
	}
	return &versionInfo{GitVersion: info.GitVersion, Platform: info.Platform}, nil
}

// secretGetter reads secrets, failing clearly when the keyring is unavailable.
func (c *Core) secretGetter() cluster.SecretGetter { return secretsFunc(c.getSecret) }

func (c *Core) getSecret(ref model.SecretRef) ([]byte, error) {
	if err := c.secretsAvailable(); err != nil {
		return nil, err
	}
	return c.opts.Store.GetSecret(ref)
}

type secretsFunc func(model.SecretRef) ([]byte, error)

func (f secretsFunc) GetSecret(r model.SecretRef) ([]byte, error) { return f(r) }
