// Package model defines the connection config types shared by Theseus components.
package model

import "slices"

// Connection modes
const (
	ModeDirect    = "direct"
	ModeSSHTunnel = "ssh-tunnel" // like direct, through port forwarding of an SSH host
	// ModeSSHKubectl runs kubectl get on an SSH host, with the connection's
	// cluster if it has one, else with the host's kubeconfig. It can only read.
	ModeSSHKubectl = "ssh-kubectl"
)

// Auth types
const (
	AuthToken      = "token"
	AuthClientCert = "client_cert"
	AuthExec       = "exec"
)

// SecretRef is the ID of an entry in secrets.json; empty means unset.
type SecretRef string

// Connection is a cluster connection.
type Connection struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Alias            string `json:"alias,omitempty"` // what the GUI shows instead of the name; MCP clients use the name
	Note             string `json:"note,omitempty"`
	Env              string `json:"env,omitempty"`
	Production       bool   `json:"production,omitempty"`
	Mode             string `json:"mode"`
	DefaultNamespace string `json:"default_namespace,omitempty"`

	Cluster *ClusterAccess `json:"cluster,omitempty"`
	SSH     *SSHTarget     `json:"ssh,omitempty"`
	Kubectl *KubectlTarget `json:"kubectl,omitempty"` // in ssh-kubectl mode without a Cluster: the host's kubeconfig

	// Shell commands of the user, run on this computer: before Theseus first uses the
	// connection (e.g. to log in; again when a login seems to have expired), and
	// after the user disconnects it in the GUI.
	ConnectCommand    string `json:"connect_command,omitempty"`
	DisconnectCommand string `json:"disconnect_command,omitempty"`

	Synced *SyncSource `json:"synced,omitempty"` // set on connections kept in step with a kubeconfig file
}

// ReadOnly reports whether Theseus may only read through the connection, whatever
// the MCP and chat permissions say.
func (c *Connection) ReadOnly() bool { return c.Production || c.Mode == ModeSSHKubectl }

// EnvironmentSettings are what the user set on an environment, a group of connections.
type EnvironmentSettings struct {
	Color      string `json:"color,omitempty"`      // a name the GUI knows; empty for its default
	Production bool   `json:"production,omitempty"` // every connection in it is a production connection
}

// SyncSource is the kubeconfig context a synced connection comes from.
type SyncSource struct {
	Path    string `json:"path"`
	Context string `json:"context"`
	Hash    string `json:"hash"` // of the context's settings, to notice changes
	// the context's namespace at the last sync: the connection's default
	// namespace follows the file's only when this changes, so one the user
	// chose stays. Nil for connections synced before it was recorded.
	Namespace *string `json:"namespace,omitempty"`
}

// SavedForward is a port forward the user keeps, to start again later.
type SavedForward struct {
	ID        string `json:"id"`
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"` // Service, Deployment, StatefulSet, DaemonSet or Pod
	Name      string `json:"name"`
	Port      int    `json:"port"`                 // the Service's port, or the pod's container port
	LocalPort int    `json:"local_port"`           // fixed, so its address stays the same
	AutoStart bool   `json:"auto_start,omitempty"` // started when the connection is first used
}

// DevNetwork is how a connection's cluster network was last connected to this
// computer. It is not part of the Connection, whose clients would be made anew
// with every change.
type DevNetwork struct {
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"` // whose Services are known by their bare names
	// PublicNamespaces are namespaces with the name of a public domain, such
	// as dev, that are known all the same. Users who may not list the
	// namespaces name others that they use here as well.
	PublicNamespaces []string `json:"public_namespaces,omitempty"`
	// Networks are the cluster's own pod and Service networks to take over.
	// If there are none, Theseus finds them, unless ManualNetworks is set.
	Networks       []string `json:"networks,omitempty"`
	ManualNetworks bool     `json:"manual_networks,omitempty"`
	CIDR           string   `json:"cidr,omitempty"` // of the virtual addresses, if not the default
}

// AppSettings are Theseus's own settings.
type AppSettings struct {
	NodeShellImages []string               `json:"node_shell_images,omitempty"` // to choose from for node shells and debug containers, the default first; none uses DefaultNodeShellImages
	NodeShellImage  string                 `json:"node_shell_image,omitempty"`  // the one image of older versions: read, no longer written
	KubeconfigSync  []string               `json:"kubeconfig_sync,omitempty"`   // kubeconfig files or folders whose contexts become connections
	Plugins         map[string]PluginState `json:"plugins,omitempty"`
	UpdateCheckOff  bool                   `json:"update_check_off,omitempty"` // no daily check for new versions
	RelayImage      string                 `json:"relay_image,omitempty"`      // of theseus-relay, if not the one that belongs to this version
}

// PluginState is what the user decided about an installed plugin.
type PluginState struct {
	Enabled  bool   `json:"enabled"`
	Approved string `json:"approved"` // hash of the permissions the user approved; a plugin asking for others is off until approved again
}

// DefaultNodeShellImage runs node shells: it needs sh and nsenter.
const DefaultNodeShellImage = "docker.io/library/alpine:latest"

// DefaultNodeShellImages are offered until the settings list others: alpine,
// ubuntu and netshoot (network tools, for debug containers) from Docker Hub,
// and their copies in the Aliyun registry, which networks in China reach more
// easily (.github/workflows/sync-images.yml copies them every week).
var DefaultNodeShellImages = []string{
	DefaultNodeShellImage,
	"docker.io/library/ubuntu:latest",
	"docker.io/nicolaka/netshoot:latest",
	"registry.cn-beijing.aliyuncs.com/gh-mirror/alpine:latest",
	"registry.cn-beijing.aliyuncs.com/gh-mirror/ubuntu:latest",
	"registry.cn-beijing.aliyuncs.com/gh-mirror/netshoot:latest",
}

// RelayRepository has the images of theseus-relay, with the versions of
// Theseus as tags. RelayMirror is its copy in the Aliyun registry, for clusters
// that cannot reach ghcr.io (sync-images.yml copies every tag).
const (
	RelayRepository = "ghcr.io/fqix/theseus-relay"
	RelayMirror     = "registry.cn-beijing.aliyuncs.com/gh-mirror/theseus-relay"
)

// ShellImages returns the images node shells can run, the default first.
func (a AppSettings) ShellImages() []string {
	switch {
	case len(a.NodeShellImages) > 0:
		return a.NodeShellImages
	case a.NodeShellImage != "":
		return []string{a.NodeShellImage}
	}
	return slices.Clone(DefaultNodeShellImages)
}

// ClusterAccess is cluster access information kept by Theseus.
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

// KubectlTarget says which cluster of the SSH host's kubeconfig to use.
type KubectlTarget struct {
	Context    string `json:"context"`
	Kubeconfig string `json:"kubeconfig,omitempty"` // a path on the host, ~/ allowed; empty uses kubectl's default
}

// SSHTarget is the remote host for the ssh modes.
type SSHTarget struct {
	Host         string   `json:"host"`
	Port         int      `json:"port,omitempty"`
	ProxyCommand string   `json:"proxy_command,omitempty"` // connects ssh to the host, like in ssh_config; empty uses the ssh config
	ExtraArgs    []string `json:"extra_args,omitempty"`
}

// Kinds of model service the AI chat can use, besides the agent CLIs (see chat.Agents)
const (
	ChatAnthropic = "anthropic"
	ChatOpenAI    = "openai" // any OpenAI-compatible chat completions API, e.g. vLLM
)

// ChatSettings configure the AI chat: what answers and what it may do. The zero
// value exposes no connection.
type ChatSettings struct {
	Configs []ChatConfig `json:"configs,omitempty"`
	Active  string       `json:"active,omitempty"` // ID of the config that answers

	AllowedConnections []string              `json:"allowed_connections,omitempty"` // empty: none exposed
	Connections        map[string]ConnPolicy `json:"connections,omitempty"`         // keyed by connection ID; ReadOnly is not used, see WritableConnections
	// WritableConnections may be changed in execute mode, each change confirmed
	// by the user. Production connections never are. Empty: none.
	WritableConnections []string `json:"writable_connections,omitempty"`

	SystemPrompt string         `json:"system_prompt,omitempty"` // empty means the built-in one
	Templates    []ChatTemplate `json:"templates,omitempty"`
	MaxSteps     int            `json:"max_steps,omitempty"`    // model calls for one message; 0 means the default
	MaxRetries   *int           `json:"max_retries,omitempty"`  // of API requests that failed for a passing reason; nil means the default
	RestoreLast  bool           `json:"restore_last,omitempty"` // open the latest chat when Theseus starts
	SkillsDir    string         `json:"skills_dir,omitempty"`   // another folder of skills, besides ~/.agents/skills
	SkillsAuto   bool           `json:"skills_auto,omitempty"`  // offer all skills, not only the ones picked in a chat
}

// ChatConfig is a model service with its options, or the options of an agent
// CLI (whose ID is its kind).
type ChatConfig struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`             // ChatAnthropic, ChatOpenAI or the ID of an agent CLI
	Model  string `json:"model,omitempty"`  // empty means the default
	Effort string `json:"effort,omitempty"` // reasoning effort; empty means the default

	// of an API
	BaseURL       string    `json:"base_url,omitempty"` // empty means the service's public API
	KeyRef        SecretRef `json:"key_ref,omitempty"`
	HeadersRef    SecretRef `json:"headers_ref,omitempty"` // a JSON object: header values may be secret
	ProxyURL      string    `json:"proxy_url,omitempty"`   // empty means the system's proxy variables
	SkipTLSVerify bool      `json:"skip_tls_verify,omitempty"`
	Window        int       `json:"window,omitempty"`     // context window in tokens; 0: found out
	MaxOutput     int       `json:"max_output,omitempty"` // tokens; 0 means the default

	// of an agent CLI
	Path   string    `json:"path,omitempty"`    // empty: looked for
	EnvRef SecretRef `json:"env_ref,omitempty"` // a JSON object: values may be secret
}

// ChatTemplate is a set of rules the user can add to a chat.
type ChatTemplate struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Policy returns the chat's permissions in the form the MCP tools enforce.
// Without write it is read-only; with it, only WritableConnections are not.
func (c *ChatSettings) Policy(write bool) MCPPolicy {
	p := MCPPolicy{Mode: MCPReadOnly, AllowedConnections: c.AllowedConnections, Connections: map[string]ConnPolicy{}}
	if write {
		p.Mode = MCPReadWrite
	}
	for _, id := range c.AllowedConnections {
		cp := c.Connections[id]
		cp.ReadOnly = !slices.Contains(c.WritableConnections, id)
		p.Connections[id] = cp
	}
	return p
}

// MCP permission modes
const (
	MCPReadOnly  = "read_only"
	MCPReadWrite = "read_write"
)

// MCPPolicy holds theseus-mcp permissions. The zero value is the strictest: read-only, no connections exposed.
type MCPPolicy struct {
	Mode               string                `json:"mode,omitempty"`                // empty means read_only
	AllowedConnections []string              `json:"allowed_connections,omitempty"` // empty: none exposed
	AllowedTools       []string              `json:"allowed_tools"`                 // nil (null): the default read-only tools; [] disables all
	Connections        map[string]ConnPolicy `json:"connections,omitempty"`         // keyed by connection ID
	SkipConfirm        bool                  `json:"skip_confirm,omitempty"`        // make changes without the user confirming each in the MCP client
}

// ConnPolicy holds the MCP limits for one connection.
type ConnPolicy struct {
	ReadOnly         bool     `json:"read_only,omitempty"`
	Namespaces       []string `json:"namespaces,omitempty"`         // empty: all
	DeniedResources  []string `json:"denied_resources,omitempty"`   // e.g. secrets, widgets.example.com
	ClusterScoped    []string `json:"cluster_scoped,omitempty"`     // cluster-scoped resources readable when namespaces are limited; nil: default list
	ShowSecretValues bool     `json:"show_secret_values,omitempty"` // default false: Secrets show only name, type and keys
}
