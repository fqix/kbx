package sanitize

import (
	"encoding/base64"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestObjectStripsNoise(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata": map[string]any{
			"name":          "web",
			"managedFields": []any{map[string]any{"manager": "kubectl"}},
			"annotations":   map[string]any{lastApplied: "{...}", "keep": "me"},
		},
	}}
	Object(obj, false)
	if _, found, _ := unstructured.NestedFieldNoCopy(obj.Object, "metadata", "managedFields"); found {
		t.Fatal("managedFields should be removed")
	}
	ann := obj.GetAnnotations()
	if _, ok := ann[lastApplied]; ok || ann["keep"] != "me" {
		t.Fatalf("only the last-applied annotation should be removed: %v", ann)
	}

	only := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "x", "annotations": map[string]any{lastApplied: "{}"}},
	}}
	Object(only, false)
	if _, found, _ := unstructured.NestedFieldNoCopy(only.Object, "metadata", "annotations"); found {
		t.Fatal("an emptied annotations map should be dropped")
	}
}

func TestSecretMasking(t *testing.T) {
	newSecret := func() *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1", "kind": "Secret",
			"metadata":   map[string]any{"name": "s"},
			"data":       map[string]any{"password": base64.StdEncoding.EncodeToString([]byte("hunter2")), "k": base64.StdEncoding.EncodeToString([]byte("ab"))},
			"stringData": map[string]any{"token": "abcdef"},
		}}
	}
	s := newSecret()
	Object(s, false)
	data := s.Object["data"].(map[string]any)
	if data["password"] != "***(7 bytes)" || data["k"] != "***(2 bytes)" {
		t.Fatalf("data should be masked with decoded sizes: %v", data)
	}
	if s.Object["stringData"].(map[string]any)["token"] != "***(6 bytes)" {
		t.Fatalf("stringData should be masked: %v", s.Object["stringData"])
	}

	shown := newSecret()
	Object(shown, true)
	if strings.HasPrefix(shown.Object["data"].(map[string]any)["password"].(string), "***") {
		t.Fatal("values should be kept when showSecretValues is set")
	}

	// a CRD named Secret in another group is not masked
	crd := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "example.com/v1", "kind": "Secret", "data": map[string]any{"a": "b"},
	}}
	Object(crd, false)
	if crd.Object["data"].(map[string]any)["a"] != "b" {
		t.Fatal("only core/v1 Secrets should be masked")
	}
}

func TestTruncate(t *testing.T) {
	short := "a\nb\n"
	if Truncate(short, "hint") != short {
		t.Fatal("short output should be unchanged")
	}
	long := strings.Repeat(strings.Repeat("x", 99)+"\n", 2000) // 200,000 bytes
	got := Truncate(long, "add a label selector")
	if len(got) > MaxResponseBytes+200 {
		t.Fatalf("output too long: %d", len(got))
	}
	if !strings.Contains(got, "truncated") || !strings.Contains(got, "add a label selector") {
		t.Fatalf("missing truncation notice: %q", got[len(got)-150:])
	}
	body := got[:strings.LastIndex(got, "\n...")]
	if !strings.HasSuffix(body, "x") {
		t.Fatal("should cut at a line boundary")
	}
}
