package mcpserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

const fakeProm = "/api/v1/namespaces/monitoring/services/prometheus-k8s:web/proxy/api/v1/"

// fakeCluster answers GETs by path; a path that is missing is not found.
func fakeCluster(t *testing.T, answers map[string]func(r *http.Request) (int, string)) *store.Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := answers[r.URL.Path]; !ok && r.URL.Path == "/api/v1/services" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"kind":"ServiceList","apiVersion":"v1","metadata":{},"items":[{"metadata":{"namespace":"monitoring","name":"prometheus-k8s"},"spec":{"ports":[{"name":"web","port":9090}]}}]}`)
			return
		}
		f, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		code, body := f(r)
		if strings.HasPrefix(body, "{") {
			w.Header().Set("Content-Type", "application/json")
		}
		if code == http.StatusFound {
			w.Header().Set("Location", body)
		}
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	cfg := testConfig()
	cfg.Connections[0].Cluster = &model.ClusterAccess{Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t"}}
	return cfg
}

func answer(body string) func(*http.Request) (int, string) {
	return func(*http.Request) (int, string) { return 200, body }
}

var spaces = regexp.MustCompile(` +`)

func TestQueryTools(t *testing.T) {
	now := time.Now().Unix()
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		fakeProm + "query": func(r *http.Request) (int, string) {
			switch r.URL.Query().Get("query") {
			case "bad(":
				return 400, `{"status":"error","errorType":"bad_data","error":"1:5: parse error: unclosed left parenthesis"}`
			case "scalar":
				return 200, `{"status":"success","data":{"resultType":"scalar","result":[1,"NaN"]}}`
			case "none":
				return 200, `{"status":"success","data":{"resultType":"vector","result":[]}}`
			}
			return 200, `{"status":"success","data":{"resultType":"vector","result":[
				{"metric":{"__name__":"q","job":"vllm","pod":"b"},"value":[1,"12"]},
				{"metric":{"__name__":"q","job":"vllm","pod":"a"},"value":[1,"0.123456789"]},
				{"metric":{"__name__":"q","job":"vllm","pod":"c"},"value":[1,"+Inf"]}]}}`
		},
		fakeProm + "query_range": func(*http.Request) (int, string) {
			return 200, fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[
				{"metric":{"pod":"a"},"values":[[%d,"1"],[%d,"3"]]},
				{"metric":{"pod":"gone"},"values":[[%d,"5"]]}]}}`, now-15, now, now-1800)
		},
		fakeProm + "label/__name__/values": answer(`{"status":"success","data":["up","vllm:num_requests_waiting","vllm:ttft_seconds_bucket"]}`),
		fakeProm + "metadata":              answer(`{"status":"success","data":{"vllm:num_requests_waiting":[{"type":"gauge","help":"Requests waiting"}],"vllm:ttft_seconds":[{"type":"histogram","help":"Time to first token"}]}}`),
		fakeProm + "series": func(r *http.Request) (int, string) {
			if r.URL.Query().Get("match[]") != "up" {
				return 200, `{"status":"success","data":[]}`
			}
			return 200, `{"status":"success","data":[{"__name__":"up","job":"a","pod":"x"},{"__name__":"up","job":"a","pod":"y"}]}`
		},
		fakeProm + "alerts": answer(`{"status":"success","data":{"alerts":[
			{"labels":{"alertname":"Slow","severity":"warning","namespace":"ml"},"annotations":{"description":"slow answers"},"state":"firing","activeAt":"2026-01-01T00:00:00Z"},
			{"labels":{"alertname":"Down","severity":"critical","namespace":"web","pod":"p1"},"annotations":{"summary":"p1 is down"},"state":"firing","activeAt":"2026-01-01T00:00:00Z"},
			{"labels":{"alertname":"Soon","severity":"critical"},"annotations":{},"state":"pending","activeAt":"2026-01-01T00:00:00Z"}]}}`),
		fakeProm + "rules": answer(`{"status":"success","data":{"groups":[{"rules":[{},{}]},{"rules":[{}]}]}}`),
	})
	cs := connect(t, cfg)
	for _, c := range []struct {
		name, tool string
		args       map[string]any
		isErr      bool
		want, not  []string
	}{
		{"instant, in Prometheus' order", "theseus_query", map[string]any{"query": "q"}, false,
			[]string{"All series have q{job=\"vllm\"}\n", "VALUE SERIES\n12 {pod=\"b\"}\n0.123457 {pod=\"a\"}\n+Inf {pod=\"c\"}\n"}, []string{"incomplete"}},
		{"cut off", "theseus_query", map[string]any{"query": "q", "limit": 2}, false, []string{"showing 2 of 3 series"}, []string{"+Inf"}},
		{"the mistake in a query", "theseus_query", map[string]any{"query": "bad("}, true, []string{"unclosed left parenthesis"}, nil},
		{"a scalar that is no number", "theseus_query", map[string]any{"query": "scalar"}, false, []string{"NaN {}\n"}, nil},
		{"no series", "theseus_query", map[string]any{"query": "none"}, false, []string{"No series match"}, nil},
		{"range", "theseus_query", map[string]any{"query": "q", "minutes": 60}, false,
			[]string{"LATEST MIN AVG MAX SERIES\n3 1 2 3 {pod=\"a\"}\n5 (30m ago) 5 5 5 {pod=\"gone\"}\n", "has stopped"}, nil},
		{"points", "theseus_query", map[string]any{"query": "q", "minutes": 60, "points": true}, false, []string{"{pod=\"a\"}\n " + time.Unix(now-15, 0).UTC().Format("15:04:05") + " 1\n"}, nil},
		{"points without a range", "theseus_query", map[string]any{"query": "q", "points": true}, true, []string{"points needs minutes"}, nil},
		{"too many points", "theseus_query", map[string]any{"query": "q", "minutes": 43200, "step_secs": 1}, true, []string{"step_secs is too small"}, nil},
		{"metrics by keyword", "theseus_metric_names", map[string]any{"keyword": "TTFT vllm"}, false, []string{"vllm:ttft_seconds_bucket histogram Time to first token\n"}, []string{"up", "waiting"}},
		{"labels of a metric", "theseus_metric_names", map[string]any{"metric": "up"}, false, []string{"up: 2 series", "job 1 a\n", "pod 2 x, y\n"}, []string{"__name__"}},
		{"one label", "theseus_metric_names", map[string]any{"metric": "up", "label": "pod"}, false, []string{"pod 2 x, y\n"}, []string{"job"}},
		{"a metric without series", "theseus_metric_names", map[string]any{"metric": "gone"}, false, []string{"No series of gone"}, nil},
		{"firing alerts, the worst first", "theseus_alerts", nil, false, []string{"critical firing Down web ", " p1 is down {pod=\"p1\"}\nwarning firing Slow ml ", " slow answers {}\n"}, []string{"Soon"}},
		{"pending alerts", "theseus_alerts", map[string]any{"state": "pending"}, false, []string{"critical pending Soon - "}, []string{"Down"}},
		{"alerts by namespace", "theseus_alerts", map[string]any{"namespace": "ml"}, false, []string{"Slow"}, []string{"Down"}},
		{"no such alerts", "theseus_alerts", map[string]any{"severity": "info"}, false, []string{"No matching alerts", "3 alert rules"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			args := map[string]any{"connection": "dev"}
			for k, v := range c.args {
				args[k] = v
			}
			out, isErr := callText(t, cs, c.tool, args)
			out = spaces.ReplaceAllString(out, " ")
			if isErr != c.isErr {
				t.Fatalf("error %v, want %v:\n%s", isErr, c.isErr, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in\n%s", w, out)
				}
			}
			for _, w := range c.not {
				if strings.Contains(out, w) {
					t.Errorf("unexpected %q in\n%s", w, out)
				}
			}
		})
	}
}

// The names are of use without their types, and it is said why those are missing.
func TestMetricNamesWithoutHelp(t *testing.T) {
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		fakeProm + "label/__name__/values": answer(`{"status":"success","data":["up"]}`),
		fakeProm + "metadata":              func(*http.Request) (int, string) { return 503, "starting" },
	})
	out, isErr := callText(t, connect(t, cfg), "theseus_metric_names", map[string]any{"connection": "dev"})
	if isErr || !strings.HasPrefix(out, "Types and help could not be read: ") || !strings.Contains(out, "\nup ") {
		t.Errorf("(%v) %s", isErr, out)
	}
}

// Metrics and the kubelet tell about all namespaces: a connection limited to
// some of them may not ask, nor one that may not read pods.
func TestWholeClusterToolsAreRefused(t *testing.T) {
	calls := map[string]map[string]any{
		"theseus_query":        {"query": "up"},
		"theseus_metric_names": {},
		"theseus_alerts":       {},
		"theseus_node_stats":   {"node": "n1"},
		"theseus_node_logs":    {"node": "n1", "query": "kubelet"},
	}
	for name, limits := range map[string]model.ConnPolicy{
		"namespaces":     {Namespaces: []string{"ml"}, ClusterScoped: []string{"nodes", "nodes/proxy"}},
		"no pods":        {DeniedResources: []string{"pods"}},
		"no nodes/proxy": {DeniedResources: []string{"nodes/proxy"}},
	} {
		cfg := fakeCluster(t, nil)
		cfg.MCP.AllowedTools = policy.AllTools
		cfg.MCP.Connections = map[string]model.ConnPolicy{"c1": limits}
		cs := connect(t, cfg)
		for tool, args := range calls {
			if name == "no nodes/proxy" && !strings.HasPrefix(tool, "theseus_node_") {
				continue
			}
			args["connection"] = "dev"
			if out, isErr := callText(t, cs, tool, args); !isErr || !strings.Contains(out, policy.CodeDenied) {
				t.Errorf("%s: %s was not refused: %s", name, tool, out)
			}
		}
	}
}

func TestNodeTools(t *testing.T) {
	const node = "/api/v1/nodes/n1/proxy/"
	const page = "<!doctype html>\n<pre>\n<a href=\"pods/\">pods/</a>\n<a href=\"a&amp;b.log\">a&amp;b.log</a>\n</pre>\n"
	logQuery := true
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		node + "stats/summary": answer(`{"node":{"nodeName":"n1","cpu":{"usageNanoCores":1500000000,"psi":{"some":{"avg60":12.5,"avg300":3}}},"memory":{"workingSetBytes":1073741824},
			"fs":{"capacityBytes":1048576000,"availableBytes":104857600,"inodes":100,"inodesFree":40}},
			"pods":[{"podRef":{"namespace":"a","name":"small"},"memory":{"workingSetBytes":1048576},"volume":[{"name":"d","pvcRef":{"name":"data"},"capacityBytes":100000000,"availableBytes":5000000,"usedBytes":95000000},{"name":"token","capacityBytes":10,"usedBytes":10}]},
				{"podRef":{"namespace":"a","name":"big"},"memory":{"workingSetBytes":524288000}}]}`),
		node + "logs": func(r *http.Request) (int, string) {
			if q := r.URL.Query(); logQuery && q.Get("query") == "kubelet" {
				return 200, "tail " + q.Get("tailLines") + "\n"
			}
			return 200, page
		},
		node + "logs/x.log": answer("1\n2\n3\n"),
	})
	cfg.MCP.AllowedTools = policy.AllTools
	cs := connect(t, cfg)
	check := func(tool string, args map[string]any, wantErr bool, want ...string) {
		t.Helper()
		args["connection"] = "dev"
		if args["node"] == nil {
			args["node"] = "n1"
		}
		out, isErr := callText(t, cs, tool, args)
		out = spaces.ReplaceAllString(out, " ")
		if isErr != wantErr || slices.ContainsFunc(want, func(w string) bool { return !strings.Contains(out, w) }) {
			t.Errorf("%s %v: want %q (error %v), got (error %v)\n%s", tool, args, want, wantErr, isErr, out)
		}
	}
	check("theseus_node_stats", map[string]any{"top": 1}, false, "cpu 1500m in use; pressure 12.5% in the last minute, 3.0% in the last 5\n", "root disk 90% full, 100Mi of 1000Mi available, inodes 60% used\n",
		"memory (working set), 1 of 2:\nPOD USED\na/big 500Mi\n", "a/small data 95% full")
	check("theseus_node_logs", map[string]any{"query": "kubelet", "tail": 5}, false, "tail 5\n")
	check("theseus_node_logs", map[string]any{"query": "/var/log/x.log", "tail": 2}, false, "2\n3\n")
	check("theseus_node_logs", map[string]any{"query": "/"}, false, "Directory /var/log/:\npods/\na&b.log\n")
	check("theseus_node_logs", map[string]any{"query": "/../../etc/shadow"}, true, "must stay under /var/log")
	check("theseus_node_logs", map[string]any{"query": "kubelet", "node": "n1/proxy/exec?x"}, true, "invalid node name")
	logQuery = false // the kubelet ignores the query and lists the directory
	check("theseus_node_logs", map[string]any{"query": "kubelet"}, true, "NodeLogQuery", "pods/, a&b.log")
}
