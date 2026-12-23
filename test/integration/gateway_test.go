//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	gatewayNS    = "theseus-it-gateway"
	gatewayClass = "theseus-it" // no controller takes it, so nothing acts on the objects
	gwGroup      = "gateway.networking.k8s.io"
	gwViewer     = "theseus-it-gateway-viewer"
)

// TestGatewayAPI checks the related objects of Gateway API resources over a
// direct connection. It needs the Gateway API CRDs (v1 of GatewayClass,
// Gateway, HTTPRoute and BackendTLSPolicy) and skips without them. A user
// allowed to list only some route types still sees the related objects of
// those.
func TestGatewayAPI(t *testing.T) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "THESEUS_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "THESEUS_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	dc := dynamic.NewForConfigOrDie(cfg)
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	gvr := func(resource string) schema.GroupVersionResource {
		return schema.GroupVersionResource{Group: gwGroup, Version: "v1", Resource: resource}
	}
	if _, err := dc.Resource(gvr("backendtlspolicies")).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		t.Skipf("no Gateway API v1 with BackendTLSPolicy: %v", err)
	}

	_ = kc.CoreV1().Namespaces().Delete(ctx, gatewayNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, gatewayNS, metav1.GetOptions{})
		return err != nil
	})
	_ = dc.Resource(gvr("gatewayclasses")).Delete(ctx, gatewayClass, metav1.DeleteOptions{})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, gatewayNS, metav1.DeleteOptions{})
		_ = dc.Resource(gvr("gatewayclasses")).Delete(ctx, gatewayClass, metav1.DeleteOptions{})
		_ = kc.RbacV1().ClusterRoleBindings().Delete(ctx, gwViewer, metav1.DeleteOptions{})
		_ = kc.RbacV1().ClusterRoles().Delete(ctx, gwViewer, metav1.DeleteOptions{})
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: gatewayNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.CoreV1().Services(gatewayNS).Create(ctx, &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	create := func(resource, ns string, obj map[string]any) {
		t.Helper()
		u := &unstructured.Unstructured{Object: obj}
		u.SetAPIVersion(gwGroup + "/v1")
		if _, err := dc.Resource(gvr(resource)).Namespace(ns).Create(ctx, u, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create %s: %v", resource, err)
		}
	}
	create("gatewayclasses", "", map[string]any{
		"kind": "GatewayClass", "metadata": map[string]any{"name": gatewayClass},
		"spec": map[string]any{"controllerName": "theseus.dev/it"},
	})
	create("gateways", gatewayNS, map[string]any{
		"kind": "Gateway", "metadata": map[string]any{"name": "gw"},
		"spec": map[string]any{"gatewayClassName": gatewayClass, "listeners": []any{
			map[string]any{"name": "http", "protocol": "HTTP", "port": int64(80)},
		}},
	})
	create("httproutes", gatewayNS, map[string]any{
		"kind": "HTTPRoute", "metadata": map[string]any{"name": "route"},
		"spec": map[string]any{
			"parentRefs": []any{map[string]any{"name": "gw"}},
			"rules":      []any{map[string]any{"backendRefs": []any{map[string]any{"name": "web", "port": int64(80)}}}},
		},
	})
	// a route of another Gateway, which must not show up under gw
	create("httproutes", gatewayNS, map[string]any{
		"kind": "HTTPRoute", "metadata": map[string]any{"name": "elsewhere"},
		"spec": map[string]any{"parentRefs": []any{map[string]any{"name": "other"}}},
	})
	create("backendtlspolicies", gatewayNS, map[string]any{
		"kind": "BackendTLSPolicy", "metadata": map[string]any{"name": "tls"},
		"spec": map[string]any{
			"targetRefs": []any{map[string]any{"group": "", "kind": "Service", "name": "web"}},
			"validation": map[string]any{"hostname": "web.example", "wellKnownCACertificates": "System"},
		},
	})

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: (&eventSink{}).emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Import(viewerKubeconfig(ctx, t, cfg), []string{gwViewer}, nil, ""); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{} // connection IDs by name
	list, _ := conns.List()
	for _, c := range list {
		ids[c.Name] = c.ID
	}
	admin, viewer := ids[env(t, "THESEUS_IT_HOST_CONTEXT")], ids[gwViewer]
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ref := func(conn, resource, ns, name string) service.ObjectRef {
		return service.ObjectRef{ConnID: conn, Resource: resource + "." + gwGroup, Namespace: ns, Name: name}
	}
	// related returns the related groups as "title: rows" lines
	related := func(r service.ObjectRef) string {
		t.Helper()
		groups, err := b.Related(ctx, r)
		if err != nil {
			t.Fatalf("related %s/%s: %v", r.Resource, r.Name, err)
		}
		var out string
		for _, g := range groups {
			out += g.Title + ":"
			for _, row := range g.Table.Rows {
				out += " " + row.Name
			}
			out += "\n"
		}
		return out
	}
	for _, c := range []struct {
		ref  service.ObjectRef
		want string
	}{
		{ref(admin, "gatewayclasses", "", gatewayClass), "Gateways: gw\n"},
		{ref(admin, "gateways", gatewayNS, "gw"), fmt.Sprintf("GatewayClass: %s\nHTTPRoutes: route\n", gatewayClass)},
		{ref(admin, "httproutes", gatewayNS, "route"), "Gateways: gw\nServices: web\n"},
		{ref(admin, "httproutes", gatewayNS, "elsewhere"), "Gateways:\n"}, // its Gateway does not exist
		{ref(admin, "backendtlspolicies", gatewayNS, "tls"), "Services: web\n"},
		// the viewer may not list the other route types, which are left out
		{ref(viewer, "gateways", gatewayNS, "gw"), fmt.Sprintf("GatewayClass: %s\nHTTPRoutes: route\n", gatewayClass)},
		// nor Gateways in other namespaces, so a GatewayClass has none it can show
		{ref(viewer, "gatewayclasses", "", gatewayClass), ""},
	} {
		if got := related(c.ref); got != c.want {
			t.Errorf("related of %s %s:\n%s\nwant:\n%s", c.ref.Resource, c.ref.Name, got, c.want)
		}
	}
	t.Log("OK: Gateway API related objects")
}

// viewerKubeconfig writes a kubeconfig, with context gwViewer, for a service
// account that may list Gateways, HTTPRoutes and Services in gatewayNS and
// GatewayClasses, and no other Gateway API resources.
func viewerKubeconfig(ctx context.Context, t *testing.T, cfg *rest.Config) string {
	t.Helper()
	kc := hostClient(t)
	rules := func(resources ...string) []rbacv1.PolicyRule {
		return []rbacv1.PolicyRule{{APIGroups: []string{gwGroup, ""}, Resources: resources, Verbs: []string{"get", "list", "watch"}}}
	}
	subject := []rbacv1.Subject{{Kind: "ServiceAccount", Name: gwViewer, Namespace: gatewayNS}}
	if _, err := kc.CoreV1().ServiceAccounts(gatewayNS).Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: gwViewer}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.RbacV1().Roles(gatewayNS).Create(ctx, &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Name: gwViewer}, Rules: rules("gateways", "httproutes", "services")}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.RbacV1().RoleBindings(gatewayNS).Create(ctx, &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: gwViewer}, Subjects: subject,
		RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: gwViewer},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = kc.RbacV1().ClusterRoleBindings().Delete(ctx, gwViewer, metav1.DeleteOptions{})
	_ = kc.RbacV1().ClusterRoles().Delete(ctx, gwViewer, metav1.DeleteOptions{})
	if _, err := kc.RbacV1().ClusterRoles().Create(ctx, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: gwViewer}, Rules: rules("gatewayclasses")}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.RbacV1().ClusterRoleBindings().Create(ctx, &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: gwViewer}, Subjects: subject,
		RoleRef: rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: gwViewer},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	tok, err := kc.CoreV1().ServiceAccounts(gatewayNS).CreateToken(ctx, gwViewer, &authnv1.TokenRequest{}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	path := t.TempDir() + "/kubeconfig"
	err = clientcmd.WriteToFile(clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{gwViewer: {Server: cfg.Host, CertificateAuthorityData: cfg.CAData}},
		AuthInfos:      map[string]*clientcmdapi.AuthInfo{gwViewer: {Token: tok.Status.Token}},
		Contexts:       map[string]*clientcmdapi.Context{gwViewer: {Cluster: gwViewer, AuthInfo: gwViewer, Namespace: gatewayNS}},
		CurrentContext: gwViewer,
	}, path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
