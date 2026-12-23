//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	topoNS    = "theseus-it-topology"
	topoClass = "theseus-it-topology" // no controller takes it
)

// TestTopology builds a Deployment behind a Service, an Ingress and (with the
// Gateway API installed) a Gateway and HTTPRoute, and checks the topology of
// each over every kind of connection.
func TestTopology(t *testing.T) {
	kc := hostClient(t)
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "THESEUS_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "THESEUS_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	dc := dynamic.NewForConfigOrDie(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	gw := func(resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: resource}
	}
	_, gwErr := dc.Resource(gw("httproutes")).List(ctx, metav1.ListOptions{Limit: 1})
	hasGateway := gwErr == nil

	_ = kc.CoreV1().Namespaces().Delete(ctx, topoNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, topoNS, metav1.GetOptions{})
		return err != nil
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, topoNS, metav1.DeleteOptions{})
		if hasGateway {
			_ = dc.Resource(gw("gatewayclasses")).Delete(ctx, topoClass, metav1.DeleteOptions{})
		}
	})
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: topoNS}}, metav1.CreateOptions{}))
	must(kc.CoreV1().ConfigMaps(topoNS).Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "app-env"}}, metav1.CreateOptions{}))
	labels := map[string]string{"app": "app"}
	must(kc.AppsV1().Deployments(topoNS).Create(ctx, &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels},
			Spec: corev1.PodSpec{TerminationGracePeriodSeconds: new(int64(0)), Containers: []corev1.Container{{
				Name: "main", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true, Command: []string{"sh", "-c", "read x"},
				EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-env"}}}},
			}}},
		}},
	}, metav1.CreateOptions{}))
	must(kc.CoreV1().Services(topoNS).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "app"},
		Spec: corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Port: 80}}}}, metav1.CreateOptions{}))
	prefix := networkingv1.PathTypePrefix
	must(kc.NetworkingV1().Ingresses(topoNS).Create(ctx, &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "site"},
		Spec: networkingv1.IngressSpec{IngressClassName: new("theseus-it-none"),
			TLS: []networkingv1.IngressTLS{{Hosts: []string{"a.example.com"}, SecretName: "site-tls"}},
			Rules: []networkingv1.IngressRule{{Host: "a.example.com", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{
					{Path: "/api", PathType: &prefix, Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "app", Port: networkingv1.ServiceBackendPort{Number: 80}}}},
					{Path: "/old", PathType: &prefix, Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "gone", Port: networkingv1.ServiceBackendPort{Number: 80}}}},
				}}}}}}}, metav1.CreateOptions{}))
	if hasGateway {
		create := func(resource, ns, doc string) {
			t.Helper()
			var u unstructured.Unstructured
			if err := u.UnmarshalJSON([]byte(doc)); err != nil {
				t.Fatal(err)
			}
			must(dc.Resource(gw(resource)).Namespace(ns).Create(ctx, &u, metav1.CreateOptions{}))
		}
		_ = dc.Resource(gw("gatewayclasses")).Delete(ctx, topoClass, metav1.DeleteOptions{})
		create("gatewayclasses", "", fmt.Sprintf(`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClass","metadata":{"name":%q},"spec":{"controllerName":"example.com/theseus-it"}}`, topoClass))
		create("gateways", topoNS, fmt.Sprintf(`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"Gateway","metadata":{"name":"gw"},
			"spec":{"gatewayClassName":%q,"listeners":[{"name":"http","protocol":"HTTP","port":80}]}}`, topoClass))
		create("httproutes", topoNS, `{"apiVersion":"gateway.networking.k8s.io/v1","kind":"HTTPRoute","metadata":{"name":"r"},
			"spec":{"parentRefs":[{"name":"gw"}],"rules":[{"matches":[{"path":{"type":"PathPrefix","value":"/api"}}],"backendRefs":[{"name":"app","port":80}]}]}}`)
	}
	var pod string
	waitUntil(t, "the pod to run", func() bool {
		l, err := kc.CoreV1().Pods(topoNS).List(ctx, metav1.ListOptions{LabelSelector: "app=app"})
		if err != nil || len(l.Items) != 1 || l.Items[0].Status.Phase != corev1.PodRunning {
			return false
		}
		pod = l.Items[0].Name
		return true
	})
	rs := pod[:strings.LastIndex(pod, "-")]

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()

	edges := func(tp service.Topology) string {
		var s strings.Builder
		for _, n := range tp.Nodes {
			fmt.Fprintf(&s, "%s %s\n", n.ID, n.Status)
		}
		for _, e := range tp.Edges {
			fmt.Fprintf(&s, "%s -> %s [%s]\n", e.From, e.To, e.Label)
		}
		return s.String()
	}
	checkIn := func(t *testing.T, connID, resource, ns, name string, want ...string) {
		t.Helper()
		tp, err := b.Topology(ctx, service.ObjectRef{ConnID: connID, Resource: resource, Namespace: ns, Name: name})
		if err != nil {
			t.Fatalf("%s %s: %v", resource, name, err)
		}
		got := edges(tp)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s %s: missing %q in\n%s", resource, name, w, got)
			}
		}
	}
	check := func(t *testing.T, connID, resource, name string, want ...string) {
		t.Helper()
		checkIn(t, connID, resource, topoNS, name, want...)
	}
	n := func(kind, name string) string { return kind + "/" + topoNS + "/" + name }
	static, err := kc.CoreV1().Pods("kube-system").List(ctx, metav1.ListOptions{LabelSelector: "component=etcd"})
	if err != nil || len(static.Items) == 0 {
		t.Fatalf("no etcd pod: %v", err)
	}
	etcd := static.Items[0]
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			check(t, conn.ID, "ingresses.networking.k8s.io", "site",
				"IngressClass//theseus-it-none missing",
				"IngressClass//theseus-it-none -> "+n("Ingress", "site")+" []",
				n("Ingress", "site")+" -> "+n("Host", "site/a.example.com")+" []",
				n("Host", "site/a.example.com")+" -> "+n("Secret", "site-tls")+" [TLS]",
				n("Host", "site/a.example.com")+" -> "+n("Service", "app")+" [/api :80]",
				n("Service", "gone")+" missing",
				n("Service", "app")+" -> "+n("Pod", pod)+" []",
				n("Pod", pod)+" ok")
			check(t, conn.ID, "deployments.apps", "app",
				n("Deployment", "app")+" -> "+n("ReplicaSet", rs)+" []",
				n("ReplicaSet", rs)+" -> "+n("Pod", pod)+" []",
				n("Service", "app")+" -> "+n("Deployment", "app")+" []",
				n("Ingress", "site")+" -> "+n("Service", "app")+" [a.example.com/api]")
			check(t, conn.ID, "configmaps", "app-env",
				n("Pod", pod)+" -> "+n("ConfigMap", "app-env")+" [env]",
				n("ReplicaSet", rs)+" -> "+n("Pod", pod)+" []")
			check(t, conn.ID, "pods", pod,
				n("Pod", pod)+" -> "+n("ConfigMap", "app-env")+" [env]",
				n("Pod", pod)+" -> "+n("ServiceAccount", "default")+" []",
				n("Deployment", "app")+" -> "+n("ReplicaSet", rs)+" []")
			// runs on the Node that owns it, which is cluster-scoped: one link
			checkIn(t, conn.ID, "pods", etcd.Namespace, etcd.Name, "Pod/"+etcd.Namespace+"/"+etcd.Name+" -> Node//"+etcd.Spec.NodeName+" []")
			if hasGateway {
				check(t, conn.ID, "gateways.gateway.networking.k8s.io", "gw",
					"GatewayClass//"+topoClass+" -> "+n("Gateway", "gw")+" []",
					n("Gateway", "gw")+" -> "+n("Listener", "gw/http")+" []",
					n("Listener", "gw/http")+" -> "+n("HTTPRoute", "r")+" []",
					n("HTTPRoute", "r")+" -> "+n("Service", "app")+" [/api :80]",
					n("Service", "app")+" -> "+n("Pod", pod)+" []")
				check(t, conn.ID, "services", "app",
					n("HTTPRoute", "r")+" -> "+n("Service", "app")+" []",
					n("Gateway", "gw")+" -> "+n("HTTPRoute", "r")+" []")
			}
		})
	}
	if !hasGateway {
		t.Logf("no Gateway API v1 (%v): its topology was not checked", gwErr)
	}
}
