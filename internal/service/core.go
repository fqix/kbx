// Package service holds the GUI's backend logic. Its services are bound to the
// frontend by Wails, but nothing here depends on Wails: events and file
// dialogs come in as plain functions so the logic can be unit tested.
package service

import (
	"errors"
	"sync"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// Event names emitted to the frontend.
const (
	EventProgress = "theseus:progress" // ProgressEvent
	EventAskpass  = "theseus:askpass"  // AskpassEvent
)

// ProgressEvent reports a step of a long operation, such as a connection test.
type ProgressEvent struct {
	Op   string `json:"op"` // operation ID chosen by the frontend
	Step string `json:"step"`
}

// Options configures a Core.
type Options struct {
	Store       *store.Store // must have a cipher unless SecretsErr is set
	SecretsErr  error        // why secrets are unavailable (e.g. keyring locked)
	LauncherEnv []string     // askpass environment for ssh
	Version     string
	Home        string // user home, for ~/.ssh/config and ~/.theseus
	BundleDir   string // where a packaged app ships theseus-mcp; development builds usually have none there
	Emit        func(name string, data any)
	PickFile    func(title, dir string) (string, error)
	SaveFile    func(title, name string) (string, error) // asks where to save; "" when cancelled
	PickFolder  func(title string) (string, error)       // "" when cancelled
	Reveal      func(path string) error                  // shows a file in the system's file manager
	// RunCommand runs an external command and returns its stdout
	// (theseus-mcp version); replaced in tests.
	RunCommand func(name string, args ...string) ([]byte, error)
}

// Core is the state shared by all services.
type Core struct {
	opts Options
	mu   sync.Mutex // serializes config read-modify-write
}

// NewCore creates a Core.
func NewCore(opts Options) *Core {
	if opts.Emit == nil {
		opts.Emit = func(string, any) {}
	}
	return &Core{opts: opts}
}

// secretsAvailable returns why secrets cannot be used, or nil.
func (c *Core) secretsAvailable() error {
	if c.opts.SecretsErr != nil {
		return c.opts.SecretsErr
	}
	return nil
}

func (c *Core) progress(op string) func(string) {
	return func(step string) { c.opts.Emit(EventProgress, ProgressEvent{Op: op, Step: step}) }
}

// update loads the config, applies f and saves the result, all under the lock.
func (c *Core) update(f func(cfg *store.Config) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg, err := c.opts.Store.LoadConfig()
	if err != nil {
		return err
	}
	if err := f(cfg); err != nil {
		return err
	}
	return c.opts.Store.SaveConfig(cfg)
}

func (c *Core) load() (*store.Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.opts.Store.LoadConfig()
}

// errNotFound is returned when a connection ID does not exist.
var errNotFound = errors.New("connection not found")

func findIndex(cfg *store.Config, id string) int {
	for i := range cfg.Connections {
		if cfg.Connections[i].ID == id {
			return i
		}
	}
	return -1
}

// secretRefs lists the secret refs a connection owns.
func secretRefs(c *model.Connection) []model.SecretRef {
	a := authOf(c)
	if a == nil {
		return nil
	}
	var refs []model.SecretRef
	for _, r := range []model.SecretRef{a.TokenRef, a.KeyRef} {
		if r != "" {
			refs = append(refs, r)
		}
	}
	return refs
}

func authOf(c *model.Connection) *model.AuthConfig {
	if c.Cluster == nil {
		return nil
	}
	return &c.Cluster.Auth
}

func (c *Core) run(name string, args ...string) ([]byte, error) {
	if c.opts.RunCommand == nil {
		return nil, errors.New("running commands is not available")
	}
	return c.opts.RunCommand(name, args...)
}
