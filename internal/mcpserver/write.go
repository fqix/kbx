package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/sanitize"
)

const fieldManager = "theseus-mcp"

func registerWriteTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	tool := func(name, title, desc string, destructive, idempotent bool) *mcp.Tool {
		return &mcp.Tool{Name: name, Title: title, Description: desc, Annotations: &mcp.ToolAnnotations{
			DestructiveHint: &destructive, IdempotentHint: idempotent,
		}}
	}
	const rules = " Works only on connections that are not read-only (READ-ONLY = no in theseus_list_connections) and within their namespace limits. " +
		"Set dry_run to preview: the server validates the change and nothing is stored. The user may be asked to confirm the change."
	if enabled["theseus_apply"] {
		addWriteTool(srv, s, tool("theseus_apply", "Apply manifests",
			"Create or update objects from a YAML or JSON manifest (several documents allowed) with server-side apply, like `kubectl apply --server-side`. "+
				"Returns what changed per object with a diff (Secret values masked). Objects without a namespace go to `namespace` or the connection's default."+rules,
			true, true), func(in *applyInput) *bool { return &in.DryRun }, s.apply)
	}
	if enabled["theseus_scale"] {
		addWriteTool(srv, s, tool("theseus_scale", "Scale",
			"Set the replicas of a Deployment, StatefulSet, ReplicaSet or any resource with a scale subresource."+rules,
			false, true), func(in *scaleInput) *bool { return &in.DryRun }, s.scale)
	}
	if enabled["theseus_rollout_restart"] {
		addWriteTool(srv, s, tool("theseus_rollout_restart", "Rollout restart",
			"Restart the pods of a Deployment, StatefulSet or DaemonSet with a rolling update, like `kubectl rollout restart`."+rules,
			false, false), func(in *objectInput) *bool { return &in.DryRun }, s.restart)
	}
	if enabled["theseus_rollout_undo"] {
		addWriteTool(srv, s, tool("theseus_rollout_undo", "Rollout undo",
			"Put back the pod template of an earlier revision of a Deployment, StatefulSet or DaemonSet, like `kubectl rollout undo`; replicas stay as they are. "+
				"Find the revision with theseus_rollout_history. Returns the change to the pod template as a diff. A paused Deployment is refused."+rules,
			false, false), func(in *rolloutUndoInput) *bool { return &in.DryRun }, s.rolloutUndo) // not idempotent: undoing twice goes back and forth, and a rollback renumbers the revision

	}
	if enabled["theseus_delete"] {
		addWriteTool(srv, s, tool("theseus_delete", "Delete",
			"Delete one object by name; dependents (e.g. a Deployment's pods) are removed in the background."+rules,
			true, true), func(in *objectInput) *bool { return &in.DryRun }, s.delete)
	}
	if enabled["theseus_exec"] {
		addWriteTool(srv, s, tool("theseus_exec", "Run a command in a container",
			"Run a command in a running container, like `kubectl exec`, and return its output and exit code. It gets no input and no terminal, and is given up after timeout_secs. "+
				"Use the read tools where they can answer the question; a command can change anything the container may."+rules,
			true, false), func(in *execInput) *bool { return &in.DryRun }, s.exec)
	}
	if enabled["theseus_run"] {
		addWriteTool(srv, s, tool("theseus_run", "Run a pod",
			"Create a pod from an image, like `kubectl run`, e.g. to test the network from inside the cluster. It runs once, or with `port` stays up behind a Service. "+
				"Use theseus_apply for anything meant to last."+rules,
			false, false), func(in *runInput) *bool { return &in.DryRun }, s.run)
	}
	const helmRules = " Needs the helm command on the user's computer. The user may be asked to confirm. Refused on connections that are read-only, limited to namespaces or denied some resources."
	if enabled["theseus_helm_install"] {
		addWriteTool(srv, s, tool("theseus_helm_install", "Install a Helm chart",
			"Install a Helm chart as a new release. Set dry_run to see the rendered manifest (Secret values masked) first."+helmRules,
			false, false), func(in *helmInstallInput) *bool { return &in.DryRun }, s.helmInstall)
	}
	if enabled["theseus_helm_uninstall"] {
		addWriteTool(srv, s, tool("theseus_helm_uninstall", "Uninstall a Helm release",
			"Uninstall a Helm release and delete its objects. Set dry_run to see which first. List releases with theseus_helm_releases."+helmRules,
			true, false), func(in *helmUninstallInput) *bool { return &in.DryRun }, s.helmUninstall)
	}
}

// writeOptions builds the options for a write; Check enforces the policy on
// every object, including each one in a manifest.
func (c *call) writeOptions(dryRun, force bool) kube.WriteOptions {
	return kube.WriteOptions{
		DryRun:       dryRun,
		Force:        force,
		FieldManager: fieldManager,
		ShowSecrets:  c.pol.ShowSecretValues(c.conn),
		Check: func(r kube.Resource, ns string) error {
			return c.pol.CheckWrite(c.conn, policyResource(r), ns)
		},
	}
}

func renderChanges(changes []kube.Change) string {
	var b strings.Builder
	for _, ch := range changes {
		target := ch.Kind + "/" + ch.Name
		if ch.Namespace != "" {
			target += " in " + ch.Namespace
		}
		action := ch.Action
		if ch.DryRun {
			action += " (dry run, nothing stored)"
		}
		fmt.Fprintf(&b, "%s: %s\n", target, action)
		if ch.Diff != "" {
			b.WriteString(ch.Diff)
			if !strings.HasSuffix(ch.Diff, "\n") {
				b.WriteByte('\n')
			}
		}
	}
	return sanitize.Truncate(b.String(), "apply fewer objects at a time")
}

// ---- theseus_apply

type applyInput struct {
	Connection     string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Manifest       string `json:"manifest" jsonschema:"YAML or JSON; several YAML documents separated by ---"`
	Namespace      string `json:"namespace,omitempty" jsonschema:"namespace for objects that do not set one; default the connection's default namespace"`
	DryRun         bool   `json:"dry_run,omitempty" jsonschema:"validate and show the diff without storing anything"`
	ForceConflicts bool   `json:"force_conflicts,omitempty" jsonschema:"take over fields another field manager owns; only after the user agreed to override them"`
	TimeoutSecs    int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) apply(ctx context.Context, _ *mcp.CallToolRequest, in applyInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_apply", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	ns := in.Namespace
	if ns == "" {
		ns = c.conn.DefaultNamespace
	}
	changes, err := kube.Apply(c.ctx, c.cl, in.Manifest, ns, c.writeOptions(in.DryRun, in.ForceConflicts))
	if err != nil {
		if len(changes) > 0 {
			done := "were applied"
			if in.DryRun {
				done = "passed the dry run"
			}
			return fail(fmt.Errorf("%w\nthe objects before the failure %s:\n%s", err, done, renderChanges(changes)))
		}
		return fail(err)
	}
	out := renderChanges(changes)
	if in.DryRun && in.ForceConflicts {
		out = "Takes over fields that other managers own (force_conflicts)\n" + out
	}
	return text(out)
}

// ---- theseus_scale

type scaleInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource,omitempty" jsonschema:"resource type, default deployments"`
	Name        string `json:"name" jsonschema:"object name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Replicas    *int32 `json:"replicas" jsonschema:"desired number of replicas, 0 or more"`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"validate without storing anything"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) scale(ctx context.Context, _ *mcp.CallToolRequest, in scaleInput) (*mcp.CallToolResult, any, error) {
	if in.Replicas == nil {
		return fail(fmt.Errorf("replicas is required"))
	}
	if in.Resource == "" {
		in.Resource = "deployments"
	}
	c, r, ns, cancel, err := s.beginObject(ctx, "theseus_scale", in.Connection, in.Resource, in.Name, in.Namespace, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	ch, err := kube.Scale(c.ctx, c.cl, r, ns, in.Name, *in.Replicas, c.writeOptions(in.DryRun, false))
	if err != nil {
		return fail(err)
	}
	return text(renderChanges([]kube.Change{ch}))
}

// ---- theseus_rollout_restart

type objectInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource" jsonschema:"resource type, e.g. deployments"`
	Name        string `json:"name" jsonschema:"object name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"validate without storing anything"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) restart(ctx context.Context, _ *mcp.CallToolRequest, in objectInput) (*mcp.CallToolResult, any, error) {
	c, r, ns, cancel, err := s.beginObject(ctx, "theseus_rollout_restart", in.Connection, in.Resource, in.Name, in.Namespace, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	ch, err := kube.Restart(c.ctx, c.cl, r, ns, in.Name, c.writeOptions(in.DryRun, false))
	if err != nil {
		return fail(err)
	}
	return text(renderChanges([]kube.Change{ch}))
}

// ---- theseus_delete

func (s *Server) delete(ctx context.Context, _ *mcp.CallToolRequest, in objectInput) (*mcp.CallToolResult, any, error) {
	c, r, ns, cancel, err := s.beginObject(ctx, "theseus_delete", in.Connection, in.Resource, in.Name, in.Namespace, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	ch, err := kube.Delete(c.ctx, c.cl, r, ns, in.Name, c.writeOptions(in.DryRun, false))
	if err != nil {
		return fail(err)
	}
	return text(renderChanges([]kube.Change{ch}))
}

// beginObject starts a call that targets one named object.
func (s *Server) beginObject(ctx context.Context, tool, conn, resource, name, namespace string, timeoutSecs int) (*call, kube.Resource, string, context.CancelFunc, error) {
	if name == "" || resource == "" {
		return nil, kube.Resource{}, "", nil, fmt.Errorf("resource and name are required")
	}
	c, cancel, err := s.begin(ctx, tool, conn, timeoutSecs)
	if err != nil {
		return nil, kube.Resource{}, "", nil, err
	}
	r, err := resolveResource(c.cl, resource)
	if err != nil {
		cancel()
		return nil, kube.Resource{}, "", nil, err
	}
	return c, r, c.namespace(r, namespace, false), cancel, nil
}
