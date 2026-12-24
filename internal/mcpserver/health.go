package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/prom"
	"github.com/fqix/theseus/internal/sanitize"
)

const healthPromptName = "cluster-health-check"

func registerHealth(srv *mcp.Server, s *Server, enabled map[string]bool) {
	if !enabled["theseus_health"] {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "theseus_health", Title: "Health check", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
		Description: "Find what is wrong in a cluster, or in one namespace, without knowing where to look: nodes, pods (also those that keep restarting), Deployments, StatefulSets, DaemonSets, Jobs, PersistentVolumeClaims, " +
			"DRA devices that a taint takes out of use, TLS certificates that have expired or soon will, the Warning events of the last hour and, for the whole cluster, firing alerts. It lists the objects that are not healthy; use theseus_diagnose to find out why."}, s.health)
	srv.AddPrompt(&mcp.Prompt{Name: healthPromptName, Title: "Cluster health check",
		Description: "Check the health of a cluster or a namespace, find the causes of what is wrong and suggest fixes",
		Arguments: []*mcp.PromptArgument{
			{Name: "connection", Description: "connection name in Theseus; empty: ask, or the only one there is"},
			{Name: "namespace", Description: "limit the check to one namespace; empty: the whole cluster"},
		}}, healthPrompt)
}

func healthPrompt(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	conn, ns := req.Params.Arguments["connection"], req.Params.Arguments["namespace"]
	where := "the connection " + strconv.Quote(conn)
	if conn == "" {
		where = "a connection from theseus_list_connections (ask me which one if there are several)"
	}
	if ns != "" {
		where += ", namespace " + strconv.Quote(ns)
	}
	return &mcp.GetPromptResult{Description: "Cluster health check", Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: "Check the health of " + where + ".\n\n" +
		"1. Run theseus_health to find what is not healthy.\n" +
		"2. Run theseus_diagnose on the most important objects it lists. Several problems often have one cause, such as a node: look for it first.\n" +
		"3. Report in this order: a verdict in one sentence; the problems by severity, each with the evidence and its likely cause; what to do about each. " +
		"Say what could not be checked. Do not change anything in the cluster.\n"}}}}, nil
}

// ---- theseus_health

type healthInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"limit the check to this namespace; empty: the whole cluster"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum number of objects shown per kind, default 20, max 200"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) health(ctx context.Context, _ *mcp.CallToolRequest, in healthInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_health", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	// refused as a whole where the pods may not be read, e.g. outside the
	// namespaces of a limited connection; other kinds are left out with a note
	if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "pods", Namespaced: true}, in.Namespace); err != nil {
		return fail(err)
	}
	checks := kube.Health(c.ctx, c.cl.Kube, in.Namespace, func(group, resource string, namespaced bool) bool {
		ns := in.Namespace
		if !namespaced {
			ns = ""
		}
		return c.pol.CheckResource(c.conn, policy.Resource{Resource: resource, Group: group, Namespaced: namespaced}, ns) == nil
	}, time.Now())
	limit := 20
	if in.Limit > 0 {
		limit = min(in.Limit, 200)
	}
	out := renderHealth(checks, in.Namespace, limit)
	if in.Namespace == "" && c.checkWholeCluster() == nil {
		out += s.healthAlerts(c, limit)
	}
	return text(sanitize.Truncate(out, "check one namespace"))
}

// healthAlerts is the part of the health check about firing alerts.
func (s *Server) healthAlerts(c *call, limit int) string {
	t, err := prom.Find(c.ctx, c.cl.Kube)
	if err != nil {
		return "\nAlerts: not checked, " + err.Error() + "\n"
	}
	alerts, rules, err := prom.Alerts(c.ctx, c.cl.Kube, t)
	if err != nil {
		return "\nAlerts: not checked, " + err.Error() + "\n"
	}
	var firing []prom.Alert
	for _, a := range alerts {
		if a.State == "firing" {
			firing = append(firing, a)
		}
	}
	switch {
	case len(firing) > 0:
		return fmt.Sprintf("\nAlerts: %d firing\n%s", len(firing), renderAlerts(firing, limit, time.Now()))
	case rules == 0:
		return "\nAlerts: Prometheus has no alert rules\n"
	}
	return fmt.Sprintf("\nAlerts: none of %d alert rules is firing\n", rules)
}

func renderHealth(checks []kube.HealthCheck, ns string, limit int) string {
	var b, details strings.Builder
	where := "the cluster"
	if ns != "" {
		where = "namespace " + ns
	}
	bad := 0
	var rows [][]string
	for _, h := range checks {
		state := "ok"
		if n := len(h.Problems); n > 0 {
			bad += n
			state = fmt.Sprintf("%d with problems", n)
		}
		total := strconv.Itoa(h.Total)
		if h.Note != "" {
			state = "incomplete: " + h.Note
			if h.Total == 0 {
				total, state = "-", "not checked: "+h.Note
			}
		}
		rows = append(rows, []string{h.Kind, total, state})
		if len(h.Problems) == 0 {
			continue
		}
		fmt.Fprintf(&details, "\n%s:\n", h.Kind)
		var ps [][]string
		events := h.Kind == kube.HealthEvents
		for _, p := range h.Problems[:min(len(h.Problems), limit)] {
			name := p.Name
			if events {
				name = strings.ToLower(p.Kind) + "/" + name
			}
			if p.Namespace != "" {
				name = p.Namespace + "/" + name
			}
			row := []string{name, p.Reason, dash(kube.OneLine(p.Detail, 200))}
			if events {
				row = append([]string{strconv.Itoa(p.Count)}, row...)
			}
			ps = append(ps, row)
		}
		headers := []string{"NAME", "REASON", "DETAIL"}
		if events {
			headers = append([]string{"COUNT"}, headers...)
		}
		details.WriteString(renderTable(headers, ps))
		if n := len(h.Problems) - len(ps); n > 0 {
			fmt.Fprintf(&details, "... (%d more — raise limit up to 200, or check one namespace)\n", n)
		}
	}
	if bad == 0 {
		fmt.Fprintf(&b, "Health of %s: nothing wrong was found in what was checked.\n", where)
	} else {
		fmt.Fprintf(&b, "Health of %s: %d problems.\n", where, bad)
	}
	b.WriteString(renderTable([]string{"CHECK", "TOTAL", "RESULT"}, rows))
	b.WriteString(details.String())
	return b.String()
}
