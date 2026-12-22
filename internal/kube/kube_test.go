package kube

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/fqix/theseus/internal/cluster"
)

func TestUnifiedDiff(t *testing.T) {
	if UnifiedDiff("a\nb\n", "a\nb\n", 3) != "" {
		t.Fatal("equal inputs should give no diff")
	}
	a := "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nl9\nl10\n"
	b := "l1\nl2\nl3\nCHANGED\nl5\nl6\nl7\nl8\nl9\nl10\nl11\n"
	got := UnifiedDiff(a, b, 1)
	want := "@@ -3,3 +3,3 @@\n l3\n-l4\n+CHANGED\n l5\n@@ -10,1 +10,2 @@\n l10\n+l11\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if d := UnifiedDiff("", "x: 1\n", 3); d != "@@ -0,0 +1,1 @@\n+x: 1\n" {
		t.Fatalf("diff from empty: %q", d)
	}
	// a small change in a huge object is diffed around the common prefix and suffix
	var hugeA, hugeB strings.Builder
	for i := range 3 * maxDiffLines {
		fmt.Fprintf(&hugeA, "line %d\n", i)
		if i == maxDiffLines {
			hugeB.WriteString("changed\n")
		} else {
			fmt.Fprintf(&hugeB, "line %d\n", i)
		}
	}
	want = fmt.Sprintf("@@ -%d,3 +%d,3 @@\n line %d\n-line %d\n+changed\n line %d\n", maxDiffLines, maxDiffLines, maxDiffLines-1, maxDiffLines, maxDiffLines+1)
	if d := UnifiedDiff(hugeA.String(), hugeB.String(), 1); d != want {
		t.Fatalf("small change in a huge object:\n%s\nwant:\n%s", d, want)
	}
	big := strings.Repeat("x\n", maxDiffLines+1)
	if !strings.Contains(UnifiedDiff(big, "y\n", 3), "too large") {
		t.Fatal("huge changes should be summarized")
	}
}

func TestDecodeManifest(t *testing.T) {
	objs, err := decodeManifest(`
apiVersion: v1
kind: ConfigMap
metadata: {name: a}
---
---
{"apiVersion": "v1", "kind": "ConfigMap", "metadata": {"name": "b", "namespace": "x"}}
`)
	if err != nil || len(objs) != 2 || objs[1].GetNamespace() != "x" {
		t.Fatalf("got %d objects, %v", len(objs), err)
	}
	for _, bad := range []string{"kind: ConfigMap\nmetadata: {name: a}\n", "apiVersion: v1\nkind: List\nmetadata: {name: l}\nitems: []\n", "a: [\n"} {
		if _, err := decodeManifest(bad); err == nil {
			t.Errorf("should reject %q", bad)
		}
	}
}

func TestMergePatch(t *testing.T) {
	a := map[string]any{"metadata": map[string]any{"name": "x", "labels": map[string]any{"a": "1", "b": "2"}}, "spec": map[string]any{"list": []any{1, 2}, "n": 1}, "status": map[string]any{"x": 1}}
	b := map[string]any{"metadata": map[string]any{"name": "x", "labels": map[string]any{"a": "1", "c": "3"}}, "spec": map[string]any{"list": []any{1, 3}, "n": 1}, "status": map[string]any{"x": 1}}
	got := MergePatch(a, b)
	want := map[string]any{"metadata": map[string]any{"labels": map[string]any{"b": nil, "c": "3"}}, "spec": map[string]any{"list": []any{1, 3}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if p := MergePatch(a, a); len(p) != 0 {
		t.Fatalf("equal objects should give an empty patch: %v", p)
	}
	// a map removed whole is one null, never a null per key: under Recreate the
	// server rejects a rollingUpdate that is emptied and left in place
	a = map[string]any{"spec": map[string]any{"strategy": map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": "25%", "maxUnavailable": "25%"}}}}
	b = map[string]any{"spec": map[string]any{"strategy": map[string]any{"type": "Recreate"}}}
	want = map[string]any{"spec": map[string]any{"strategy": map[string]any{"type": "Recreate", "rollingUpdate": nil}}}
	if got := MergePatch(a, b); !reflect.DeepEqual(got, want) {
		t.Errorf("removed map: got %v, want %v", got, want)
	}
}

func TestEditKeepsHiddenAnnotations(t *testing.T) {
	const hidden = "kubectl.kubernetes.io/last-applied-configuration"
	res := Resource{
		GVR:        schema.GroupVersionResource{Version: "v1", Resource: "configmaps"},
		GVK:        schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"},
		Namespaced: true,
	}
	// the YAML of the view and of the edit: the hidden annotation is not in it
	manifest := func(annotations string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: ns\n" + annotations + "data:\n  k: v\n"
	}
	const note = "  annotations:\n    note: x\n"
	for name, c := range map[string]struct {
		live        map[string]any
		shown, edit string
		want        map[string]any
		action      string
	}{
		"block removed":  {map[string]any{hidden: "{}", "note": "x"}, note, "", map[string]any{hidden: "{}"}, "configured"},
		"key left bare":  {map[string]any{hidden: "{}", "note": "x"}, note, "  annotations:\n", map[string]any{hidden: "{}"}, "configured"},
		"bare key added": {map[string]any{hidden: "{}"}, "", "  annotations:\n", map[string]any{hidden: "{}"}, "unchanged"},
		// not a string: sent as it is, for the API server to reject
		"number": {map[string]any{hidden: "{}", "note": "x"}, note, "  annotations:\n    note: 5\n", map[string]any{hidden: "{}", "note": int64(5)}, "configured"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			live := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]any{"name": "cm", "namespace": "ns", "annotations": c.live},
				"data":       map[string]any{"k": "v"},
			}}
			cl := &cluster.Clients{Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), live)}
			original, err := DecodeObject(manifest(c.shown))
			if err != nil {
				t.Fatal(err)
			}
			edited, err := DecodeObject(manifest(c.edit))
			if err != nil {
				t.Fatal(err)
			}
			ch, err := Edit(ctx, cl, res, "ns", original, edited, WriteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if ch.Action != c.action {
				t.Errorf("action = %q, want %s", ch.Action, c.action)
			}
			got, err := cl.Dynamic.Resource(res.GVR).Namespace("ns").Get(ctx, "cm", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if ann, _, _ := unstructured.NestedMap(got.Object, "metadata", "annotations"); !reflect.DeepEqual(ann, c.want) {
				t.Errorf("annotations after the edit = %v, want %v", ann, c.want)
			}
		})
	}
}

func TestKindResource(t *testing.T) {
	for _, c := range [][3]string{
		{"v1", "Pod", "pod"},
		{"apps/v1", "ReplicaSet", "replicaset.apps"},
		{"example.com/v1alpha1", "Widget", "widget.example.com"},
		{"", "", ""},
	} {
		if got := KindResource(c[0], c[1]); got != c[2] {
			t.Errorf("KindResource(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
