package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/policy"
	"github.com/fqix/kbx/internal/sanitize"
)

const tableAccept = "application/json;as=Table;v=v1;g=meta.k8s.io, application/json"

func registerTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	tool := func(name, title, desc string) *mcp.Tool {
		return &mcp.Tool{Name: name, Title: title, Description: desc, Annotations: ro}
	}
	if enabled["kbx_list_connections"] {
		mcp.AddTool(srv, tool("kbx_list_connections", "List connections",
			"List the Kubernetes connections exposed to MCP: name, mode, environment, whether it is production or read-only, and a note. "+
				"Pass the name as `connection` to the other tools. If two connections look alike (e.g. dev and prod), ask the user which one to use."),
			s.listConnections)
	}
	if enabled["kbx_api_resources"] {
		mcp.AddTool(srv, tool("kbx_api_resources", "Find resource types",
			"Search the resource types the cluster serves, including CRDs, by name, kind, short name or group. "+
				"Use it to find the right `resource` for kbx_get instead of guessing."),
			s.apiResources)
	}
	if enabled["kbx_get"] {
		mcp.AddTool(srv, tool("kbx_get", "Get resources",
			"List resources or get one by name. Output `table` (default, the same columns as kubectl get) or `yaml` (managedFields removed, Secret values masked). "+
				"Namespaced resources default to the connection's default namespace; set all_namespaces for all. "+
				"At most `limit` items (default 100, max 1000); an incomplete result says so."),
			s.get)
	}
	if enabled["kbx_describe"] {
		mcp.AddTool(srv, tool("kbx_describe", "Describe a resource",
			"Show one object as YAML (managedFields removed, Secret values masked) followed by its events."),
			s.describe)
	}
	if enabled["kbx_events"] {
		mcp.AddTool(srv, tool("kbx_events", "List events",
			"List events, newest first, optionally filtered by involved object kind/name, type (Normal or Warning) and age (`since`, e.g. 1h). Default 100, max 1000."),
			s.events)
	}
	if enabled["kbx_logs"] {
		mcp.AddTool(srv, tool("kbx_logs", "Container logs",
			"Get the last lines of a container's log (tail default 200, max 2000; no follow). Set previous for the last terminated container. "+
				"Name the container for multi-container pods."),
			s.logs)
	}
	if enabled["kbx_top"] {
		mcp.AddTool(srv, tool("kbx_top", "Resource usage",
			"Show CPU and memory usage of nodes or pods from metrics-server (metrics.k8s.io)."),
			s.top)
	}
	if enabled["kbx_explain"] {
		mcp.AddTool(srv, tool("kbx_explain", "Explain fields",
			"Describe a resource type or one of its fields from the cluster's OpenAPI schema, e.g. resource=deployments field_path=spec.strategy."),
			s.explain)
	}
}

func text(s string) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}, nil, nil
}

func fail(err error) (*mcp.CallToolResult, any, error) { return nil, nil, mapError(err) }

// ---- kbx_list_connections

type listConnectionsInput struct{}

func (s *Server) listConnections(_ context.Context, _ *mcp.CallToolRequest, _ listConnectionsInput) (*mcp.CallToolResult, any, error) {
	cfg, pol, err := s.loadPolicy("kbx_list_connections")
	if err != nil {
		return fail(err)
	}
	var rows [][]string
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		if !pol.ConnectionAllowed(c.ID) {
			continue
		}
		rows = append(rows, []string{c.Name, c.Mode, via(c), dash(c.Env), yesNo(c.Production), yesNo(pol.ConnectionReadOnly(c)), dash(c.DefaultNamespace), oneLine(c.Note, 120)})
	}
	if len(rows) == 0 {
		return text("No connections are exposed to MCP. Enable them in kbx under Settings > MCP.")
	}
	return text(renderTable([]string{"NAME", "MODE", "VIA", "ENV", "PRODUCTION", "READ-ONLY", "DEFAULT NAMESPACE", "NOTE"}, rows))
}

// via names the remote host without revealing addresses or credentials.
func via(c *model.Connection) string {
	switch {
	case c.Mode == model.ModeSSHRemote && c.SSH != nil:
		return "ssh " + c.SSH.Host
	case c.Mode == model.ModeTshRemote && c.Tsh != nil:
		if c.Tsh.Cluster != "" {
			return "tsh " + c.Tsh.Node + "@" + c.Tsh.Cluster
		}
		return "tsh " + c.Tsh.Node
	default:
		return "-"
	}
}

// ---- kbx_api_resources

type apiResourcesInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Keyword     string `json:"keyword,omitempty" jsonschema:"case-insensitive match on name, kind, short name, group or category; empty lists all"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) apiResources(ctx context.Context, _ *mcp.CallToolRequest, in apiResourcesInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_api_resources", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	c.cl.Discovery.Invalidate() // pick up CRDs installed since the last call
	var lists []*metav1.APIResourceList
	err = runCtx(c.ctx, func() error {
		var derr error
		lists, derr = discovery.ServerPreferredResources(c.cl.Discovery)
		return derr
	})
	note := ""
	if err != nil {
		if !discovery.IsGroupDiscoveryFailedError(err) || len(lists) == 0 {
			return fail(err)
		}
		note = "\nnote: some API groups could not be discovered: " + err.Error()
	}
	kw := strings.ToLower(in.Keyword)
	var rows [][]string
	for _, l := range lists {
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") {
				continue
			}
			hay := strings.ToLower(strings.Join(append(append([]string{r.Name, r.Kind, l.GroupVersion}, r.ShortNames...), r.Categories...), " "))
			if kw != "" && !strings.Contains(hay, kw) {
				continue
			}
			rows = append(rows, []string{r.Name, dash(strings.Join(r.ShortNames, ",")), l.GroupVersion, fmt.Sprint(r.Namespaced), r.Kind, strings.Join(r.Verbs, ",")})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][2]+rows[i][0] < rows[j][2]+rows[j][0] })
	if len(rows) == 0 {
		return text(fmt.Sprintf("No resource types match %q.%s", in.Keyword, note))
	}
	out := renderTable([]string{"NAME", "SHORTNAMES", "APIVERSION", "NAMESPACED", "KIND", "VERBS"}, rows)
	return text(sanitize.Truncate(out, "use a more specific keyword") + note)
}

// ---- kbx_get

type getInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Resource      string `json:"resource" jsonschema:"resource type, e.g. pods, deploy, deployments.apps or a CRD plural"`
	Name          string `json:"name,omitempty" jsonschema:"object name; empty lists objects"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"list across all namespaces"`
	LabelSelector string `json:"label_selector,omitempty" jsonschema:"label selector, e.g. app=web"`
	FieldSelector string `json:"field_selector,omitempty" jsonschema:"field selector, e.g. status.phase=Running"`
	Output        string `json:"output,omitempty" jsonschema:"table (default) or yaml"`
	Limit         int    `json:"limit,omitempty" jsonschema:"maximum number of items, default 100, max 1000"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) get(ctx context.Context, _ *mcp.CallToolRequest, in getInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_get", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	r, err := resolveResource(c.cl, in.Resource)
	if err != nil {
		return fail(err)
	}
	ns := c.namespace(r, in.Namespace, in.AllNamespaces)
	if in.Name != "" && r.Namespaced && ns == "" {
		return fail(fmt.Errorf("getting %s by name needs a namespace", r.GVR.Resource))
	}
	if err := c.pol.CheckResource(c.conn, r.policyResource(), ns); err != nil {
		return fail(err)
	}
	limit := clampLimit(in.Limit)
	switch strings.ToLower(in.Output) {
	case "", "table":
		out, err := c.getTable(r, ns, in, limit)
		if err != nil {
			return fail(err)
		}
		return text(out)
	case "yaml":
		out, err := c.getYAML(r, ns, in, limit)
		if err != nil {
			return fail(err)
		}
		return text(out)
	default:
		return fail(fmt.Errorf("output must be table or yaml"))
	}
}

// namespace picks the namespace for a namespaced resource: the given one, all
// namespaces (""), or the connection's default.
func (c *call) namespace(r resolved, ns string, all bool) string {
	if !r.Namespaced || all {
		return ""
	}
	if ns != "" {
		return ns
	}
	if c.conn.DefaultNamespace != "" {
		return c.conn.DefaultNamespace
	}
	return "default"
}

func (c *call) getTable(r resolved, ns string, in getInput, limit int) (string, error) {
	req := c.cl.Kube.Discovery().RESTClient().Get().AbsPath(r.apiPath(ns, in.Name)).
		SetHeader("Accept", tableAccept).Param("includeObject", "Metadata")
	if in.Name == "" {
		req = req.Param("limit", fmt.Sprint(limit))
		if in.LabelSelector != "" {
			req = req.Param("labelSelector", in.LabelSelector)
		}
		if in.FieldSelector != "" {
			req = req.Param("fieldSelector", in.FieldSelector)
		}
	}
	raw, err := req.Do(c.ctx).Raw()
	if err != nil {
		return "", err
	}
	var tbl metav1.Table
	if err := json.Unmarshal(raw, &tbl); err != nil || tbl.Kind != "Table" {
		return "", fmt.Errorf("the server did not return a table for %s; use output=yaml", r.GVR.Resource)
	}
	if len(tbl.Rows) == 0 {
		return fmt.Sprintf("No %s found%s.", r.GVR.Resource, inNamespace(r, ns)), nil
	}
	withNS := r.Namespaced && ns == ""
	var headers []string
	var cols []int
	if withNS {
		headers = append(headers, "NAMESPACE")
	}
	for i, col := range tbl.ColumnDefinitions {
		if col.Priority == 0 {
			headers = append(headers, strings.ToUpper(col.Name))
			cols = append(cols, i)
		}
	}
	rows := make([][]string, 0, len(tbl.Rows))
	for _, row := range tbl.Rows {
		var cells []string
		if withNS {
			cells = append(cells, rowNamespace(row))
		}
		for _, i := range cols {
			if i < len(row.Cells) {
				cells = append(cells, cell(row.Cells[i]))
			}
		}
		rows = append(rows, cells)
	}
	out := renderTable(headers, rows)
	if tbl.Continue != "" {
		out += moreNotice(len(tbl.Rows), tbl.RemainingItemCount)
	}
	return sanitize.Truncate(out, "narrow it with label_selector or field_selector"), nil
}

func (c *call) getYAML(r resolved, ns string, in getInput, limit int) (string, error) {
	ri := c.resourceClient(r, ns)
	show := c.pol.ShowSecretValues(c.conn)
	if in.Name != "" {
		obj, err := ri.Get(c.ctx, in.Name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		sanitize.Object(obj, show)
		return toYAML(obj.Object)
	}
	list, err := ri.List(c.ctx, metav1.ListOptions{Limit: int64(limit), LabelSelector: in.LabelSelector, FieldSelector: in.FieldSelector})
	if err != nil {
		return "", err
	}
	if len(list.Items) == 0 {
		return fmt.Sprintf("No %s found%s.", r.GVR.Resource, inNamespace(r, ns)), nil
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		sanitize.Object(&list.Items[i], show)
		items = append(items, list.Items[i].Object)
	}
	out, err := toYAML(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
	if err != nil {
		return "", err
	}
	if list.GetContinue() != "" {
		out += moreNotice(len(list.Items), list.GetRemainingItemCount())
	}
	return sanitize.Truncate(out, "get fewer objects, or one by name"), nil
}

func (c *call) resourceClient(r resolved, ns string) dynamic.ResourceInterface {
	ri := c.cl.Dynamic.Resource(r.GVR)
	if r.Namespaced && ns != "" {
		return ri.Namespace(ns)
	}
	return ri
}

// ---- kbx_describe

type describeInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Resource    string `json:"resource" jsonschema:"resource type, e.g. pods, deploy, deployments.apps or a CRD plural"`
	Name        string `json:"name" jsonschema:"object name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) describe(ctx context.Context, _ *mcp.CallToolRequest, in describeInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_describe", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	r, err := resolveResource(c.cl, in.Resource)
	if err != nil {
		return fail(err)
	}
	ns := c.namespace(r, in.Namespace, false)
	if err := c.pol.CheckResource(c.conn, r.policyResource(), ns); err != nil {
		return fail(err)
	}
	obj, err := c.resourceClient(r, ns).Get(c.ctx, in.Name, metav1.GetOptions{})
	if err != nil {
		return fail(err)
	}
	sanitize.Object(obj, c.pol.ShowSecretValues(c.conn))
	body, err := toYAML(obj.Object)
	if err != nil {
		return fail(err)
	}
	evNS := obj.GetNamespace() // "" for cluster-scoped objects: search all namespaces
	evSection := "Events:\n"
	if perr := c.pol.CheckResource(c.conn, policy.Resource{Resource: "events", Namespaced: true}, evNS); perr != nil {
		evSection += "  (not shown: " + perr.Error() + ")\n"
	} else {
		evs, err := c.cl.Kube.CoreV1().Events(evNS).List(c.ctx, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + string(obj.GetUID())})
		switch {
		case err != nil:
			evSection += "  (failed to list events: " + mapError(err).Error() + ")\n"
		case len(evs.Items) == 0:
			evSection += "  <none>\n"
		default:
			evSection += renderEvents(evs.Items, false, 50)
		}
	}
	return text(sanitize.Truncate(body+"---\n"+evSection, "use kbx_get with output=yaml for the object, or kbx_events for events"))
}

// ---- kbx_events

type eventsInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"list across all namespaces"`
	Kind          string `json:"kind,omitempty" jsonschema:"involved object kind, e.g. Pod"`
	Name          string `json:"name,omitempty" jsonschema:"involved object name"`
	Type          string `json:"type,omitempty" jsonschema:"Normal or Warning"`
	Since         string `json:"since,omitempty" jsonschema:"only events newer than this, e.g. 30m or 2h"`
	Limit         int    `json:"limit,omitempty" jsonschema:"maximum number of events, default 100, max 1000"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) events(ctx context.Context, _ *mcp.CallToolRequest, in eventsInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_events", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	evRes := resolved{Namespaced: true}
	evRes.GVR.Resource = "events"
	ns := c.namespace(evRes, in.Namespace, in.AllNamespaces)
	if err := c.pol.CheckResource(c.conn, evRes.policyResource(), ns); err != nil {
		return fail(err)
	}
	var cutoff time.Time
	if in.Since != "" {
		d, err := time.ParseDuration(in.Since)
		if err != nil {
			return fail(fmt.Errorf("invalid since %q: use a duration such as 30m or 2h", in.Since))
		}
		cutoff = time.Now().Add(-d)
	}
	var sel []string
	for k, v := range map[string]string{"involvedObject.kind": in.Kind, "involvedObject.name": in.Name, "type": in.Type} {
		if v != "" {
			sel = append(sel, k+"="+v)
		}
	}
	sort.Strings(sel)
	list, err := c.cl.Kube.CoreV1().Events(ns).List(c.ctx, metav1.ListOptions{FieldSelector: strings.Join(sel, ","), Limit: maxLimit})
	if err != nil {
		return fail(err)
	}
	items := list.Items[:0]
	for _, e := range list.Items {
		if cutoff.IsZero() || eventTime(e).After(cutoff) {
			items = append(items, e)
		}
	}
	if len(items) == 0 {
		return text("No events found.")
	}
	out := renderEvents(items, ns == "", clampLimit(in.Limit))
	if list.Continue != "" {
		out += fmt.Sprintf("... (only the first %d events were fetched; older events may be missing — narrow with namespace, kind, name or type)\n", maxLimit)
	}
	return text(sanitize.Truncate(out, "narrow with namespace, kind, name, type or since"))
}

// renderEvents sorts events newest first and renders at most limit of them.
func renderEvents(items []corev1.Event, withNS bool, limit int) string {
	sort.Slice(items, func(i, j int) bool { return eventTime(items[i]).After(eventTime(items[j])) })
	total := len(items)
	if total > limit {
		items = items[:limit]
	}
	var headers []string
	if withNS {
		headers = append(headers, "NAMESPACE")
	}
	headers = append(headers, "LAST SEEN", "TYPE", "REASON", "OBJECT", "COUNT", "MESSAGE")
	rows := make([][]string, 0, len(items))
	for _, e := range items {
		var row []string
		if withNS {
			row = append(row, e.Namespace)
		}
		count := e.Count
		if count == 0 && e.Series != nil {
			count = e.Series.Count
		}
		row = append(row, age(eventTime(e)), e.Type, e.Reason,
			strings.ToLower(e.InvolvedObject.Kind)+"/"+e.InvolvedObject.Name, fmt.Sprint(max(count, 1)), oneLine(e.Message, 300))
		rows = append(rows, row)
	}
	out := renderTable(headers, rows)
	if total > limit {
		out += fmt.Sprintf("... (showing the newest %d of %d events — the result is incomplete; raise limit or narrow the query)\n", limit, total)
	}
	return out
}

func eventTime(e corev1.Event) time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	case !e.FirstTimestamp.IsZero():
		return e.FirstTimestamp.Time
	default:
		return e.CreationTimestamp.Time
	}
}

// ---- kbx_logs

type logsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Pod         string `json:"pod" jsonschema:"pod name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Container   string `json:"container,omitempty" jsonschema:"container name; required for multi-container pods"`
	Previous    bool   `json:"previous,omitempty" jsonschema:"logs of the previous, terminated container instance"`
	Since       string `json:"since,omitempty" jsonschema:"only lines newer than this, e.g. 10m"`
	Tail        int    `json:"tail,omitempty" jsonschema:"number of last lines, default 200, max 2000"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

const (
	defaultTail = 200
	maxTail     = 2000
)

func (s *Server) logs(ctx context.Context, _ *mcp.CallToolRequest, in logsInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_logs", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	podRes := resolved{Namespaced: true}
	podRes.GVR.Resource = "pods"
	ns := c.namespace(podRes, in.Namespace, false)
	for _, res := range []string{"pods", "pods/log"} {
		if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: res, Namespaced: true}, ns); err != nil {
			return fail(err)
		}
	}
	tail := int64(defaultTail)
	if in.Tail > 0 {
		tail = int64(min(in.Tail, maxTail))
	}
	opts := &corev1.PodLogOptions{Container: in.Container, Previous: in.Previous, TailLines: &tail}
	if in.Since != "" {
		d, err := time.ParseDuration(in.Since)
		if err != nil {
			return fail(fmt.Errorf("invalid since %q: use a duration such as 10m", in.Since))
		}
		secs := int64(d.Seconds())
		opts.SinceSeconds = &secs
	}
	// No server-side LimitBytes: it counts from the start of the tail window and
	// would cut off the newest lines. Keep the newest bytes while streaming instead.
	stream, err := c.cl.Kube.CoreV1().Pods(ns).GetLogs(in.Pod, opts).Stream(c.ctx)
	if err != nil {
		return fail(err)
	}
	defer stream.Close()
	buf := &tailKeeper{max: sanitize.MaxResponseBytes}
	if _, err := io.Copy(buf, stream); err != nil {
		return fail(err)
	}
	if buf.total == 0 {
		return text("(no log lines)")
	}
	out := string(buf.data)
	if buf.total > len(buf.data) {
		if i := strings.IndexByte(out, '\n'); i >= 0 {
			out = out[i+1:] // drop the partial first line
		}
		out = fmt.Sprintf("... (earlier output truncated: showing the last %d KiB of %d KiB — the result is incomplete; lower tail or use since)\n",
			len(out)/1024, buf.total/1024) + out
	}
	return text(out)
}

// tailKeeper keeps only the last max bytes written to it.
type tailKeeper struct {
	max   int
	data  []byte
	total int
}

func (t *tailKeeper) Write(p []byte) (int, error) {
	t.total += len(p)
	t.data = append(t.data, p...)
	if len(t.data) > t.max {
		t.data = append(t.data[:0], t.data[len(t.data)-t.max:]...)
	}
	return len(p), nil
}

// ---- kbx_top

type topInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from kbx_list_connections"`
	Kind          string `json:"kind" jsonschema:"nodes or pods"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"for pods: namespace; empty means the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"for pods: all namespaces"`
	LabelSelector string `json:"label_selector,omitempty" jsonschema:"label selector"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) top(ctx context.Context, _ *mcp.CallToolRequest, in topInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "kbx_top", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	m := c.cl.Metrics.MetricsV1beta1()
	opts := metav1.ListOptions{LabelSelector: in.LabelSelector}
	var rows [][]string
	var headers []string
	switch strings.ToLower(in.Kind) {
	case "nodes", "node":
		if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "nodes"}, ""); err != nil {
			return fail(err)
		}
		list, err := m.NodeMetricses().List(c.ctx, opts)
		if err != nil {
			return fail(metricsError(err))
		}
		headers = []string{"NAME", "CPU", "MEMORY"}
		for _, n := range list.Items {
			rows = append(rows, []string{n.Name, fmt.Sprintf("%dm", n.Usage.Cpu().MilliValue()), fmt.Sprintf("%dMi", n.Usage.Memory().Value()/(1<<20))})
		}
	case "pods", "pod":
		podRes := resolved{Namespaced: true}
		podRes.GVR.Resource = "pods"
		ns := c.namespace(podRes, in.Namespace, in.AllNamespaces)
		if err := c.pol.CheckResource(c.conn, podRes.policyResource(), ns); err != nil {
			return fail(err)
		}
		list, err := m.PodMetricses(ns).List(c.ctx, opts)
		if err != nil {
			return fail(metricsError(err))
		}
		if ns == "" {
			headers = append(headers, "NAMESPACE")
		}
		headers = append(headers, "NAME", "CPU", "MEMORY")
		for _, p := range list.Items {
			var cpu, mem int64
			for _, ct := range p.Containers {
				cpu += ct.Usage.Cpu().MilliValue()
				mem += ct.Usage.Memory().Value()
			}
			row := []string{p.Name, fmt.Sprintf("%dm", cpu), fmt.Sprintf("%dMi", mem/(1<<20))}
			if ns == "" {
				row = append([]string{p.Namespace}, row...)
			}
			rows = append(rows, row)
		}
	default:
		return fail(fmt.Errorf("kind must be nodes or pods"))
	}
	if len(rows) == 0 {
		return text("No metrics found.")
	}
	sort.Slice(rows, func(i, j int) bool { return strings.Join(rows[i], " ") < strings.Join(rows[j], " ") })
	return text(sanitize.Truncate(renderTable(headers, rows), "use a namespace or label_selector"))
}

func metricsError(err error) error {
	if apierrors.IsNotFound(err) || apierrors.IsServiceUnavailable(err) {
		return coded(CodeClusterError, "the metrics API (metrics.k8s.io) is not available; metrics-server may not be installed: "+err.Error())
	}
	return err
}

// ---- helpers

func clampLimit(n int) int {
	if n <= 0 {
		return defaultLimit
	}
	return min(n, maxLimit)
}

func moreNotice(shown int, remaining *int64) string {
	more := "more exist"
	if remaining != nil && *remaining > 0 {
		more = fmt.Sprintf("%d more exist", *remaining)
	}
	return fmt.Sprintf("... (showing %d items, %s — the result is incomplete; narrow it with label_selector or field_selector, or raise limit up to %d)\n", shown, more, maxLimit)
}

func inNamespace(r resolved, ns string) string {
	if r.Namespaced && ns != "" {
		return " in namespace " + ns
	}
	return ""
}

func rowNamespace(row metav1.TableRow) string {
	var m struct {
		Metadata struct {
			Namespace string `json:"namespace"`
		} `json:"metadata"`
	}
	if len(row.Object.Raw) > 0 && json.Unmarshal(row.Object.Raw, &m) == nil {
		return m.Metadata.Namespace
	}
	return ""
}

func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return "<none>"
	case string:
		if t == "" {
			return "<none>"
		}
		return oneLine(t, 200)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprint(int64(t))
		}
		return fmt.Sprint(t)
	default:
		b, _ := json.Marshal(t)
		return oneLine(string(b), 200)
	}
}

func toYAML(v any) (string, error) {
	b, err := yaml.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("render yaml: %w", err)
	}
	return string(b), nil
}

func age(t time.Time) string {
	if t.IsZero() {
		return "<unknown>"
	}
	return duration.HumanDuration(time.Since(t))
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > max {
		return string([]rune(s)[:max]) + "..."
	}
	return s
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// runCtx runs f but returns early when ctx is done (f keeps running in the
// background); for client-go calls that take no context.
func runCtx(ctx context.Context, f func() error) error {
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
