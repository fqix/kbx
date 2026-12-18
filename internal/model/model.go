// Package model defines the connection config types shared by kbx components.
package model

// Connection modes
const (
	ModeDirect    = "direct"
	ModeSSHRemote = "ssh-remote"
	ModeTshRemote = "tsh-remote"
)

// Auth types
const (
	AuthToken      = "token"
	AuthClientCert = "client_cert"
	AuthExec       = "exec"
)

// Where the agent gets cluster credentials in remote modes
const (
	CredRemoteKubeconfig = "remote_kubeconfig"
	CredKbx              = "kbx"
)

// SecretRef is the ID of an entry in secrets.json; empty means unset.
type SecretRef string

// Connection is a cluster connection.
type Connection struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Note             string `json:"note,omitempty"`
	Env              string `json:"env,omitempty"`
	Production       bool   `json:"production,omitempty"`
	Mode             string `json:"mode"`
	DefaultNamespace string `json:"default_namespace,omitempty"`

	Cluster *ClusterAccess `json:"cluster,omitempty"`
	MCPAuth *AuthConfig    `json:"mcp_auth,omitempty"` // optional: credentials for kbx-mcp only (e.g. a read-only ServiceAccount)
	SSH     *SSHTarget     `json:"ssh,omitempty"`
	Tsh     *TshTarget     `json:"tsh,omitempty"`
	Remote  *RemoteKube    `json:"remote,omitempty"`

	Prometheus *PrometheusConfig `json:"prometheus,omitempty"` // where the cluster's Prometheus is; nil looks for it
	Synced     *SyncSource       `json:"synced,omitempty"`     // set on connections kept in step with a kubeconfig file
}

// PrometheusConfig says where kbx queries the cluster's Prometheus, through
// the API server's service proxy.
type PrometheusConfig struct {
	Disabled   bool   `json:"disabled,omitempty"`
	Service    string `json:"service,omitempty"`     // namespace/name:port; empty looks for a well-known one
	PathPrefix string `json:"path_prefix,omitempty"` // e.g. /prometheus when it serves under a route prefix
}

// SyncSource is the kubeconfig context a synced connection comes from.
type SyncSource struct {
	Path    string `json:"path"`
	Context string `json:"context"`
	Hash    string `json:"hash"` // of the context's settings, to notice changes
}

// AppSettings are kbx's own settings.
type AppSettings struct {
	NodeShellImage string                 `json:"node_shell_image,omitempty"` // empty uses DefaultNodeShellImage
	KubeconfigSync []string               `json:"kubeconfig_sync,omitempty"`  // kubeconfig files or folders whose contexts become connections
	Plugins        map[string]PluginState `json:"plugins,omitempty"`
	UpdateCheckOff bool                   `json:"update_check_off,omitempty"` // no daily check for new versions
}

// PluginState is what the user decided about an installed plugin.
type PluginState struct {
	Enabled  bool   `json:"enabled"`
	Approved string `json:"approved"` // hash of the permissions the user approved; a plugin asking for others is off until approved again
}

// DefaultNodeShellImage runs node shells: it needs sh and nsenter.
const DefaultNodeShellImage = "docker.io/library/alpine:3.21"

// ClusterAccess is cluster access information kept by kbx.
type ClusterAccess struct {
	Server          string     `json:"server"`
	CAData          []byte     `json:"ca_data,omitempty"`
	TLSServerName   string     `json:"tls_server_name,omitempty"`
	InsecureSkipTLS bool       `json:"insecure_skip_tls,omitempty"`
	ProxyURL        string     `json:"proxy_url,omitempty"`
	UseEnvProxy     bool       `json:"use_env_proxy,omitempty"`
	Auth            AuthConfig `json:"auth"`
}

// AuthConfig is how to authenticate to a cluster.
type AuthConfig struct {
	Type     string      `json:"type"`
	TokenRef SecretRef   `json:"token_ref,omitempty"`
	CertData []byte      `json:"cert_data,omitempty"`
	KeyRef   SecretRef   `json:"key_ref,omitempty"`
	Exec     *ExecConfig `json:"exec,omitempty"`
}

// ExecConfig mirrors a kubeconfig exec credential plugin.
type ExecConfig struct {
	Command         string   `json:"command"`
	Args            []string `json:"args,omitempty"`
	Env             []EnvVar `json:"env,omitempty"`
	APIVersion      string   `json:"api_version"`
	InteractiveMode string   `json:"interactive_mode,omitempty"`
}

// EnvVar is an environment variable for an exec plugin.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// SSHTarget is the remote host for ssh-remote mode.
type SSHTarget struct {
	Host      string   `json:"host"`
	Port      int      `json:"port,omitempty"`
	ExtraArgs []string `json:"extra_args,omitempty"`
}

// TshTarget is the Teleport node for tsh-remote mode.
type TshTarget struct {
	Node    string `json:"node"`
	Login   string `json:"login,omitempty"`
	Proxy   string `json:"proxy,omitempty"`
	Cluster string `json:"cluster,omitempty"`
}

// RemoteKube describes the credentials the remote agent uses to reach the cluster.
type RemoteKube struct {
	CredSource     string `json:"cred_source"`
	Context        string `json:"context,omitempty"`
	KubeconfigPath string `json:"kubeconfig_path,omitempty"`
}

// IsRemote reports whether the connection goes through a remote agent.
func (c *Connection) IsRemote() bool {
	return c.Mode == ModeSSHRemote || c.Mode == ModeTshRemote
}

// MCP permission modes
const (
	MCPReadOnly  = "read_only"
	MCPReadWrite = "read_write"
)

// MCPPolicy holds kbx-mcp permissions. The zero value is the strictest: read-only, no connections exposed.
type MCPPolicy struct {
	Mode               string                `json:"mode,omitempty"`                // empty means read_only
	AllowedConnections []string              `json:"allowed_connections,omitempty"` // empty: none exposed
	AllowedTools       []string              `json:"allowed_tools"`                 // nil (null): the default read-only tools; [] disables all
	Connections        map[string]ConnPolicy `json:"connections,omitempty"`         // keyed by connection ID
}

// ConnPolicy holds the MCP limits for one connection.
type ConnPolicy struct {
	ReadOnly         bool     `json:"read_only,omitempty"`
	Namespaces       []string `json:"namespaces,omitempty"`         // empty: all
	DeniedResources  []string `json:"denied_resources,omitempty"`   // e.g. secrets, widgets.example.com
	ClusterScoped    []string `json:"cluster_scoped,omitempty"`     // cluster-scoped resources readable when namespaces are limited; nil: default list
	ShowSecretValues bool     `json:"show_secret_values,omitempty"` // default false: Secrets show only name, type and keys
}
