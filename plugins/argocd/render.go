package main

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	applications = "applications.argoproj.io"
	maxListed    = 2000 // what Theseus lists at most
	maxResources = 200
	maxHistory   = 10
)

type block map[string]any

type blocks struct {
	Blocks []block `json:"blocks"`
}

// cell is a table cell or a value with a color.
type cell struct {
	Text string `json:"text"`
	Tone string `json:"tone,omitempty"`
}

var now = time.Now // replaced in tests

// The colors follow what each status asks of the user, not Argo CD's own.
var tones = map[string]string{
	"Synced": "success", "OutOfSync": "warning",
	"Healthy": "success", "Progressing": "info", "Degraded": "error", "Missing": "warning", "Suspended": "muted",
	"Succeeded": "success", "Running": "info", "Terminating": "warning", "Failed": "error", "Error": "error",
}

func status(s string) cell {
	if s == "" {
		return cell{Text: "-"}
	}
	if t, ok := tones[s]; ok {
		return cell{s, t}
	}
	return cell{s, "muted"}
}

// syncStatus is status for a sync status: Unknown means that Argo CD could not compare.
func syncStatus(s string) cell {
	if s == "Unknown" {
		return cell{s, "error"}
	}
	return status(s)
}

func unhealthy(s string) bool { return s == "Degraded" || s == "Missing" }

func failed(o *operationState) bool { return o != nil && (o.Phase == "Failed" || o.Phase == "Error") }

// urgency sorts what needs a look first.
func (a app) urgency() int {
	switch {
	case a.Status.Health.Status == "Degraded" || failed(a.Status.OperationState):
		return 0
	case a.Status.Health.Status == "Missing" || a.Status.Sync.Status == "Unknown":
		return 1
	case a.Status.Sync.Status == "OutOfSync":
		return 2
	case a.Status.Health.Status != "Healthy":
		return 3
	}
	return 4
}

func page(t theseus, conn string) (any, error) {
	var apps []app
	if err := t.call("kube.list", map[string]any{"connection": conn, "resource": applications, "fields": []string{
		"metadata.name", "metadata.namespace", "spec.project", "spec.destination",
		"status.sync.status", "status.sync.revision", "status.sync.revisions", "status.health.status",
		"status.operationState.phase", "status.operationState.finishedAt",
	}}, &apps); err != nil {
		return nil, err
	}
	slices.SortStableFunc(apps, func(a, b app) int {
		return cmp.Or(a.urgency()-b.urgency(), strings.Compare(a.Metadata.Name, b.Metadata.Name), strings.Compare(a.Metadata.Namespace, b.Metadata.Namespace))
	})
	var out, bad, progressing, errored int
	rows, links := [][]any{}, []map[string]string{}
	for _, a := range apps {
		if a.Status.Sync.Status == "OutOfSync" {
			out++
		}
		if unhealthy(a.Status.Health.Status) {
			bad++
		}
		if a.Status.Health.Status == "Progressing" {
			progressing++
		}
		if failed(a.Status.OperationState) {
			errored++
		}
		rows = append(rows, []any{a.Metadata.Name, a.Spec.Project, syncStatus(a.Status.Sync.Status), status(a.Status.Health.Status), lastSync(a.Status.OperationState),
			revision(a.Status.Sync.Revision, a.Status.Sync.Revisions), a.Spec.Destination.String()})
		links = append(links, map[string]string{"resource": applications, "kind": "Application", "namespace": a.Metadata.Namespace, "name": a.Metadata.Name})
	}
	res := blocks{[]block{
		{"type": "stats", "items": []block{
			stat("Applications", len(apps), ""), stat("Out of sync", out, "warning"), stat("Unhealthy", bad, "error"), stat("Progressing", progressing, "info"), stat("Last sync failed", errored, "error"),
		}},
		{"type": "table", "columns": []string{"Name", "Project", "Sync", "Health", "Last sync", "Revision", "Destination"}, "rows": rows, "links": links, "search": true, "filters": []int{1, 2, 3}},
	}}
	if len(apps) == 0 {
		res.Blocks[1] = block{"type": "markdown", "text": "There are no applications."}
	}
	if len(apps) >= maxListed {
		res.Blocks = append(res.Blocks, block{"type": "markdown", "text": fmt.Sprintf("Only the first %d applications are counted and shown.", maxListed)})
	}
	return res, nil
}

// stat is a number that is only colored when it is not zero.
func stat(label string, n int, tone string) block {
	if n == 0 {
		tone = ""
	}
	return block{"label": label, "value": strconv.Itoa(n), "tone": tone}
}

func lastSync(o *operationState) cell {
	if o == nil || o.Phase == "" {
		return cell{Text: "-"}
	}
	c := status(o.Phase)
	if o.FinishedAt != nil && !o.running() {
		c.Text += " " + age(*o.FinishedAt)
	}
	return c
}

func age(t time.Time) string {
	d := now().Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func details(a app) any {
	rows := [][]any{{"Sync", syncStatus(a.Status.Sync.Status)}, {"Health", status(a.Status.Health.Status)}}
	add := func(label, v string) {
		if v != "" {
			rows = append(rows, []any{label, v})
		}
	}
	add("Health message", a.Status.Health.Message)
	rows = append(rows, []any{"Last sync", lastSync(a.Status.OperationState)})
	if o := a.Status.OperationState; o != nil {
		add("Sync message", o.Message)
	}
	add("Project", a.Spec.Project)
	for _, s := range a.sources() {
		v := s.RepoURL
		if s.Chart != "" {
			v += ", chart " + s.Chart
		} else if s.Path != "" {
			v += ", path " + s.Path
		}
		add("Source", v+", "+cmp.Or(s.TargetRevision, "HEAD"))
	}
	add("Compared revision", revision(a.Status.Sync.Revision, a.Status.Sync.Revisions))
	add("Destination", a.Spec.Destination.String())
	add("Automatic sync", a.Spec.SyncPolicy.String())
	res := []block{{"type": "rows", "rows": rows}}
	if cs := a.Status.Conditions; len(cs) > 0 {
		var rows [][]any
		for _, c := range cs {
			tone := "warning"
			if strings.HasSuffix(c.Type, "Error") {
				tone = "error"
			}
			rows = append(rows, []any{cell{c.Type, tone}, c.Message})
		}
		res = append(res, block{"type": "table", "title": "Conditions", "columns": []string{"Type", "Message"}, "rows": rows})
	}
	res = append(res, resources(a)...)
	if h := a.Status.History; len(h) > 0 {
		var rows [][]any
		for i := len(h) - 1; i >= max(0, len(h)-maxHistory); i-- {
			by := cmp.Or(h[i].InitiatedBy.Username, "-")
			if h[i].InitiatedBy.Automated {
				by = "automated"
			}
			rows = append(rows, []any{age(h[i].DeployedAt), revision(h[i].Revision, h[i].Revisions), by})
		}
		res = append(res, block{"type": "table", "title": "History", "columns": []string{"Deployed", "Revision", "By"}, "rows": rows})
	}
	return blocks{res}
}

// resources lists what the application deploys, those that need a look first.
func resources(a app) []block {
	rs := slices.Clone(a.Status.Resources)
	if len(rs) == 0 {
		return nil
	}
	rank := func(r resource) int {
		switch {
		case r.Health != nil && unhealthy(r.Health.Status):
			return 0
		case r.Status != "" && r.Status != "Synced":
			return 1
		case r.Health != nil && r.Health.Status != "" && r.Health.Status != "Healthy":
			return 2
		}
		return 3
	}
	slices.SortStableFunc(rs, func(a, b resource) int {
		return cmp.Or(rank(a)-rank(b), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name))
	})
	withHealth := slices.ContainsFunc(rs, func(r resource) bool { return r.Health != nil && r.Health.Status != "" })
	here := a.Spec.Destination.here()
	cols := []string{"Kind", "Name", "Namespace", "Sync"}
	if withHealth {
		cols = append(cols, "Health")
	}
	var rows [][]any
	links := []map[string]string{}
	for _, r := range rs[:min(len(rs), maxResources)] {
		s := syncStatus(r.Status)
		if r.RequiresPruning {
			s = cell{s.Text + ", not in Git", "warning"}
		}
		row := []any{r.Kind, r.Name, cmp.Or(r.Namespace, "-"), s}
		if withHealth {
			h := cell{Text: "-"}
			if r.Health != nil {
				h = status(r.Health.Status)
			}
			row = append(row, h)
		}
		rows = append(rows, row)
		name := strings.ToLower(r.Kind)
		if r.Group != "" {
			name += "." + r.Group
		}
		links = append(links, map[string]string{"resource": name, "kind": r.Kind, "namespace": r.Namespace, "name": r.Name})
	}
	table := block{"type": "table", "title": fmt.Sprintf("Resources (%d)", len(rs)), "columns": cols, "rows": rows}
	out := []block{table}
	if here {
		table["links"] = links
	} else {
		out = append(out, block{"type": "markdown", "text": "They are in another cluster, so they cannot be opened from here."})
	}
	if len(rs) > maxResources {
		out = append(out, block{"type": "markdown", "text": fmt.Sprintf("The first %d are shown.", maxResources)})
	}
	return out
}
