package mcpserver

import (
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/kube"
)

func TestRenderDiagnosis(t *testing.T) {
	d := kube.Diagnosis{Kind: "Deployment", Namespace: "app", Name: "web", Unhealthy: 1, Total: 3,
		Findings: []kube.Finding{{Severity: "error", Title: "The rollout is stuck", Detail: "timed out"}},
		Pods: []kube.PodDiagnosis{{Name: "web-1", Status: "CrashLoopBackOff", Node: "n1", Findings: []kube.Finding{{
			Severity: "error", Container: "main", Title: "The application exits with an error", Evidence: []string{"log: panic: boom"}, Hint: "Read its logs."}}}},
		Notes: []string{"logs: not allowed to read them"}}
	out := renderDiagnosis(d)
	for _, want := range []string{
		"Diagnosis of Deployment app/web: 1 of 3 pods unhealthy\n",
		"- [error] The rollout is stuck\n  timed out\n",
		"Pod web-1 (CrashLoopBackOff, node n1):\n  - [error] The application exits with an error (container main)\n    > log: panic: boom\n    Next: Read its logs.\n",
		"Note: logs: not allowed to read them",
		"Theseus changed nothing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
}

func TestRenderHealth(t *testing.T) {
	out := renderHealth([]kube.HealthCheck{
		{Kind: "Pods", Total: 3},
		{Kind: kube.HealthCertificates, Total: 2, Problems: []kube.HealthProblem{{Kind: "Secret", Namespace: "app", Name: "tls", Reason: "Expired", Detail: "expired 3d ago"}}},
		{Kind: kube.HealthEvents, Total: 7, Problems: []kube.HealthProblem{{Kind: "Pod", Namespace: "app", Name: "web", Reason: "BackOff", Count: 7}}},
	}, "", 20)
	for _, want := range []string{"Certificates", "app/tls", "expired 3d ago", "app/pod/web"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}
