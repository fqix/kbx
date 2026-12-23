package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	c, err := secret.NewCipher(bytes.Repeat([]byte{1}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return New(t.TempDir(), c)
}

func TestConfigRoundTrip(t *testing.T) {
	s := newStore(t)
	cfg, err := s.LoadConfig()
	if err != nil || len(cfg.Connections) != 0 {
		t.Fatalf("an empty directory should give an empty config: %v", err)
	}
	cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "dev", Mode: model.ModeDirect})
	if err := s.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := got.Connection("c1"); !ok || c.Name != "dev" {
		t.Fatalf("config read back is wrong: %+v", got)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(filepath.Join(s.Dir(), configFile))
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("config file mode should be 0600, got %v", fi.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

// Every reader, theseus-mcp included, sees the connections of a production
// environment as read-only, even if the file does not say so of each.
func TestProductionEnvironmentConfig(t *testing.T) {
	s := newStore(t)
	data := `{"schema_version": 1, "connections": [{"id": "a", "env": "live"}, {"id": "b", "env": "dev"}, {"id": "c"}],
		"environment_settings": {"live": {"production": true}, "dev": {"color": "green"}}}`
	if err := os.WriteFile(filepath.Join(s.Dir(), configFile), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := s.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"a": true, "b": false, "c": false} {
		if c, _ := cfg.Connection(id); c.ReadOnly() != want {
			t.Errorf("connection %s: read-only = %v, want %v", id, c.ReadOnly(), want)
		}
	}
	// the file says it of each connection, for versions that do not know the settings
	b, _ := cfg.Connection("b")
	b.Env = "live"
	if err := s.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	saved, _ := os.ReadFile(filepath.Join(s.Dir(), configFile))
	var old struct {
		Connections []struct {
			ID         string
			Production bool
		}
	}
	if err := json.Unmarshal(saved, &old); err != nil {
		t.Fatal(err)
	}
	for _, c := range old.Connections {
		if want := c.ID != "c"; c.Production != want {
			t.Errorf("saved connection %s: production = %v, want %v", c.ID, c.Production, want)
		}
	}
}

func TestConfigNewerSchema(t *testing.T) {
	s := newStore(t)
	if err := os.WriteFile(filepath.Join(s.Dir(), configFile), []byte(`{"schema_version": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadConfig(); err == nil {
		t.Fatal("a config from a newer version should be an error")
	}
}

func TestSecrets(t *testing.T) {
	s := newStore(t)
	ref := NewSecretRef()
	if err := s.PutSecret(ref, []byte("tok")); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetSecret(ref)
	if err != nil || string(got) != "tok" {
		t.Fatalf("read back failed: %q %v", got, err)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir(), secretsFile))
	if bytes.Contains(raw, []byte("tok")) {
		t.Fatal("plaintext found in the secrets file")
	}
	if err := s.DeleteSecret(ref); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSecret(ref); !errors.Is(err, ErrSecretNotFound) {
		t.Fatalf("want ErrSecretNotFound after delete, got %v", err)
	}
	if err := s.DeleteSecret(ref); err != nil {
		t.Fatalf("deleting twice should not be an error: %v", err)
	}
}

func TestDefaultDir(t *testing.T) {
	t.Setenv("THESEUS_DATA_DIR", "/x/y")
	if d, _ := DefaultDir(); d != "/x/y" {
		t.Fatalf("should use THESEUS_DATA_DIR, got %s", d)
	}
}

func TestEmptyToolListSurvives(t *testing.T) {
	s := newStore(t)
	cfg := &Config{MCP: model.MCPPolicy{AllowedTools: []string{}}}
	if err := s.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	got, _ := s.LoadConfig()
	if got.MCP.AllowedTools == nil || len(got.MCP.AllowedTools) != 0 {
		t.Fatal("an empty tool list (all tools disabled) must not turn into the default set")
	}
	_ = s.SaveConfig(&Config{})
	if got, _ := s.LoadConfig(); got.MCP.AllowedTools != nil {
		t.Fatal("an unset tool list should stay nil")
	}
}
