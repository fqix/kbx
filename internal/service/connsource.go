package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"sigs.k8s.io/yaml"
	goyaml "sigs.k8s.io/yaml/goyaml.v2"

	"github.com/fqix/kbx/internal/model"
)

// Formats of a connection's source text
const (
	sourceYAML = "yaml"
	sourceJSON = "json"
)

// connSource is a connection as the user edits it as text: the fields of
// model.Connection, with typed secrets in place of the secret refs. The outer
// fields shadow the embedded ones.
type connSource struct {
	model.Connection
	ID      string         `json:"id,omitempty"` // never written; kbx keeps it
	Cluster *clusterSource `json:"cluster,omitempty"`
	MCPAuth *authSource    `json:"mcp_auth,omitempty"`
}

type clusterSource struct {
	model.ClusterAccess
	Auth authSource `json:"auth"`
}

type authSource struct {
	model.AuthConfig
	Token   string `json:"token,omitempty"`
	KeyData []byte `json:"key_data,omitempty"` // PEM, like cert_data
}

// managed reports whether the text sets a field only kbx may set.
func (a *authSource) managed() bool { return a.TokenRef != "" || a.KeyRef != "" }

// FormatSource writes a connection as YAML or JSON to edit as text. What kbx
// keeps itself (ID, sync source, stored secrets) is left out.
func (s *ConnectionService) FormatSource(c model.Connection, format string) (string, error) {
	c.Synced = nil
	src := connSource{Connection: c}
	if c.Cluster != nil {
		src.Cluster = &clusterSource{ClusterAccess: *c.Cluster, Auth: withoutRefs(c.Cluster.Auth)}
	}
	if c.MCPAuth != nil {
		a := withoutRefs(*c.MCPAuth)
		src.MCPAuth = &a
	}
	switch format {
	case sourceYAML:
		out, err := yaml.Marshal(src)
		return string(out), err
	case sourceJSON:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		err := enc.Encode(src)
		return buf.String(), err
	}
	return "", fmt.Errorf("unknown format %q", format)
}

func withoutRefs(a model.AuthConfig) authSource {
	a.TokenRef, a.KeyRef = "", ""
	return authSource{AuthConfig: a}
}

// ParseSource reads a connection written as YAML or JSON. base is the saved
// connection being edited (or an empty one): its ID, sync source and stored
// secrets are kept. Fields may still be missing, as in the form; Save checks them.
func (s *ConnectionService) ParseSource(text string, base model.Connection) (SaveInput, error) {
	if strings.TrimSpace(text) == "" {
		return SaveInput{}, errors.New("the connection is empty")
	}
	var src connSource
	if err := yaml.UnmarshalStrict([]byte(text), &src); err != nil {
		return SaveInput{}, fmt.Errorf("parse connection: %w", err)
	}
	if err := singleDocument(text); err != nil {
		return SaveInput{}, fmt.Errorf("parse connection: %w", err)
	}
	if src.ID != "" || src.Synced != nil || (src.Cluster != nil && src.Cluster.Auth.managed()) || (src.MCPAuth != nil && src.MCPAuth.managed()) {
		return SaveInput{}, errors.New("id, synced, token_ref and key_ref are set by kbx; remove them")
	}
	// the form can only show values it knows
	switch src.Mode {
	case model.ModeDirect, model.ModeSSHTunnel, model.ModeSSHRemote:
	default:
		return SaveInput{}, fmt.Errorf("unknown mode %q; use direct, ssh-tunnel or ssh-remote", src.Mode)
	}
	if r := src.Remote; r != nil && r.CredSource != model.CredRemoteKubeconfig && r.CredSource != model.CredKbx {
		return SaveInput{}, fmt.Errorf("unknown remote.cred_source %q; use remote_kubeconfig or kbx", r.CredSource)
	}

	in := SaveInput{Connection: src.Connection}
	c := &in.Connection
	c.ID, c.Synced = base.ID, base.Synced
	if src.Cluster != nil {
		access := src.Cluster.ClusterAccess
		access.Auth = src.Cluster.Auth.AuthConfig
		switch access.Auth.Type {
		case model.AuthToken, model.AuthClientCert, model.AuthExec:
		default:
			return SaveInput{}, fmt.Errorf("unknown cluster.auth.type %q; use token, client_cert or exec", access.Auth.Type)
		}
		if base.Cluster != nil {
			access.Auth.TokenRef, access.Auth.KeyRef = base.Cluster.Auth.TokenRef, base.Cluster.Auth.KeyRef
		}
		c.Cluster = &access
		in.Token, in.ClientKey = src.Cluster.Auth.Token, string(src.Cluster.Auth.KeyData)
	}
	if src.MCPAuth != nil {
		auth := src.MCPAuth.AuthConfig
		if auth.Type != model.AuthToken && auth.Type != model.AuthClientCert {
			return SaveInput{}, fmt.Errorf("unknown mcp_auth.type %q; use token or client_cert", auth.Type)
		}
		if base.MCPAuth != nil {
			auth.TokenRef, auth.KeyRef = base.MCPAuth.TokenRef, base.MCPAuth.KeyRef
		}
		c.MCPAuth = &auth
		in.MCPToken, in.MCPClientKey = src.MCPAuth.Token, string(src.MCPAuth.KeyData)
	}
	return in, nil
}

// singleDocument rejects text after the first YAML document, which
// yaml.Unmarshal would silently ignore.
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
			return errors.New("more than one connection; add them one at a time")
		}
	}
}
