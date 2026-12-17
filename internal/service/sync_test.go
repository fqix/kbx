package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/store"
)

const syncKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: a
  cluster: {server: "https://a.example:6443"}
- name: b
  cluster: {server: "https://b.example:6443"}
users:
- name: u
  user: {token: "%TOKEN%"}
contexts:
- name: ctx-a
  context: {cluster: a, user: u}
- name: ctx-b
  context: {cluster: b, user: u}
current-context: ctx-a
`

func TestSyncKubeconfigs(t *testing.T) {
	core, _ := newCore(t, nil)
	app := NewAppService(core)
	dir := t.TempDir()
	file := filepath.Join(dir, "config")
	write := func(s string) {
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(s, "%TOKEN%", "t1")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(syncKubeconfig)
	// a connection of the user's own is never touched
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "mine", Name: "mine", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{Server: "https://m"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.SaveSettings(model.AppSettings{KubeconfigSync: []string{dir}}); err != nil {
		t.Fatal(err)
	}
	res, err := app.SyncKubeconfigs()
	if err != nil || len(res.Added) != 2 || len(res.Errors) != 0 {
		t.Fatalf("first sync: %+v %v", res, err)
	}
	cfg, _ := core.load()
	var a *model.Connection
	for i := range cfg.Connections {
		if cfg.Connections[i].Synced != nil && cfg.Connections[i].Synced.Context == "ctx-a" {
			a = &cfg.Connections[i]
		}
	}
	if a == nil || a.Cluster.Server != "https://a.example:6443" || a.Cluster.Auth.TokenRef == "" {
		t.Fatalf("synced connection: %+v", a)
	}
	id, name := a.ID, a.Name

	// nothing changed: nothing happens
	if res, err = app.SyncKubeconfigs(); err != nil || len(res.Added)+len(res.Updated)+len(res.Removed) != 0 {
		t.Fatalf("second sync: %+v %v", res, err)
	}

	// a changed server updates the connection in place; a removed context goes
	write(strings.Replace(strings.Replace(syncKubeconfig, "https://a.example:6443", "https://a2.example:6443", 1),
		"- name: ctx-b\n  context: {cluster: b, user: u}\n", "", 1))
	res, err = app.SyncKubeconfigs()
	if err != nil || len(res.Updated) != 1 || len(res.Removed) != 1 {
		t.Fatalf("third sync: %+v %v", res, err)
	}
	cfg, _ = core.load()
	if len(cfg.Connections) != 2 {
		t.Fatalf("connections: %+v", cfg.Connections)
	}
	for _, c := range cfg.Connections {
		if c.Synced != nil && (c.ID != id || c.Name != name || c.Cluster.Server != "https://a2.example:6443") {
			t.Errorf("updated connection: %+v", c)
		}
	}

	// an unreadable file keeps its connections
	if err := os.WriteFile(file, []byte("not: [yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err = app.SyncKubeconfigs(); err != nil || len(res.Errors) != 1 || len(res.Removed) != 0 {
		t.Fatalf("broken file: %+v %v", res, err)
	}

	// a file removed from the folder takes its connections with it
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if res, err = app.SyncKubeconfigs(); err != nil || len(res.Removed) != 1 {
		t.Fatalf("removed file: %+v %v", res, err)
	}
	if cfg, _ = core.load(); len(cfg.Connections) != 1 || cfg.Connections[0].ID != "mine" {
		t.Fatalf("connections after the file went: %+v", cfg.Connections)
	}
}
