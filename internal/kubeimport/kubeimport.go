// Package kubeimport parses a kubeconfig into connections to import; the file itself is only read.
package kubeimport

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// Candidate is the connection to import for one kubeconfig context.
type Candidate struct {
	ContextName string
	Original    string           // the context's name in the file; ContextName adds a number if it was used before
	Current     bool             // the current-context of its kubeconfig
	Connection  model.Connection // Mode=direct; secret refs are created by Save
	Token       []byte           // token to be stored encrypted
	Key         []byte           // client key to be stored encrypted
	Warnings    []string
	Unsupported string // non-empty: why the context cannot be imported
}

// ParseFile reads and parses a kubeconfig file; relative paths resolve against its directory.
func ParseFile(path string) ([]Candidate, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read kubeconfig: %w", err)
	}
	return Parse(data, filepath.Dir(path))
}

// documentStart matches the marker between YAML documents; what follows it on the line belongs to the document.
var documentStart = regexp.MustCompile(`(?m)^---(?:[ \t]|\r?$)`)

// Parse parses kubeconfig data, which may hold several kubeconfigs as YAML
// documents; baseDir resolves relative file references. Documents do not share
// clusters or users, and a context name used before gets a number.
func Parse(data []byte, baseDir string) ([]Candidate, error) {
	var out []Candidate
	taken := map[string]bool{}
	n := 0
	for _, doc := range documentStart.Split(string(data), -1) {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		n++
		cands, err := parseDocument([]byte(doc), baseDir)
		if err != nil {
			if n > 1 {
				return nil, fmt.Errorf("parse kubeconfig, document %d: %w", n, err)
			}
			return nil, fmt.Errorf("parse kubeconfig: %w", err)
		}
		for _, c := range cands {
			c.Original = c.ContextName
			for i := 2; taken[c.ContextName]; i++ {
				c.ContextName = fmt.Sprintf("%s (%d)", c.Original, i)
			}
			taken[c.ContextName] = true
			if c.Unsupported == "" {
				c.Connection.Name = c.ContextName
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func parseDocument(data []byte, baseDir string) ([]Candidate, error) {
	cfg, err := clientcmd.Load(data)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(cfg.Contexts))
	for name := range cfg.Contexts {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]Candidate, 0, len(names))
	for _, name := range names {
		c := parseContext(cfg, name, baseDir)
		c.Current = name == cfg.CurrentContext
		out = append(out, c)
	}
	return out, nil
}

func parseContext(cfg *clientcmdapi.Config, name, baseDir string) Candidate {
	c := Candidate{ContextName: name}
	ctx := cfg.Contexts[name]
	cluster, ok := cfg.Clusters[ctx.Cluster]
	if !ok {
		c.Unsupported = fmt.Sprintf("cluster %q not found", ctx.Cluster)
		return c
	}
	auth, ok := cfg.AuthInfos[ctx.AuthInfo]
	if !ok {
		c.Unsupported = fmt.Sprintf("user %q not found", ctx.AuthInfo)
		return c
	}

	access := &model.ClusterAccess{
		Server:          cluster.Server,
		TLSServerName:   cluster.TLSServerName,
		InsecureSkipTLS: cluster.InsecureSkipTLSVerify,
		ProxyURL:        cluster.ProxyURL,
	}
	var err error
	if access.CAData, err = dataOrFile(cluster.CertificateAuthorityData, cluster.CertificateAuthority, baseDir); err != nil {
		c.Unsupported = "read CA: " + err.Error()
		return c
	}
	if access.InsecureSkipTLS {
		c.Warnings = append(c.Warnings, "TLS certificate verification is disabled (insecure-skip-tls-verify)")
	}

	switch {
	case auth.AuthProvider != nil:
		c.Unsupported = fmt.Sprintf("auth-provider %q is not supported; use an exec plugin (e.g. kubelogin)", auth.AuthProvider.Name)
		return c
	case auth.Username != "" || auth.Password != "":
		c.Unsupported = "username/password auth is not supported"
		return c
	case auth.Exec != nil:
		e := auth.Exec
		ec := &model.ExecConfig{Command: e.Command, Args: e.Args, APIVersion: e.APIVersion, InteractiveMode: string(e.InteractiveMode)}
		for _, v := range e.Env {
			ec.Env = append(ec.Env, model.EnvVar{Name: v.Name, Value: v.Value})
		}
		if e.ProvideClusterInfo {
			c.Warnings = append(c.Warnings, "exec plugin asks for provideClusterInfo, which Theseus does not pass yet")
		}
		access.Auth = model.AuthConfig{Type: model.AuthExec, Exec: ec}
	case len(auth.ClientCertificateData) > 0 || auth.ClientCertificate != "":
		cert, err := dataOrFile(auth.ClientCertificateData, auth.ClientCertificate, baseDir)
		if err != nil {
			c.Unsupported = "read client certificate: " + err.Error()
			return c
		}
		key, err := dataOrFile(auth.ClientKeyData, auth.ClientKey, baseDir)
		if err != nil || len(key) == 0 {
			c.Unsupported = "failed to read client key"
			return c
		}
		access.Auth = model.AuthConfig{Type: model.AuthClientCert, CertData: cert}
		c.Key = key
		if auth.Token != "" || auth.TokenFile != "" {
			c.Warnings = append(c.Warnings, "both a token and a client certificate are set; only the client certificate is imported")
		}
	case auth.Token != "" || auth.TokenFile != "":
		tok := []byte(auth.Token)
		if len(tok) == 0 {
			if tok, err = os.ReadFile(resolve(auth.TokenFile, baseDir)); err != nil {
				c.Unsupported = "read tokenFile: " + err.Error()
				return c
			}
			c.Warnings = append(c.Warnings, "tokenFile is read once at import; later changes to the file are not picked up")
		}
		access.Auth = model.AuthConfig{Type: model.AuthToken}
		c.Token = tok
	default:
		c.Unsupported = "no usable credentials"
		return c
	}

	c.Connection = model.Connection{
		Name:             name,
		Mode:             model.ModeDirect,
		DefaultNamespace: ctx.Namespace,
		Cluster:          access,
	}
	return c
}

// Save stores the candidate's secrets and returns the connection with secret refs and a new ID; it does not touch the config file.
func (c *Candidate) Save(st *store.Store) (model.Connection, error) {
	if c.Unsupported != "" {
		return model.Connection{}, fmt.Errorf("context %s cannot be imported: %s", c.ContextName, c.Unsupported)
	}
	conn := c.Connection
	access := *conn.Cluster
	if len(c.Token) > 0 {
		access.Auth.TokenRef = store.NewSecretRef()
		if err := st.PutSecret(access.Auth.TokenRef, c.Token); err != nil {
			return model.Connection{}, err
		}
	}
	if len(c.Key) > 0 {
		access.Auth.KeyRef = store.NewSecretRef()
		if err := st.PutSecret(access.Auth.KeyRef, c.Key); err != nil {
			return model.Connection{}, err
		}
	}
	conn.Cluster = &access
	conn.ID = string(store.NewSecretRef())
	return conn, nil
}

func dataOrFile(data []byte, file, baseDir string) ([]byte, error) {
	if len(data) > 0 || file == "" {
		return data, nil
	}
	return os.ReadFile(resolve(file, baseDir))
}

func resolve(p, baseDir string) string {
	if filepath.IsAbs(p) || baseDir == "" {
		return p
	}
	return filepath.Join(baseDir, p)
}
