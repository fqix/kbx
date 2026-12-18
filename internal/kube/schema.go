package kube

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// TypeRef names an object type the way a manifest does.
type TypeRef struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
}

// OpenAPIPath is the key of an apiVersion's document in the cluster's
// OpenAPI v3 discovery: api/v1 or apis/<group>/<version>.
func OpenAPIPath(apiVersion string) string {
	if strings.Contains(apiVersion, "/") {
		return "apis/" + apiVersion
	}
	return "api/" + apiVersion
}

const refPrefix = "#/components/schemas/"

// ManifestSchema builds a JSON Schema (draft-07) for manifests of the given
// types from the cluster's OpenAPI v3 documents, for an editor's completion,
// hover and validation. fetch returns the document of an OpenAPIPath, or nil
// when the cluster publishes none. Types without a schema are left out; with
// none left the schema accepts anything. With several types each document of
// a multi-document manifest is checked against the one its apiVersion and
// kind name.
//
// Fields the schema does not declare are reported, unlike in the OpenAPI
// documents, which leave objects open (kubectl rejects unknown fields too).
func ManifestSchema(fetch func(path string) ([]byte, error), types []TypeRef) ([]byte, error) {
	defs := map[string]any{}
	type root struct {
		t    TypeRef
		name string
	}
	var roots []root
	docs := map[string]map[string]any{}
	for _, t := range types {
		path := OpenAPIPath(t.APIVersion)
		schemas, ok := docs[path]
		if !ok {
			raw, err := fetch(path)
			if err != nil {
				return nil, fmt.Errorf("get OpenAPI schema for %s: %w", t.APIVersion, err)
			}
			if raw != nil {
				var doc struct {
					Components struct {
						Schemas map[string]any `json:"schemas"`
					} `json:"components"`
				}
				if err := json.Unmarshal(raw, &doc); err != nil {
					return nil, fmt.Errorf("parse OpenAPI schema for %s: %w", t.APIVersion, err)
				}
				schemas = doc.Components.Schemas
			}
			docs[path] = schemas
		}
		group, version := splitAPIVersion(t.APIVersion)
		for name, s := range schemas {
			if hasGVK(s, group, version, t.Kind) {
				roots = append(roots, root{t, name})
				collect(schemas, name, defs)
				break
			}
		}
	}

	out := map[string]any{"$schema": "http://json-schema.org/draft-07/schema#"}
	switch len(roots) {
	case 0:
		return json.Marshal(out)
	case 1:
		out["allOf"] = []any{map[string]any{"$ref": "#/definitions/" + roots[0].name}}
	default:
		sort.Slice(roots, func(i, j int) bool { return roots[i].name < roots[j].name })
		var branches []any
		for _, r := range roots {
			branches = append(branches, map[string]any{
				"if": map[string]any{
					"required": []any{"apiVersion", "kind"},
					"properties": map[string]any{
						"apiVersion": map[string]any{"const": r.t.APIVersion},
						"kind":       map[string]any{"const": r.t.Kind},
					},
				},
				"then": map[string]any{"$ref": "#/definitions/" + r.name},
			})
		}
		out["allOf"] = branches
	}
	out["definitions"] = defs
	return json.Marshal(out)
}

func splitAPIVersion(apiVersion string) (group, version string) {
	if i := strings.LastIndex(apiVersion, "/"); i >= 0 {
		return apiVersion[:i], apiVersion[i+1:]
	}
	return "", apiVersion
}

func hasGVK(s any, group, version, kind string) bool {
	m, _ := s.(map[string]any)
	list, _ := m["x-kubernetes-group-version-kind"].([]any)
	for _, g := range list {
		gm, _ := g.(map[string]any)
		if gm["group"] == group && gm["version"] == version && gm["kind"] == kind {
			return true
		}
	}
	return false
}

// collect copies the named schema and every schema it refers to into defs,
// converted to JSON Schema.
func collect(schemas map[string]any, name string, defs map[string]any) {
	if _, done := defs[name]; done {
		return
	}
	s, ok := schemas[name]
	if !ok {
		return
	}
	defs[name] = nil // taken: stops cycles (JSONSchemaProps refers to itself)
	var refs []string
	defs[name] = convert(s, &refs)
	for _, r := range refs {
		collect(schemas, r, defs)
	}
}

// convert returns a copy of an OpenAPI v3 schema as JSON Schema: references
// point into definitions, objects with declared properties are closed, and
// int-or-string fields take both.
func convert(v any, refs *[]string) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = convert(e, refs)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			switch k {
			case "$ref":
				if s, ok := e.(string); ok && strings.HasPrefix(s, refPrefix) {
					name := strings.TrimPrefix(s, refPrefix)
					*refs = append(*refs, name)
					out[k] = "#/definitions/" + name
					continue
				}
				out[k] = e
			case "properties", "patternProperties", "definitions":
				// keys here are field names, not keywords
				props, _ := e.(map[string]any)
				cp := make(map[string]any, len(props))
				for name, p := range props {
					cp[name] = convert(p, refs)
				}
				out[k] = cp
			case "default", "example", "enum", "const":
				out[k] = e // values, not schemas
			default:
				out[k] = convert(e, refs)
			}
		}
		_, hasProps := t["properties"]
		_, hasAdditional := t["additionalProperties"]
		if hasProps && !hasAdditional && t["x-kubernetes-preserve-unknown-fields"] != true {
			out["additionalProperties"] = false
		}
		if t["x-kubernetes-int-or-string"] == true && t["type"] == nil && t["anyOf"] == nil && t["oneOf"] == nil {
			out["type"] = []any{"integer", "string"}
		}
		return out
	default:
		return v
	}
}
