package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
)

// A connection shown as a kubeconfig and read back is the same, and its secrets
// are neither shown nor lost.
func TestKubeconfigRoundTrip(t *testing.T) {
	core, st := newCore(t, nil)
	svc := NewConnectionService(core)
	access := func(a model.AuthConfig) *model.ClusterAccess {
		return &model.ClusterAccess{Server: "https://k8s.example:6443", CAData: []byte("CA-PEM"), TLSServerName: "k8s", ProxyURL: "socks5://127.0.0.1:1080", Auth: a}
	}
	for name, in := range map[string]SaveInput{
		"token": {Token: "secret-token", Connection: model.Connection{Cluster: access(model.AuthConfig{Type: model.AuthToken})}},
		"cert":  {ClientKey: "secret-key", Connection: model.Connection{Cluster: access(model.AuthConfig{Type: model.AuthClientCert, CertData: []byte("CERT-PEM")})}},
		"exec": {Connection: model.Connection{Cluster: access(model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{
			Command: "tsh", Args: []string{"kube", "a<b"}, Env: []model.EnvVar{{Name: "A", Value: "b"}}, APIVersion: "client.authentication.k8s.io/v1", InteractiveMode: "Never"}})}},
	} {
		in.Connection.Name, in.Connection.Mode, in.Connection.DefaultNamespace = name, model.ModeDirect, "web"
		id, err := svc.Save(in)
		if err != nil {
			t.Fatal(err)
		}
		saved := func() model.Connection {
			cfg, _ := core.load()
			c, _ := cfg.Connection(id)
			return *c
		}
		before := saved()
		text, err := svc.FormatKubeconfig(before)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text, "secret-") || strings.Contains(text, storedMarker) {
			t.Errorf("%s: shows what it should not:\n%s", name, text)
		}
		if name != "exec" && strings.Count(text, storedSecret) != 1 {
			t.Errorf("%s: want the stored secret marked:\n%s", name, text)
		}
		for _, format := range []string{"yaml", "json", "yaml"} {
			if text, err = svc.ConvertKubeconfig(text, format); err != nil {
				t.Fatal(err)
			}
			if name != "exec" && !strings.Contains(text, storedSecret) {
				t.Errorf("%s as %s: the mark should stay readable:\n%s", name, format, text)
			}
			list, err := svc.ReadKubeconfig(text)
			if err != nil || len(list) != 1 || list[0].Unsupported != "" {
				t.Fatalf("%s as %s: %+v %v\n%s", name, format, list, err, text)
			}
			got := list[0].Input
			if got.Token != "" || got.ClientKey != "" {
				t.Errorf("%s as %s: the mark was read as a secret: %+v", name, format, got)
			}
			got.Connection.ID, got.Connection.DefaultNamespace = id, "web"
			if _, err := svc.Save(got); err != nil {
				t.Fatalf("%s as %s: %v", name, format, err)
			}
			if after := saved(); !reflect.DeepEqual(after, before) {
				t.Errorf("%s as %s: changed on the way:\n got %+v\nwant %+v", name, format, after.Cluster, before.Cluster)
			}
		}
		// a new secret replaces the stored one
		if name == "token" {
			list, err := svc.ReadKubeconfig(strings.Replace(text, storedSecret, "new-token", 1))
			if err != nil {
				t.Fatal(err)
			}
			list[0].Input.Connection.ID = id
			if _, err := svc.Save(list[0].Input); err != nil {
				t.Fatal(err)
			}
			if tok, err := st.GetSecret(saved().Cluster.Auth.TokenRef); err != nil || string(tok) != "new-token" {
				t.Errorf("token %q %v", tok, err)
			}
		}
	}
	// there is nothing stored for a new connection
	list, err := svc.ReadKubeconfig(strings.Replace(kubeconfig, "token: tok", "token: "+storedSecret, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Context == "dev" {
			if _, err := svc.Save(c.Input); err == nil || !strings.Contains(err.Error(), "token is required") {
				t.Errorf("want an error, got %v", err)
			}
		}
	}
}

func TestConvertKubeconfigErrors(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	for text, want := range map[string]string{
		"a: 1\n---\nb: 2\n": "several kubeconfigs",
		"a: [":              "yaml",
	} {
		if _, err := svc.ConvertKubeconfig(text, "json"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", text, want, err)
		}
	}
	if _, err := svc.ConvertKubeconfig("a: 1", "toml"); err == nil {
		t.Error("an unknown format should be an error")
	}
	if _, err := svc.FormatKubeconfig(model.Connection{Name: "k", Mode: model.ModeSSHKubectl}); err == nil {
		t.Error("want an error without a cluster")
	}
}

// What kubectl config view shows cannot be used as a kubeconfig of Theseus.
func TestHiddenSecrets(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	if _, err := svc.ReadKubeconfig("clusters: [{name: c, cluster: {certificate-authority-data: DATA+OMITTED}}]"); !errors.Is(err, errHiddenSecrets) {
		t.Errorf("omitted data: %v", err)
	}
	list, err := svc.ReadKubeconfig(strings.Replace(kubeconfig, "token: tok", "token: REDACTED", 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range list {
		if c.Context == "dev" && c.Unsupported != errHiddenSecrets.Error() {
			t.Errorf("redacted token: %+v", c)
		}
	}
	id, err := svc.Save(SaveInput{Connection: direct("dev", model.AuthToken), Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.HostKubeconfig(t.Context(), id); err == nil {
		t.Error("a direct connection has no kubeconfig on an SSH host")
	}
}

func TestHideExecEnv(t *testing.T) {
	const plain = "apiVersion: v1\nusers:\n- name: u\n  user:\n    token: REDACTED\n"
	if out, err := hideExecEnv(plain); err != nil || out != plain {
		t.Errorf("nothing to hide: %q %v", out, err)
	}
	withEnv := `clusters: [{name: c, cluster: {server: "https://a"}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
users:
- name: u
  user: {exec: {apiVersion: client.authentication.k8s.io/v1, command: aws, interactiveMode: Never, env: [{name: AWS_SECRET_ACCESS_KEY, value: s3cr3t}]}}
`
	out, err := hideExecEnv(withEnv)
	if err != nil || strings.Contains(out, "s3cr3t") || !strings.Contains(out, "AWS_SECRET_ACCESS_KEY") || !strings.Contains(out, "command: aws") {
		t.Errorf("%q %v", out, err)
	}
	// and what is shown cannot be saved as if it were complete
	core, _ := newCore(t, nil)
	list, err := NewConnectionService(core).ReadKubeconfig(out)
	if err != nil || len(list) != 1 || list[0].Unsupported != errHiddenSecrets.Error() {
		t.Errorf("%+v %v", list, err)
	}
}
