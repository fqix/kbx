package mcpserver

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/prom"
	"github.com/fqix/theseus/internal/sanitize"
)

// ---- theseus_gpus

// maxGPUObjects caps the nodes and the pods listed, as the GUI does.
const maxGPUObjects = 20000

type gpusInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) gpus(ctx context.Context, _ *mcp.CallToolRequest, in gpusInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_gpus", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	// the pods of all namespaces: a connection limited to namespaces is refused here
	if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "nodes"}, ""); err != nil {
		return fail(err)
	}
	if err := c.pol.CheckResource(c.conn, policy.Resource{Resource: "pods", Namespaced: true}, ""); err != nil {
		return fail(err)
	}
	// DRA is read only where the policy lets every kind of it be read
	var draDenied error
	for _, r := range []policy.Resource{
		{Resource: "resourceclaims", Group: "resource.k8s.io", Namespaced: true},
		{Resource: "resourceclaimtemplates", Group: "resource.k8s.io", Namespaced: true},
		{Resource: "resourceslices", Group: "resource.k8s.io"},
		{Resource: "deviceclasses", Group: "resource.k8s.io"},
	} {
		if err := c.pol.CheckResource(c.conn, r, ""); err != nil && draDenied == nil {
			draDenied = err
		}
	}
	v, err := kube.GPUs(c.ctx, c.cl.Kube, maxGPUObjects, draDenied == nil)
	if err != nil {
		return fail(mapError(err))
	}
	if draDenied != nil {
		v.Errors = append(v.Errors, "dynamic resource allocation (GPUs of ResourceClaims are left out): "+draDenied.Error())
	}
	usage := prom.GPUUsage{}
	if t, err := prom.Find(c.ctx, c.cl.Kube); err != nil {
		usage.Error = err.Error()
	} else if usage, err = prom.GPUs(c.ctx, c.cl.Kube, t); err != nil {
		return fail(err)
	}
	return text(sanitize.Truncate(renderGPUs(v, usage), "use theseus_get on the pods of one namespace for fewer"))
}

func renderGPUs(v kube.GPUView, u prom.GPUUsage) string {
	var b strings.Builder
	for _, e := range v.Errors {
		b.WriteString("Could not load " + e + "\n")
	}
	if v.Truncated {
		fmt.Fprintf(&b, "The list is incomplete: only the first %d nodes or pods were read.\n", maxGPUObjects)
	}
	if len(v.Resources) == 0 && len(v.Waiting) == 0 {
		b.WriteString("No node offers GPUs and no pod requests any.\n")
		return b.String()
	}
	b.WriteString("GPUs that pods request, by resource (not utilization; free counts only ready, schedulable nodes):\n")
	var rows [][]string
	for _, r := range v.Resources {
		rows = append(rows, []string{draName(r.Name, r.DRA), itoa(r.Requested), itoa(r.Allocatable), itoa(r.Free), yesNo(r.Shared)})
	}
	b.WriteString(renderTable([]string{"RESOURCE", "REQUESTED", "ALLOCATABLE", "FREE", "SHARED"}, rows))

	if len(v.Nodes) > 0 {
		b.WriteString("\nNodes:\n")
		rows = nil
		for _, n := range v.Nodes {
			state := "Ready"
			if !n.Ready {
				state = "NotReady"
			}
			if n.Unschedulable {
				state += ",SchedulingDisabled"
			}
			for _, r := range n.Resources {
				name := draName(r.Name, r.DRA)
				if r.Shared {
					name += " (shared"
					if r.Physical > 0 {
						name += fmt.Sprintf(", %d cards", r.Physical)
					}
					name += ")"
				}
				rows = append(rows, []string{n.Name, state, dash(n.Model), name, itoa(r.Requested), itoa(r.Allocatable), itoa(r.Unhealthy)})
			}
		}
		b.WriteString(renderTable([]string{"NODE", "STATUS", "MODEL", "RESOURCE", "REQUESTED", "ALLOCATABLE", "UNHEALTHY"}, rows))
	}

	podUsage := map[[2]string]prom.GPUPodUsage{}
	for _, p := range u.Pods {
		podUsage[[2]string{p.Namespace, p.Name}] = p
	}
	if len(v.Pods) > 0 {
		fmt.Fprintf(&b, "\nPods that hold GPUs (%d):\n", len(v.Pods))
		head := []string{"NAMESPACE", "NAME", "NODE", "REQUESTS", "STATUS", "AGE"}
		if u.Available {
			head = append(head, "GPU UTIL", "GPU MEMORY")
		}
		rows = nil
		for _, p := range v.Pods {
			row := []string{p.Namespace, p.Name, p.Node, requests(p.Requests), p.Status, p.Age}
			if u.Available {
				pu := podUsage[[2]string{p.Namespace, p.Name}]
				row = append(row, percent(pu.Util), mib(pu.MemoryUsed))
			}
			rows = append(rows, row)
		}
		b.WriteString(renderTable(head, rows))
	}
	if len(v.Waiting) > 0 {
		fmt.Fprintf(&b, "\nPods waiting for GPUs (%d, oldest first):\n", len(v.Waiting))
		rows = nil
		for _, p := range v.Waiting {
			rows = append(rows, []string{p.Namespace, p.Name, requests(p.Requests), p.Age, strings.TrimSpace(p.Reason + ": " + p.Message)})
		}
		b.WriteString(renderTable([]string{"NAMESPACE", "NAME", "REQUESTS", "AGE", "REASON"}, rows))
	}

	if !u.Available {
		b.WriteString("\nUtilization is not available: " + u.Error + "\n")
		return b.String()
	}
	fmt.Fprintf(&b, "\nUtilization now, from the DCGM exporter's metrics in Prometheus at %s:\n", u.Source)
	rows = nil
	for _, d := range u.Devices {
		gpu := d.Index
		if d.Instance != "" {
			gpu += " (MIG " + d.Instance + ")"
		}
		mem := mib(d.MemoryUsed)
		if d.MemoryTotal != nil {
			mem += " / " + mib(d.MemoryTotal)
		}
		rows = append(rows, []string{dash(d.Node), gpu, dash(d.Model), percent(d.Util), mem, unit(d.Temperature, "°C"), unit(d.Power, "W")})
	}
	b.WriteString(renderTable([]string{"NODE", "GPU", "MODEL", "UTIL", "MEMORY", "TEMP", "POWER"}, rows))
	return b.String()
}

func requests(a []kube.GPUAmount) string {
	parts := make([]string, len(a))
	for i, r := range a {
		value := itoa(r.Value)
		if r.DRA && r.Value == 0 {
			value = "all"
		}
		parts[i] = draName(r.Name, r.DRA) + "=" + value
	}
	return strings.Join(parts, ",")
}

// draName marks the resources of DRA drivers.
func draName(name string, dra bool) string {
	if dra {
		return name + " (DRA)"
	}
	return name
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func percent(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", *v*100)
}

func mib(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0fMi", *v/(1<<20))
}

func unit(v *float64, u string) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%s", *v, u)
}
