package service

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/policy"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/store"
)

func newCore(t *testing.T, mod func(*Options)) (*Core, *store.Store) {
	t.Helper()
	c, err := secret.NewCipher(bytes.Repeat([]byte{3}, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(t.TempDir(), c)
	opts := Options{Store: st, Home: t.TempDir(), Version: "v1"}
	if mod != nil {
		mod(&opts)
	}
	return NewCore(opts), st
}

func direct(name, authType string) model.Connection {
	return model.Connection{Name: name, Mode: model.ModeDirect, Cluster: &model.ClusterAccess{
		Server: "https://k8s.example:6443", Auth: model.AuthConfig{Type: authType},
	}}
}

func secretCount(t *testing.T, st *store.Store) int {
	data, err := os.ReadFile(filepath.Join(st.Dir(), "secrets.json"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	return strings.Count(string(data), ":")
}

func TestSaveSecrets(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)

	if _, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken)}); err == nil || !strings.Contains(err.Error(), "token is required") {
		t.Fatalf("a new token connection needs a token: %v", err)
	}
	id, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := svc.List()
	ref1 := list[0].Cluster.Auth.TokenRef
	if got, _ := st.GetSecret(ref1); string(got) != "t1" || !list[0].HasToken {
		t.Fatalf("token not stored: %q", got)
	}

	// an empty token keeps the stored one
	c := list[0].Connection
	c.Note = "edited"
	if _, err := svc.Save(SaveInput{Connection: c}); err != nil {
		t.Fatal(err)
	}
	list, _ = svc.List()
	if list[0].Cluster.Auth.TokenRef != ref1 || list[0].Note != "edited" {
		t.Fatal("the stored token should be kept")
	}

	// a new token replaces the old secret
	if _, err := svc.Save(SaveInput{Connection: list[0].Connection, Token: "t2"}); err != nil {
		t.Fatal(err)
	}
	list, _ = svc.List()
	if got, _ := st.GetSecret(list[0].Cluster.Auth.TokenRef); string(got) != "t2" {
		t.Fatal("token not replaced")
	}
	if _, err := st.GetSecret(ref1); err == nil {
		t.Fatal("the old token should be deleted")
	}

	// switching to a client certificate needs a key and drops the token
	c = list[0].Connection
	c.Cluster.Auth.Type = model.AuthClientCert
	c.Cluster.Auth.CertData = []byte("CERT")
	if _, err := svc.Save(SaveInput{Connection: c}); err == nil {
		t.Fatal("a client cert without a key should be rejected")
	}
	if _, err := svc.Save(SaveInput{Connection: c, ClientKey: "KEY"}); err != nil {
		t.Fatal(err)
	}
	list, _ = svc.List()
	if list[0].HasToken || !list[0].HasKey || secretCount(t, st) != 1 {
		t.Fatalf("want only the key stored: %+v, %d secrets", list[0], secretCount(t, st))
	}

	// MCP credentials are stored separately
	c = list[0].Connection
	c.MCPAuth = &model.AuthConfig{Type: model.AuthToken}
	if _, err := svc.Save(SaveInput{Connection: c, MCPToken: "ro"}); err != nil {
		t.Fatal(err)
	}
	if secretCount(t, st) != 2 {
		t.Fatal("the MCP token should be stored too")
	}

	// delete removes the secrets and MCP references
	if err := NewMCPService(core).SaveSettings(model.MCPPolicy{AllowedConnections: []string{id}, Connections: map[string]model.ConnPolicy{id: {ReadOnly: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(id); err != nil {
		t.Fatal(err)
	}
	cfg, _ := st.LoadConfig()
	if len(cfg.Connections) != 0 || len(cfg.MCP.AllowedConnections) != 0 || len(cfg.MCP.Connections) != 0 || secretCount(t, st) != 0 {
		t.Fatalf("delete should clean up everything: %+v, %d secrets", cfg, secretCount(t, st))
	}
}

func TestSaveValidation(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	remoteKC := model.Connection{Name: "r", Mode: model.ModeSSHRemote, SSH: &model.SSHTarget{Host: "jump"},
		Remote:  &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: "prod"},
		Cluster: &model.ClusterAccess{Server: "https://ignored"}}
	if _, err := svc.Save(SaveInput{Connection: remoteKC}); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.List()
	if list[0].Cluster != nil {
		t.Fatal("cluster settings should be dropped when the remote kubeconfig is used")
	}
	cases := map[string]model.Connection{
		"name is required":     {Mode: model.ModeDirect},
		"already exists":       {Name: "r", Mode: model.ModeSSHRemote, SSH: &model.SSHTarget{Host: "x"}, Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig}},
		"ssh host is required": {Name: "a", Mode: model.ModeSSHRemote, Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig}},
		"cluster server":       {Name: "a", Mode: model.ModeDirect},
		"need a direct connection or SSH port forwarding": {Name: "a", Mode: model.ModeSSHRemote, SSH: &model.SSHTarget{Host: "x"}, Remote: &model.RemoteKube{CredSource: model.CredKbx},
			Cluster: &model.ClusterAccess{Server: "https://a", Auth: model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{Command: "kubelogin"}}}},
		"unknown mode":  {Name: "a", Mode: "telnet"},
		"invalid proxy": {Name: "a", Mode: model.ModeDirect, Cluster: &model.ClusterAccess{Server: "https://a", ProxyURL: "127.0.0.1:1080", Auth: model.AuthConfig{Type: model.AuthToken}}},
	}
	for want, c := range cases {
		if _, err := svc.Save(SaveInput{Connection: c}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want error %q, got %v", want, err)
		}
	}
}

func TestSecretsUnavailable(t *testing.T) {
	core, _ := newCore(t, func(o *Options) { o.SecretsErr = secret.ErrKeyringAccess })
	svc := NewConnectionService(core)
	if s := svc.Secrets(); s.Available {
		t.Fatal("secrets should be reported unavailable")
	}
	if _, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "t"}); !errors.Is(err, secret.ErrKeyringAccess) {
		t.Fatalf("storing a token should fail: %v", err)
	}
	exec := direct("exec", model.AuthExec)
	exec.Cluster.Auth.Exec = &model.ExecConfig{Command: "kubelogin", APIVersion: "client.authentication.k8s.io/v1"}
	if _, err := svc.Save(SaveInput{Connection: exec}); err != nil {
		t.Fatalf("connections without secrets should still work: %v", err)
	}
}

const kubeconfig = `apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://1.2.3.4"}}]
contexts:
- {name: dev, context: {cluster: c, user: u, namespace: app}}
- {name: basic, context: {cluster: c, user: b}}
users:
- {name: u, user: {token: tok}}
- {name: b, user: {username: a, password: b}}
`

func TestImport(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(kubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "x"}); err != nil {
		t.Fatal(err)
	}
	cands, err := svc.ParseKubeconfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || !cands[1].NameTaken || cands[0].Unsupported == "" || cands[1].Namespace != "app" {
		t.Fatalf("unexpected candidates: %+v", cands)
	}
	names, err := svc.Import(path, []string{"dev"}, map[string]string{"dev": " Team dev ", "other": "x"})
	if err != nil || !reflect.DeepEqual(names, []string{"dev (2)"}) {
		t.Fatalf("import should rename on conflict: %v %v", names, err)
	}
	list, _ := svc.List()
	if got, _ := st.GetSecret(list[1].Cluster.Auth.TokenRef); string(got) != "tok" {
		t.Fatal("imported token not stored")
	}
	if list[0].Alias != "" || list[1].Alias != "Team dev" {
		t.Fatalf("aliases: %q, %q", list[0].Alias, list[1].Alias)
	}
	if _, err := svc.Import(path, []string{"basic"}, nil); err == nil {
		t.Fatal("importing an unsupported context should fail")
	}
}

func TestReadKubeconfig(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	ca := filepath.Join(core.opts.Home, ".kube", "ca.crt")
	if err := os.MkdirAll(filepath.Dir(ca), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, []byte("CA"), 0o600); err != nil {
		t.Fatal(err)
	}
	const asYAML = `clusters: [{name: a, cluster: {server: "https://a:6443", certificate-authority: ca.crt}}]
users: [{name: u, user: {token: tok}}]
contexts: [{name: dev, context: {cluster: a, user: u, namespace: app}}, {name: gone, context: {cluster: b, user: u}}]
current-context: dev`
	const asJSON = `{"clusters": [{"name": "a", "cluster": {"server": "https://a:6443", "certificate-authority": "ca.crt"}}],
	"users": [{"name": "u", "user": {"token": "tok"}}],
	"contexts": [{"name": "dev", "context": {"cluster": "a", "user": "u", "namespace": "app"}}, {"name": "gone", "context": {"cluster": "b", "user": "u"}}],
	"current-context": "dev"}`
	for _, text := range []string{asYAML, asJSON} {
		got, err := svc.ReadKubeconfig(text)
		if err != nil || len(got) != 2 {
			t.Fatalf("%v, %v", got, err)
		}
		dev := got[0]
		if !dev.Current || got[1].Current || got[1].Unsupported == "" || dev.Server != "https://a:6443" || dev.Input.Token != "tok" ||
			string(dev.Input.Connection.Cluster.CAData) != "CA" || dev.Input.Connection.DefaultNamespace != "app" {
			t.Fatalf("contexts: %+v", got)
		}
	}
	// the pasted context, through an SSH host
	got, _ := svc.ReadKubeconfig(asYAML)
	in := got[0].Input
	in.Connection.Mode, in.Connection.SSH = model.ModeSSHTunnel, &model.SSHTarget{Host: "bastion"}
	if _, err := svc.Save(in); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.List()
	if tok, _ := st.GetSecret(list[0].Cluster.Auth.TokenRef); string(tok) != "tok" || list[0].SSH == nil || list[0].Mode != model.ModeSSHTunnel {
		t.Fatalf("saved: %+v", list[0])
	}
	for text, want := range map[string]string{"": "no contexts", "name: dev": "no contexts", "clusters: [": "parse kubeconfig"} {
		if _, err := svc.ReadKubeconfig(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want an error with %q, got %v", text, want, err)
		}
	}
}

func TestMCPSettings(t *testing.T) {
	core, _ := newCore(t, nil)
	conns := NewConnectionService(core)
	id, _ := conns.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "x"})
	svc := NewMCPService(core)
	if err := svc.SaveSettings(model.MCPPolicy{AllowedTools: []string{"kbx_rm_rf"}}); err == nil {
		t.Fatal("unknown tools should be rejected")
	}
	if err := svc.SaveSettings(model.MCPPolicy{AllowedConnections: []string{"nope"}}); err == nil {
		t.Fatal("unknown connections should be rejected")
	}
	err := svc.SaveSettings(model.MCPPolicy{
		AllowedConnections: []string{id},
		Connections: map[string]model.ConnPolicy{
			id:     {Namespaces: []string{" app ", "", "app", "web"}},
			"gone": {ReadOnly: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Settings()
	if !reflect.DeepEqual(got.Policy.Connections[id].Namespaces, []string{"app", "web"}) || len(got.Policy.Connections) != 1 {
		t.Fatalf("lists should be cleaned and stale entries dropped: %+v", got.Policy)
	}
	if len(got.Connections) != 1 || len(got.AllTools) != len(policy.AllTools) || len(got.WriteTools) != len(policy.WriteTools) {
		t.Fatalf("settings should list connections and tools: %+v", got)
	}
}

func TestMCPStatus(t *testing.T) {
	core, _ := newCore(t, func(o *Options) {
		o.RunCommand = func(name string, args ...string) ([]byte, error) { return []byte("v1\n"), nil }
	})
	svc := NewMCPService(core)
	st := svc.Status()
	if st.Installed || len(st.Clients) == 0 || !strings.HasPrefix(st.Clients[0].Command, "claude mcp add --scope user kbx -- ") {
		t.Fatalf("not installed yet: %+v", st)
	}
	if err := os.MkdirAll(filepath.Dir(st.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.Path, []byte("bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	st = svc.Status()
	if !st.Installed || st.Version != "v1" || !st.VersionMatches {
		t.Fatalf("installed with a matching version: %+v", st)
	}
}

func TestMCPClients(t *testing.T) {
	byID := func(path, goos string) map[string]MCPClient {
		m := map[string]MCPClient{}
		for _, c := range mcpClients(path, goos) {
			if (c.Command == "") == (c.Config == "") {
				t.Errorf("%s needs either a command or a config: %+v", c.ID, c)
			}
			if c.Config != "" && !json.Valid([]byte(c.Config)) {
				t.Errorf("%s: invalid JSON %s", c.ID, c.Config)
			}
			m[c.ID] = c
		}
		return m
	}
	for _, c := range []struct{ path, goos, id, want string }{
		{"/h/.kbx/bin/kbx-mcp", "darwin", "claude-code", "claude mcp add --scope user kbx -- /h/.kbx/bin/kbx-mcp"},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "codex", "codex mcp add kbx -- /h/.kbx/bin/kbx-mcp"},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "gemini-cli", "gemini mcp add --scope user kbx /h/.kbx/bin/kbx-mcp"},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "vscode", `code --add-mcp '{"name":"kbx","command":"/h/.kbx/bin/kbx-mcp"}'`},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "copilot-cli", "copilot mcp add kbx -- /h/.kbx/bin/kbx-mcp"},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "opencode", "opencode mcp add kbx -- /h/.kbx/bin/kbx-mcp"},
		{"/h/.kbx/bin/kbx-mcp", "darwin", "qwen-code", "qwen mcp add --scope user kbx /h/.kbx/bin/kbx-mcp"},
		{"/h/it's me/kbx-mcp", "linux", "codex", `codex mcp add kbx -- '/h/it'\''s me/kbx-mcp'`},
		{`C:\Users\A B\kbx-mcp.exe`, "windows", "codex", `codex mcp add kbx -- "C:\Users\A B\kbx-mcp.exe"`},
		{"/h/a&b/kbx-mcp", "darwin", "codex", "codex mcp add kbx -- '/h/a&b/kbx-mcp'"},
		{`C:\k\kbx-mcp.exe`, "windows", "codex", `codex mcp add kbx -- C:\k\kbx-mcp.exe`},
		{`C:\k\kbx-mcp.exe`, "windows", "vscode", ""}, // PowerShell and cmd.exe quote JSON differently
	} {
		if got := byID(c.path, c.goos)[c.id].Command; got != c.want {
			t.Errorf("%s on %s:\n got %s\nwant %s", c.id, c.goos, got, c.want)
		}
	}
	for id, key := range map[string]string{"cursor": "mcpServers", "vscode": "servers", "other": "mcpServers"} {
		var cfg map[string]map[string]struct{ Command string }
		c := byID(`C:\k\kbx-mcp.exe`, "windows")[id]
		if err := json.Unmarshal([]byte(c.Config), &cfg); err != nil || cfg[key]["kbx"].Command != `C:\k\kbx-mcp.exe` {
			t.Errorf("%s config: %v %s", id, err, c.Config)
		}
	}
}

func TestSSHHosts(t *testing.T) {
	core, _ := newCore(t, nil)
	sshDir := filepath.Join(core.opts.Home, ".ssh")
	os.MkdirAll(filepath.Join(sshDir, "conf.d"), 0o700)
	os.WriteFile(filepath.Join(sshDir, "config"), []byte(`
Include conf.d/*
Host jump bastion-* !bad
  HostName 10.0.0.1
Host=web # comment
Host *
  ServerAliveInterval 30
`), 0o600)
	os.WriteFile(filepath.Join(sshDir, "conf.d", "work"), []byte("Host jms-prod\n  ProxyCommand autoflow proxy jms\n"), 0o600)
	hosts, err := NewRemoteService(core).SSHHosts()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(hosts, []string{"jms-prod", "jump", "web"}) {
		t.Fatalf("got %v", hosts)
	}

	empty, _ := newCore(t, nil)
	if hosts, err := NewRemoteService(empty).SSHHosts(); err != nil || len(hosts) != 0 {
		t.Fatalf("a missing config is not an error: %v %v", hosts, err)
	}
}

func TestConnectionTest(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"gitVersion":"v1.37.0","platform":"linux/arm64"}`)
	}))
	defer srv.Close()
	var events []ProgressEvent
	core, _ := newCore(t, func(o *Options) {
		o.Emit = func(name string, data any) {
			if name == EventProgress {
				events = append(events, data.(ProgressEvent))
			}
		}
	})
	svc := NewConnectionService(core)
	c := direct("dev", model.AuthToken)
	c.Cluster.Server = srv.URL
	c.Cluster.CAData = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	id, err := svc.Save(SaveInput{Connection: c, Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.Test(context.Background(), "op1", id)
	if err != nil || !res.OK || res.Version != "v1.37.0" || res.Platform != "linux/arm64" {
		t.Fatalf("test failed: %+v %v", res, err)
	}
	if len(events) == 0 || events[0].Op != "op1" {
		t.Fatalf("progress should be emitted with the op ID: %+v", events)
	}

	c.ID, c.Name = "", "bad"
	c.Cluster.CAData = nil
	id2, _ := svc.Save(SaveInput{Connection: c, Token: "tok"})
	res, err = svc.Test(context.Background(), "op2", id2)
	if err != nil || res.OK || !strings.Contains(res.Error, "certificate") {
		t.Fatalf("an untrusted server should fail the test: %+v %v", res, err)
	}
}

func TestConnectionTestDraft(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"gitVersion":"v1.37.0","platform":"linux/arm64"}`)
	}))
	defer srv.Close()
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	c := direct("", model.AuthToken)
	c.Cluster.Server = srv.URL
	c.Cluster.CAData = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})

	if res, _ := svc.TestDraft(context.Background(), "d", SaveInput{Connection: c}); res.OK || !strings.Contains(res.Error, "token is required") {
		t.Fatalf("a draft without a token should say so: %+v", res)
	}
	res, err := svc.TestDraft(context.Background(), "d", SaveInput{Connection: c, Token: "tok"})
	if err != nil || !res.OK {
		t.Fatalf("draft with a typed token: %+v %v", res, err)
	}
	if secretCount(t, st) != 0 {
		t.Fatal("testing a draft must not store secrets")
	}
	// editing: an empty token falls back to the stored one
	c.Name = "saved"
	id, _ := svc.Save(SaveInput{Connection: c, Token: "tok"})
	list, _ := svc.List()
	edited := list[0].Connection
	edited.Note = "unsaved edit"
	if res, err := svc.TestDraft(context.Background(), "d", SaveInput{Connection: edited}); err != nil || !res.OK {
		t.Fatalf("editing should fall back to the stored token: %+v %v (id %s)", res, err, id)
	}
}

func TestSaveFailureKeepsOldSecret(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("uses chflags to make only config.json unwritable")
	}
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	if _, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "old"}); err != nil {
		t.Fatal(err)
	}
	list, _ := svc.List()
	oldRef := list[0].Cluster.Auth.TokenRef
	// config.json stays readable but cannot be replaced; secrets.json still can be written
	cfgPath := filepath.Join(st.Dir(), "config.json")
	if out, err := exec.Command("chflags", "uchg", cfgPath).CombinedOutput(); err != nil {
		t.Skipf("chflags: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("chflags", "nouchg", cfgPath).Run() })
	if _, err := svc.Save(SaveInput{Connection: list[0].Connection, Token: "new"}); err == nil {
		t.Fatal("replacing an immutable config.json should fail")
	}
	if got, err := st.GetSecret(oldRef); err != nil || string(got) != "old" {
		t.Fatalf("the old token must survive a failed save: %q %v", got, err)
	}
}

func TestBuiltinGroup(t *testing.T) {
	for g, want := range map[string]bool{"": true, "apps": true, "batch": true, "networking.k8s.io": true, "rbac.authorization.k8s.io": true, "metrics.k8s.io": true, "cert-manager.io": false, "example.com": false,
		"gateway.networking.k8s.io": false, "snapshot.storage.k8s.io": false, "autoscaling.k8s.io": false} {
		if builtinGroup(g) != want {
			t.Errorf("builtinGroup(%q) = %v", g, !want)
		}
	}
}

func TestCategoryFor(t *testing.T) {
	for _, c := range []struct{ name, group, want string }{
		{"pods", "", "Workloads"},
		{"deployments", "apps", "Workloads"},
		{"ingresses", "networking.k8s.io", "Network"},
		{"nodes", "", "Cluster"},
		{"events", "", "Cluster"},
		// same names served by other built-in groups are not the same resource
		{"pods", "metrics.k8s.io", "Other"},
		{"nodes", "metrics.k8s.io", "Other"},
		{"events", "events.k8s.io", "Other"},
		{"flowschemas", "flowcontrol.apiserver.k8s.io", "Other"},
		{"pods", "example.com", "Custom Resources"},
		{"widgets", "example.com", "Custom Resources"},
		{"httproutes", "gateway.networking.k8s.io", "Custom Resources"},
	} {
		if got := categoryFor(c.name, c.group); got != c.want {
			t.Errorf("categoryFor(%q, %q) = %q, want %q", c.name, c.group, got, c.want)
		}
	}
}

func TestStreamReuse(t *testing.T) {
	core, _ := newCore(t, nil)
	b := NewBrowseService(core)
	first := b.startStream("w", "c1")
	second := b.startStream("w", "c1")
	if first.ctx.Err() == nil {
		t.Fatal("starting a stream with the same ID should cancel the earlier one")
	}
	b.endStream("w", first) // the old goroutine finishing must not touch the new stream
	if second.ctx.Err() != nil || b.streams["w"] != second {
		t.Fatal("the newer stream must survive the old one's cleanup")
	}
	b.StopStream("w")
	if second.ctx.Err() == nil || len(b.streams) != 0 {
		t.Fatal("StopStream should cancel and forget the stream")
	}
}

func TestInstall(t *testing.T) {
	bundle := t.TempDir()
	core, _ := newCore(t, func(o *Options) {
		o.BundleDir = bundle
		o.RunCommand = func(string, ...string) ([]byte, error) { return []byte("v1\n"), nil }
	})
	svc := NewMCPService(core)
	if st := svc.Status(); st.CanInstall {
		t.Fatal("without a bundled kbx-mcp, install should not be offered")
	}
	if _, err := svc.Install(); err == nil {
		t.Fatal("install without a bundled kbx-mcp should fail")
	}
	os.WriteFile(filepath.Join(bundle, exeName("kbx-mcp")), []byte("new-binary"), 0o755)
	os.MkdirAll(filepath.Join(bundle, "agent"), 0o755)
	for _, a := range []string{"amd64", "arm64"} {
		os.WriteFile(filepath.Join(bundle, "agent", "kbx-agent-v1-linux-"+a+".gz"), []byte(a), 0o644)
	}
	home := core.opts.Home
	oldPkg := filepath.Join(home, ".kbx", "agent", "kbx-agent-v0-linux-amd64.gz")
	os.MkdirAll(filepath.Dir(oldPkg), 0o755)
	os.WriteFile(oldPkg, []byte("old"), 0o644)

	st, err := svc.Install()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.CanInstall || st.Version != "v1" {
		t.Fatalf("status after install: %+v", st)
	}
	bin, _ := os.ReadFile(filepath.Join(home, ".kbx", "bin", exeName("kbx-mcp")))
	fi, _ := os.Stat(filepath.Join(home, ".kbx", "bin", exeName("kbx-mcp")))
	if string(bin) != "new-binary" || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755) {
		t.Fatalf("kbx-mcp not installed correctly: %q %v", bin, fi.Mode())
	}
	pkgs, _ := filepath.Glob(filepath.Join(home, ".kbx", "agent", "*.gz"))
	if len(pkgs) != 2 {
		t.Fatalf("want exactly the 2 current agent packages, got %v", pkgs)
	}
	if _, err := os.Stat(oldPkg); !os.IsNotExist(err) {
		t.Fatal("packages of other versions should be removed")
	}
}
