//go:build integration

package integration

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/kubeimport"
	"github.com/fqix/theseus/internal/mcpserver"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

type staticConfig struct{ cfg *store.Config }

func (s staticConfig) LoadConfig() (*store.Config, error) { return s.cfg, nil }

// mcpSession starts theseus-mcp's server in memory against the kind cluster with
// a direct connection, one through an SSH host, one with the kubectl of that
// host, a namespace-limited one and
// one that is not exposed. mods may change the config before the server starts.
func mcpSession(t *testing.T, mods ...func(*store.Config)) *mcp.ClientSession {
	t.Helper()
	cands, err := kubeimport.ParseFile(env(t, "THESEUS_IT_HOST_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	var direct model.Connection
	secrets := memSecrets{}
	for _, c := range cands {
		if c.ContextName == env(t, "THESEUS_IT_HOST_CONTEXT") {
			direct = c.Connection
			secrets["key"], secrets["tok"] = c.Key, c.Token
		}
	}
	direct.ID, direct.Name = "d", "kind-direct"
	direct.Cluster.Auth.KeyRef, direct.Cluster.Auth.TokenRef = "key", "tok"

	// tunnel goes through the SSH host, with the same credentials
	tunnel := func(id, name, namespace string) model.Connection {
		c := tunnelConnection(t).Connection
		c.ID, c.Name, c.DefaultNamespace = id, name, namespace
		c.Cluster.Auth.KeyRef, c.Cluster.Auth.TokenRef = "key", "tok"
		return c
	}
	kubectl := kubectlConnection(t)
	kubectl.ID, kubectl.Name, kubectl.DefaultNamespace = "k", "kind-kubectl", "kube-system"
	own := tunnel("o", "kind-kubectl-own", "kube-system") // the host's kubectl with Theseus's kubeconfig
	own.Mode = model.ModeSSHKubectl
	cfg := &store.Config{
		Connections: []model.Connection{
			direct,
			tunnel("s", "kind-ssh", "kube-system"),
			kubectl,
			own,
			tunnel("l", "kind-limited", ""),
			tunnel("h", "kind-hidden", ""),
		},
		MCP: model.MCPPolicy{
			AllowedConnections: []string{"d", "s", "k", "o", "l"},
			Connections: map[string]model.ConnPolicy{
				"l": {Namespaces: []string{"kube-system"}, DeniedResources: []string{"configmaps"}},
			},
		},
	}
	for _, m := range mods {
		m(cfg)
	}
	s := mcpserver.New(mcpserver.Options{Config: staticConfig{cfg}, Secrets: secrets})
	t.Cleanup(s.Close)
	ms, err := s.MCPServer("it")
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := ms.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "it"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// mustOK calls a tool that must succeed and contain every want string.
func mustOK(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, want ...string) string {
	t.Helper()
	out, isErr := call(t, cs, tool, args)
	if isErr {
		t.Fatalf("%s %v failed: %s", tool, args, out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Fatalf("%s %v: output lacks %q:\n%s", tool, args, w, out)
		}
	}
	t.Logf("OK: %s %v (%d bytes)", tool, args, len(out))
	return out
}

// mustErr calls a tool that must fail with an error containing want.
func mustErr(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, want string) {
	t.Helper()
	out, isErr := call(t, cs, tool, args)
	if !isErr || !strings.Contains(out, want) {
		t.Fatalf("%s %v: want an error containing %q, got (error=%v) %s", tool, args, want, isErr, out)
	}
	t.Logf("OK: %s %v denied: %s", tool, args, firstLine(out))
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

// dnsPod finds a CoreDNS pod name with plain client-go, for the logs test.
func dnsPod(t *testing.T) string {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "THESEUS_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "THESEUS_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	kc := kubernetes.NewForConfigOrDie(cfg)
	pods, err := kc.CoreV1().Pods("kube-system").List(context.Background(), metav1.ListOptions{LabelSelector: "k8s-app=kube-dns"})
	if err != nil || len(pods.Items) == 0 {
		t.Fatalf("no CoreDNS pod: %v", err)
	}
	return pods.Items[0].Name
}

func TestMCPTools(t *testing.T) {
	cs := mcpSession(t)

	out := mustOK(t, cs, "theseus_list_connections", nil, "kind-direct", "kind-ssh", "kind-limited", "ssh root@127.0.0.1")
	if strings.Contains(out, "kind-hidden") {
		t.Fatalf("an unexposed connection was listed:\n%s", out)
	}

	for _, conn := range []string{"kind-direct", "kind-ssh", "kind-kubectl", "kind-kubectl-own"} {
		badQuery := "unclosed left parenthesis"
		if strings.HasPrefix(conn, "kind-kubectl") {
			badQuery = "mistake in the query" // kubectl get --raw prints no answer of an error
		}
		t.Run(conn, func(t *testing.T) {
			mustOK(t, cs, "theseus_api_resources", map[string]any{"connection": conn, "keyword": "deploy"}, "deployments", "apps/v1")
			mustOK(t, cs, "theseus_get", map[string]any{"connection": conn, "resource": "po", "namespace": "kube-system"}, "NAME", "READY", "kube-apiserver")
			mustOK(t, cs, "theseus_get", map[string]any{"connection": conn, "resource": "nodes"}, "control-plane")
			yml := mustOK(t, cs, "theseus_get", map[string]any{"connection": conn, "resource": "deployments.apps", "namespace": "kube-system", "name": "coredns", "output": "yaml"}, "kind: Deployment", "replicas:")
			if strings.Contains(yml, "managedFields") || strings.Contains(yml, "last-applied-configuration") {
				t.Fatalf("yaml was not sanitized:\n%s", yml)
			}
			mustOK(t, cs, "theseus_get", map[string]any{"connection": conn, "resource": "pods", "all_namespaces": true, "limit": 2}, "NAMESPACE", "the result is incomplete")
			mustOK(t, cs, "theseus_describe", map[string]any{"connection": conn, "resource": "deploy", "namespace": "kube-system", "name": "coredns"}, "kind: Deployment", "Events:")
			mustOK(t, cs, "theseus_events", map[string]any{"connection": conn, "all_namespaces": true, "limit": 5})
			mustOK(t, cs, "theseus_logs", map[string]any{"connection": conn, "namespace": "kube-system", "pod": dnsPod(t), "tail": 5})
			mustOK(t, cs, "theseus_explain", map[string]any{"connection": conn, "resource": "deployments", "field_path": "spec.replicas"}, "FIELD:    spec.replicas <integer>")
			// without metrics-server theseus_top fails with a clear error; with it (run.sh installs one), it answers
			if out, isErr := call(t, cs, "theseus_top", map[string]any{"connection": conn, "kind": "nodes"}); isErr && !strings.Contains(out, "metrics") {
				t.Fatalf("theseus_top error should mention metrics: %s", out)
			}
			// Helm releases (run.sh installs metrics-server and Prometheus with helm); values stay hidden
			mustOK(t, cs, "theseus_helm_releases", map[string]any{"connection": conn, "all_namespaces": true}, "prometheus", "metrics-server")
			mustOK(t, cs, "theseus_helm_releases", map[string]any{"connection": conn, "namespace": "monitoring", "name": "prometheus"}, "History:", "Objects:", "Values and notes are not shown")
			// metrics history from that Prometheus
			mustOK(t, cs, "theseus_metrics", map[string]any{"connection": conn, "kind": "node", "name": "k8s-control-plane", "minutes": 30}, "prometheus-server", "cpu", "memory")
			mustOK(t, cs, "theseus_metrics", map[string]any{"connection": conn, "kind": "cluster"}, "the cluster")
			mustErr(t, cs, "theseus_metrics", map[string]any{"connection": conn, "kind": "pod", "namespace": "kube-system", "name": "x\"}) or vector(1"}, "invalid name")
			mustErr(t, cs, "theseus_get", map[string]any{"connection": conn, "resource": "nosuchthings"}, "unknown resource")

			// the next page starts where the first one ended
			page := func(cont string) (names []string, next string) {
				args := map[string]any{"connection": conn, "resource": "pods", "namespace": "kube-system", "limit": 2}
				if cont != "" {
					args["continue"] = cont
				}
				out := mustOK(t, cs, "theseus_get", args, "for the next page set continue=")
				lines := strings.Split(out, "\n")
				for _, l := range lines[1:3] {
					names = append(names, strings.Fields(l)[0])
				}
				_, next, _ = strings.Cut(out, "continue=")
				next, _, _ = strings.Cut(next, ";")
				return names, next
			}
			first, next := page("")
			if second, _ := page(next); slices.ContainsFunc(second, func(n string) bool { return slices.Contains(first, n) }) {
				t.Errorf("the second page %v repeats the first %v", second, first)
			}

			mustOK(t, cs, "theseus_health", map[string]any{"connection": conn}, "Health of the cluster", "Nodes", "Warning events", "Alerts:")
			mustOK(t, cs, "theseus_health", map[string]any{"connection": conn, "namespace": "kube-system"}, "Health of namespace kube-system", "Pods")
			mustOK(t, cs, "theseus_query", map[string]any{"connection": conn, "query": `sum by (job) (up{job="prometheus"})`}, "VALUE", `{job="prometheus"}`)
			mustOK(t, cs, "theseus_query", map[string]any{"connection": conn, "query": "up", "minutes": 10}, "LATEST", "AVG")
			mustErr(t, cs, "theseus_query", map[string]any{"connection": conn, "query": "sum("}, badQuery)
			// for some seconds after a target came or went (TestGPUs) Prometheus has no types
			waitLong(t, context.Background(), "the type of a metric", func() bool {
				out := mustOK(t, cs, "theseus_metric_names", map[string]any{"connection": conn, "keyword": "working_set container"}, "container_memory_working_set_bytes")
				return strings.Contains(out, "gauge")
			})
			mustOK(t, cs, "theseus_metric_names", map[string]any{"connection": conn, "metric": `up{job="prometheus"}`}, "series in the last hour", "instance")
			mustOK(t, cs, "theseus_alerts", map[string]any{"connection": conn}, "Prometheus at monitoring/prometheus-server")
			mustOK(t, cs, "theseus_node_stats", map[string]any{"connection": conn, "node": "k8s-control-plane"}, "root disk", "Pods that use the most memory", "kube-apiserver")
		})
	}

	// node logs have to be enabled
	t.Run("node logs", func(t *testing.T) {
		nl := mcpSession(t, func(c *store.Config) { c.MCP.AllowedTools = policy.OptionalTools })
		for _, conn := range []string{"kind-direct", "kind-kubectl"} {
			mustOK(t, nl, "theseus_node_logs", map[string]any{"connection": conn, "node": "k8s-control-plane", "query": "/"}, "Directory /var/log/", "pods/")
			mustOK(t, nl, "theseus_node_logs", map[string]any{"connection": conn, "node": "k8s-control-plane", "query": "/alternatives.log", "tail": 1}, "update-alternatives")
		}
	})

	// kubectl over SSH stays read-only when writes are allowed
	t.Run("kubectl refuses writes", func(t *testing.T) {
		rw := mcpSession(t, func(c *store.Config) { c.MCP.Mode, c.MCP.AllowedTools = model.MCPReadWrite, policy.AllTools })
		mustErr(t, rw, "theseus_delete", map[string]any{"connection": "kind-kubectl", "resource": "pods", "name": "nosuchpod"}, "THESEUS_READ_ONLY")
	})

	t.Run("limited", func(t *testing.T) {
		mustOK(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "pods", "namespace": "kube-system"}, "kube-apiserver")
		mustOK(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "nodes"}, "control-plane")
		mustOK(t, cs, "theseus_health", map[string]any{"connection": "kind-limited", "namespace": "kube-system"}, "Health of namespace kube-system")
		mustErr(t, cs, "theseus_health", map[string]any{"connection": "kind-limited"}, "THESEUS_POLICY_DENIED")
		mustErr(t, cs, "theseus_query", map[string]any{"connection": "kind-limited", "query": "up"}, "THESEUS_POLICY_DENIED")
		mustErr(t, cs, "theseus_node_stats", map[string]any{"connection": "kind-limited", "node": "k8s-control-plane"}, "THESEUS_POLICY_DENIED")
		mustErr(t, cs, "theseus_helm_releases", map[string]any{"connection": "kind-limited", "namespace": "monitoring"}, "may not access namespace monitoring")
		mustErr(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "pods"}, "THESEUS_POLICY_DENIED")
		mustErr(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "pods", "all_namespaces": true}, "specify one of: kube-system")
		mustErr(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "configmaps", "namespace": "kube-system"}, "may not access resource configmaps")
		mustErr(t, cs, "theseus_get", map[string]any{"connection": "kind-limited", "resource": "clusterroles"}, "cluster-scoped resource clusterroles is not allowed")
		mustErr(t, cs, "theseus_logs", map[string]any{"connection": "kind-limited", "namespace": "default", "pod": "x"}, "THESEUS_POLICY_DENIED")
	})

	mustErr(t, cs, "theseus_get", map[string]any{"connection": "kind-hidden", "resource": "pods"}, "not exposed to MCP")
}
