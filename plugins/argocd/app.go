package main

import (
	"cmp"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// app is what the plugin uses of an Application.
type app struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		Project     string      `json:"project"`
		Source      *source     `json:"source"`
		Sources     []source    `json:"sources"`
		Destination destination `json:"destination"`
		SyncPolicy  *syncPolicy `json:"syncPolicy"`
	} `json:"spec"`
	Operation map[string]any `json:"operation"`
	Status    struct {
		Sync struct {
			Status    string   `json:"status"`
			Revision  string   `json:"revision"`
			Revisions []string `json:"revisions"`
		} `json:"sync"`
		Health         health          `json:"health"`
		OperationState *operationState `json:"operationState"`
		Resources      []resource      `json:"resources"`
		Conditions     []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"conditions"`
		History []deployment `json:"history"` // the oldest first
	} `json:"status"`
}

type meta struct {
	Name              string     `json:"name"`
	Namespace         string     `json:"namespace"`
	ResourceVersion   string     `json:"resourceVersion"`
	DeletionTimestamp *time.Time `json:"deletionTimestamp"`
}

type deployment struct {
	ID          int64     `json:"id"`
	Revision    string    `json:"revision"`
	Revisions   []string  `json:"revisions"`
	DeployedAt  time.Time `json:"deployedAt"`
	InitiatedBy struct {
		Username  string `json:"username"`
		Automated bool   `json:"automated"`
	} `json:"initiatedBy"`
	// as they are, with the parameters of Helm and others: a rollback uses them again
	Source  json.RawMessage   `json:"source"`
	Sources []json.RawMessage `json:"sources"`
}

func (d deployment) by() string {
	if d.InitiatedBy.Automated {
		return "automated"
	}
	return cmp.Or(d.InitiatedBy.Username, "-")
}

// sources returns where it was deployed from; none if Argo CD did not keep it.
func (d deployment) sources() []source {
	var out []source
	for _, raw := range append(d.Sources[:len(d.Sources):len(d.Sources)], d.Source) {
		var s source
		if json.Unmarshal(raw, &s) == nil && s.RepoURL != "" { // the source is empty when there are several
			out = append(out, s)
		}
	}
	return out
}

// sameSettings reports whether two deployments have the same sources, with all their parameters.
func (d deployment) sameSettings(o deployment) bool {
	all := func(d deployment) (v any) {
		b, _ := json.Marshal([]any{d.Source, d.Sources})
		_ = json.Unmarshal(b, &v)
		return v
	}
	return reflect.DeepEqual(all(d), all(o))
}

type source struct {
	RepoURL        string `json:"repoURL"`
	Path           string `json:"path"`
	Chart          string `json:"chart"`
	TargetRevision string `json:"targetRevision"`
}

func (s source) String() string {
	v := s.RepoURL
	if s.Chart != "" {
		v += ", chart " + s.Chart
	} else if s.Path != "" {
		v += ", path " + s.Path
	}
	return v + ", " + cmp.Or(s.TargetRevision, "HEAD")
}

type destination struct {
	Server    string `json:"server"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type syncPolicy struct {
	Automated *struct {
		Prune    bool  `json:"prune"`
		SelfHeal bool  `json:"selfHeal"`
		Enabled  *bool `json:"enabled"`
	} `json:"automated"`
	SyncOptions []string       `json:"syncOptions"`
	Retry       map[string]any `json:"retry"`
}

type health struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type operationState struct {
	Phase      string     `json:"phase"`
	Message    string     `json:"message"`
	FinishedAt *time.Time `json:"finishedAt"`
}

func (o *operationState) running() bool {
	return o != nil && (o.Phase == "Running" || o.Phase == "Terminating")
}

type resource struct {
	Group           string  `json:"group"`
	Kind            string  `json:"kind"`
	Namespace       string  `json:"namespace"`
	Name            string  `json:"name"`
	Status          string  `json:"status"` // sync; empty for what is not compared, such as hooks
	Health          *health `json:"health"` // nil unless Argo CD is set to keep it in the Application
	RequiresPruning bool    `json:"requiresPruning"`
}

func (a app) sources() []source {
	if len(a.Spec.Sources) > 0 {
		return a.Spec.Sources
	}
	if a.Spec.Source != nil {
		return []source{*a.Spec.Source}
	}
	return nil
}

// here reports whether the application deploys to the cluster that Argo CD
// itself runs in, the only one its resources can be opened in.
func (d destination) here() bool {
	return d.Name == "in-cluster" || strings.TrimSuffix(d.Server, "/") == "https://kubernetes.default.svc"
}

func (d destination) String() string {
	cluster := d.Name
	if cluster == "" {
		cluster = d.Server
	}
	if d.here() {
		cluster = "this cluster"
	}
	if d.Namespace == "" {
		return cluster
	}
	return cluster + ", namespace " + d.Namespace
}

func (p *syncPolicy) automatic() bool {
	return p != nil && p.Automated != nil && (p.Automated.Enabled == nil || *p.Automated.Enabled)
}

func (p *syncPolicy) String() string {
	if !p.automatic() {
		return "Off"
	}
	var with []string
	if p.Automated.Prune {
		with = append(with, "prune")
	}
	if p.Automated.SelfHeal {
		with = append(with, "self-heal")
	}
	if len(with) == 0 {
		return "On"
	}
	return "On, with " + strings.Join(with, " and ")
}

var commit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// revision shortens commits and leaves chart versions as they are.
func revision(one string, several []string) string {
	if len(several) == 0 {
		several = []string{one}
	}
	out := slices.Clone(several)
	for i, r := range out {
		if commit.MatchString(r) {
			out[i] = r[:7]
		}
	}
	return strings.Join(out, ", ")
}
