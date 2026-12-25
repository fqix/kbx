// Package store reads and writes the Theseus config file and encrypted credentials.
//
// The GUI is the only writer and theseus-mcp only reads; writes go to a temp file that replaces the target, so readers always see a complete file.
package store

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
)

// SchemaVersion is the current config format version.
const SchemaVersion = 1

const (
	configFile  = "config.json"
	secretsFile = "secrets.json"
)

// ErrSecretNotFound means the secret does not exist.
var ErrSecretNotFound = errors.New("secret not found")

// Config is the content of config.json.
type Config struct {
	SchemaVersion int                                  `json:"schema_version"`
	Connections   []model.Connection                   `json:"connections"`
	Environments  []string                             `json:"environments,omitempty"`         // in the sidebar's order; kept while no connection is in them
	EnvSettings   map[string]model.EnvironmentSettings `json:"environment_settings,omitempty"` // by name; apart from Environments, whose format older versions read
	MCP           model.MCPPolicy                      `json:"mcp"`
	App           model.AppSettings                    `json:"app"`
	Chat          model.ChatSettings                   `json:"chat"`
	PortForwards  []model.SavedForward                 `json:"port_forwards,omitempty"`
	DevNetworks   []model.DevNetwork                   `json:"dev_networks,omitempty"`
	Intercepts    []string                             `json:"intercepts,omitempty"` // IDs of the connections where requests to Services may be sent to this computer
}

// markProduction marks the connections of production environments as production.
// The mark is on each connection because everything that refuses changes looks
// there, versions of theseus-mcp that do not know environment settings included.
func (c *Config) markProduction() {
	for i := range c.Connections {
		if c.EnvSettings[c.Connections[i].Env].Production {
			c.Connections[i].Production = true
		}
	}
}

// ForgetConnection removes a deleted connection from the MCP and AI chat
// permissions, its saved port forwards and network settings.
func (c *Config) ForgetConnection(id string) {
	is := func(x string) bool { return x == id }
	c.PortForwards = slices.DeleteFunc(c.PortForwards, func(f model.SavedForward) bool { return f.ConnID == id })
	c.DevNetworks = slices.DeleteFunc(c.DevNetworks, func(d model.DevNetwork) bool { return d.ConnID == id })
	c.Intercepts = slices.DeleteFunc(c.Intercepts, is)
	c.MCP.AllowedConnections = slices.DeleteFunc(c.MCP.AllowedConnections, is)
	delete(c.MCP.Connections, id)
	c.Chat.AllowedConnections = slices.DeleteFunc(c.Chat.AllowedConnections, is)
	c.Chat.WritableConnections = slices.DeleteFunc(c.Chat.WritableConnections, is)
	delete(c.Chat.Connections, id)
}

// Connection looks up a connection by ID.
func (c *Config) Connection(id string) (*model.Connection, bool) {
	for i := range c.Connections {
		if c.Connections[i].ID == id {
			return &c.Connections[i], true
		}
	}
	return nil, false
}

// DefaultDir returns the data directory when the user names no other: os.UserConfigDir()/theseus.
func DefaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("get user config directory: %w", err)
	}
	return filepath.Join(base, "theseus"), nil
}

// Store reads and writes the data directory.
type Store struct {
	dir    string
	cipher *secret.Cipher
	mu     sync.Mutex // serializes read-modify-write of secrets.json in this process
}

// New creates a Store; with a nil cipher only the config can be used, not secrets.
func New(dir string, c *secret.Cipher) *Store {
	return &Store{dir: dir, cipher: c}
}

// Dir returns the data directory.
func (s *Store) Dir() string { return s.dir }

// LoadConfig reads the config; a missing file yields an empty config.
func (s *Store) LoadConfig() (*Config, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, configFile))
	if errors.Is(err, fs.ErrNotExist) {
		return &Config{SchemaVersion: SchemaVersion}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if cfg.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("config version %d is newer than the supported %d; upgrade Theseus", cfg.SchemaVersion, SchemaVersion)
	}
	cfg.markProduction()
	return &cfg, nil
}

// SaveConfig writes the config atomically.
func (s *Store) SaveConfig(cfg *Config) error {
	cfg.SchemaVersion = SchemaVersion
	cfg.markProduction()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	return writeFileAtomic(filepath.Join(s.dir, configFile), data)
}

// NewSecretRef generates a new secret ID.
func NewSecretRef() model.SecretRef {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return model.SecretRef(hex.EncodeToString(b))
}

// PutSecret encrypts and stores a secret.
func (s *Store) PutSecret(ref model.SecretRef, plaintext []byte) error {
	if s.cipher == nil {
		return errors.New("store has no master key")
	}
	blob, err := s.cipher.Seal(string(ref), plaintext)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadSecrets()
	if err != nil {
		return err
	}
	m[string(ref)] = base64.StdEncoding.EncodeToString(blob)
	return s.saveSecrets(m)
}

// GetSecret reads and decrypts a secret.
func (s *Store) GetSecret(ref model.SecretRef) ([]byte, error) {
	if s.cipher == nil {
		return nil, errors.New("store has no master key")
	}
	s.mu.Lock()
	m, err := s.loadSecrets()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	v, ok := m[string(ref)]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSecretNotFound, ref)
	}
	blob, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("secret %s has an invalid encoding: %w", ref, err)
	}
	return s.cipher.Open(string(ref), blob)
}

// DeleteSecret deletes a secret; deleting a missing one is not an error.
func (s *Store) DeleteSecret(ref model.SecretRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.loadSecrets()
	if err != nil {
		return err
	}
	if _, ok := m[string(ref)]; !ok {
		return nil
	}
	delete(m, string(ref))
	return s.saveSecrets(m)
}

const chatsDir = "chats"

// ErrChatNotFound means there is no saved chat with the ID.
var ErrChatNotFound = errors.New("chat not found")

var chatIDRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)

func (s *Store) chatPath(id string) (string, error) {
	if !chatIDRE.MatchString(id) {
		return "", fmt.Errorf("invalid chat ID %q", id)
	}
	return filepath.Join(s.dir, chatsDir, id), nil
}

// PutChat encrypts and saves an AI chat: it holds what was read from clusters.
func (s *Store) PutChat(id string, plaintext []byte) error {
	path, err := s.chatPath(id)
	if err != nil {
		return err
	}
	if s.cipher == nil {
		return errors.New("store has no master key")
	}
	blob, err := s.cipher.Seal(chatsDir+"/"+id, plaintext)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, blob)
}

// GetChat reads a saved chat.
func (s *Store) GetChat(id string) ([]byte, error) {
	path, err := s.chatPath(id)
	if err != nil {
		return nil, err
	}
	if s.cipher == nil {
		return nil, errors.New("store has no master key")
	}
	blob, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrChatNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read chat: %w", err)
	}
	return s.cipher.Open(chatsDir+"/"+id, blob)
}

// ChatIDs lists the saved chats.
func (s *Store) ChatIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, chatsDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("list chats: %w", err)
	}
	var ids []string
	for _, e := range entries {
		if chatIDRE.MatchString(e.Name()) { // not the temp files of a write
			ids = append(ids, e.Name())
		}
	}
	return ids, nil
}

// DeleteChat deletes a saved chat; deleting a missing one is not an error.
func (s *Store) DeleteChat(id string) error {
	path, err := s.chatPath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete chat: %w", err)
	}
	return nil
}

func (s *Store) loadSecrets() (map[string]string, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, secretsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read secrets file: %w", err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse secrets file: %w", err)
	}
	return m, nil
}

func (s *Store) saveSecrets(m map[string]string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal secrets file: %w", err)
	}
	return writeFileAtomic(filepath.Join(s.dir, secretsFile), data)
}

// writeFileAtomic writes a temp file in the same directory, then replaces the target with it.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp) // after a successful replace the temp file is gone; ignore the error
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return fmt.Errorf("set file mode: %w", err)
	}
	if err := replaceFile(tmp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}
