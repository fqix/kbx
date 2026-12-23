//go:build integration

package integration

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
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
	admissionNS     = "theseus-it-admission"
	admissionGroup  = "admissionregistration.k8s.io"
	admissionPrefix = "theseus-it-" // of the cluster-scoped policies and bindings
)

// TestAdmissionPolicies checks the related objects of admission policies and
// their bindings over a direct connection: a policy's bindings, a binding's
// policy and the parameters its paramRef selects. It needs v1 of
// ValidatingAdmissionPolicy and MutatingAdmissionPolicy (Kubernetes 1.36+)
// and skips without them. The policies only match ConfigMaps created in
// admissionNS and change nothing.
func TestAdmissionPolicies(t *testing.T) {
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
		return schema.GroupVersionResource{Group: admissionGroup, Version: "v1", Resource: resource}
	}
	if _, err := dc.Resource(gvr("mutatingadmissionpolicies")).List(ctx, metav1.ListOptions{Limit: 1}); err != nil {
		t.Skipf("no admissionregistration.k8s.io/v1 MutatingAdmissionPolicy: %v", err)
	}

	cleanup := func(ctx context.Context) {
		for _, r := range []string{"validatingadmissionpolicybindings", "validatingadmissionpolicies", "mutatingadmissionpolicybindings", "mutatingadmissionpolicies"} {
			list, _ := dc.Resource(gvr(r)).List(ctx, metav1.ListOptions{})
			if list == nil {
				continue
			}
			for _, o := range list.Items {
				if strings.HasPrefix(o.GetName(), admissionPrefix) {
					_ = dc.Resource(gvr(r)).Delete(ctx, o.GetName(), metav1.DeleteOptions{})
				}
			}
		}
		_ = kc.CoreV1().Namespaces().Delete(ctx, admissionNS, metav1.DeleteOptions{})
	}
	cleanup(ctx)
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, admissionNS, metav1.GetOptions{})
		return err != nil
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cleanup(ctx)
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: admissionNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for name, tier := range map[string]string{"limits": "", "gold": "gold", "gold-2": "gold", "silver": "silver"} {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name}}
		if tier != "" {
			cm.Labels = map[string]string{"tier": tier}
		}
		if _, err := kc.CoreV1().ConfigMaps(admissionNS).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	create := func(resource, kind, name string, spec map[string]any) {
		t.Helper()
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": admissionGroup + "/v1", "kind": kind,
			"metadata": map[string]any{"name": admissionPrefix + name}, "spec": spec,
		}}
		if _, err := dc.Resource(gvr(resource)).Create(ctx, u, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create %s %s: %v", kind, name, err)
		}
	}
	// match only ConfigMaps created in admissionNS
	match := map[string]any{
		"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": admissionNS}},
		"resourceRules": []any{map[string]any{
			"apiGroups": []any{""}, "apiVersions": []any{"v1"}, "resources": []any{"configmaps"}, "operations": []any{"CREATE"},
		}},
	}
	paramKind := map[string]any{"apiVersion": "v1", "kind": "ConfigMap"}
	create("validatingadmissionpolicies", "ValidatingAdmissionPolicy", "vap", map[string]any{
		"paramKind": paramKind, "matchConstraints": match,
		"validations": []any{map[string]any{"expression": "true"}},
	})
	create("validatingadmissionpolicies", "ValidatingAdmissionPolicy", "unbound", map[string]any{
		"matchConstraints": match, "validations": []any{map[string]any{"expression": "true"}},
	})
	create("validatingadmissionpolicybindings", "ValidatingAdmissionPolicyBinding", "vap-by-name", map[string]any{
		"policyName": admissionPrefix + "vap", "validationActions": []any{"Audit"},
		"paramRef": map[string]any{"name": "limits", "namespace": admissionNS, "parameterNotFoundAction": "Allow"},
	})
	create("validatingadmissionpolicybindings", "ValidatingAdmissionPolicyBinding", "vap-by-selector", map[string]any{
		"policyName": admissionPrefix + "vap", "validationActions": []any{"Audit"},
		"paramRef": map[string]any{
			"selector":                map[string]any{"matchLabels": map[string]any{"tier": "gold"}},
			"parameterNotFoundAction": "Allow",
		},
	})
	// a binding of a policy that does not exist
	create("validatingadmissionpolicybindings", "ValidatingAdmissionPolicyBinding", "orphan", map[string]any{
		"policyName": admissionPrefix + "missing", "validationActions": []any{"Audit"},
	})
	create("mutatingadmissionpolicies", "MutatingAdmissionPolicy", "map", map[string]any{
		"paramKind": paramKind, "matchConstraints": match, "reinvocationPolicy": "Never",
		"mutations": []any{map[string]any{"patchType": "ApplyConfiguration", "applyConfiguration": map[string]any{"expression": "Object{}"}}},
	})
	create("mutatingadmissionpolicybindings", "MutatingAdmissionPolicyBinding", "map", map[string]any{
		"policyName": admissionPrefix + "map",
		"paramRef":   map[string]any{"name": "silver", "namespace": admissionNS, "parameterNotFoundAction": "Allow"},
	})

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: (&eventSink{}).emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	var conn string
	for _, c := range list {
		if c.Name == env(t, "THESEUS_IT_HOST_CONTEXT") {
			conn = c.ID
		}
	}
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	// related returns the related groups as "title: rows" lines
	related := func(resource, name string) string {
		t.Helper()
		groups, err := b.Related(ctx, service.ObjectRef{ConnID: conn, Resource: resource + "." + admissionGroup, Name: admissionPrefix + name})
		if err != nil {
			t.Fatalf("related %s/%s: %v", resource, name, err)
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
	p := admissionPrefix
	for _, c := range []struct{ resource, name, want string }{
		{"validatingadmissionpolicies", "vap", "ValidatingAdmissionPolicyBindings: " + p + "vap-by-name " + p + "vap-by-selector\n"},
		{"validatingadmissionpolicies", "unbound", "ValidatingAdmissionPolicyBindings:\n"},
		{"validatingadmissionpolicybindings", "vap-by-name", "ValidatingAdmissionPolicy: " + p + "vap\nParams: limits\n"},
		{"validatingadmissionpolicybindings", "vap-by-selector", "ValidatingAdmissionPolicy: " + p + "vap\nParams: gold gold-2\n"},
		{"validatingadmissionpolicybindings", "orphan", "ValidatingAdmissionPolicy:\n"},
		{"mutatingadmissionpolicies", "map", "MutatingAdmissionPolicyBindings: " + p + "map\n"},
		{"mutatingadmissionpolicybindings", "map", "MutatingAdmissionPolicy: " + p + "map\nParams: silver\n"},
	} {
		if got := related(c.resource, c.name); got != c.want {
			t.Errorf("related of %s %s:\n%s\nwant:\n%s", c.resource, c.name, got, c.want)
		}
	}
	t.Log("OK: admission policy related objects")
}
