package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// Tools that ask a node's kubelet: theseus_node_stats and theseus_node_logs.

func registerNodeTools(srv *mcp.Server, s *Server, enabled map[string]bool) {
	ro := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	if enabled["theseus_node_stats"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_node_stats", Title: "Node statistics", Annotations: ro, Description: "What a node's kubelet measures now, beyond theseus_top: CPU, memory, disk and inode usage, processes, network errors and pressure stall information (PSI: how long tasks waited for CPU, memory or I/O), " +
			"the pods that use the most, and volumes that are nearly full. Use it for evictions, full disks and slow nodes. Needs the permission to get nodes/proxy."}, s.nodeStats)
	}
	if enabled["theseus_node_logs"] {
		mcp.AddTool(srv, &mcp.Tool{Name: "theseus_node_logs", Title: "Node logs", Annotations: ro, Description: "Get the last lines of the log of a node's system service, e.g. query=kubelet or containerd, or of a file or directory under /var/log, e.g. query=/ or /pods/. " +
			"Services need log queries turned on in the kubelet. Needs the permission to get nodes/proxy. For containers use theseus_logs."}, s.nodeLogs)
	}
}

// kubelet begins a call to a node's kubelet, whose API is about all pods of
// the node.
func (s *Server) kubelet(ctx context.Context, tool, conn, node string, timeoutSecs int, also ...policy.Resource) (*call, context.CancelFunc, error) {
	if node == "" {
		return nil, nil, errors.New("name the node")
	}
	if strings.ContainsAny(node, "/?#%") {
		return nil, nil, fmt.Errorf("invalid node name %q", node)
	}
	c, cancel, err := s.begin(ctx, tool, conn, timeoutSecs)
	if err != nil {
		return nil, nil, err
	}
	err = c.checkWholeCluster()
	if err == nil {
		err = c.pol.CheckResource(c.conn, policy.Resource{Resource: "nodes/proxy"}, "")
	}
	for _, r := range also {
		if err == nil {
			err = c.pol.CheckResource(c.conn, r, "")
		}
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return c, cancel, nil
}

// ---- theseus_node_stats

type nodeStatsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Node        string `json:"node" jsonschema:"node name"`
	Top         int    `json:"top,omitempty" jsonschema:"how many pods to show for each of CPU, memory and disk, default 5, max 50"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) nodeStats(ctx context.Context, _ *mcp.CallToolRequest, in nodeStatsInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.kubelet(ctx, "theseus_node_stats", in.Connection, in.Node, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	sum, err := kube.NodeStats(c.ctx, c.cl.Kube, in.Node)
	if err != nil {
		return fail(err)
	}
	top := 5
	if in.Top > 0 {
		top = min(in.Top, 50)
	}
	return text(sanitize.Truncate(renderNodeStats(sum, top), "lower top"))
}

// volumeFull is the share of a volume in use from which it is shown.
const volumeFull = 0.8

func renderNodeStats(s kube.NodeSummary, top int) string {
	var b strings.Builder
	n := s.Node
	fmt.Fprintf(&b, "Node %s, kubelet statistics (pressure: share of time in which tasks waited for the resource):\n", n.NodeName)
	var rows [][]string
	add := func(name, value string) { rows = append(rows, []string{name, value}) }
	if n.CPU != nil && n.CPU.UsageNanoCores != nil {
		add("cpu", milli(*n.CPU.UsageNanoCores)+" in use"+pressure(n.CPU.PSI))
	}
	if n.Memory != nil && n.Memory.WorkingSetBytes != nil {
		v := mebi(*n.Memory.WorkingSetBytes) + " working set"
		if n.Memory.AvailableBytes != nil {
			v += ", " + mebi(*n.Memory.AvailableBytes) + " available"
		}
		add("memory", v+pressure(n.Memory.PSI))
	}
	if n.IO != nil && n.IO.PSI != nil {
		add("io", strings.TrimPrefix(pressure(n.IO.PSI), "; "))
	}
	if n.Swap != nil && n.Swap.UsageBytes != nil && *n.Swap.UsageBytes > 0 {
		add("swap", mebi(*n.Swap.UsageBytes)+" in use")
	}
	add("root disk", disk(n.FS))
	if n.Runtime != nil {
		add("image disk", disk(n.Runtime.ImageFS))
	}
	if n.Rlimit != nil && n.Rlimit.Running != nil && n.Rlimit.MaxPID != nil {
		add("processes", fmt.Sprintf("%d of %d", *n.Rlimit.Running, *n.Rlimit.MaxPID))
	}
	if n.Network != nil && n.Network.RxErrors != nil && n.Network.TxErrors != nil {
		add("network errors", fmt.Sprintf("%d received, %d sent since the node started", *n.Network.RxErrors, *n.Network.TxErrors))
	}
	b.WriteString(renderTable([]string{"RESOURCE", "USAGE"}, rows))

	type use struct {
		pod string
		v   uint64
	}
	var cpu, mem, fs []use
	var full [][]string
	for _, p := range s.Pods {
		name := p.PodRef.Namespace + "/" + p.PodRef.Name
		if p.CPU != nil && p.CPU.UsageNanoCores != nil {
			cpu = append(cpu, use{name, *p.CPU.UsageNanoCores})
		}
		if p.Memory != nil && p.Memory.WorkingSetBytes != nil {
			mem = append(mem, use{name, *p.Memory.WorkingSetBytes})
		}
		if p.EphemeralStorage != nil && p.EphemeralStorage.UsedBytes != nil {
			fs = append(fs, use{name, *p.EphemeralStorage.UsedBytes})
		}
		for _, v := range p.Volumes {
			// others live on the node's own disk, shown above
			if v.PVC != nil && v.UsedBytes != nil && v.CapacityBytes != nil && *v.CapacityBytes > 0 && float64(*v.UsedBytes) >= volumeFull*float64(*v.CapacityBytes) {
				full = append(full, []string{name, v.PVC.Name, disk(&v.FSStats)})
			}
		}
	}
	for _, l := range []struct {
		title  string // follows "Pods that use the most"
		uses   []use
		format func(uint64) string
	}{{"CPU", cpu, milli}, {"memory (working set)", mem, mebi}, {"disk of the node (logs, writable layers, emptyDir)", fs, mebi}} {
		if len(l.uses) == 0 {
			continue
		}
		slices.SortStableFunc(l.uses, func(a, b use) int { return cmp.Compare(b.v, a.v) })
		var rows [][]string
		for _, u := range l.uses[:min(len(l.uses), top)] {
			rows = append(rows, []string{u.pod, l.format(u.v)})
		}
		fmt.Fprintf(&b, "\nPods that use the most %s, %d of %d:\n%s", l.title, len(rows), len(l.uses), renderTable([]string{"POD", "USED"}, rows))
	}
	if len(full) > 0 {
		fmt.Fprintf(&b, "\nVolumes at least %.0f%% full:\n%s", volumeFull*100, renderTable([]string{"POD", "CLAIM", "USAGE"}, full))
	}
	return b.String()
}

func milli(nano uint64) string { return fmt.Sprintf("%dm", (nano+500_000)/1_000_000) }
func mebi(n uint64) string     { return fmt.Sprintf("%dMi", n>>20) }

func disk(f *kube.FSStats) string {
	if f == nil || f.CapacityBytes == nil || f.AvailableBytes == nil || *f.CapacityBytes == 0 {
		return "-"
	}
	v := fmt.Sprintf("%.0f%% full, %s of %s available", 100-100*float64(*f.AvailableBytes)/float64(*f.CapacityBytes), mebi(*f.AvailableBytes), mebi(*f.CapacityBytes))
	if f.Inodes != nil && f.InodesFree != nil && *f.Inodes > 0 {
		v += fmt.Sprintf(", inodes %.0f%% used", 100-100*float64(*f.InodesFree)/float64(*f.Inodes))
	}
	return v
}

// pressure is the share of time in which some task waited for the resource.
func pressure(p *kube.PSI) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("; pressure %.1f%% in the last minute, %.1f%% in the last 5", p.Some.Avg60, p.Some.Avg300)
}

// ---- theseus_node_logs

type nodeLogsInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Node        string `json:"node" jsonschema:"node name"`
	Query       string `json:"query" jsonschema:"a system service such as kubelet or containerd, or a path under /var/log starting with /"`
	Tail        int    `json:"tail,omitempty" jsonschema:"number of last lines, default 200, max 2000"`
	Since       string `json:"since,omitempty" jsonschema:"services only: lines newer than this, e.g. 10m"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) nodeLogs(ctx context.Context, _ *mcp.CallToolRequest, in nodeLogsInput) (*mcp.CallToolResult, any, error) {
	if in.Query == "" {
		return fail(errors.New("query names a service such as kubelet, or a path under /var/log"))
	}
	var since time.Duration
	if in.Since != "" {
		var err error
		if since, err = time.ParseDuration(in.Since); err != nil {
			return fail(fmt.Errorf("invalid since %q: use a duration such as 10m", in.Since))
		}
	}
	// the logs of all containers are under /var/log too
	c, cancel, err := s.kubelet(ctx, "theseus_node_logs", in.Connection, in.Node, in.TimeoutSecs, policy.Resource{Resource: "pods/log", Namespaced: true})
	if err != nil {
		return fail(err)
	}
	defer cancel()
	tail := defaultTail
	if in.Tail > 0 {
		tail = min(in.Tail, maxTail)
	}
	out, err := kube.NodeLog(c.ctx, c.cl.Kube, in.Node, in.Query, tail, since)
	if err != nil {
		return fail(err)
	}
	if strings.TrimSpace(out) == "" {
		return text("(no log lines)")
	}
	return text(keepEnd(out, sanitize.MaxResponseBytes))
}

// keepEnd keeps the last lines of a log up to max bytes.
func keepEnd(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[len(s)-max:]
	if i := strings.IndexByte(cut, '\n'); i >= 0 {
		cut = cut[i+1:]
	}
	return fmt.Sprintf("... (earlier output truncated: showing the last %d KiB of %d KiB — the result is incomplete; lower tail)\n", len(cut)/1024, len(s)/1024) + cut
}
