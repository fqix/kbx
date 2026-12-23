package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/prom"
	"github.com/fqix/theseus/internal/sanitize"
)

// Tools that ask the cluster's Prometheus anything: theseus_query,
// theseus_metric_names and theseus_alerts.

func registerQueryTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	if enabled["theseus_query"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_query", Title: "PromQL query", Annotations: ro, Description: "Run a PromQL query against the cluster's Prometheus: the value now, or with `minutes` the values over a range. " +
			"A range gives the latest, minimum, average and maximum of each series; set `points` to see the values over time. " +
			"Look metric and label names up with theseus_metric_names instead of guessing. For CPU, memory, network and GPUs of a pod, node or namespace theseus_metrics needs no PromQL. " +
			"Aggregate (sum by, topk) rather than fetching many series."}, s.query)
	}
	if enabled["theseus_metric_names"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_metric_names", Title: "Find metrics", Annotations: ro, Description: "Find what the cluster's Prometheus can be asked. With `keyword`: the metrics whose name contains all its words, with type and help, e.g. `vllm queue`. " +
			"With `metric` (a name or a selector such as up{job=\"x\"}): its labels and their values in the last hour, and its number of series."}, s.metricNames)
	}
	if enabled["theseus_alerts"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_alerts", Title: "Alerts", Annotations: ro, Description: "List the alerts of the cluster's Prometheus, the most severe first: severity, what they are about, since when, and their summary. Firing ones by default. " +
			"Silences are kept by Alertmanager and are not shown."}, s.alerts)
	}
}

// prometheus begins a call that reads any metric: they are about the nodes and
// the pods of all namespaces, so a connection limited to namespaces is refused.
func (s *Server) prometheus(ctx context.Context, tool, conn string, timeoutSecs int) (*call, prom.Target, context.CancelFunc, error) {
	c, cancel, err := s.begin(ctx, tool, conn, timeoutSecs)
	if err != nil {
		return nil, prom.Target{}, nil, err
	}
	t, err := func() (prom.Target, error) {
		if err := c.checkWholeCluster(); err != nil {
			return prom.Target{}, err
		}
		t, err := prom.Find(c.ctx, c.cl.Kube)
		if err != nil {
			return t, coded(CodeClusterError, err.Error())
		}
		return t, nil
	}()
	if err != nil {
		cancel()
		return nil, prom.Target{}, nil, err
	}
	return c, t, cancel, nil
}

// checkWholeCluster checks that the nodes and the pods of all namespaces may be read.
func (c *call) checkWholeCluster() error {
	if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "nodes"}, ""); err != nil {
		return err
	}
	return c.pol.CheckResource(c.conn, policy.Resource{Resource: "pods", Namespaced: true}, "")
}

// ---- theseus_query

type queryInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Query       string `json:"query" jsonschema:"PromQL, e.g. sum by (pod) (rate(container_cpu_usage_seconds_total{namespace=\"x\"}[5m]))"`
	Minutes     int    `json:"minutes,omitempty" jsonschema:"evaluate over this many minutes before now, max 43200 (30 days); 0 or empty: the value now"`
	StepSecs    int    `json:"step_secs,omitempty" jsonschema:"with minutes: seconds between two points; default about 240 points, or 30 with points=true"`
	Points      bool   `json:"points,omitempty" jsonschema:"with minutes: show the values over time instead of a summary"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum number of series shown, default 50, max 500"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

const (
	defaultSeries  = 50
	maxSeries      = 500
	maxQueryPoints = 11000 // what Prometheus gives per series at most
)

func (s *Server) query(ctx context.Context, _ *mcp.CallToolRequest, in queryInput) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.Query) == "" {
		return fail(errors.New("query is empty"))
	}
	if in.Minutes < 0 || in.Minutes > 43200 {
		return fail(errors.New("minutes must be between 0 and 43200"))
	}
	over, points := time.Duration(in.Minutes)*time.Minute, 240
	if in.Points {
		if over == 0 {
			return fail(errors.New("points needs minutes: without a range there is only the value now"))
		}
		points = 30
	}
	step := time.Duration(max(15, int(over.Seconds())/points)) * time.Second
	if in.StepSecs > 0 {
		step = time.Duration(in.StepSecs) * time.Second
		if over/step > maxQueryPoints {
			return fail(fmt.Errorf("step_secs is too small: %d minutes would give more than %d points per series", in.Minutes, maxQueryPoints))
		}
	}
	c, t, cancel, err := s.prometheus(ctx, "theseus_query", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	series, err := prom.Eval(c.ctx, c.cl.Kube, t, in.Query, time.Now(), over, step)
	if err != nil {
		return fail(err)
	}
	if len(series) == 0 {
		return text("No series match. Check the metric and label names with theseus_metric_names.")
	}
	limit := defaultSeries
	if in.Limit > 0 {
		limit = min(in.Limit, maxSeries)
	}
	return text(sanitize.Truncate(renderQuery(series, over, step, in.Points, limit), "aggregate the query, or lower limit"))
}

func renderQuery(series []prom.LabeledSeries, over, step time.Duration, points bool, limit int) string {
	var b strings.Builder
	total := len(series)
	series = series[:min(total, limit)]
	common := commonLabels(series)
	if len(common) > 0 {
		fmt.Fprintf(&b, "All series have %s\n", labelString(common, nil))
	}
	anyStopped := false
	latest := func(s prom.LabeledSeries) string {
		v := number(s.Points[len(s.Points)-1].Value)
		if s.Stopped > 0 {
			anyStopped = true
			v += " (" + duration.HumanDuration(s.Stopped) + " ago)"
		}
		return v
	}
	switch {
	case points:
		layout := "15:04:05"
		if over > 24*time.Hour {
			layout = "01-02 15:04"
		}
		fmt.Fprintf(&b, "Values every %s, times in UTC\n", step)
		for _, s := range series {
			fmt.Fprintf(&b, "\n%s\n", labelString(s.Labels, common))
			for _, p := range s.Points {
				fmt.Fprintf(&b, "  %s  %s\n", p.Time.UTC().Format(layout), number(p.Value))
			}
		}
	case over > 0:
		var rows [][]string
		for _, s := range series {
			lo, hi, sum, n := math.Inf(1), math.Inf(-1), 0.0, 0
			for _, p := range s.Points {
				if !math.IsNaN(p.Value) {
					lo, hi, sum, n = math.Min(lo, p.Value), math.Max(hi, p.Value), sum+p.Value, n+1
				}
			}
			row := []string{latest(s), "NaN", "NaN", "NaN"}
			if n > 0 {
				row = []string{latest(s), number(lo), number(sum / float64(n)), number(hi)}
			}
			rows = append(rows, append(row, labelString(s.Labels, common)))
		}
		b.WriteString(renderTable([]string{"LATEST", "MIN", "AVG", "MAX", "SERIES"}, rows))
	default:
		var rows [][]string
		for _, s := range series {
			rows = append(rows, []string{latest(s), labelString(s.Labels, common)})
		}
		b.WriteString(renderTable([]string{"VALUE", "SERIES"}, rows))
	}
	if anyStopped {
		b.WriteString(stoppedNote)
	}
	if total > len(series) {
		fmt.Fprintf(&b, "... (showing %d of %d series — the result is incomplete; aggregate the query, use topk, or raise limit up to %d)\n", len(series), total, maxSeries)
	}
	return b.String()
}

// commonLabels returns the labels that are the same in all of several series,
// to show them once.
func commonLabels(series []prom.LabeledSeries) map[string]string {
	if len(series) < 2 {
		return nil
	}
	common := map[string]string{}
	for k, v := range series[0].Labels {
		if !slices.ContainsFunc(series, func(s prom.LabeledSeries) bool { got, ok := s.Labels[k]; return !ok || got != v }) {
			common[k] = v
		}
	}
	return common
}

// labelString writes labels as PromQL does, without those in leaveOut.
func labelString(labels, leaveOut map[string]string) string {
	var parts []string
	for k, v := range labels {
		if _, ok := leaveOut[k]; !ok && k != "__name__" {
			parts = append(parts, k+"="+strconv.Quote(v))
		}
	}
	slices.Sort(parts)
	name := labels["__name__"]
	if _, ok := leaveOut["__name__"]; ok {
		name = ""
	}
	return name + "{" + strings.Join(parts, ", ") + "}"
}

// number writes a value in full when it is whole, else with six digits.
func number(v float64) string {
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', 6, 64)
}

// ---- theseus_metric_names

type metricNamesInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Keyword     string `json:"keyword,omitempty" jsonschema:"words the metric name contains, e.g. vllm queue; empty lists all"`
	Metric      string `json:"metric,omitempty" jsonschema:"a metric name or series selector, to see its labels and their values"`
	Label       string `json:"label,omitempty" jsonschema:"with metric: show only this label, with all its values"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum number of metrics, default 100, max 1000"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

// shownValues is how many values of a label are shown among others.
const shownValues = 10

func (s *Server) metricNames(ctx context.Context, _ *mcp.CallToolRequest, in metricNamesInput) (*mcp.CallToolResult, any, error) {
	if in.Label != "" && in.Metric == "" {
		return fail(errors.New("label needs metric"))
	}
	c, t, cancel, err := s.prometheus(ctx, "theseus_metric_names", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	if in.Metric != "" {
		labels, n, err := prom.Labels(c.ctx, c.cl.Kube, t, in.Metric, time.Now(), time.Hour)
		if err != nil {
			return fail(err)
		}
		if n == 0 {
			return text(fmt.Sprintf("No series of %s in the last hour.", in.Metric))
		}
		return text(sanitize.Truncate(renderLabels(in.Metric, labels, n, in.Label), "name one label with `label`, or use a narrower selector"))
	}
	metrics, noHelp, err := prom.Metrics(c.ctx, c.cl.Kube, t, in.Keyword)
	if err != nil {
		return fail(err)
	}
	if len(metrics) == 0 {
		return text(fmt.Sprintf("No metric name contains %q.", in.Keyword))
	}
	limit := clampLimit(in.Limit)
	var rows [][]string
	for _, m := range metrics[:min(len(metrics), limit)] {
		rows = append(rows, []string{m.Name, dash(m.Type), dash(kube.OneLine(m.Help, 160))})
	}
	out := renderTable([]string{"METRIC", "TYPE", "HELP"}, rows)
	if len(metrics) > limit {
		out += fmt.Sprintf("... (showing %d of %d metrics — the result is incomplete; use a more specific keyword)\n", limit, len(metrics))
	}
	if noHelp != nil {
		out = fmt.Sprintf("Types and help could not be read: %v\n", noHelp) + out
	}
	return text(sanitize.Truncate(out, "use a more specific keyword"))
}

func renderLabels(metric string, labels []prom.Label, series int, only string) string {
	var rows [][]string
	for _, l := range labels {
		if l.Name == "__name__" || only != "" && l.Name != only {
			continue
		}
		shown := l.Values
		if only == "" && len(shown) > shownValues {
			shown = shown[:shownValues]
		}
		values := strings.Join(shown, ", ")
		if n := len(l.Values) - len(shown); n > 0 {
			values += fmt.Sprintf(", ... %d more", n)
		}
		rows = append(rows, []string{l.Name, strconv.Itoa(len(l.Values)), values})
	}
	if len(rows) == 0 && only != "" {
		return fmt.Sprintf("%s has no label %s.\n", metric, only)
	}
	return fmt.Sprintf("%s: %d series in the last hour\n", metric, series) + renderTable([]string{"LABEL", "VALUES", ""}, rows)
}

// ---- theseus_alerts

type alertsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	State       string `json:"state,omitempty" jsonschema:"firing (default), pending or all"`
	Severity    string `json:"severity,omitempty" jsonschema:"only alerts with this severity label, e.g. critical"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"only alerts with this namespace label"`
	Limit       int    `json:"limit,omitempty" jsonschema:"maximum number of alerts, default 100, max 1000"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) alerts(ctx context.Context, _ *mcp.CallToolRequest, in alertsInput) (*mcp.CallToolResult, any, error) {
	state := strings.ToLower(in.State)
	if state == "" {
		state = "firing"
	}
	if !slices.Contains([]string{"firing", "pending", "all"}, state) {
		return fail(errors.New("state must be firing, pending or all"))
	}
	c, t, cancel, err := s.prometheus(ctx, "theseus_alerts", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	alerts, rules, err := prom.Alerts(c.ctx, c.cl.Kube, t)
	if err != nil {
		return fail(err)
	}
	if rules == 0 && len(alerts) == 0 {
		return text(fmt.Sprintf("Prometheus at %s has no alert rules, so nothing can fire. This does not mean that all is well: use theseus_health.", t))
	}
	alerts = slices.DeleteFunc(alerts, func(a prom.Alert) bool {
		return state != "all" && a.State != state ||
			in.Severity != "" && !strings.EqualFold(a.Labels["severity"], in.Severity) ||
			in.Namespace != "" && a.Labels["namespace"] != in.Namespace
	})
	if len(alerts) == 0 {
		return text(fmt.Sprintf("No matching alerts (state %s); Prometheus at %s has %d alert rules.", state, t, rules))
	}
	return text(sanitize.Truncate(renderAlerts(alerts, clampLimit(in.Limit), time.Now()), "filter by severity or namespace"))
}

func renderAlerts(alerts []prom.Alert, limit int, now time.Time) string {
	rank := func(a prom.Alert) int {
		if i := slices.Index([]string{"critical", "error", "warning", "info", "none"}, strings.ToLower(a.Labels["severity"])); i >= 0 {
			return i
		}
		return 2 // unknown: between error and info
	}
	slices.SortStableFunc(alerts, func(a, b prom.Alert) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		return b.ActiveAt.Compare(a.ActiveAt)
	})
	known := map[string]string{"alertname": "", "severity": "", "namespace": ""}
	var rows [][]string
	for _, a := range alerts[:min(len(alerts), limit)] {
		summary := ""
		for _, k := range []string{"summary", "message", "description"} {
			if summary = a.Annotations[k]; summary != "" {
				break
			}
		}
		rows = append(rows, []string{dash(a.Labels["severity"]), a.State, a.Labels["alertname"], dash(a.Labels["namespace"]),
			duration.HumanDuration(now.Sub(a.ActiveAt)), dash(kube.OneLine(summary, 200)), kube.OneLine(labelString(a.Labels, known), 200)})
	}
	out := renderTable([]string{"SEVERITY", "STATE", "ALERT", "NAMESPACE", "SINCE", "SUMMARY", "LABELS"}, rows)
	if len(alerts) > limit {
		out += fmt.Sprintf("... (showing %d of %d alerts — the result is incomplete; filter by severity or namespace)\n", limit, len(alerts))
	}
	return out
}
