// Package policy decides whether theseus-mcp requests are allowed (design doc §9).
package policy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/fqix/theseus/internal/model"
)

// DefaultTools are the tools exposed when no allowlist is set (all read-only).
var DefaultTools = []string{
	"theseus_list_connections", "theseus_api_resources", "theseus_get", "theseus_describe",
	"theseus_events", "theseus_logs", "theseus_top", "theseus_explain", "theseus_helm_releases", "theseus_metrics",
	"theseus_rollout_history", "theseus_gpus", "theseus_diagnose", "theseus_health", "theseus_query", "theseus_metric_names",
	"theseus_alerts", "theseus_node_stats",
}

// OptionalTools only read, but more than an agent needs as a rule: the logs of
// nodes can hold anything. They are not enabled by default.
var OptionalTools = []string{"theseus_node_logs"}

// WriteTools change the cluster. They are never enabled by default, and work
// only on connections that are not read-only (see ConnectionReadOnly).
var WriteTools = []string{
	"theseus_apply", "theseus_scale", "theseus_rollout_restart", "theseus_rollout_undo", "theseus_delete",
	"theseus_exec", "theseus_run", "theseus_helm_install", "theseus_helm_uninstall",
}

// Platform is a group of tools for one platform that runs on Kubernetes. The
// tools come from kubernetes-mcp-server (package kmcp). None is enabled by default.
type Platform struct {
	Name  string   `json:"name"`
	Read  []string `json:"read"`
	Write []string `json:"write"`
}

// Platforms are the groups the user can enable.
var Platforms = []Platform{
	{Name: "tekton", Read: []string{"theseus_tekton_pipelinerun_logs", "theseus_tekton_pipelinerun_diagnose", "theseus_tekton_taskrun_logs"},
		Write: []string{"theseus_tekton_pipeline_start", "theseus_tekton_pipelinerun_lifecycle", "theseus_tekton_task_start", "theseus_tekton_taskrun_restart"}},
	{Name: "kubevirt", Read: []string{"theseus_vm_console_screenshot", "theseus_vm_guest_info", "theseus_vm_troubleshoot"},
		Write: []string{"theseus_vm_clone", "theseus_vm_create", "theseus_vm_create_from_template", "theseus_vm_lifecycle"}},
	{Name: "kiali", Read: []string{"theseus_kiali_get_mesh_traffic_graph", "theseus_kiali_get_mesh_status", "theseus_kiali_manage_istio_config_read", "theseus_kiali_list_mesh_clusters",
		"theseus_kiali_get_resource_details", "theseus_kiali_list_traces", "theseus_kiali_get_trace_details", "theseus_kiali_get_pod_performance", "theseus_kiali_get_logs", "theseus_kiali_get_metrics"},
		Write: []string{"theseus_kiali_manage_istio_config"}},
	{Name: "loki", Read: []string{"theseus_loki_list_instances", "theseus_loki_label_names", "theseus_loki_label_values", "theseus_loki_query_range"}},
	{Name: "tempo", Read: []string{"theseus_tempo_list_instances", "theseus_tempo_get_trace_by_id", "theseus_tempo_search_traces", "theseus_tempo_search_tags", "theseus_tempo_search_tag_values"}},
}

// AllTools are all tools theseus-mcp knows.
var AllTools = func() []string {
	all := slices.Concat(DefaultTools, OptionalTools, WriteTools)
	for _, p := range Platforms {
		all = slices.Concat(all, p.Read, p.Write)
	}
	return all
}()

// IsWrite reports whether a tool changes the cluster.
func IsWrite(tool string) bool {
	return slices.Contains(WriteTools, tool) || slices.ContainsFunc(Platforms, func(p Platform) bool { return slices.Contains(p.Write, tool) })
}

// DefaultClusterScoped are the cluster-scoped resources readable by default when namespaces are limited.
var DefaultClusterScoped = []string{"namespaces", "nodes", "storageclasses", "ingressclasses", "customresourcedefinitions"}

// Error codes
const (
	CodeDenied   = "THESEUS_POLICY_DENIED"
	CodeReadOnly = "THESEUS_READ_ONLY"
)

// Error is returned when the policy denies a request.
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("Error [%s]: %s", e.Code, e.Msg) }

func denied(format string, args ...any) error {
	return &Error{Code: CodeDenied, Msg: fmt.Sprintf(format, args...)}
}

// Resource is the resource type a request targets.
type Resource struct {
	Resource   string // plural name, e.g. pods
	Group      string // empty for the core group
	Namespaced bool
}

func (r Resource) matches(names []string) bool {
	full := r.Resource
	if r.Group != "" {
		full += "." + r.Group
	}
	return slices.Contains(names, r.Resource) || slices.Contains(names, full)
}

// Client names who a policy applies to, for the messages it produces.
type Client struct {
	Name     string // e.g. MCP
	Settings string // the Theseus settings page that changes the policy
}

// MCPClient is theseus-mcp's Client.
var MCPClient = Client{Name: "MCP", Settings: "Settings > MCP access"}

// Policy wraps an MCP permission config.
type Policy struct {
	p      model.MCPPolicy
	client Client
}

// New creates a Policy for theseus-mcp.
func New(p model.MCPPolicy) *Policy { return NewFor(p, MCPClient) }

// NewFor creates a Policy for another client of the same tools.
func NewFor(p model.MCPPolicy, c Client) *Policy { return &Policy{p: p, client: c} }

// Client returns who the policy applies to.
func (p *Policy) Client() Client { return p.client }

// ReadOnly reports global read-only mode (the default).
func (p *Policy) ReadOnly() bool { return p.p.Mode != model.MCPReadWrite }

// ConnectionReadOnly reports whether MCP access to the connection must be read-only: global read-only, a connection set to read-only, or one that always is (production, ssh-kubectl mode).
func (p *Policy) ConnectionReadOnly(c *model.Connection) bool {
	return p.ReadOnly() || p.conn(c.ID).ReadOnly || c.ReadOnly()
}

// Tools returns the names of the exposed tools.
func (p *Policy) Tools() []string {
	if p.p.AllowedTools == nil {
		return DefaultTools
	}
	return p.p.AllowedTools
}

// CheckTool checks that the tool is allowlisted.
func (p *Policy) CheckTool(name string) error {
	if !slices.Contains(p.Tools(), name) {
		return denied("tool %s is not enabled", name)
	}
	return nil
}

// ConnectionAllowed reports whether the connection is exposed to MCP.
func (p *Policy) ConnectionAllowed(id string) bool {
	return slices.Contains(p.p.AllowedConnections, id)
}

// CheckConnection checks that the connection is exposed to MCP.
func (p *Policy) CheckConnection(c *model.Connection) error {
	if !p.ConnectionAllowed(c.ID) {
		return denied("connection %s is not exposed to %s; enable it in Theseus under %s", c.Name, p.client.Name, p.client.Settings)
	}
	return nil
}

// CheckResource checks a read of a resource type in a namespace (empty namespace means all namespaces).
func (p *Policy) CheckResource(c *model.Connection, r Resource, namespace string) error {
	cp := p.conn(c.ID)
	if r.matches(cp.DeniedResources) {
		return denied("connection %s may not access resource %s", c.Name, r.Resource)
	}
	if len(cp.Namespaces) == 0 {
		return nil
	}
	if !r.Namespaced {
		allowed := cp.ClusterScoped
		if allowed == nil {
			allowed = DefaultClusterScoped
		}
		if !r.matches(allowed) {
			return denied("connection %s is limited to namespaces; cluster-scoped resource %s is not allowed", c.Name, r.Resource)
		}
		return nil
	}
	if namespace == "" {
		return denied("connection %s is limited to namespaces; specify one of: %s", c.Name, strings.Join(cp.Namespaces, ", "))
	}
	if !slices.Contains(cp.Namespaces, namespace) {
		return denied("connection %s may not access namespace %s; allowed: %s", c.Name, namespace, strings.Join(cp.Namespaces, ", "))
	}
	return nil
}

// CheckWrite checks a write to a resource type in a namespace: the connection
// must not be read-only, a connection limited to namespaces may not write
// cluster-scoped resources, and the read limits apply too.
func (p *Policy) CheckWrite(c *model.Connection, r Resource, namespace string) error {
	if p.ConnectionReadOnly(c) {
		why := "MCP access is read-only (Settings > MCP access > mode)"
		switch {
		case c.Production:
			why = "it is marked production, which is always read-only"
		case c.ReadOnly():
			why = "it runs kubectl get on an SSH host, which is always read-only"
		case p.conn(c.ID).ReadOnly:
			why = "it is set to read-only under Settings > MCP access"
		}
		return &Error{Code: CodeReadOnly, Msg: fmt.Sprintf("connection %s does not allow writes: %s", c.Name, why)}
	}
	if !r.Namespaced && len(p.conn(c.ID).Namespaces) > 0 {
		return denied("connection %s is limited to namespaces; writing cluster-scoped resource %s is not allowed", c.Name, r.Resource)
	}
	return p.CheckResource(c, r, namespace)
}

// Limited reports whether a connection may only access some namespaces or resources.
func (p *Policy) Limited(c *model.Connection) bool {
	cp := p.conn(c.ID)
	return len(cp.Namespaces) > 0 || len(cp.DeniedResources) > 0
}

// ShowSecretValues reports whether Secret values may be returned (default no).
func (p *Policy) ShowSecretValues(c *model.Connection) bool { return p.conn(c.ID).ShowSecretValues }

func (p *Policy) conn(id string) model.ConnPolicy { return p.p.Connections[id] }
