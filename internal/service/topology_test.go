package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// memFetch serves objects from memory, by resource; absent types are not installed.
type memFetch map[string][]unstructured.Unstructured

func (m memFetch) list(_ context.Context, resource, ns string) ([]unstructured.Unstructured, bool, error) {
	items, ok := m[resource]
	if !ok {
		return nil, false, nil
	}
	if ns != "" && slices.Contains([]string{"nodes", "persistentvolumes", "gatewayclasses." + gatewayGroup}, resource) {
		return nil, false, fmt.Errorf("list %s: the server could not find the requested resource", resource) // as the API server answers
	}
	var out []unstructured.Unstructured
	for _, o := range items {
		if ns == "" || o.GetNamespace() == ns {
			out = append(out, o)
		}
	}
	return out, true, nil
}

// refused: a "!resource" key marks the resource as one the user may not list.
func (m memFetch) refused(resource, _ string) bool {
	_, ok := m["!"+resource]
	return ok
}

var testAPIVersions = map[string]string{
	"Gateway": gatewayGroup + "/v1", "GatewayClass": gatewayGroup + "/v1", "HTTPRoute": gatewayGroup + "/v1", "TCPRoute": gatewayGroup + "/v1alpha2",
	"Ingress": "networking.k8s.io/v1", "IngressClass": "networking.k8s.io/v1", "Deployment": "apps/v1", "ReplicaSet": "apps/v1",
	"HorizontalPodAutoscaler": "autoscaling/v2", "StorageClass": "storage.k8s.io/v1",
}

func (memFetch) resourceFor(gvk schema.GroupVersionKind) (resource string, namespaced, ok bool) {
	r := map[string]string{"Deployment": "deployments.apps", "ReplicaSet": "replicasets.apps", "StatefulSet": "statefulsets.apps",
		"Database": "databases.db.example.com", "Node": "nodes", "GatewayClass": "gatewayclasses." + gatewayGroup}[gvk.Kind]
	return r, gvk.Kind != "Node" && gvk.Kind != "GatewayClass", r != ""
}

func objs(t *testing.T, docs ...string) []unstructured.Unstructured {
	t.Helper()
	var out []unstructured.Unstructured
	for _, d := range docs {
		// through JSON, as the API answers: numbers are int64
		var m map[string]any
		if err := yaml.Unmarshal([]byte(d), &m); err != nil {
			t.Fatal(err)
		}
		if m["apiVersion"] == nil {
			m["apiVersion"] = cmpString(testAPIVersions[fmt.Sprint(m["kind"])], "v1")
		}
		j, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var u unstructured.Unstructured
		if err := u.UnmarshalJSON(j); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

func pod(name, app string, ready bool) string {
	return fmt.Sprintf("{kind: Pod, metadata: {namespace: web, name: %s, labels: {app: %s}}, status: {phase: Running, conditions: [{type: Ready, status: %q}]}}", name, app, map[bool]string{true: "True", false: "False"}[ready])
}

// describe lists the graph as lines, edges as "from -> to [label]".
func describe(tp Topology) string {
	var b strings.Builder
	for _, n := range tp.Nodes {
		fmt.Fprintf(&b, "%s %s %q %s\n", n.ID, n.Status, n.Detail, n.Resource)
	}
	for _, e := range tp.Edges {
		fmt.Fprintf(&b, "%s -> %s [%s]\n", e.From, e.To, e.Label)
	}
	return b.String()
}

func TestGatewayTopology(t *testing.T) {
	gw := objs(t, `{kind: Gateway, metadata: {namespace: web, name: gw}, spec: {gatewayClassName: eg, listeners: [
	  {name: http, protocol: HTTP, port: 80}, {name: https, protocol: HTTPS, port: 443, hostname: "*.example.com"}, {name: tcp, protocol: TCP, port: 5432}]},
	  status: {addresses: [{value: 10.0.0.1}], conditions: [{type: Accepted, status: "True"}, {type: Programmed, status: "True"}],
	    listeners: [{name: http, attachedRoutes: 1, conditions: [{type: Programmed, status: "True"}]}]}}`)[0]
	pods := []string{pod("api-0", "api", true), pod("api-1", "api", false)}
	for i := range 7 {
		pods = append(pods, pod(fmt.Sprintf("web-%d", i), "web", true))
	}
	f := memFetch{
		"gatewayclasses." + gatewayGroup: objs(t, `{kind: GatewayClass, metadata: {name: eg}, spec: {controllerName: gateway.envoyproxy.io/gatewayclass-controller}, status: {conditions: [{type: Accepted, status: "True"}]}}`),
		"httproutes." + gatewayGroup: objs(t,
			// attaches to the HTTP listeners only (no sectionName), with two rules
			`{kind: HTTPRoute, metadata: {namespace: web, name: site}, spec: {parentRefs: [{name: gw}], hostnames: [www.example.com], rules: [
			  {matches: [{path: {value: /api}}], backendRefs: [{name: api, port: 8080, weight: 90}, {name: gone, port: 80}]},
			  {backendRefs: [{name: web, port: 80}]}]},
			  status: {parents: [{parentRef: {name: gw}, conditions: [{type: Accepted, status: "True"}, {type: ResolvedRefs, status: "False"}]}]}}`,
			// another Gateway's route is left out
			`{kind: HTTPRoute, metadata: {namespace: web, name: other}, spec: {parentRefs: [{name: other-gw}], rules: [{backendRefs: [{name: api}]}]}}`),
		"tcproutes." + gatewayGroup: objs(t, `{kind: TCPRoute, metadata: {namespace: web, name: db}, spec: {parentRefs: [{name: gw, sectionName: tcp}], rules: [{backendRefs: [{name: pg, namespace: data, port: 5432}]}]}}`),
		"services": objs(t,
			`{kind: Service, metadata: {namespace: web, name: api}, spec: {type: ClusterIP, selector: {app: api}, ports: [{port: 8080}]}}`,
			`{kind: Service, metadata: {namespace: web, name: web}, spec: {type: ClusterIP, selector: {app: web}, ports: [{port: 80}]}}`,
			`{kind: Service, metadata: {namespace: data, name: pg}, spec: {type: ClusterIP, ports: [{port: 5432}]}}`),
		"pods": objs(t, pods...),
	}
	g := newTopoGraph(f)
	if err := g.gateway(context.Background(), &gw); err != nil {
		t.Fatal(err)
	}
	got := describe(g.t)
	for _, want := range []string{
		`GatewayClass//eg ok "gateway.envoyproxy.io/gatewayclass-controller" gatewayclasses.gateway.networking.k8s.io`,
		`Gateway/web/gw ok "10.0.0.1"`,
		`Listener/web/gw/http ok "HTTP :80 (1 routes)"`,
		`Listener/web/gw/https  "HTTPS :443 *.example.com"`,
		`HTTPRoute/web/site error "www.example.com"`,
		`Service/web/api warning "ClusterIP 8080, 1/2 ready"` + " services",
		`Service/web/gone missing ""`,
		`Service/web/web ok "ClusterIP 80, 7/7 ready"`,
		`Service/data/pg  "ClusterIP 5432"`, // no selector: no pods
		`Pod/web/api-1 warning`,
		`More/Service/web/web  ""`,
		"GatewayClass//eg -> Gateway/web/gw []",
		"Listener/web/gw/http -> HTTPRoute/web/site []",
		"Listener/web/gw/https -> HTTPRoute/web/site []",
		"HTTPRoute/web/site -> Service/web/api [/api :8080 w=90]",
		"HTTPRoute/web/site -> Service/web/gone [/api :80]",
		"HTTPRoute/web/site -> Service/web/web [/ :80]",
		"Listener/web/gw/tcp -> TCPRoute/web/db []",
		"TCPRoute/web/db -> Service/data/pg [:5432]",
		"Service/web/web -> Pod/web/web-4 []",
		"Service/web/web -> More/Service/web/web []",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	for _, no := range []string{"HTTPRoute/web/other", "Listener/web/gw/tcp -> HTTPRoute", "Pod/web/web-5", "Listener/web/gw/http -> TCPRoute"} {
		if strings.Contains(got, no) {
			t.Errorf("unexpected %q in\n%s", no, got)
		}
	}
	if strings.Contains(got, "More/Service/web/api") {
		t.Errorf("two pods are not cut:\n%s", got)
	}
	for _, n := range g.t.Nodes {
		if n.ID == "More/Service/web/web" && n.Name != "+2" {
			t.Errorf("more node: %+v", n)
		}
	}
}

func TestIngressTopology(t *testing.T) {
	ing := objs(t, `{kind: Ingress, metadata: {namespace: web, name: site, annotations: {kubernetes.io/ingress.class: nginx}}, spec: {
	  defaultBackend: {service: {name: web, port: {number: 80}}},
	  tls: [{hosts: [www.example.com], secretName: site-tls}],
	  rules: [{host: www.example.com, http: {paths: [{path: /api, backend: {service: {name: api, port: {name: http}}}}, {path: /, backend: {service: {name: web, port: {number: 80}}}}]}},
	          {http: {paths: [{backend: {resource: {apiGroup: k8s.example.com, kind: StorageBucket, name: assets}}}]}}]},
	  status: {loadBalancer: {ingress: [{hostname: lb.example.com}]}}}`)[0]
	f := memFetch{
		"ingressclasses.networking.k8s.io": objs(t), // installed, but no class named nginx
		"services":                         objs(t, `{kind: Service, metadata: {namespace: web, name: web}, spec: {selector: {app: web}, ports: [{port: 80}]}}`),
		"pods":                             objs(t, pod("web-0", "web", true)),
	}
	g := newTopoGraph(f)
	if err := g.ingress(context.Background(), &ing); err != nil {
		t.Fatal(err)
	}
	got := describe(g.t)
	for _, want := range []string{
		`Ingress/web/site  "lb.example.com"`,
		`IngressClass//nginx missing ""`,
		"IngressClass//nginx -> Ingress/web/site []",
		"Ingress/web/site -> Service/web/web [default :80]",
		"Ingress/web/site -> Host/web/site/www.example.com []",
		"Host/web/site/www.example.com -> Secret/web/site-tls [TLS]",
		"Host/web/site/www.example.com -> Service/web/api [/api :http]",
		`Service/web/api missing ""`,
		"Host/web/site/www.example.com -> Service/web/web [/ :80]",
		"Host/web/site/* -> StorageBucket/web/assets [/]",
		"Service/web/web -> Pod/web/web-0 []",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// labels of the same link are joined once each
func TestTopologyEdgeLabels(t *testing.T) {
	g := newTopoGraph(memFetch{})
	g.edge("a", "b", "/x")
	g.edge("a", "b", "/y")
	g.edge("a", "b", "/x")
	if len(g.t.Edges) != 1 || g.t.Edges[0].Label != "/x, /y" {
		t.Fatalf("%+v", g.t.Edges)
	}
}

func TestGenericTopology(t *testing.T) {
	f := memFetch{
		"deployments.apps": objs(t, `{kind: Deployment, metadata: {namespace: web, name: api, uid: d1, ownerReferences: [{apiVersion: db.example.com/v1, kind: Database, name: shop, uid: c1}]},
		  spec: {replicas: 2, template: {metadata: {labels: {app: api, tier: be}}}}, status: {readyReplicas: 1}}`),
		"databases.db.example.com": objs(t, `{apiVersion: db.example.com/v1, kind: Database, metadata: {namespace: web, name: shop, uid: c1}}`),
		"replicasets.apps":         objs(t, `{kind: ReplicaSet, metadata: {namespace: web, name: api-7f, uid: r1, ownerReferences: [{apiVersion: apps/v1, kind: Deployment, name: api, uid: d1}]}, spec: {replicas: 1}, status: {readyReplicas: 1}}`),
		"pods": objs(t, `{kind: Pod, metadata: {namespace: web, name: api-7f-a, labels: {app: api, tier: be}, ownerReferences: [{apiVersion: apps/v1, kind: ReplicaSet, name: api-7f, uid: r1}]},
		  spec: {nodeName: n1, serviceAccountName: api, containers: [{name: c, envFrom: [{configMapRef: {name: api-env}}], env: [{name: P, valueFrom: {secretKeyRef: {name: db, key: p}}}]}],
		    volumes: [{name: d, persistentVolumeClaim: {claimName: data}}, {name: kube-api-access-x1, projected: {sources: [{configMap: {name: kube-root-ca.crt}}]}}]},
		  status: {phase: Running, conditions: [{type: Ready, status: "True"}]}}`,
			`{kind: Pod, metadata: {namespace: kube-system, name: coredns-x}, spec: {nodeName: n1, containers: [{name: c}]}}`), // on the same node, unrelated
		"services": objs(t, `{kind: Service, metadata: {namespace: web, name: api}, spec: {selector: {app: api}}}`,
			`{kind: Service, metadata: {namespace: web, name: other}, spec: {selector: {app: other}}}`),
		"horizontalpodautoscalers.autoscaling": objs(t, `{kind: HorizontalPodAutoscaler, metadata: {namespace: web, name: api}, spec: {scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: api}}}`),
		"configmaps":                           objs(t, `{kind: ConfigMap, metadata: {namespace: web, name: api-env}}`),
		"secrets":                              objs(t),
		"serviceaccounts":                      objs(t, `{kind: ServiceAccount, metadata: {namespace: web, name: api}}`),
		"persistentvolumeclaims":               objs(t, `{kind: PersistentVolumeClaim, metadata: {namespace: web, name: data}, spec: {volumeName: pv1, storageClassName: fast}, status: {phase: Bound}}`),
		"persistentvolumes":                    objs(t, `{kind: PersistentVolume, metadata: {name: pv1}, spec: {storageClassName: fast, claimRef: {namespace: web, name: data}}, status: {phase: Bound}}`),
		"nodes":                                objs(t, `{kind: Node, metadata: {name: n1}, status: {conditions: [{type: Ready, status: "True"}]}}`),
		"ingresses.networking.k8s.io":          objs(t, `{kind: Ingress, metadata: {namespace: web, name: site}, spec: {rules: [{host: a.example.com, http: {paths: [{path: /api, backend: {service: {name: api}}}]}}]}}`),
	}
	build := func(resource string, o unstructured.Unstructured) string {
		g := newTopoGraph(f)
		if err := g.generic(context.Background(), topoObject{&o, resource}); err != nil {
			t.Fatal(err)
		}
		return describe(g.t)
	}

	// a Deployment: its owner, Services and HPA above; its ReplicaSet and pods below
	got := build("deployments.apps", f["deployments.apps"][0])
	for _, want := range []string{
		`Deployment/web/api warning "" deployments.apps`,
		"Database/web/shop -> Deployment/web/api []",
		"Service/web/api -> Deployment/web/api []",
		"HorizontalPodAutoscaler/web/api -> Deployment/web/api [scales]",
		"Deployment/web/api -> ReplicaSet/web/api-7f []",
		"ReplicaSet/web/api-7f -> Pod/web/api-7f-a []",
		"Ingress/web/site -> Service/web/api [a.example.com/api]", // two steps up
	} {
		if !strings.Contains(got, want) {
			t.Errorf("deployment: missing %q in\n%s", want, got)
		}
	}
	for _, no := range []string{"Service/web/other", "ConfigMap/web/api-env"} { // three steps down
		if strings.Contains(got, no) {
			t.Errorf("deployment: unexpected %q in\n%s", no, got)
		}
	}

	// a pod: what it uses, and up to the Deployment
	got = build("pods", f["pods"][0])
	for _, want := range []string{
		"ReplicaSet/web/api-7f -> Pod/web/api-7f-a []",
		"Deployment/web/api -> ReplicaSet/web/api-7f []",
		"Service/web/api -> Pod/web/api-7f-a []",
		"Pod/web/api-7f-a -> ConfigMap/web/api-env [env]",
		"Pod/web/api-7f-a -> Secret/web/db [env]",
		`Secret/web/db missing ""`,
		"Pod/web/api-7f-a -> PersistentVolumeClaim/web/data [volume]",
		"PersistentVolumeClaim/web/data -> PersistentVolume//pv1 []",
		"PersistentVolumeClaim/web/data -> StorageClass//fast []",
		"Pod/web/api-7f-a -> ServiceAccount/web/api []",
		`Node//n1 ok`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("pod: missing %q in\n%s", want, got)
		}
	}
	for _, no := range []string{"coredns-x", "kube-root-ca.crt"} { // the node's other pods; the token volume every pod has
		if strings.Contains(got, no) {
			t.Errorf("pod: unexpected %q in\n%s", no, got)
		}
	}
	if strings.Contains(got, `StorageClass//fast missing`) || !strings.Contains(got, `StorageClass//fast  ""`) {
		t.Errorf("a type the cluster does not serve is not missing:\n%s", got)
	}

	// a Secret the user may not list is not missing: it may well be there
	f["!secrets"] = nil
	got = build("pods", f["pods"][0])
	delete(f, "!secrets")
	if !strings.Contains(got, `Secret/web/db  ""`) {
		t.Errorf("refused secrets are not missing:\n%s", got)
	}

	// a ConfigMap: the pods that use it, and their owners
	got = build("configmaps", f["configmaps"][0])
	for _, want := range []string{"Pod/web/api-7f-a -> ConfigMap/web/api-env [env]", "ReplicaSet/web/api-7f -> Pod/web/api-7f-a []"} {
		if !strings.Contains(got, want) {
			t.Errorf("configmap: missing %q in\n%s", want, got)
		}
	}

	// a custom resource: what it owns
	got = build("databases.db.example.com", f["databases.db.example.com"][0])
	if !strings.Contains(got, "Database/web/shop -> Deployment/web/api []") {
		t.Errorf("custom resource:\n%s", got)
	}
}

// Two objects are linked once: a static pod runs on the Node that owns it.
func TestTopologyLinksOnce(t *testing.T) {
	f := memFetch{
		"nodes": objs(t, `{kind: Node, metadata: {name: n1}, status: {conditions: [{type: Ready, status: "True"}]}}`),
		"pods":  objs(t, `{kind: Pod, metadata: {namespace: kube-system, name: etcd-n1, ownerReferences: [{apiVersion: v1, kind: Node, name: n1}]}, spec: {nodeName: n1, containers: [{name: c}]}}`),
	}
	for _, resource := range []string{"pods", "nodes"} {
		g := newTopoGraph(f)
		if err := g.generic(context.Background(), topoObject{&f[resource][0], resource}); err != nil {
			t.Fatal(err)
		}
		if len(g.t.Edges) != 1 {
			t.Errorf("from %s: %d links, want 1:\n%s", resource, len(g.t.Edges), describe(g.t))
		}
	}
}

// Owners can be cluster-scoped: the Node of a static pod, the GatewayClass of
// Envoy Gateway's proxies. They are not looked for in the object's namespace.
func TestTopologyClusterScopedOwner(t *testing.T) {
	f := memFetch{
		"nodes":                          objs(t, `{kind: Node, metadata: {name: n1}, status: {conditions: [{type: Ready, status: "True"}]}}`),
		"gatewayclasses." + gatewayGroup: objs(t, `{kind: GatewayClass, metadata: {name: eg}}`),
		"deployments.apps":               objs(t, `{kind: Deployment, metadata: {namespace: eg-system, name: proxy, ownerReferences: [{apiVersion: gateway.networking.k8s.io/v1, kind: GatewayClass, name: eg}]}, spec: {replicas: 0}}`),
		"pods":                           objs(t, `{kind: Pod, metadata: {namespace: kube-system, name: etcd-n1, ownerReferences: [{apiVersion: v1, kind: Node, name: n1}]}, spec: {containers: [{name: c}]}}`),
	}
	for resource, want := range map[string][]string{
		"pods":             {"Node//n1 -> Pod/kube-system/etcd-n1 []", "Node//n1 ok"},
		"deployments.apps": {"GatewayClass//eg -> Deployment/eg-system/proxy []"},
	} {
		g := newTopoGraph(f)
		if err := g.generic(context.Background(), topoObject{&f[resource][0], resource}); err != nil {
			t.Errorf("%s: %v", resource, err)
			continue
		}
		got := describe(g.t)
		for _, w := range want {
			if !strings.Contains(got, w) || strings.Contains(got, "missing") {
				t.Errorf("%s: missing %q in\n%s", resource, w, got)
			}
		}
	}
}
