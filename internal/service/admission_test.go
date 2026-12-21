package service

import "testing"

func TestParamSelectors(t *testing.T) {
	for _, c := range []struct {
		name                   string
		ref                    map[string]any
		namespaced             bool
		ns, labelSel, fieldSel string
	}{
		{"by name", map[string]any{"name": "limits", "namespace": "apps"}, true, "apps", "", "metadata.name=limits"},
		// looked up in the namespace of each request
		{"by name, any namespace", map[string]any{"name": "limits"}, true, "", "", "metadata.name=limits"},
		{"cluster-scoped kind", map[string]any{"name": "limits", "namespace": "apps"}, false, "", "", "metadata.name=limits"},
		{"by selector", map[string]any{"namespace": "apps", "selector": map[string]any{"matchLabels": map[string]any{"tier": "gold"}}}, true, "apps", "tier=gold", ""},
		{"empty selector", map[string]any{"selector": map[string]any{}}, false, "", "", ""},
	} {
		ns, labelSel, fieldSel, err := paramSelectors(c.ref, c.namespaced)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if ns != c.ns || labelSel != c.labelSel || fieldSel != c.fieldSel {
			t.Errorf("%s: got %q, %q, %q, want %q, %q, %q", c.name, ns, labelSel, fieldSel, c.ns, c.labelSel, c.fieldSel)
		}
	}
	bad := map[string]any{"selector": map[string]any{"matchExpressions": []any{map[string]any{"key": "tier", "operator": "Bogus"}}}}
	if _, _, _, err := paramSelectors(bad, true); err == nil {
		t.Error("an invalid selector gave no error")
	}
}
