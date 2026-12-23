package mcpserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kmcp"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
)

// The policy lists the platform tools by hand, as the GUI and the chat do not
// load them; the lists have to be those of kubernetes-mcp-server.
func TestPlatformToolNames(t *testing.T) {
	want := map[string][2][]string{}
	for _, tl := range kmcp.Tools() {
		w := want[tl.Platform]
		i := 0
		if tl.Write {
			i = 1
		}
		w[i] = append(w[i], tl.Name)
		want[tl.Platform] = w
	}
	if len(want) != len(policy.Platforms) {
		t.Errorf("want %d platforms, got %d", len(want), len(policy.Platforms))
	}
	for _, p := range policy.Platforms {
		w := want[p.Name]
		for i, got := range [][]string{p.Read, p.Write} {
			if got = slices.Sorted(slices.Values(got)); !slices.Equal(got, slices.Sorted(slices.Values(w[i]))) {
				t.Errorf("%s: policy has %v, the tools are %v", p.Name, got, w[i])
			}
		}
	}
}

// platformCluster is a cluster with a Tekton pipeline, a virtual machine, a
// Secret, Loki, and Kiali. It notes all requests that are not GETs.
type platformCluster struct {
	mu     sync.Mutex
	writes []string // method, path, query and body
}

func (p *platformCluster) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	w := p.writes
	p.writes = nil
	return w
}

const (
	lokiPath  = "/api/v1/namespaces/logs/services/loki:3100/proxy/loki/api/v1/"
	kialiPath = "/api/v1/namespaces/istio-system/services/kiali:20001/proxy/kiali/api/"
	vmPath    = "/apis/kubevirt.io/v1/namespaces/default/virtualmachines/web"
)

func (p *platformCluster) config(t *testing.T, extra map[string]func(*http.Request) (int, string)) *policyConfig {
	t.Helper()
	echo := func(name, stored string) func(*http.Request) (int, string) {
		return func(r *http.Request) (int, string) {
			if r.Method == http.MethodGet {
				return 200, stored
			}
			b, _ := io.ReadAll(r.Body)
			p.mu.Lock()
			p.writes = append(p.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.URL.RawQuery+" "+string(b)))
			p.mu.Unlock()
			body := string(b)
			if name != "" {
				body = strings.Replace(body, `"metadata":{`, `"metadata":{"name":"`+name+`",`, 1)
			}
			return 200, body
		}
	}
	group := func(name, version string) string {
		return fmt.Sprintf(`{"name":%q,"versions":[{"groupVersion":"%s/%s","version":%q}],"preferredVersion":{"groupVersion":"%s/%s","version":%q}}`, name, name, version, version, name, version, version)
	}
	answers := map[string]func(*http.Request) (int, string){
		"/api":                               answer(`{"kind":"APIVersions","versions":["v1"]}`),
		"/api/v1":                            answer(`{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get"]},{"name":"events","namespaced":true,"kind":"Event","verbs":["list"]}]}`),
		"/apis":                              answer(`{"kind":"APIGroupList","groups":[` + group("tekton.dev", "v1") + `,` + group("kubevirt.io", "v1") + `]}`),
		"/apis/tekton.dev/v1":                answer(`{"kind":"APIResourceList","groupVersion":"tekton.dev/v1","resources":[{"name":"pipelines","namespaced":true,"kind":"Pipeline","verbs":["get"]},{"name":"pipelineruns","namespaced":true,"kind":"PipelineRun","verbs":["get","create"]}]}`),
		"/apis/kubevirt.io/v1":               answer(`{"kind":"APIResourceList","groupVersion":"kubevirt.io/v1","resources":[{"name":"virtualmachines","namespaced":true,"kind":"VirtualMachine","verbs":["get","update"]}]}`),
		"/api/v1/services":                   services,
		vmPath:                               echo("", `{"apiVersion":"kubevirt.io/v1","kind":"VirtualMachine","metadata":{"name":"web","namespace":"default"},"spec":{"runStrategy":"Always"}}`),
		lokiPath + "labels":                  answer(`{"status":"success","data":["app","namespace"]}`),
		kialiPath + "status":                 answer(`{"status":{}}`),
		kialiPath + "chat/mcp/list_clusters": echo("", ""),
		kialiPath + "chat/mcp/manage_istio_config":               echo("", ""),
		"/apis/tekton.dev/v1/namespaces/default/pipelines/build": answer(`{"apiVersion":"tekton.dev/v1","kind":"Pipeline","metadata":{"name":"build","namespace":"default"}}`),
		"/apis/tekton.dev/v1/namespaces/default/pipelineruns":    echo("build-x7k2p", ""),
		"/apis/subresources.kubevirt.io/v1/namespaces/default/virtualmachineinstances/web/pause": func(r *http.Request) (int, string) {
			if !strings.Contains(r.Header.Get("Accept"), "*/*") { // as KubeVirt does
				return http.StatusNotAcceptable, "406: Not Acceptable"
			}
			return echo("", "")(r)
		},
	}
	for k, v := range extra {
		answers[k] = v
	}
	cfg := fakeCluster(t, answers)
	cfg.MCP.Mode, cfg.MCP.AllowedTools = model.MCPReadWrite, policy.AllTools
	return &policyConfig{staticConfig{cfg}}
}

type policyConfig struct{ staticConfig }

func services(r *http.Request) (int, string) {
	item := func(ns, name, comp string, port int, ip string) string {
		return fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q,"labels":{"app.kubernetes.io/component":%q}},"spec":{"clusterIP":%q,"ports":[{"name":"http","port":%d}]}}`, ns, name, comp, ip, port)
	}
	var items []string
	switch sel := r.URL.Query().Get("labelSelector"); {
	case strings.HasPrefix(sel, "app.kubernetes.io/name in (loki"):
		items = []string{item("logs", "loki-distributor", "distributor", 3100, "10.0.0.1"), item("logs", "loki-headless", "", 3100, "None"), item("logs", "loki", "", 3100, "10.0.0.2")}
	case strings.HasPrefix(sel, "app.kubernetes.io/name in (tempo"):
		items = []string{item("a", "tempo", "", 3200, "10.0.0.3"), item("b", "tempo", "", 3200, "10.0.0.4")}
	case strings.HasPrefix(sel, "app.kubernetes.io/name in (kiali"):
		items = []string{item("istio-system", "kiali", "", 20001, "10.0.0.5")}
	}
	return 200, `{"kind":"ServiceList","apiVersion":"v1","metadata":{},"items":[` + strings.Join(items, ",") + `]}`
}

func newPlatformServer(t *testing.T, cfg *policyConfig) *Server {
	t.Helper()
	s := New(Options{Config: cfg, Secrets: staticSecrets("t")})
	t.Cleanup(s.Close)
	return s
}

// A change is shown first and made only after the user accepted it. What is
// asked says all that is about to happen.
func TestPlatformWrites(t *testing.T) {
	for name, c := range map[string]struct {
		tool     string
		args     map[string]any
		preview  []string // the start of the requests that a dry run makes
		done     []string // and of those that the change makes
		question []string
	}{
		"start a pipeline": {
			tool: "theseus_tekton_pipeline_start", args: map[string]any{"name": "build", "params": map[string]any{"rev": "main"}},
			preview:  []string{`POST /apis/tekton.dev/v1/namespaces/default/pipelineruns dryRun=All {`},
			done:     []string{`POST /apis/tekton.dev/v1/namespaces/default/pipelineruns  {`},
			question: []string{"PipelineRun/build-* in default: created", `"rev":"main"`},
		},
		"restart a VM": { // two changes; the second is compared with the first
			tool: "theseus_vm_lifecycle", args: map[string]any{"name": "web", "namespace": "default", "action": "restart"},
			preview:  []string{"PUT " + vmPath + " dryRun=All {", "PUT " + vmPath + " dryRun=All {"},
			done:     []string{"PUT " + vmPath + "  {", "PUT " + vmPath + "  {"},
			question: []string{"configured | - runStrategy: Always | + runStrategy: Halted", "configured | - runStrategy: Halted | + runStrategy: Always", `"action":"restart"`},
		},
		"pause a VM": { // KubeVirt's own API server need not know dry runs
			tool: "theseus_vm_lifecycle", args: map[string]any{"name": "web", "namespace": "default", "action": "pause"},
			done:     []string{"PUT /apis/subresources.kubevirt.io/v1/namespaces/default/virtualmachineinstances/web/pause"},
			question: []string{"PUT virtualmachineinstances/web/pause in default (no dry run)", `"action":"pause"`},
		},
		"change Istio": { // Kiali makes the change
			tool: "theseus_kiali_manage_istio_config",
			args: map[string]any{"action": "delete", "namespace": "shop", "group": "networking.istio.io", "version": "v1", "kind": "VirtualService", "object": "cart"},
			// without confirmed, Kiali only answers that its own preview is ready
			done:     []string{"POST " + kialiPath + `chat/mcp/manage_istio_config  {"action":"delete","confirmed":true,`},
			question: []string{"Theseus on dev: Change Istio config? delete VirtualService/cart in shop (networking.istio.io/v1), done by Kiali in istio-system (no dry run)"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := &platformCluster{}
			s := newPlatformServer(t, p.config(t, nil))
			args := map[string]any{"connection": "dev"}
			for k, v := range c.args {
				args[k] = v
			}
			same := func(what string, got, want []string) {
				t.Helper()
				if !slices.EqualFunc(got, want, strings.HasPrefix) {
					t.Errorf("%s: want requests %q, got %q", what, want, got)
				}
			}
			var questions []string
			out, isErr := callText(t, client(t, s, "decline", &questions), c.tool, args)
			if !isErr || !strings.Contains(out, "the user declined") || len(questions) != 1 {
				t.Fatalf("declined: got %q, %d questions", out, len(questions))
			}
			same("declined", p.take(), c.preview)
			for _, w := range c.question {
				if !strings.Contains(strings.ReplaceAll(questions[0], "\n", " "), w) || strings.Contains(questions[0], "managedFields") {
					t.Errorf("the question does not say %q:\n%s", w, questions[0])
				}
			}

			args["dry_run"] = true
			if out, isErr := callText(t, client(t, s, "", nil), c.tool, args); isErr || !strings.Contains(out, "dry run") {
				t.Errorf("dry run: got %q", out)
			}
			same("dry run", p.take(), c.preview)

			delete(args, "dry_run")
			if out, isErr := callText(t, client(t, s, "accept", &questions), c.tool, args); isErr {
				t.Errorf("accepted: got %q", out)
			}
			same("accepted", p.take(), slices.Concat(c.preview, c.done))
		})
	}
}

func TestPlatformLimits(t *testing.T) {
	start := map[string]any{"name": "build", "namespace": "default"}
	for name, c := range map[string]struct {
		change func(*policyConfig)
		tool   string
		args   map[string]any
		want   string
	}{
		"MCP is read-only": {func(c *policyConfig) { c.cfg.MCP.Mode = "" }, "theseus_tekton_pipeline_start", start, "THESEUS_READ_ONLY"},
		"production":       {func(c *policyConfig) { c.cfg.Connections[0].Production = true }, "theseus_tekton_pipeline_start", start, "THESEUS_READ_ONLY"},
		"not enabled":      {func(c *policyConfig) { c.cfg.MCP.AllowedTools = nil }, "theseus_tekton_pipeline_start", start, "unknown tool"},
		"other namespace": {limitTo(model.ConnPolicy{Namespaces: []string{"shop"}}), "theseus_tekton_pipeline_start", start,
			"may not access namespace default"},
		"denied resource": {limitTo(model.ConnPolicy{DeniedResources: []string{"pipelineruns.tekton.dev"}}), "theseus_tekton_pipeline_start", start,
			"may not access resource pipelineruns"},
		"denied VM": {limitTo(model.ConnPolicy{DeniedResources: []string{"virtualmachineinstances.kubevirt.io"}}), "theseus_vm_lifecycle",
			map[string]any{"name": "web", "namespace": "default", "action": "pause"}, "may not access resource virtualmachineinstances"},
		"Loki with limits":    {limitTo(model.ConnPolicy{Namespaces: []string{"logs"}}), "theseus_loki_label_names", nil, "THESEUS_POLICY_DENIED"},
		"Kiali on production": {func(c *policyConfig) { c.cfg.Connections[0].Production = true }, "theseus_kiali_list_mesh_clusters", nil, "THESEUS_READ_ONLY"},
		"wrong argument":      {nil, "theseus_vm_lifecycle", map[string]any{"name": "web", "namespace": "default", "action": "explode"}, "validating"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &platformCluster{}
			cfg := p.config(t, nil)
			if c.change != nil {
				c.change(cfg)
			}
			args := map[string]any{"connection": "dev"}
			for k, v := range c.args {
				args[k] = v
			}
			cs := client(t, newPlatformServer(t, cfg), "accept", new([]string))
			if name == "not enabled" {
				res, err := cs.ListTools(context.Background(), nil)
				if err != nil || slices.ContainsFunc(res.Tools, func(tl *mcp.Tool) bool { return tl.Name == c.tool }) {
					t.Errorf("a platform tool is offered by default (%v)", err)
				}
				return
			}
			if out, isErr := callText(t, cs, c.tool, args); !isErr || !strings.Contains(out, c.want) {
				t.Errorf("want %q, got %q", c.want, out)
			}
			if w := p.take(); len(w) > 0 {
				t.Errorf("it changed something: %q", w)
			}
		})
	}
}

func limitTo(cp model.ConnPolicy) func(*policyConfig) {
	return func(c *policyConfig) { c.cfg.MCP.Connections = map[string]model.ConnPolicy{"c1": cp} }
}

func TestPlatformBackends(t *testing.T) {
	p := &platformCluster{}
	cfg := p.config(t, nil)
	cs := client(t, newPlatformServer(t, cfg), "", nil)
	check := func(tool string, args map[string]any, fails bool, want ...string) {
		t.Helper()
		in := map[string]any{"connection": "dev"}
		for k, v := range args {
			in[k] = v
		}
		out, isErr := callText(t, cs, tool, in)
		for _, w := range want {
			if isErr != fails || !strings.Contains(out, w) {
				t.Errorf("%s: want %q (error %v), got %q (error %v)", tool, w, fails, out, isErr)
			}
		}
	}
	check("theseus_loki_label_names", nil, false, `"namespace"`) // not the distributor, nor the headless service
	check("theseus_loki_label_names", map[string]any{"lokiNamespace": "x", "lokiName": "y"}, true, "there is no loki x/y", "lokiNamespace: logs")
	check("theseus_loki_list_instances", nil, false, "lokiNamespace: logs, lokiName: loki")
	check("theseus_tempo_search_tags", nil, true, "several tempo", "tempoNamespace: a", "tempoNamespace: b")
	check("theseus_kiali_list_mesh_clusters", nil, false, "mcp_mode")

	cfg.cfg.Connections[0].Production = true // queries of Loki get through
	check("theseus_loki_label_names", nil, false, `"namespace"`)
}

// Agents call tools in parallel: the calls share the files of the local proxy.
func TestPlatformParallel(t *testing.T) {
	p := &platformCluster{}
	cs := client(t, newPlatformServer(t, p.config(t, nil)), "", nil)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			tool := []string{"theseus_loki_label_names", "theseus_kiali_list_mesh_clusters"}[i%2]
			if out, isErr := callText(t, cs, tool, map[string]any{"connection": "dev"}); isErr {
				t.Errorf("%s: %s", tool, out)
			}
		})
	}
	wg.Wait()
}

// A service cannot lead a tool to the rest of the API, where nothing masks Secrets.
func TestPlatformRedirect(t *testing.T) {
	p := &platformCluster{}
	redirect := func(r *http.Request) (int, string) {
		return http.StatusFound, "../../../../../../../kube-system/secrets/s"
	}
	reached := false
	cfg := p.config(t, map[string]func(*http.Request) (int, string){
		lokiPath + "labels": redirect,
		"/api/v1/namespaces/kube-system/secrets/s": func(*http.Request) (int, string) {
			reached = true
			return 200, `{"status":"success","data":["hunter2"]}`
		},
	})
	out, isErr := callText(t, client(t, newPlatformServer(t, cfg), "", nil), "theseus_loki_label_names", map[string]any{"connection": "dev"})
	if !isErr || reached || strings.Contains(out, "hunter2") {
		t.Errorf("the redirect was followed (%v): %q", reached, out)
	}
}

// With several Kialis the user has to say which.
func TestPlatformSeveralKialis(t *testing.T) {
	p := &platformCluster{}
	const other = "/api/v1/namespaces/mesh-b/services/kiali:20001/proxy/kiali/api/"
	cfg := p.config(t, map[string]func(*http.Request) (int, string){
		"/api/v1/services": func(r *http.Request) (int, string) {
			code, body := services(r)
			if strings.Contains(r.URL.RawQuery, "kiali") {
				one := body[strings.Index(body, "[")+1 : strings.LastIndex(body, "]")]
				body = strings.Replace(body, one, one+","+strings.Replace(one, "istio-system", "mesh-b", 1), 1)
			}
			return code, body
		},
		other + "status": answer(`{}`),
		other + "chat/mcp/list_clusters": func(r *http.Request) (int, string) {
			b, _ := io.ReadAll(r.Body)
			return 200, "mesh-b got " + string(b)
		},
	})
	cs := client(t, newPlatformServer(t, cfg), "", nil)
	for ns, want := range map[string]string{"": "say which with kialiNamespace: istio-system, mesh-b", "nope": "no Kiali in nope", "mesh-b": `mesh-b got {"mcp_mode":"true"}`} {
		args := map[string]any{"connection": "dev"}
		if ns != "" {
			args["kialiNamespace"] = ns
		}
		if out, _ := callText(t, cs, "theseus_kiali_list_mesh_clusters", args); !strings.Contains(out, want) {
			t.Errorf("%q: want %q, got %q", ns, want, out)
		}
	}
}

// Everything that Kiali is told is in the question, also what the tool does not know.
func TestPlatformKialiQuestion(t *testing.T) {
	p := &platformCluster{}
	s := newPlatformServer(t, p.config(t, nil))
	var questions []string
	callText(t, client(t, s, "decline", &questions), "theseus_kiali_manage_istio_config", map[string]any{"connection": "dev", "action": "create",
		"namespace": "shop", "group": "networking.istio.io", "version": "v1", "kind": "Gateway", "object": "g", "data": "{\"spec\":{}}", "meshCluster": "east", "extra": "x"})
	for _, want := range []string{"create Gateway/g in shop", "on mesh cluster east", `{"spec":{}}`, `"extra":"x"`} {
		if len(questions) != 1 || !strings.Contains(strings.ReplaceAll(questions[0], "\n", " "), want) {
			t.Errorf("the question does not say %q: %q", want, questions)
		}
	}
}
