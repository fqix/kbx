package mcpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
)

func rolloutAPI(t *testing.T) *httptest.Server {
	tmpl := func(image string) corev1.PodTemplateSpec {
		return corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web"}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: image}}}}
	}
	d := appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{Kind: "Deployment", APIVersion: "apps/v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "ns", UID: "d"},
		Spec:       appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}, Template: tmpl("web:2")},
	}
	rss := appsv1.ReplicaSetList{TypeMeta: metav1.TypeMeta{Kind: "ReplicaSetList", APIVersion: "apps/v1"}}
	for i, img := range []string{"web:1", "web:2"} {
		rss.Items = append(rss.Items, appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{
			Name: fmt.Sprintf("web-%d", i+1), Namespace: "ns",
			Annotations:     map[string]string{"deployment.kubernetes.io/revision": fmt.Sprint(i + 1), "kubernetes.io/change-cause": "set image " + img},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&d, appsv1.SchemeGroupVersion.WithKind("Deployment"))},
		}, Spec: appsv1.ReplicaSetSpec{Template: tmpl(img)}})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var body any
		switch r.URL.Path {
		case "/api":
			body = map[string]any{"kind": "APIVersions", "versions": []string{"v1"}}
		case "/apis":
			body = map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": []any{map[string]any{"name": "apps",
				"versions": []any{map[string]any{"groupVersion": "apps/v1", "version": "v1"}}, "preferredVersion": map[string]any{"groupVersion": "apps/v1", "version": "v1"}}}}
		case "/api/v1":
			body = map[string]any{"kind": "APIResourceList", "groupVersion": "v1", "resources": []any{}}
		case "/apis/apps/v1":
			body = map[string]any{"kind": "APIResourceList", "groupVersion": "apps/v1", "resources": []any{
				map[string]any{"name": "deployments", "namespaced": true, "kind": "Deployment", "verbs": []string{"get", "list", "patch"}},
				map[string]any{"name": "replicasets", "namespaced": true, "kind": "ReplicaSet", "verbs": []string{"get", "list"}},
			}}
		case "/apis/apps/v1/namespaces/ns/deployments/web":
			body = d
		case "/apis/apps/v1/namespaces/ns/replicasets":
			body = rss
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRolloutHistory(t *testing.T) {
	cfg := testConfig()
	cfg.Connections[0].Cluster = &model.ClusterAccess{Server: rolloutAPI(t).URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t"}}
	cs := connect(t, cfg)
	args := func(extra map[string]any) map[string]any {
		a := map[string]any{"connection": "dev", "name": "web", "namespace": "ns"}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	out, isErr := callText(t, cs, "theseus_rollout_history", args(nil))
	if isErr || !strings.Contains(out, "set image web:1") || !strings.Contains(out, "REVISION") {
		t.Fatalf("list: %s", out)
	}
	if lines := strings.Split(out, "\n"); !strings.HasPrefix(lines[2], "2 ") || !strings.Contains(lines[2], "*") || strings.Contains(lines[1], "*") {
		t.Errorf("revision 2 should be current:\n%s", out)
	}
	if out, isErr = callText(t, cs, "theseus_rollout_history", args(map[string]any{"revision": 1})); isErr || !strings.Contains(out, "image: web:1") {
		t.Errorf("revision: %s", out)
	}
	if out, isErr = callText(t, cs, "theseus_rollout_history", args(map[string]any{"revision": 2, "compare_to": 1})); isErr || !strings.Contains(out, "-  - image: web:1") || !strings.Contains(out, "+  - image: web:2") {
		t.Errorf("diff: %s", out)
	}
	// replicasets denied: the history is not shown
	cfg.MCP.Connections = map[string]model.ConnPolicy{"c1": {DeniedResources: []string{"replicasets"}}}
	if out, isErr = callText(t, connect(t, cfg), "theseus_rollout_history", args(nil)); !isErr || !strings.Contains(out, policy.CodeDenied) {
		t.Errorf("denied replicasets: %s", out)
	}
}

func TestRolloutUndoDenied(t *testing.T) {
	cfg := testConfig()
	cfg.MCP.AllowedTools = policy.AllTools
	cfg.MCP.Mode = model.MCPReadWrite
	out, isErr := callText(t, connect(t, cfg), "theseus_rollout_undo", map[string]any{"connection": "prod", "name": "web"})
	if !isErr || !strings.Contains(out, policy.CodeReadOnly) || !strings.Contains(out, "production") {
		t.Fatalf("production should refuse a rollback: %s", out)
	}
}
