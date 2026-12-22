package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/prom"
	"github.com/fqix/theseus/internal/sanitize"
)

// ---- theseus_diagnose

type diagnoseInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource,omitempty" jsonschema:"pods (default), deployments, statefulsets, daemonsets, replicasets, jobs, cronjobs, services, ingresses or persistentvolumeclaims"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"default: the connection's default namespace"`
	Name        string `json:"name" jsonschema:"the object to diagnose"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) diagnose(ctx context.Context, _ *mcp.CallToolRequest, in diagnoseInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_diagnose", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	if in.Name == "" {
		return fail(errors.New("name the object to diagnose"))
	}
	if in.Resource == "" {
		in.Resource = "pods"
	}
	r, err := resolveResource(c.cl, in.Resource)
	if err != nil {
		return fail(err)
	}
	gk := r.GVK.GroupKind()
	if !kube.CanDiagnose(gk) {
		return fail(fmt.Errorf("%s cannot be diagnosed; diagnose one of: %s", gk.Kind, strings.Join(kube.DiagnoseKinds, ", ")))
	}
	ns := c.namespace(r, in.Namespace, false)
	// it reads the object, its events, the pods behind it and their logs
	checks := []policy.Resource{policyResource(r), {Resource: "events", Namespaced: true}}
	if gk.Kind != "PersistentVolumeClaim" {
		checks = append(checks, policy.Resource{Resource: "pods", Namespaced: true}, policy.Resource{Resource: "pods/log", Namespaced: true})
	}
	switch gk.Kind {
	case "Ingress":
		checks = append(checks, policy.Resource{Resource: "services", Namespaced: true})
	case "CronJob":
		checks = append(checks, policy.Resource{Resource: "jobs", Group: "batch", Namespaced: true})
	}
	for _, pr := range checks {
		if err := c.pol.CheckResource(c.conn, pr, ns); err != nil {
			return fail(err)
		}
	}
	o := kube.DiagnoseOptions{MayRead: func(group, resource string, namespaced bool) bool {
		in := ns
		if !namespaced {
			in = ""
		}
		return c.pol.CheckResource(c.conn, policy.Resource{Resource: resource, Group: group, Namespaced: namespaced}, in) == nil
	}, MemoryPeak: func(ctx context.Context, ns, pod, container string) (float64, bool) {
		t, err := prom.Find(ctx, c.cl.Kube)
		if err != nil {
			return 0, false
		}
		return prom.MemoryPeak(ctx, c.cl.Kube, t, ns, pod, container)
	}}
	d, err := kube.Diagnose(c.ctx, c.cl.Kube, gk.Kind, ns, in.Name, o)
	if err != nil {
		return fail(mapError(err))
	}
	return text(sanitize.Truncate(renderDiagnosis(d), "diagnose one of the pods instead"))
}

func renderDiagnosis(d kube.Diagnosis) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Diagnosis of %s %s/%s", d.Kind, d.Namespace, d.Name)
	if d.Kind != "Pod" && d.Total > 0 {
		fmt.Fprintf(&b, ": %d of %d pods unhealthy", d.Unhealthy, d.Total)
	}
	b.WriteString("\n")
	if d.Healthy {
		b.WriteString("Nothing wrong was found.\n")
	}
	writeFindings(&b, "", d.Findings)
	for _, p := range d.Pods {
		fmt.Fprintf(&b, "\nPod %s (%s", p.Name, p.Status)
		if p.Node != "" {
			b.WriteString(", node " + p.Node)
		}
		b.WriteString("):\n")
		writeFindings(&b, "  ", p.Findings)
	}
	for _, n := range d.Notes {
		b.WriteString("\nNote: " + n + "\n")
	}
	b.WriteString("\nThese are causes read from status, events and logs; Theseus changed nothing.\n")
	return b.String()
}

func writeFindings(b *strings.Builder, indent string, fs []kube.Finding) {
	for _, f := range fs {
		fmt.Fprintf(b, "%s- [%s] %s", indent, f.Severity, f.Title)
		if f.Container != "" {
			fmt.Fprintf(b, " (container %s)", f.Container)
		}
		b.WriteString("\n")
		if f.Detail != "" {
			fmt.Fprintf(b, "%s  %s\n", indent, f.Detail)
		}
		for _, e := range f.Evidence {
			fmt.Fprintf(b, "%s  > %s\n", indent, e)
		}
		if f.Hint != "" {
			fmt.Fprintf(b, "%s  Next: %s\n", indent, f.Hint)
		}
	}
}
