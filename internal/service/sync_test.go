package service

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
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
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections[slices.IndexFunc(cfg.Connections, func(c model.Connection) bool { return c.ID == id })].Alias = "Shop"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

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
		if c.Synced != nil && (c.ID != id || c.Name != name || c.Alias != "Shop" || c.Cluster.Server != "https://a2.example:6443") {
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

// Contexts of the same name in one file are numbered by position, so a
// connection follows its cluster, not its number: the production mark and the
// permissions must not move to another cluster.
func TestSyncSameContextName(t *testing.T) {
	core, _ := newCore(t, nil)
	app := NewAppService(core)
	file := filepath.Join(t.TempDir(), "config")
	write := func(hosts ...string) {
		t.Helper()
		var docs []string
		for _, h := range hosts {
			docs = append(docs, `clusters: [{name: kubernetes, cluster: {server: "https://`+h+`"}}]
users: [{name: admin, user: {token: t}}]
contexts: [{name: admin@kubernetes, context: {cluster: kubernetes, user: admin}}]
`)
		}
		if err := os.WriteFile(file, []byte(strings.Join(docs, "---\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		if res, err := app.SyncKubeconfigs(); err != nil || len(res.Errors) != 0 {
			t.Fatalf("sync: %+v %v", res, err)
		}
	}
	// by host: the note given to the connection of that host
	want := func(notes map[string]string) {
		t.Helper()
		cfg, err := core.load()
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, c := range cfg.Connections {
			got[strings.TrimPrefix(c.Cluster.Server, "https://")] = c.Note
		}
		if len(cfg.Connections) != len(notes) || !maps.Equal(got, notes) {
			t.Fatalf("got %v, want %v", got, notes)
		}
	}
	if err := app.SaveSettings(model.AppSettings{KubeconfigSync: []string{file}}); err != nil {
		t.Fatal(err)
	}
	write("a", "b", "c")
	if err := core.update(func(cfg *store.Config) error {
		for i := range cfg.Connections {
			c := &cfg.Connections[i]
			c.Note = "note of " + strings.TrimPrefix(c.Cluster.Server, "https://")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a, b, c := "note of a", "note of b", "note of c"
	want(map[string]string{"a": a, "b": b, "c": c})
	write("c", "a", "b") // another order
	want(map[string]string{"a": a, "b": b, "c": c})
	write("c", "b") // one in the middle goes
	want(map[string]string{"b": b, "c": c})
	write("c", "d") // one is replaced by another cluster
	want(map[string]string{"c": c, "d": ""})
	write("c") // the name is unique again
	want(map[string]string{"c": c})
	write("e", "c") // a new one comes first
	want(map[string]string{"c": c, "e": ""})
}

// A synced connection that was changed to use the kubeconfig on an SSH host
// must not get the file's credentials: they would be sent to that host.
func TestSyncKeepsHostKubeconfig(t *testing.T) {
	core, st := newCore(t, nil)
	app := NewAppService(core)
	file := filepath.Join(t.TempDir(), "config")
	write := func(token string) {
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(syncKubeconfig, "%TOKEN%", token)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("t1")
	if err := app.SaveSettings(model.AppSettings{KubeconfigSync: []string{file}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SyncKubeconfigs(); err != nil {
		t.Fatal(err)
	}
	cfg, _ := core.load()
	svc := NewConnectionService(core)
	for _, c := range cfg.Connections {
		c.Mode, c.SSH, c.Cluster, c.Kubectl = model.ModeSSHKubectl, &model.SSHTarget{Host: "jump"}, nil, &model.KubectlTarget{Context: "x"}
		if _, err := svc.Save(SaveInput{Connection: c}); err != nil {
			t.Fatal(err)
		}
	}
	write("t2")
	for range 2 {
		if res, err := app.SyncKubeconfigs(); err != nil || len(res.Added)+len(res.Updated)+len(res.Removed) != 0 {
			t.Fatalf("sync: %+v %v", res, err)
		}
	}
	after, _ := core.load()
	if len(after.Connections) != len(cfg.Connections) || len(cfg.Connections) == 0 {
		t.Fatalf("connections: %+v", after.Connections)
	}
	for _, c := range after.Connections {
		if c.Cluster != nil || c.Kubectl == nil {
			t.Errorf("%s got the file's cluster: %+v", c.Name, c)
		}
	}
	if n := secretCount(t, st); n != 0 {
		t.Errorf("%d secrets stored", n)
	}
}

// A context's namespace becomes its connection's default namespace when it
// changes in the file, and only then: a namespace the user chose stays.
func TestSyncNamespace(t *testing.T) {
	core, _ := newCore(t, nil)
	app := NewAppService(core)
	file := filepath.Join(t.TempDir(), "config")
	write := func(ns, token string) {
		s := strings.ReplaceAll(syncKubeconfig, "%TOKEN%", token)
		s = strings.Replace(s, "{cluster: a, user: u}", "{cluster: a, user: u, namespace: "+ns+"}", 1)
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	namespace := func() (string, string) {
		cfg, _ := core.load()
		for _, c := range cfg.Connections {
			if c.Synced != nil && c.Synced.Context == "ctx-a" {
				if c.Synced.Namespace == nil {
					return c.DefaultNamespace, "<not recorded>"
				}
				return c.DefaultNamespace, *c.Synced.Namespace
			}
		}
		t.Fatal("no connection for ctx-a")
		return "", ""
	}
	setNamespace := func(ns string, record bool) {
		if err := core.update(func(cfg *store.Config) error {
			for i, c := range cfg.Connections {
				if c.Synced != nil && c.Synced.Context == "ctx-a" {
					cfg.Connections[i].DefaultNamespace = ns
					if record {
						cfg.Connections[i].Synced.Namespace = nil
					}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	write("shop", "t1")
	if err := app.SaveSettings(model.AppSettings{KubeconfigSync: []string{file}}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.SyncKubeconfigs(); err != nil {
		t.Fatal(err)
	}
	if ns, from := namespace(); ns != "shop" || from != "shop" {
		t.Fatalf("added: namespace %q, from the file %q", ns, from)
	}

	// the file's namespace changes: the connection follows it
	write("cart", "t1")
	if res, err := app.SyncKubeconfigs(); err != nil || len(res.Updated) != 1 {
		t.Fatalf("namespace changed: %+v %v", res, err)
	}
	if ns, from := namespace(); ns != "cart" || from != "cart" {
		t.Fatalf("namespace changed: namespace %q, from the file %q", ns, from)
	}

	// the user picks another one; a new token leaves it
	setNamespace("mine", false)
	write("cart", "t2")
	if res, err := app.SyncKubeconfigs(); err != nil || !slices.Contains(res.Updated, "ctx-a") {
		t.Fatalf("token changed: %+v %v", res, err)
	}
	if ns, _ := namespace(); ns != "mine" {
		t.Fatalf("token changed: the user's namespace became %q", ns)
	}

	// a connection synced before the file's namespace was recorded keeps its
	// namespace when something else changes, and records the file's
	setNamespace("mine", true)
	write("cart", "t3")
	if _, err := app.SyncKubeconfigs(); err != nil {
		t.Fatal(err)
	}
	if ns, from := namespace(); ns != "mine" || from != "cart" {
		t.Fatalf("older record: namespace %q, from the file %q", ns, from)
	}
}
