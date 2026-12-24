package service

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestSecretValue(t *testing.T) {
	obj := func(apiVersion, kind string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": apiVersion, "kind": kind, "metadata": map[string]any{"name": "db"},
			"data": map[string]any{"password": "cMOkc3M=", "empty": "", "a.key": "/wA=", "broken": "%"}}}
	}
	for key, want := range map[string]SecretValue{
		"password": {Text: "päss"},
		"empty":    {},
		"a.key":    {Text: "/wA=", Binary: true}, // a key with a dot is no path
	} {
		if got, err := secretValue(obj("v1", "Secret"), key); err != nil || got != want {
			t.Errorf("%s: %+v, %v", key, got, err)
		}
	}
	if _, err := secretValue(obj("v1", "Secret"), "gone"); err == nil || !strings.Contains(err.Error(), "no key") {
		t.Errorf("a missing key: %v", err)
	}
	// the error must not repeat the value
	if _, err := secretValue(obj("v1", "Secret"), "broken"); err == nil || strings.Contains(err.Error(), "%") {
		t.Errorf("a broken value: %v", err)
	}
	if _, err := secretValue(obj("example.com/v1", "Secret"), "password"); err == nil {
		t.Error("only core Secrets have values to show")
	}
}
