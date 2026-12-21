package mcpserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
)

func TestGPUs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/nodes":
			fmt.Fprint(w, `{"kind":"NodeList","apiVersion":"v1","metadata":{},"items":[{"metadata":{"name":"n1","labels":{"nvidia.com/gpu.product":"A100"}},
				"status":{"capacity":{"nvidia.com/gpu":"2"},"allocatable":{"nvidia.com/gpu":"2"},"conditions":[{"type":"Ready","status":"True"}]}}]}`)
		case "/api/v1/pods":
			fmt.Fprint(w, `{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[
				{"metadata":{"namespace":"ml","name":"train-0"},"spec":{"nodeName":"n1","containers":[{"name":"c","resources":{"requests":{"nvidia.com/gpu":"1"}}}]},"status":{"phase":"Running"}},
				{"metadata":{"namespace":"ml","name":"train-1"},"spec":{"containers":[{"name":"c","resources":{"requests":{"nvidia.com/gpu":"4"}}}]},
				 "status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/1 nodes are available"}]}}]}`)
		case "/api/v1/services":
			fmt.Fprint(w, `{"kind":"ServiceList","apiVersion":"v1","metadata":{},"items":[{"metadata":{"namespace":"monitoring","name":"prometheus-k8s"},"spec":{"ports":[{"name":"web","port":9090}]}}]}`)
		case "/api/v1/namespaces/monitoring/services/prometheus-k8s:web/proxy/api/v1/query":
			q := r.URL.Query().Get("query")
			result := ""
			gpu := `"hostname":"n1","gpu":"0","UUID":"GPU-a","modelName":"NVIDIA A100"`
			switch {
			case strings.Contains(q, `"exported_pod"`) && strings.HasPrefix(q, "max by (hostname, Hostname, gpu, UUID, GPU_I_ID, namespace, pod) (label_replace(label_replace(DCGM_FI_DEV_GPU_UTIL_RATIO"):
				result = `{"metric":{` + gpu + `,"namespace":"ml","pod":"train-0"},"value":[1,"0.8"]}`
			case strings.HasPrefix(q, "max by (hostname, Hostname, gpu, UUID, GPU_I_ID, modelName) (DCGM_FI_DEV_GPU_UTIL_RATIO)"):
				result = `{"metric":{` + gpu + `},"value":[1,"0.8"]}`
			case strings.HasPrefix(q, "max by (hostname, Hostname, gpu, UUID, GPU_I_ID, modelName) (DCGM_FI_DEV_FB_USED_BYTES)"):
				result = `{"metric":{` + gpu + `},"value":[1,"1073741824"]}`
			case strings.HasPrefix(q, "max by (hostname, Hostname, gpu, UUID, GPU_I_ID, modelName) (DCGM_FI_DEV_FB_FREE_BYTES)"):
				result = `{"metric":{` + gpu + `},"value":[1,"3221225472"]}`
			}
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[`+result+`]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := testConfig()
	cfg.Connections[0].Cluster = &model.ClusterAccess{Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t"}}
	cs := connect(t, cfg)
	out, isErr := callText(t, cs, "theseus_gpus", map[string]any{"connection": "dev"})
	out = regexp.MustCompile(` +`).ReplaceAllString(out, " ") // columns are padded
	for _, want := range []string{
		"nvidia.com/gpu 1 2 1 no\n",
		"n1 Ready A100 nvidia.com/gpu 1 2 0\n",
		"ml train-0 n1 nvidia.com/gpu=1 Running ",
		" 80% -\n", // no memory of the pod
		"ml train-1 nvidia.com/gpu=4 ",
		" Unschedulable: 0/1 nodes are available\n",
		"Prometheus at monitoring/prometheus-k8s:web:\n",
		"n1 0 NVIDIA A100 80% 1024Mi / 4096Mi - -\n",
	} {
		if isErr || !strings.Contains(out, want) {
			t.Fatalf("missing %q in (%v)\n%s", want, isErr, out)
		}
	}

	// the pods of all namespaces are needed
	cfg.MCP.Connections = map[string]model.ConnPolicy{"c1": {Namespaces: []string{"ml"}}}
	if out, isErr := callText(t, connect(t, cfg), "theseus_gpus", map[string]any{"connection": "dev"}); !isErr || !strings.Contains(out, policy.CodeDenied) {
		t.Errorf("a connection limited to namespaces: (%v) %s", isErr, out)
	}
}
