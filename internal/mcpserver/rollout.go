package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// ---- theseus_rollout_history

type rolloutHistoryInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource,omitempty" jsonschema:"deployments (default), statefulsets or daemonsets"`
	Name        string `json:"name" jsonschema:"workload name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Revision    int64  `json:"revision,omitempty" jsonschema:"show this revision's pod template; with compare_to, the change from compare_to to it"`
	CompareTo   int64  `json:"compare_to,omitempty" jsonschema:"with revision: an older revision to diff against"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) rolloutHistory(ctx context.Context, _ *mcp.CallToolRequest, in rolloutHistoryInput) (*mcp.CallToolResult, any, error) {
	if in.Resource == "" {
		in.Resource = "deployments"
	}
	c, r, ns, cancel, err := s.beginObject(ctx, "theseus_rollout_history", in.Connection, in.Resource, in.Name, in.Namespace, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	if err := c.checkHistory(r, ns, false); err != nil {
		return fail(err)
	}
	switch {
	case in.Revision != 0 && in.CompareTo != 0:
		diff, err := kube.RevisionDiff(c.ctx, c.cl, r, ns, in.Name, in.CompareTo, in.Revision)
		if err != nil {
			return fail(err)
		}
		if diff == "" {
			return text(fmt.Sprintf("Revisions %d and %d have the same pod template.", in.CompareTo, in.Revision))
		}
		return text(sanitize.Truncate(diff, "compare fewer revisions"))
	case in.Revision != 0:
		y, err := kube.RevisionYAML(c.ctx, c.cl, r, ns, in.Name, in.Revision)
		if err != nil {
			return fail(err)
		}
		return text(sanitize.Truncate(fmt.Sprintf("Pod template of revision %d:\n%s", in.Revision, y), "compare two revisions instead"))
	case in.CompareTo != 0:
		return fail(fmt.Errorf("compare_to needs revision"))
	}
	revs, err := kube.History(c.ctx, c.cl, r, ns, in.Name)
	if err != nil {
		return fail(err)
	}
	if len(revs) == 0 {
		return text(fmt.Sprintf("%s/%s in %s has no recorded revisions.", r.GVK.Kind, in.Name, ns))
	}
	rows := make([][]string, 0, len(revs))
	for _, v := range revs {
		cur := ""
		if v.Current {
			cur = "*"
		}
		pods := "-"
		if v.Replicas != nil {
			pods = fmt.Sprintf("%d/%d", *v.Ready, *v.Replicas)
		}
		rows = append(rows, []string{strconv.FormatInt(v.Revision, 10), cur, age(v.Created), pods, strings.Join(v.Images, ","), dash(kube.OneLine(v.ChangeCause, 80))})
	}
	return text(renderTable([]string{"REVISION", "CURRENT", "AGE", "READY", "IMAGES", "CHANGE-CAUSE"}, rows) +
		"\nPass `revision` to see a pod template, with `compare_to` to see what changed.")
}

// checkHistory checks reading where the workload keeps its history.
func (c *call) checkHistory(r kube.Resource, ns string, write bool) error {
	check := c.pol.CheckResource
	if write {
		check = c.pol.CheckWrite
	}
	if err := check(c.conn, policyResource(r), ns); err != nil {
		return err
	}
	return c.pol.CheckResource(c.conn, policy.Resource{Resource: kube.HistoryResource(r), Group: "apps", Namespaced: true}, ns)
}

// ---- theseus_rollout_undo

type rolloutUndoInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource,omitempty" jsonschema:"deployments (default), statefulsets or daemonsets"`
	Name        string `json:"name" jsonschema:"workload name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	ToRevision  int64  `json:"to_revision,omitempty" jsonschema:"revision to go back to, from theseus_rollout_history; 0 or empty means the one before the current"`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"validate without storing anything"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) rolloutUndo(ctx context.Context, _ *mcp.CallToolRequest, in rolloutUndoInput) (*mcp.CallToolResult, any, error) {
	if in.Resource == "" {
		in.Resource = "deployments"
	}
	c, r, ns, cancel, err := s.beginObject(ctx, "theseus_rollout_undo", in.Connection, in.Resource, in.Name, in.Namespace, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	if err := c.checkHistory(r, ns, true); err != nil {
		return fail(err)
	}
	ch, err := kube.Rollback(c.ctx, c.cl, r, ns, in.Name, in.ToRevision, c.writeOptions(in.DryRun, false))
	if err != nil {
		return fail(err)
	}
	return text(renderChanges([]kube.Change{ch}))
}
