package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/duration"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/prom"
)

// maxHealthProblems is how many problems of a check go to the frontend.
const maxHealthProblems = 200

// HealthProblem is an object that is not healthy; see kube.HealthProblem.
type HealthProblem = kube.HealthProblem

// Health is what is wrong in a cluster, or in one namespace.
type Health struct {
	Namespace string        `json:"namespace"`
	Problems  int           `json:"problems"` // objects that are not healthy and firing alerts; events only hint at them
	Checks    []HealthCheck `json:"checks"`
	Alerts    *HealthAlerts `json:"alerts"` // nil for one namespace: alerts are about the cluster
}

// HealthCheck is one part of a health check, with at most maxHealthProblems problems.
type HealthCheck struct {
	kube.HealthCheck
	Found int `json:"found"` // all problems
}

// HealthAlerts are the alerts that fire in the cluster's Prometheus.
type HealthAlerts struct {
	Error  string        `json:"error,omitempty"` // why they could not be read
	Rules  int           `json:"rules"`           // alert rules; with none, no alert means nothing
	Found  int           `json:"found"`           // firing alerts that are problems, so not Watchdog, which always fires
	Firing []HealthAlert `json:"firing"`          // the most severe first
}

// HealthAlert is a firing alert.
type HealthAlert struct {
	Name      string `json:"name"`
	Severity  string `json:"severity"`
	Namespace string `json:"namespace"`
	Summary   string `json:"summary"`
	Age       string `json:"age"`
}

// Health looks for what is wrong in the cluster, or in one namespace when
// namespace is set, like the theseus_health tool. It only reads.
func (s *BrowseService) Health(ctx context.Context, connID, namespace string) (Health, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return Health{}, err
	}
	h := Health{Namespace: namespace}
	now := time.Now()
	var wg sync.WaitGroup
	if namespace == "" {
		wg.Go(func() { h.Alerts = s.healthAlerts(ctx, connID, now) })
	}
	checks := kube.Health(ctx, cl.Kube, namespace, nil, now)
	wg.Wait()
	h.add(cl.Mapper, checks)
	return h, nil
}

// add fills in the checks, and counts the problems of these and of the alerts.
func (h *Health) add(mapper meta.RESTMapper, checks []kube.HealthCheck) {
	for _, c := range checks {
		out := HealthCheck{HealthCheck: c, Found: len(c.Problems)}
		out.HealthCheck.Problems = append([]HealthProblem{}, c.Problems[:min(len(c.Problems), maxHealthProblems)]...)
		if c.Kind == kube.HealthEvents {
			forgetUnopenable(mapper, out.HealthCheck.Problems)
		} else {
			h.Problems += out.Found
		}
		h.Checks = append(h.Checks, out)
	}
	if h.Alerts != nil {
		for _, a := range h.Alerts.Firing {
			if !strings.EqualFold(a.Severity, "none") {
				h.Alerts.Found++
			}
		}
		h.Problems += h.Alerts.Found
	}
}

// forgetUnopenable clears the resource of namespaced objects whose event does
// not say their namespace, as some controllers leave it out.
func forgetUnopenable(mapper meta.RESTMapper, ps []HealthProblem) {
	for i, p := range ps {
		if p.Namespace != "" {
			continue
		}
		_, group, _ := strings.Cut(p.Resource, ".")
		if m, err := mapper.RESTMapping(schema.GroupKind{Group: group, Kind: p.Kind}); err == nil && m.Scope.Name() == meta.RESTScopeNameNamespace {
			ps[i].Resource = ""
		}
	}
}

func (s *BrowseService) healthAlerts(ctx context.Context, connID string, now time.Time) *HealthAlerts {
	out := &HealthAlerts{Firing: []HealthAlert{}}
	kc, t, missing, err := s.prometheus(ctx, connID)
	if err == nil {
		err = missing
	}
	var alerts []prom.Alert
	if err == nil {
		alerts, out.Rules, err = prom.Alerts(ctx, kc, t)
	}
	if err != nil {
		out.Error = err.Error()
		return out
	}
	prom.SortAlerts(alerts)
	for _, a := range alerts {
		if a.State == "firing" {
			out.Firing = append(out.Firing, HealthAlert{Name: a.Labels["alertname"], Severity: a.Labels["severity"], Namespace: a.Labels["namespace"],
				Summary: a.Summary(), Age: duration.HumanDuration(now.Sub(a.ActiveAt))})
		}
	}
	return out
}
