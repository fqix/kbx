package kubeimport

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/store"
)

const kubeconfig = `apiVersion: v1
kind: Config
current-context: tok
clusters:
- name: c-file
  cluster:
    server: https://10.0.0.1:6443
    certificate-authority: ca.crt
    proxy-url: socks5://127.0.0.1:1080
- name: c-insecure
  cluster:
    server: https://10.0.0.2:6443
    insecure-skip-tls-verify: true
contexts:
- {name: tok, context: {cluster: c-file, user: u-tok, namespace: ns1}}
- {name: cert, context: {cluster: c-file, user: u-cert}}
- {name: exec, context: {cluster: c-insecure, user: u-exec}}
- {name: tokfile, context: {cluster: c-file, user: u-tokfile}}
- {name: provider, context: {cluster: c-file, user: u-provider}}
- {name: basic, context: {cluster: c-file, user: u-basic}}
- {name: missing, context: {cluster: nope, user: u-tok}}
users:
- name: u-tok
  user: {token: tok-123}
- name: u-cert
  user: {client-certificate: client.crt, client-key: client.key}
- name: u-exec
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1
      command: tsh
      args: [kube, credentials]
      env: [{name: A, value: b}]
      interactiveMode: Never
- name: u-tokfile
  user: {tokenFile: token.txt}
- name: u-provider
  user: {auth-provider: {name: oidc}}
- name: u-basic
  user: {username: admin, password: pw}
`

func writeFiles(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"config":     kubeconfig,
		"ca.crt":     "CA-PEM",
		"client.crt": "CERT-PEM",
		"client.key": "KEY-PEM",
		"token.txt":  "tok-from-file",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestParseFile(t *testing.T) {
	dir := writeFiles(t)
	cands, err := ParseFile(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Candidate{}
	for _, c := range cands {
		byName[c.ContextName] = c
	}
	if len(byName) != 7 {
		t.Fatalf("want 7 candidates, got %d", len(byName))
	}

	tok := byName["tok"]
	if tok.Unsupported != "" || string(tok.Token) != "tok-123" || tok.Connection.Cluster.Auth.Type != model.AuthToken {
		t.Fatalf("wrong token auth: %+v", tok)
	}
	if string(tok.Connection.Cluster.CAData) != "CA-PEM" || tok.Connection.Cluster.ProxyURL != "socks5://127.0.0.1:1080" || tok.Connection.DefaultNamespace != "ns1" {
		t.Fatalf("wrong CA / proxy-url / namespace: %+v", tok.Connection)
	}

	cert := byName["cert"]
	if string(cert.Connection.Cluster.Auth.CertData) != "CERT-PEM" || string(cert.Key) != "KEY-PEM" {
		t.Fatalf("wrong client certificate auth: %+v", cert)
	}

	ex := byName["exec"]
	e := ex.Connection.Cluster.Auth.Exec
	if e == nil || e.Command != "tsh" || e.InteractiveMode != "Never" || len(e.Env) != 1 || !ex.Connection.Cluster.InsecureSkipTLS || len(ex.Warnings) == 0 {
		t.Fatalf("wrong exec config: %+v %+v", ex, e)
	}

	if string(byName["tokfile"].Token) != "tok-from-file" {
		t.Fatalf("tokenFile not read: %+v", byName["tokfile"])
	}
	for _, n := range []string{"provider", "basic", "missing"} {
		if byName[n].Unsupported == "" {
			t.Errorf("%s should be marked unsupported", n)
		}
	}
}

func TestSave(t *testing.T) {
	dir := writeFiles(t)
	cands, _ := ParseFile(filepath.Join(dir, "config"))
	c, _ := secret.NewCipher(bytes.Repeat([]byte{2}, secret.KeySize))
	st := store.New(t.TempDir(), c)
	for _, cand := range cands {
		if cand.ContextName == "cert" {
			conn, err := cand.Save(st)
			if err != nil {
				t.Fatal(err)
			}
			if conn.ID == "" || conn.Cluster.Auth.KeyRef == "" {
				t.Fatalf("an ID and a key ref should be created: %+v", conn)
			}
			key, err := st.GetSecret(conn.Cluster.Auth.KeyRef)
			if err != nil || string(key) != "KEY-PEM" {
				t.Fatalf("client key not stored correctly: %q %v", key, err)
			}
			if cand.Connection.Cluster.Auth.KeyRef != "" {
				t.Fatal("Save should not modify the candidate itself")
			}
		}
		if cand.ContextName == "basic" {
			if _, err := cand.Save(st); err == nil || !strings.Contains(err.Error(), "cannot be imported") {
				t.Fatalf("an unsupported candidate should be an error: %v", err)
			}
		}
	}
}
