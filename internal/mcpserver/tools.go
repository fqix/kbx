package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

func registerTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	tool := func(name, title, desc string) *mcp.Tool {
		return &mcp.Tool{Name: name, Title: title, Description: desc, Annotations: ro}
	}
	if enabled["theseus_list_connections"] {
		mcp.AddTool(srv, tool("theseus_list_connections", "List connections",
			"List the Kubernetes connections exposed to "+s.opts.Client.Name+": name, mode, environment, whether it is production or read-only, and a note. "+
				"Pass the name as `connection` to the other tools. If two connections look alike (e.g. dev and prod), ask the user which one to use."),
			s.listConnections)
	}
	if enabled["theseus_api_resources"] {
		mcp.AddTool(srv, tool("theseus_api_resources", "Find resource types",
			"Search the resource types the cluster serves, including CRDs, by name, kind, short name or group. "+
				"Use it to find the right `resource` for theseus_get instead of guessing."),
			s.apiResources)
	}
	if enabled["theseus_get"] {
		mcp.AddTool(srv, tool("theseus_get", "Get resources",
			"List resources or get one by name. Output `table` (default, the same columns as kubectl get) or `yaml` (managedFields removed, Secret values masked). "+
				"Namespaced resources default to the connection's default namespace; set all_namespaces for all. "+
				"At most `limit` items (default 100, max 1000); an incomplete result says so and gives the `continue` token of the next page."),
			s.get)
	}
	if enabled["theseus_describe"] {
		mcp.AddTool(srv, tool("theseus_describe", "Describe a resource",
			"Show one object as YAML (managedFields removed, Secret values masked) followed by its events."),
			s.describe)
	}
	if enabled["theseus_events"] {
		mcp.AddTool(srv, tool("theseus_events", "List events",
			"List events, newest first, optionally filtered by involved object kind/name, type (Normal or Warning) and age (`since`, e.g. 1h). Default 100, max 1000."),
			s.events)
	}
	if enabled["theseus_logs"] {
		mcp.AddTool(srv, tool("theseus_logs", "Container logs",
			"Get the last lines of a container's log (tail default 200, max 2000; no follow). Set previous for the last terminated container. "+
				"To find something in a long log, set grep: it searches the whole current log file, or what since selects, and returns the last matching lines. "+
				"Name the container for multi-container pods."),
			s.logs)
	}
	if enabled["theseus_top"] {
		mcp.AddTool(srv, tool("theseus_top", "Resource usage",
			"Show CPU and memory usage of nodes or pods from metrics-server (metrics.k8s.io)."),
			s.top)
	}
	if enabled["theseus_explain"] {
		mcp.AddTool(srv, tool("theseus_explain", "Explain fields",
			"Describe a resource type or one of its fields from the cluster's OpenAPI schema, e.g. resource=deployments field_path=spec.strategy."),
			s.explain)
	}
}

func text(s string) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}, nil, nil
}

func fail(err error) (*mcp.CallToolResult, any, error) { return nil, nil, mapError(err) }

// ---- theseus_list_connections

type listConnectionsInput struct{}

func (s *Server) listConnections(_ context.Context, _ *mcp.CallToolRequest, _ listConnectionsInput) (*mcp.CallToolResult, any, error) {
	cfg, pol, err := s.loadPolicy("theseus_list_connections")
	if err != nil {
		return fail(err)
	}
	var rows [][]string
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		if !pol.ConnectionAllowed(c.ID) {
			continue
		}
		rows = append(rows, []string{c.Name, c.Mode, via(c), dash(c.Env), yesNo(c.Production), yesNo(pol.ConnectionReadOnly(c)), dash(c.DefaultNamespace), kube.OneLine(c.Note, 120)})
	}
	if len(rows) == 0 {
		return text(fmt.Sprintf("No connections are exposed to %s. Enable them in Theseus under %s.", pol.Client().Name, pol.Client().Settings))
	}
	return text(renderTable([]string{"NAME", "MODE", "VIA", "ENV", "PRODUCTION", "READ-ONLY", "DEFAULT NAMESPACE", "NOTE"}, rows))
}

// via names the SSH host without revealing addresses or credentials.
func via(c *model.Connection) string {
	if c.Mode != model.ModeDirect && c.SSH != nil {
		return "ssh " + c.SSH.Host
	}
	return "-"
}

// ---- theseus_api_resources

type apiResourcesInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Keyword     string `json:"keyword,omitempty" jsonschema:"case-insensitive match on name, kind, short name, group or category; empty lists all"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) apiResources(ctx context.Context, _ *mcp.CallToolRequest, in apiResourcesInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_api_resources", in.Connection, in.TimeoutSecs)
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

// ---- theseus_get

type getInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource      string `json:"resource" jsonschema:"resource type, e.g. pods, deploy, deployments.apps or a CRD plural"`
	Name          string `json:"name,omitempty" jsonschema:"object name; empty lists objects"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"list across all namespaces"`
	LabelSelector string `json:"label_selector,omitempty" jsonschema:"label selector, e.g. app=web"`
	FieldSelector string `json:"field_selector,omitempty" jsonschema:"field selector, e.g. status.phase=Running"`
	Output        string `json:"output,omitempty" jsonschema:"table (default) or yaml"`
	Limit         int    `json:"limit,omitempty" jsonschema:"maximum number of items, default 100, max 1000"`
	Continue      string `json:"continue,omitempty" jsonschema:"token from an incomplete result, to get the next page; keep the other arguments the same"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) get(ctx context.Context, _ *mcp.CallToolRequest, in getInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_get", in.Connection, in.TimeoutSecs)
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
	if err := c.pol.CheckResource(c.conn, policyResource(r), ns); err != nil {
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
	tbl, err := kube.FetchTable(c.ctx, c.cl, r, ns, in.Name, kube.ListOptions{Limit: limit, Continue: in.Continue, LabelSelector: in.LabelSelector, FieldSelector: in.FieldSelector})
	if err != nil {
		if errors.Is(err, kube.ErrNoTable) {
			return "", fmt.Errorf("%w; use output=yaml", err)
		}
		return "", err
	}
	if len(tbl.Rows) == 0 {
		if tbl.Continue != "" {
			return emptyPageNotice(r.GVR.Resource, tbl.RemainingItemCount, nextPage(tbl.Continue)+"name a namespace or raise limit"), nil
		}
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
			rowNS, _ := kube.RowMeta(row)
			cells = append(cells, rowNS)
		}
		for _, i := range cols {
			if i < len(row.Cells) {
				cells = append(cells, kube.Cell(row.Cells[i], 200))
			}
		}
		rows = append(rows, cells)
	}
	out := renderTable(headers, rows)
	if tbl.Continue != "" {
		out += moreNotice(len(tbl.Rows), tbl.RemainingItemCount, tbl.Continue)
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
	list, err := ri.List(c.ctx, metav1.ListOptions{Limit: int64(limit), Continue: in.Continue, LabelSelector: in.LabelSelector, FieldSelector: in.FieldSelector})
	if err != nil {
		return "", err
	}
	if len(list.Items) == 0 {
		if list.GetContinue() != "" {
			return emptyPageNotice(r.GVR.Resource, list.GetRemainingItemCount(), nextPage(list.GetContinue())+"name a namespace or raise limit"), nil
		}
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
		out += moreNotice(len(list.Items), list.GetRemainingItemCount(), list.GetContinue())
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

// ---- theseus_describe

type describeInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource" jsonschema:"resource type, e.g. pods, deploy, deployments.apps or a CRD plural"`
	Name        string `json:"name" jsonschema:"object name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) describe(ctx context.Context, _ *mcp.CallToolRequest, in describeInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_describe", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	r, err := resolveResource(c.cl, in.Resource)
	if err != nil {
		return fail(err)
	}
	ns := c.namespace(r, in.Namespace, false)
	if err := c.pol.CheckResource(c.conn, policyResource(r), ns); err != nil {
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
	return text(sanitize.Truncate(body+"---\n"+evSection, "use theseus_get with output=yaml for the object, or theseus_events for events"))
}

// ---- theseus_events

type eventsInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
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
	c, cancel, err := s.begin(ctx, "theseus_events", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	evRes := resolved{Namespaced: true}
	evRes.GVR.Resource = "events"
	ns := c.namespace(evRes, in.Namespace, in.AllNamespaces)
	if err := c.pol.CheckResource(c.conn, policyResource(evRes), ns); err != nil {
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
		if list.Continue != "" {
			return text(emptyPageNotice("events", list.RemainingItemCount, "narrow with namespace, kind, name or type"))
		}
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
			strings.ToLower(e.InvolvedObject.Kind)+"/"+e.InvolvedObject.Name, fmt.Sprint(max(count, 1)), kube.OneLine(e.Message, 300))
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

// ---- theseus_logs

type logsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Pod         string `json:"pod" jsonschema:"pod name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Container   string `json:"container,omitempty" jsonschema:"container name; required for multi-container pods"`
	Previous    bool   `json:"previous,omitempty" jsonschema:"logs of the previous, terminated container instance"`
	Since       string `json:"since,omitempty" jsonschema:"only lines newer than this, e.g. 10m"`
	Grep        string `json:"grep,omitempty" jsonschema:"only lines that match this regular expression (RE2), e.g. (?i)error|timeout"`
	Tail        int    `json:"tail,omitempty" jsonschema:"number of last lines, or of last matching lines with grep; default 200, max 2000"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

const (
	defaultTail = 200
	maxTail     = 2000

	// Container runtimes store a long line in pieces, of 16 KiB or, by CRI-O, 8 KiB,
	// and the kubelet counts those for tailLines. This is how many more of them than
	// lines there can be in a response.
	linePieces = sanitize.MaxResponseBytes / (8 << 10)
)

func (s *Server) logs(ctx context.Context, _ *mcp.CallToolRequest, in logsInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_logs", in.Connection, in.TimeoutSecs)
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
	tail := defaultTail
	if in.Tail > 0 {
		tail = min(in.Tail, maxTail)
	}
	opts := &corev1.PodLogOptions{Container: in.Container, Previous: in.Previous}
	var grep *regexp.Regexp
	if in.Grep != "" {
		var err error
		if grep, err = regexp.Compile(in.Grep); err != nil {
			return fail(fmt.Errorf("invalid grep: %w", err))
		}
	} else {
		more := int64(tail) + 1 + linePieces // one more line tells whether there are earlier ones
		opts.TailLines = &more
	}
	if in.Since != "" {
		d, err := time.ParseDuration(in.Since)
		if err != nil {
			return fail(fmt.Errorf("invalid since %q: use a duration such as 10m", in.Since))
		}
		secs := int64(d.Seconds())
		opts.SinceSeconds = &secs
	}
	// No server-side LimitBytes: it counts from the start of the tail window and
	// would cut off the newest lines. Keep the newest lines while streaming instead.
	stream, err := c.cl.Kube.CoreV1().Pods(ns).GetLogs(in.Pod, opts).Stream(c.ctx)
	if err != nil {
		return fail(err)
	}
	defer stream.Close()
	l, err := readLog(stream, grep, tail)
	if err != nil && (grep == nil || l.total == 0 || !errors.Is(err, context.DeadlineExceeded)) {
		return fail(err)
	}
	return text(l.render(grep != nil, tail, err != nil))
}

// logLines are the last lines of a log, or the last that match a pattern.
type logLines struct {
	lines   []string
	size    int // of lines, with their line breaks
	total   int // lines read
	matched int
	long    int // lines longer than sanitize.MaxResponseBytes, which are cut there
}

// readLog reads a log to its end and keeps the last tail lines that match grep,
// as far as they fit into a response. What it read before an error is returned too.
func readLog(r io.Reader, grep *regexp.Regexp, tail int) (*logLines, error) {
	l := &logLines{}
	br := bufio.NewReaderSize(r, sanitize.MaxResponseBytes)
	for {
		line, err := br.ReadSlice('\n')
		if len(line) > 0 {
			l.total++
			if err == bufio.ErrBufferFull {
				l.long++
			}
			if grep == nil || grep.Match(bytes.TrimSuffix(line, []byte("\n"))) {
				l.add(string(bytes.TrimSuffix(line, []byte("\n"))), tail)
			}
		}
		for err == bufio.ErrBufferFull { // the rest of a long line
			_, err = br.ReadSlice('\n')
		}
		if err == io.EOF {
			return l, nil
		}
		if err != nil {
			return l, err
		}
	}
}

func (l *logLines) add(line string, tail int) {
	l.matched++
	l.lines, l.size = append(l.lines, line), l.size+len(line)+1
	for len(l.lines) > tail || l.size > sanitize.MaxResponseBytes && len(l.lines) > 1 {
		l.size -= len(l.lines[0]) + 1
		l.lines = l.lines[1:]
	}
}

// render puts what is missing from the lines before them.
func (l *logLines) render(grep bool, tail int, timedOut bool) string {
	if l.total == 0 {
		return "(no log lines)"
	}
	var notes []string
	switch {
	case grep && l.matched == 0:
		notes = append(notes, fmt.Sprintf("none of %d lines matches", l.total))
	case grep:
		notes = append(notes, fmt.Sprintf("%d of %d lines match", l.matched, l.total))
	}
	if n := len(l.lines); n < min(l.matched, tail) {
		notes = append(notes, fmt.Sprintf("only the last %d are shown, more do not fit into %d KiB — the result is incomplete; lower tail or use a narrower grep", n, sanitize.MaxResponseBytes/1024))
	} else if n < l.matched && grep {
		notes = append(notes, fmt.Sprintf("only the last %d are shown; raise tail (max %d) or use a narrower grep", n, maxTail))
	} else if n < l.matched {
		notes = append(notes, fmt.Sprintf("only the last %d lines are shown, there are earlier ones; raise tail (max %d) or search all of them with grep", n, maxTail))
	}
	if l.long > 0 {
		notes = append(notes, fmt.Sprintf("lines longer than %d KiB: %d, read only up to there", sanitize.MaxResponseBytes/1024, l.long))
	}
	if timedOut {
		notes = append(notes, "the time ran out before the newest lines were searched — the result is incomplete; raise timeout_secs (max 60) or use since")
	}
	out := strings.Join(l.lines, "\n")
	if len(notes) == 0 {
		return out
	}
	return strings.TrimSuffix("... ("+strings.Join(notes, "; ")+")\n"+out, "\n")
}

// tailKeeper keeps only the last max bytes written to it. A command that is
// given up may still write while its output is read.
type tailKeeper struct {
	mu    sync.Mutex
	max   int
	data  []byte
	total int
}

func (t *tailKeeper) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.total += len(p)
	t.data = append(t.data, p...)
	if len(t.data) > t.max {
		t.data = append(t.data[:0], t.data[len(t.data)-t.max:]...)
	}
	return len(p), nil
}

// kept returns a copy of what was kept, and how much was written.
func (t *tailKeeper) kept() ([]byte, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.data), t.total
}

// ---- theseus_top

type topInput struct {
	Connection    string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Kind          string `json:"kind" jsonschema:"nodes or pods"`
	Namespace     string `json:"namespace,omitempty" jsonschema:"for pods: namespace; empty means the connection's default namespace"`
	AllNamespaces bool   `json:"all_namespaces,omitempty" jsonschema:"for pods: all namespaces"`
	LabelSelector string `json:"label_selector,omitempty" jsonschema:"label selector"`
	TimeoutSecs   int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) top(ctx context.Context, _ *mcp.CallToolRequest, in topInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_top", in.Connection, in.TimeoutSecs)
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
		if err := c.pol.CheckResource(c.conn, policyResource(podRes), ns); err != nil {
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

// emptyPageNotice says that a page without items is not the end of the list: a
// proxy such as Teleport drops what the user may not see after the API server
// has cut the page, and events are filtered by age here.
func emptyPageNotice(what string, remaining *int64, hint string) string {
	more := "more exist"
	if remaining != nil && *remaining > 0 {
		more = fmt.Sprintf("%d more exist", *remaining)
	}
	return fmt.Sprintf("No %s in the first part of the list, but %s that were not checked — the result is incomplete; %s.\n", what, more, hint)
}

// nextPage tells how to get the page after a token.
func nextPage(token string) string { return "for the next page set continue=" + token + "; or " }

func moreNotice(shown int, remaining *int64, token string) string {
	more := "more exist"
	if remaining != nil && *remaining > 0 {
		more = fmt.Sprintf("%d more exist", *remaining)
	}
	return fmt.Sprintf("... (showing %d items, %s — the result is incomplete; %snarrow it with label_selector or field_selector, or raise limit up to %d)\n", shown, more, nextPage(token), maxLimit)
}

func inNamespace(r resolved, ns string) string {
	if r.Namespaced && ns != "" {
		return " in namespace " + ns
	}
	return ""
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
