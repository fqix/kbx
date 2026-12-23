package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kmcp"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// Tools for platforms on top of Kubernetes: Tekton, KubeVirt, Kiali, Loki and
// Tempo. They come from kubernetes-mcp-server, see package kmcp.

func registerPlatformTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	for _, t := range kmcp.Tools() {
		if !enabled[t.Name] {
			continue
		}
		tool := &mcp.Tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: platformSchema(&t),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !t.Write, IdempotentHint: t.Idempotent}}
		h := func(ctx context.Context, _ *mcp.CallToolRequest, in platformInput) (*mcp.CallToolResult, any, error) {
			return s.platform(ctx, &t, in)
		}
		if !t.Write {
			mcp.AddTool(srv, tool, h)
			continue
		}
		tool.Annotations.DestructiveHint = &t.Destructive
		tool.Description += "\nWorks only on connections that are not read-only. Set dry_run to preview. The user may be asked to confirm the change."
		addWriteTool(srv, s, tool, func(in *platformInput) *bool { return &in.dryRun }, h)
	}
}

// platformSchema adds the arguments that all Theseus tools have.
func platformSchema(t *kmcp.Tool) *jsonschema.Schema {
	schema := *t.Schema
	schema.Properties = maps.Clone(schema.Properties)
	schema.Properties["connection"] = &jsonschema.Schema{Type: "string", Description: "connection name from theseus_list_connections"}
	schema.Properties["timeout_secs"] = &jsonschema.Schema{Type: "integer", Description: "request timeout in seconds, default 15, max 60"}
	if t.Write {
		schema.Properties["dry_run"] = &jsonschema.Schema{Type: "boolean", Description: "show what would change without changing anything"}
	}
	schema.Required = append([]string{"connection"}, schema.Required...)
	return &schema
}

// platformInput is the arguments of a platform tool: Theseus's own and the tool's.
type platformInput struct {
	connection  string
	timeoutSecs int
	dryRun      bool
	args        map[string]any
}

func (in *platformInput) UnmarshalJSON(b []byte) error {
	var own struct {
		Connection  string `json:"connection"`
		TimeoutSecs int    `json:"timeout_secs"`
		DryRun      bool   `json:"dry_run"`
	}
	if err := json.Unmarshal(b, &own); err != nil {
		return err
	}
	in.connection, in.timeoutSecs, in.dryRun, in.args = own.Connection, own.TimeoutSecs, own.DryRun, nil
	if err := json.Unmarshal(b, &in.args); err != nil {
		return err
	}
	for _, k := range []string{"connection", "timeout_secs", "dry_run"} {
		delete(in.args, k)
	}
	return nil
}

func (in platformInput) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	maps.Copy(m, in.args)
	m["connection"], m["timeout_secs"], m["dry_run"] = in.connection, in.timeoutSecs, in.dryRun
	return json.Marshal(m)
}

func (s *Server) platform(ctx context.Context, t *kmcp.Tool, in platformInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, t.Name, in.connection, in.timeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	switch t.Platform {
	case "loki", "tempo", "kiali":
		// their answers are about the whole cluster, and Theseus cannot tell what is in them
		if c.pol.Limited(c.conn) {
			return fail(coded(policy.CodeDenied, fmt.Sprintf("connection %s is limited to namespaces or denied some resources; the %s tools cannot keep to that, so they are not available on it", c.conn.Name, t.Platform)))
		}
	}
	if t.Platform == "kiali" && c.conn.ReadOnly() {
		return fail(coded(policy.CodeReadOnly, fmt.Sprintf("the kiali tools are not available on %s: Kiali takes its queries as POST requests, which production connections and connections through kubectl on an SSH host do not let through", c.conn.Name)))
	}
	kubeconfig, err := s.proxy.Kubeconfig(c.conn.ID)
	if err != nil {
		return fail(err)
	}
	args := maps.Clone(in.args) // some tools add to them
	res, err := t.Run(c.ctx, kmcp.Cluster{Connection: c.conn, Policy: c.pol, Clients: c.cl, Kubeconfig: kubeconfig, ServiceToken: s.proxy.ServiceToken(c.conn.ID)}, args, in.dryRun)
	if err != nil {
		return fail(err)
	}
	if in.dryRun {
		return platformPreview(res, t.Platform == "kiali")
	}
	out, _, _ := text(sanitize.Truncate(res.Text, "narrow the query"))
	for _, img := range res.Images {
		out.Content = append(out.Content, &mcp.ImageContent{Data: img.Data, MIMEType: img.MIME})
	}
	return out, nil, nil
}

// platformPreview shows what a call would do. The arguments are a part of what
// the user confirms: they say what a new object is made from. showBody is for a
// request that tells more than the arguments shown.
func platformPreview(res *kmcp.Result, showBody bool) (*mcp.CallToolResult, any, error) {
	given, err := json.Marshal(res.Args)
	if err != nil {
		return fail(err)
	}
	var shown strings.Builder
	var summary []string
	shown.WriteString(renderChanges(res.Changes))
	for _, ch := range res.Changes {
		if ch.Action == "created" {
			ch.Diff = "" // comes from the arguments
		}
		summary = append(summary, changedLines(renderChanges([]kube.Change{ch}), true, false))
	}
	if res.Blind != "" {
		fmt.Fprintf(&shown, "%s\n%s\nThere is no dry run for this, so its effect, and what follows it, cannot be shown.\n", res.Blind, res.Body)
		summary = append(summary, res.Blind+" (no dry run)")
		if showBody && res.Body != "" {
			summary = append(summary, res.Body)
		}
	}
	if len(summary) == 0 {
		shown.WriteString("Nothing would change: " + res.Text + "\n")
		summary = append(summary, "nothing would change")
	}
	if len(res.Args) > 0 {
		fmt.Fprintf(&shown, "Arguments: %s\n", given)
		summary = append(summary, "arguments "+string(given))
	}
	return textFor(shown.String(), strings.Join(summary, " | "))
}
