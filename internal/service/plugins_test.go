package service

import (
	"encoding/json"
	"testing"
)

func TestOnlyFields(t *testing.T) {
	obj := map[string]any{"metadata": map[string]any{"name": "a", "labels": map[string]any{"x": "y"}}, "spec": map[string]any{"list": []any{int64(1)}}, "status": "none"}
	for _, tc := range []struct {
		fields []string
		want   string
	}{
		{nil, `{"metadata":{"labels":{"x":"y"},"name":"a"},"spec":{"list":[1]},"status":"none"}`},
		{[]string{"metadata.name", "spec.list", "metadata.gone", "status.below", "spec.list.0"}, `{"metadata":{"name":"a"},"spec":{"list":[1]}}`},
		{[]string{"metadata", "metadata.name"}, `{"metadata":{"labels":{"x":"y"},"name":"a"}}`},
		{[]string{"", "."}, `{}`},
	} {
		if b, _ := json.Marshal(onlyFields(obj, tc.fields)); string(b) != tc.want {
			t.Errorf("%q: %s, want %s", tc.fields, b, tc.want)
		}
	}
}
