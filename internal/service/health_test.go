package service

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/kube"
)

func TestHealthCounts(t *testing.T) {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{corev1.SchemeGroupVersion})
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Node"), meta.RESTScopeRoot)
	h := Health{Alerts: &HealthAlerts{Firing: []HealthAlert{{Name: "Down", Severity: "critical"}, {Name: "Watchdog", Severity: "none"}}}}
	h.add(mapper, []kube.HealthCheck{
		{Kind: "Pods", Total: 900, Problems: make([]HealthProblem, maxHealthProblems+5)},
		{Kind: "Jobs"},
		{Kind: kube.HealthEvents, Problems: []HealthProblem{
			{Kind: "Pod", Resource: "pod", Namespace: "ns", Name: "a"}, {Kind: "Pod", Resource: "pod", Name: "b"}, {Kind: "Node", Resource: "node", Name: "n"}}},
	})
	if want := maxHealthProblems + 5 + 1; h.Problems != want {
		t.Errorf("%d problems, want %d: all pods and one alert, no events and no Watchdog", h.Problems, want)
	}
	if h.Alerts.Found != 1 {
		t.Errorf("%d alerts are problems, want 1", h.Alerts.Found)
	}
	if c := h.Checks[0]; c.Found != maxHealthProblems+5 || len(c.Problems) != maxHealthProblems {
		t.Errorf("found %d, sent %d", c.Found, len(c.Problems))
	}
	if h.Checks[1].Problems == nil {
		t.Error("the frontend gets null for a check without problems")
	}
	ev := h.Checks[2].Problems
	if ev[0].Resource != "pod" || ev[1].Resource != "" || ev[2].Resource != "node" {
		t.Errorf("a pod without its namespace cannot be opened: %+v", ev)
	}
}
