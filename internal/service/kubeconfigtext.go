package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/yaml"
	goyaml "sigs.k8s.io/yaml/goyaml.v2"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/model"
)

// storedSecret stands in a kubeconfig shown to the user for a token or key that
// Theseus keeps: left as it is, the stored one stays.
const storedSecret = "<stored>"

// keys in a kubeconfig are base64, so there storedSecret is written as this
// marker, which is valid as both a token and a key
const storedKey = "kept by Theseus"

var storedMarker = base64.StdEncoding.EncodeToString([]byte(storedKey))

// FormatKubeconfig writes a connection's cluster and credentials as a
// kubeconfig to edit. The default namespace is left out: it is a field of its own.
func (s *ConnectionService) FormatKubeconfig(c model.Connection) (string, error) {
	if c.Cluster == nil {
		return "", errors.New("the connection has no cluster")
	}
	a := c.Cluster.Auth
	user := &clientcmdapi.AuthInfo{}
	switch a.Type {
	case model.AuthToken:
		if a.TokenRef != "" {
			user.Token = storedMarker
		}
	case model.AuthClientCert:
		user.ClientCertificateData = a.CertData
		if a.KeyRef != "" {
			user.ClientKeyData = []byte(storedKey)
		}
	case model.AuthExec:
		if e := a.Exec; e != nil {
			user.Exec = &clientcmdapi.ExecConfig{Command: e.Command, Args: e.Args, APIVersion: e.APIVersion, InteractiveMode: clientcmdapi.ExecInteractiveMode(e.InteractiveMode)}
			for _, v := range e.Env {
				user.Exec.Env = append(user.Exec.Env, clientcmdapi.ExecEnvVar{Name: v.Name, Value: v.Value})
			}
		}
	}
	cfg := clientcmdapi.NewConfig()
	cfg.Clusters[c.Name] = &clientcmdapi.Cluster{
		Server:                   c.Cluster.Server,
		CertificateAuthorityData: c.Cluster.CAData,
		TLSServerName:            c.Cluster.TLSServerName,
		InsecureSkipTLSVerify:    c.Cluster.InsecureSkipTLS,
		ProxyURL:                 c.Cluster.ProxyURL,
	}
	cfg.AuthInfos[c.Name] = user
	cfg.Contexts[c.Name] = &clientcmdapi.Context{Cluster: c.Name, AuthInfo: c.Name}
	cfg.CurrentContext = c.Name
	out, err := clientcmd.Write(*cfg)
	if err != nil {
		return "", err
	}
	return strings.ReplaceAll(string(out), storedMarker, storedSecret), nil
}

// ConvertKubeconfig rewrites a kubeconfig as YAML or JSON.
func (s *ConnectionService) ConvertKubeconfig(text, format string) (string, error) {
	if err := singleDocument(text); err != nil {
		return "", err
	}
	data, err := yaml.YAMLToJSON([]byte(text))
	if err != nil {
		return "", err
	}
	switch format {
	case "yaml":
		out, err := yaml.JSONToYAML(data)
		return string(out), err
	case "json":
		var v any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return "", err
		}
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false) // storedSecret
		enc.SetIndent("", "  ")
		err := enc.Encode(v)
		return buf.String(), err
	}
	return "", fmt.Errorf("unknown format %q", format)
}

// errHiddenSecrets is about a kubeconfig as kubectl config view shows it.
var errHiddenSecrets = errors.New("the credentials in this kubeconfig are hidden (REDACTED, DATA+OMITTED); paste one with the real ones, as from kubectl config view --raw")

// in place of a certificate or key, and of a token or an environment variable
const (
	hiddenData  = "DATA+OMITTED"
	hiddenToken = "REDACTED"
)

// HostKubeconfig shows the kubeconfig on the SSH host that a saved ssh-kubectl
// connection uses. kubectl hides the credentials, which stay on the host.
func (s *ConnectionService) HostKubeconfig(ctx context.Context, id string) (string, error) {
	cfg, err := s.core.load()
	if err != nil {
		return "", err
	}
	f := cluster.NewFactory(cfg, cluster.Options{Secrets: s.core.secretGetter(), Interactive: true, LauncherEnv: s.core.opts.LauncherEnv})
	defer f.Close()
	cl, err := f.Get(id)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := cl.Warm(ctx); err != nil {
		return "", err
	}
	text, err := cl.HostKubeconfig(ctx)
	if err != nil {
		return "", err
	}
	return hideExecEnv(text)
}

// hideExecEnv hides the values of the environment variables of exec plugins,
// which may be credentials but which kubectl config view shows.
func hideExecEnv(text string) (string, error) {
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(text), &cfg); err != nil {
		return "", fmt.Errorf("read the kubeconfig on the SSH host: %w", err)
	}
	hidden := false
	users, _ := cfg["users"].([]any)
	for _, u := range users {
		env, _, _ := unstructured.NestedSlice(asMap(u), "user", "exec", "env")
		for _, e := range env {
			if v := asMap(e); v["value"] != nil {
				v["value"], hidden = hiddenToken, true
			}
		}
		if len(env) > 0 {
			if err := unstructured.SetNestedSlice(asMap(u), env, "user", "exec", "env"); err != nil {
				return "", err
			}
		}
	}
	if !hidden {
		return text, nil
	}
	out, err := yaml.Marshal(cfg)
	return string(out), err
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// singleDocument rejects text with several YAML documents, of which the
// conversion would silently drop all but the first.
func singleDocument(text string) error {
	dec := goyaml.NewDecoder(strings.NewReader(text))
	for n := 0; ; {
		var doc any
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		if doc != nil {
			n++
		}
		if n > 1 {
			return errors.New("several kubeconfigs in one text can only be shown as they are")
		}
	}
}
