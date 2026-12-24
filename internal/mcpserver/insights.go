package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/fqix/theseus/internal/helm"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/prom"
)

func registerInsightTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	if enabled["theseus_helm_releases"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_helm_releases", Title: "Helm releases", Annotations: ro, Description: "List Helm releases (latest revision of each: chart, version, status, last update), or with `name` show one release: " +
			"its history and the objects it installed; its values and notes only on connections that show Secret values. Read from Helm's release records, which are Secrets, so the connection must be allowed to read secrets."},
			s.helmReleases)
	}
	if enabled["theseus_metrics"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_metrics", Title: "Metrics history", Annotations: ro, Description: "CPU, memory and network history from the cluster's Prometheus (found automatically, or as set on the connection) " +
			"for a pod, a namespace, a node or the whole cluster, and GPU utilization and memory (from NVIDIA's DCGM exporter, not for a namespace) where there are any: for each, the latest value and the minimum, average and maximum over the range (default 60 minutes). For current usage only, theseus_top is enough."},
			s.metrics)
	}
	if enabled["theseus_gpus"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_gpus", Title: "GPUs", Annotations: ro, Description: "Show the cluster's GPUs and other accelerators: by resource and by node, what pods request of what device plugins offer " +
			"and what ResourceClaims are allocated of the GPUs DRA drivers publish (resource.k8s.io/v1), which of these are tainted and so unavailable, " +
			"the pods that hold GPUs and those waiting for them with the scheduler's reason. When the cluster's Prometheus has NVIDIA DCGM exporter metrics, " +
			"also the current utilization, memory, temperature and power of each GPU and the usage of each pod. Needs the nodes and the pods of all namespaces."},
			s.gpus)
	}
	if enabled["theseus_diagnose"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_diagnose", Title: "Diagnose", Annotations: ro, Description: "Explain why a pod or a workload (deployment, statefulset, daemonset, replicaset, job, cronjob) is not healthy, " +
			"why a service or an ingress reaches no pod, or why a persistentvolumeclaim is not bound: " +
			"reads its status, events, the last run's logs, its claims and its node, and names the likely cause (unschedulable and why, image pull errors, " +
			"crash loops by exit code, OOMKilled, failing probes, missing ConfigMaps or Secrets, quota, stuck terminating; selectors, target ports and backends that lead nowhere; " +
			"missing storage classes and provisioning errors; missed or blocked schedules) with the evidence and what to check next. " +
			"Up to three unhealthy pods behind the object are diagnosed. Read-only: it changes nothing."},
			s.diagnose)
	}
	if enabled["theseus_rollout_history"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_rollout_history", Title: "Rollout history", Annotations: ro, Description: "List the revisions of a Deployment, StatefulSet or DaemonSet, like `kubectl rollout history`: " +
			"number, age, images and change cause, the current one marked. With `revision`, show that revision's pod template; with `compare_to` as well, what changed between the two."},
			s.rolloutHistory)
	}
}

// ---- theseus_helm_releases

type helmInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace; default the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"list releases in all namespaces"`
	Name          string `json:"name,omitempty" jsonschema:"a release to show in detail"`
	Revision      int    `json:"revision,omitempty" jsonschema:"with name: a revision to show; default the latest"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) helmReleases(ctx context.Context, _ *mcp.CallToolRequest, in helmInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_helm_releases", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	secrets := resolved{Namespaced: true}
	secrets.GVR.Resource = "secrets"
	ns := c.namespace(secrets, in.Namespace, in.AllNamespaces && in.Name == "")
	if err := c.pol.CheckResource(c.conn, policyResource(secrets), ns); err != nil {
		return fail(err)
	}
	if in.Name == "" {
		rels, err := helm.List(c.ctx, c.cl.Kube, ns)
		if err != nil {
			return fail(err)
		}
		if len(rels) == 0 {
			return text("No Helm releases found.")
		}
		var rows [][]string
		for _, r := range rels {
			rows = append(rows, []string{r.Namespace, r.Name, fmt.Sprint(r.Revision), r.Status, r.Chart + "-" + r.ChartVersion, dash(r.AppVersion), r.Updated})
		}
		return text(renderTable([]string{"NAMESPACE", "NAME", "REVISION", "STATUS", "CHART", "APP VERSION", "UPDATED"}, rows))
	}
	d, err := helm.Get(c.ctx, c.cl.Kube, ns, in.Name, in.Revision, false)
	if err != nil {
		return fail(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Release %s/%s revision %d: %s, chart %s %s, app version %s, updated %s\n", d.Namespace, d.Name, d.Revision, d.Status, d.Chart, d.ChartVersion, dash(d.AppVersion), d.Updated)
	if d.Description != "" {
		fmt.Fprintf(&b, "Description: %s\n", d.Description)
	}
	b.WriteString("\nHistory:\n")
	var rows [][]string
	for _, h := range d.History {
		rows = append(rows, []string{fmt.Sprint(h.Revision), h.Status, h.Chart + "-" + h.ChartVersion, dash(h.AppVersion), h.Updated, kube.OneLine(h.Description, 100)})
	}
	b.WriteString(renderTable([]string{"REVISION", "STATUS", "CHART", "APP VERSION", "UPDATED", "DESCRIPTION"}, rows))
	b.WriteString("\nObjects:\n")
	rows = nil
	for _, r := range d.Resources {
		rows = append(rows, []string{r.Kind, r.Namespace, r.Name})
	}
	b.WriteString(renderTable([]string{"KIND", "NAMESPACE", "NAME"}, rows))
	if c.pol.ShowSecretValues(c.conn) {
		if d.Values != "" {
			b.WriteString("\nValues:\n" + d.Values)
		}
		if d.Notes != "" {
			b.WriteString("\nNotes:\n" + d.Notes + "\n")
		}
	} else {
		fmt.Fprintf(&b, "\nValues and notes are not shown: they may hold secrets, and this connection does not show Secret values (Theseus %s).\n", c.pol.Client().Settings)
	}
	return text(b.String())
}

// ---- theseus_metrics

type metricsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Kind        string `json:"kind" jsonschema:"pod, namespace, node or cluster"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"for pod and namespace; default the connection's default namespace"`
	Name        string `json:"name,omitempty" jsonschema:"the pod or node"`
	Minutes     int    `json:"minutes,omitempty" jsonschema:"how far back, default 60, max 10080 (7 days)"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

var seriesUnits = map[string]func(float64) string{
	"cpu":        func(v float64) string { return fmt.Sprintf("%.0fm", v*1000) },
	"memory":     func(v float64) string { return fmt.Sprintf("%.0fMi", v/(1<<20)) },
	"net_rx":     func(v float64) string { return fmt.Sprintf("%.1fKiB/s", v/1024) },
	"net_tx":     func(v float64) string { return fmt.Sprintf("%.1fKiB/s", v/1024) },
	"gpu_util":   func(v float64) string { return fmt.Sprintf("%.0f%%", v*100) },
	"gpu_memory": func(v float64) string { return fmt.Sprintf("%.0fMi", v/(1<<20)) },
}

func (s *Server) metrics(ctx context.Context, _ *mcp.CallToolRequest, in metricsInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_metrics", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	kind := strings.ToLower(in.Kind)
	req := prom.Request{Kind: kind, Name: in.Name, Minutes: min(max(in.Minutes, 0), 10080)}
	switch kind {
	case "pod", "namespace":
		pods := resolved{Namespaced: true}
		pods.GVR.Resource = "pods"
		req.Namespace = c.namespace(pods, in.Namespace, false)
		if kind == "namespace" && in.Namespace == "" && in.Name != "" {
			req.Namespace = in.Name
		}
		if err := c.pol.CheckResource(c.conn, policyResource(pods), req.Namespace); err != nil {
			return fail(err)
		}
	case "node", "cluster":
		if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "nodes"}, ""); err != nil {
			return fail(err)
		}
	default:
		return fail(errors.New("kind must be pod, namespace, node or cluster"))
	}
	if (kind == "pod" || kind == "node") && in.Name == "" {
		return fail(errors.New("name the " + kind))
	}
	t, err := prom.Find(c.ctx, c.cl.Kube)
	if err != nil {
		return fail(coded(CodeClusterError, err.Error()))
	}
	res, err := prom.Query(c.ctx, c.cl.Kube, t, req)
	if err != nil {
		return fail(err)
	}
	if !res.Available {
		return fail(coded(CodeClusterError, res.Error))
	}
	minutes := req.Minutes
	if minutes == 0 {
		minutes = 60
	}
	header := fmt.Sprintf("Metrics of %s over the last %s, from Prometheus at %s:\n", describeTarget(req), time.Duration(minutes)*time.Minute, res.Source)
	return text(header + renderMetrics(res))
}

// stoppedNote explains the age of a value.
const stoppedNote = "\nA series with an age in LATEST has stopped: that is its last value, not the current one.\n"

// renderMetrics is the table of a metrics result. The last value of a series
// that has stopped comes with its age.
func renderMetrics(res prom.Result) string {
	var rows [][]string
	note := ""
	for _, sr := range res.Series {
		f := seriesUnits[sr.Name]
		if len(sr.Points) == 0 {
			if strings.HasPrefix(sr.Name, "gpu_") { // no GPUs, or no DCGM exporter
				continue
			}
			rows = append(rows, []string{sr.Name, "-", "-", "-", "-"})
			continue
		}
		lo, hi, sum := math.Inf(1), math.Inf(-1), 0.0
		for _, p := range sr.Points {
			lo, hi, sum = math.Min(lo, p[1]), math.Max(hi, p[1]), sum+p[1]
		}
		latest := f(sr.Points[len(sr.Points)-1][1])
		if sr.Stopped > 0 {
			latest += " (" + duration.HumanDuration(time.Duration(sr.Stopped)*time.Second) + " ago)"
			note = stoppedNote
		}
		rows = append(rows, []string{sr.Name, latest, f(lo), f(sum / float64(len(sr.Points))), f(hi)})
	}
	return renderTable([]string{"SERIES", "LATEST", "MIN", "AVG", "MAX"}, rows) + note
}

func describeTarget(r prom.Request) string {
	switch r.Kind {
	case "pod":
		return "pod " + r.Namespace + "/" + r.Name
	case "namespace":
		return "namespace " + r.Namespace
	case "node":
		return "node " + r.Name
	}
	return "the cluster"
}
