package service

import (
	"reflect"
	"strings"
	"testing"

	"github.com/fqix/kbx/internal/model"
)

// fullConnection sets every part of a connection, with stored secrets.
func fullConnection() model.Connection {
	return model.Connection{
		ID: "conn-id", Name: "prod a", Alias: "Shop", Note: "a < b & c", Env: "prod", Production: true,
		Mode: model.ModeSSHRemote, DefaultNamespace: "web",
		Cluster: &model.ClusterAccess{
			Server: "https://k8s.example:6443", CAData: []byte("CA-PEM"), TLSServerName: "k8s", ProxyURL: "socks5://127.0.0.1:1080",
			Auth: model.AuthConfig{
				Type: model.AuthClientCert, CertData: []byte("CERT-PEM"), TokenRef: "ref-token", KeyRef: "ref-key",
				Exec: &model.ExecConfig{Command: "tsh", Args: []string{"kube"}, Env: []model.EnvVar{{Name: "A", Value: "b"}}, APIVersion: "v1"},
			},
		},
		MCPAuth:    &model.AuthConfig{Type: model.AuthToken, TokenRef: "ref-mcp-token", KeyRef: "ref-mcp-key"},
		SSH:        &model.SSHTarget{Host: "bastion", Port: 2222, ExtraArgs: []string{"-J", "jump"}},
		Tsh:        &model.TshTarget{Node: "n1"},
		Remote:     &model.RemoteKube{CredSource: model.CredKbx},
		Prometheus: &model.PrometheusConfig{Service: "monitoring/prometheus:web"},
		Synced:     &model.SyncSource{Path: "/kube/config", Context: "a", Hash: "ref-hash"},
	}
}

func TestSourceRoundTrip(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	conn := fullConnection()
	for _, format := range []string{sourceYAML, sourceJSON} {
		text, err := svc.FormatSource(conn, format)
		if err != nil {
			t.Fatal(err)
		}
		for _, hidden := range []string{"conn-id", "ref-", "_ref", "synced"} {
			if strings.Contains(text, hidden) {
				t.Errorf("%s: %q should not be shown:\n%s", format, hidden, text)
			}
		}
		if !strings.Contains(text, "a < b & c") {
			t.Errorf("%s: the note should stay readable:\n%s", format, text)
		}
		in, err := svc.ParseSource(text, conn)
		if err != nil {
			t.Fatalf("%s: %v\n%s", format, err, text)
		}
		if !reflect.DeepEqual(in, SaveInput{Connection: conn}) {
			t.Errorf("%s: changed on the way:\n got %+v\nwant %+v", format, in.Connection, conn)
		}
	}
	if !reflect.DeepEqual(conn, fullConnection()) {
		t.Error("formatting should not modify the connection")
	}
	if _, err := svc.FormatSource(conn, "toml"); err == nil {
		t.Error("an unknown format should be an error")
	}
}

func TestParseSourceSecrets(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	sources := map[string]string{
		"yaml": `
name: yaml
mode: direct
cluster:
  server: https://k8s.example:6443
  auth: {type: client_cert, cert_data: Q0VSVA==, key_data: S0VZ}
mcp_auth:
  type: token
  token: mcp-tok
`,
		// tabs, as many JSON formatters write
		"json": "{\n\t\"name\": \"json\",\n\t\"mode\": \"direct\",\n\t\"cluster\": {\n\t\t\"server\": \"https://k8s.example:6443\",\n" +
			"\t\t\"auth\": {\"type\": \"client_cert\", \"cert_data\": \"Q0VSVA==\", \"key_data\": \"S0VZ\"}\n\t},\n" +
			"\t\"mcp_auth\": {\"type\": \"token\", \"token\": \"mcp-tok\"}\n}\n",
	}
	for name, text := range sources {
		in, err := svc.ParseSource(text, model.Connection{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if in.ClientKey != "KEY" || in.MCPToken != "mcp-tok" || string(in.Connection.Cluster.Auth.CertData) != "CERT" {
			t.Fatalf("%s: wrong secrets: %+v", name, in)
		}
		if _, err := svc.Save(in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	list, err := svc.List()
	if err != nil || len(list) != 2 {
		t.Fatalf("want 2 connections: %v, %v", list, err)
	}
	for _, c := range list {
		key, err := st.GetSecret(c.Cluster.Auth.KeyRef)
		if err != nil || string(key) != "KEY" {
			t.Errorf("%s: client key not stored: %q, %v", c.Name, key, err)
		}
		// saving the text as shown keeps the stored secrets
		text, err := svc.FormatSource(c.Connection, sourceYAML)
		if err != nil {
			t.Fatal(err)
		}
		in, err := svc.ParseSource(text, c.Connection)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Save(in); err != nil {
			t.Errorf("%s: saving unchanged text: %v", c.Name, err)
		}
	}
	if again, _ := svc.List(); !reflect.DeepEqual(again, list) {
		t.Errorf("unchanged text should change nothing:\n got %+v\nwant %+v", again, list)
	}
}

func TestParseSourceErrors(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	for text, want := range map[string]string{
		" \n":                             "empty",
		"mode: [":                         "parse connection",
		"name: a":                         "unknown mode",
		"mode: telnet":                    "unknown mode",
		"mode: direct\nhost: x":           `unknown field "host"`,
		"mode: direct\nmode: direct":      "already set",
		"mode: direct\nid: x":             "set by kbx",
		"mode: direct\nsynced: {path: x}": "set by kbx",
		"mode: direct\ncluster: {auth: {type: token, token_ref: x}}":     "set by kbx",
		"mode: direct\nmcp_auth: {type: token, key_ref: x}":              "set by kbx",
		"mode: direct\ncluster: {auth: {type: basic}}":                   "unknown cluster.auth.type",
		"mode: direct\nmcp_auth: {type: exec}":                           "unknown mcp_auth.type",
		"mode: ssh-remote\nremote: {cred_source: vault}":                 "unknown remote.cred_source",
		"mode: direct\ncluster: {ca_data: '-----', auth: {type: token}}": "base64",
		"{mode: direct, name: a}}":                                       "parse connection",
		"mode: direct\nname: a\n---\nmode: direct\nname: b":              "more than one connection",
	} {
		if _, err := svc.ParseSource(text, model.Connection{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want an error with %q, got %v", text, want, err)
		}
	}
	if _, err := svc.ParseSource("---\nmode: direct\n---\n", model.Connection{}); err != nil {
		t.Errorf("document markers around one connection are fine: %v", err)
	}
}
