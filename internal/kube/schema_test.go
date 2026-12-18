package kube

import (
	"encoding/json"
	"testing"
)

const testOpenAPI = `{"components":{"schemas":{
  "io.k8s.api.apps.v1.Deployment":{
    "type":"object",
    "x-kubernetes-group-version-kind":[{"group":"apps","version":"v1","kind":"Deployment"}],
    "properties":{
      "apiVersion":{"type":"string"},
      "kind":{"type":"string"},
      "spec":{"default":{},"allOf":[{"$ref":"#/components/schemas/io.k8s.api.apps.v1.DeploymentSpec"}]}
    }
  },
  "io.k8s.api.apps.v1.DeploymentSpec":{
    "type":"object",
    "properties":{
      "replicas":{"type":"integer"},
      "maxSurge":{"x-kubernetes-int-or-string":true},
      "template":{"type":"object","x-kubernetes-preserve-unknown-fields":true,"properties":{"a":{"type":"string"}}},
      "labels":{"type":"object","additionalProperties":{"type":"string"}},
      "self":{"$ref":"#/components/schemas/io.k8s.api.apps.v1.DeploymentSpec"},
      "properties":{"type":"string","default":{"properties":{}}}
    }
  },
  "io.k8s.api.apps.v1.Unused":{"type":"object","properties":{"x":{"type":"string"}}}
}}}`

const testCoreOpenAPI = `{"components":{"schemas":{
  "io.k8s.api.core.v1.ConfigMap":{
    "type":"object",
    "x-kubernetes-group-version-kind":[{"group":"","version":"v1","kind":"ConfigMap"}],
    "properties":{"data":{"type":"object","additionalProperties":{"type":"string"}}}
  }
}}}`

func testFetch(path string) ([]byte, error) {
	switch path {
	case "apis/apps/v1":
		return []byte(testOpenAPI), nil
	case "api/v1":
		return []byte(testCoreOpenAPI), nil
	}
	return nil, nil
}

func TestManifestSchemaOneType(t *testing.T) {
	raw, err := ManifestSchema(testFetch, []TypeRef{{APIVersion: "apps/v1", Kind: "Deployment"}})
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	ref := s["allOf"].([]any)[0].(map[string]any)["$ref"]
	if ref != "#/definitions/io.k8s.api.apps.v1.Deployment" {
		t.Fatalf("root ref = %v", ref)
	}
	defs := s["definitions"].(map[string]any)
	if len(defs) != 2 {
		t.Fatalf("definitions = %v, want Deployment and DeploymentSpec only", keys(defs))
	}
	dep := defs["io.k8s.api.apps.v1.Deployment"].(map[string]any)
	if dep["additionalProperties"] != false {
		t.Error("Deployment is not closed")
	}
	specRef := dep["properties"].(map[string]any)["spec"].(map[string]any)["allOf"].([]any)[0].(map[string]any)["$ref"]
	if specRef != "#/definitions/io.k8s.api.apps.v1.DeploymentSpec" {
		t.Errorf("spec ref = %v", specRef)
	}
	props := defs["io.k8s.api.apps.v1.DeploymentSpec"].(map[string]any)["properties"].(map[string]any)
	if typ, _ := json.Marshal(props["maxSurge"].(map[string]any)["type"]); string(typ) != `["integer","string"]` {
		t.Errorf("int-or-string type = %s", typ)
	}
	if _, closed := props["template"].(map[string]any)["additionalProperties"]; closed {
		t.Error("an object that preserves unknown fields was closed")
	}
	if props["labels"].(map[string]any)["additionalProperties"].(map[string]any)["type"] != "string" {
		t.Error("a map's additionalProperties was replaced")
	}
	// a field named "properties" is a field, and default values are left alone
	field := props["properties"].(map[string]any)
	if field["type"] != "string" {
		t.Errorf("field named properties = %v", field)
	}
	if _, changed := field["default"].(map[string]any)["additionalProperties"]; changed {
		t.Error("a default value was converted")
	}
}

func TestManifestSchemaSeveralTypes(t *testing.T) {
	raw, err := ManifestSchema(testFetch, []TypeRef{
		{APIVersion: "apps/v1", Kind: "Deployment"},
		{APIVersion: "v1", Kind: "ConfigMap"},
		{APIVersion: "example.com/v1", Kind: "Unknown"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		AllOf []struct {
			If struct {
				Properties map[string]struct {
					Const string `json:"const"`
				} `json:"properties"`
			} `json:"if"`
			Then map[string]string `json:"then"`
		} `json:"allOf"`
		Definitions map[string]any `json:"definitions"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if len(s.AllOf) != 2 {
		t.Fatalf("got %d branches, want 2 (the unknown type left out)", len(s.AllOf))
	}
	if b := s.AllOf[1]; b.If.Properties["kind"].Const != "ConfigMap" || b.If.Properties["apiVersion"].Const != "v1" || b.Then["$ref"] != "#/definitions/io.k8s.api.core.v1.ConfigMap" {
		t.Errorf("ConfigMap branch = %+v", b)
	}
	if len(s.Definitions) != 3 {
		t.Errorf("definitions = %v", keys(s.Definitions))
	}
}

func TestManifestSchemaNoTypes(t *testing.T) {
	raw, err := ManifestSchema(testFetch, []TypeRef{{APIVersion: "example.com/v1", Kind: "Unknown"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"$schema":"http://json-schema.org/draft-07/schema#"}` {
		t.Errorf("schema = %s", raw)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
