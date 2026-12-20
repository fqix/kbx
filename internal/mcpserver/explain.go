package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/sanitize"
)

type explainInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Resource    string `json:"resource" jsonschema:"resource type, e.g. deployments, deploy or a CRD plural"`
	FieldPath   string `json:"field_path,omitempty" jsonschema:"dot-separated field path, e.g. spec.template.spec.containers; empty describes the whole type"`
	TimeoutSecs int    `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

// oaSchema is the subset of an OpenAPI v3 schema that explain needs.
type oaSchema struct {
	Type                 string               `json:"type"`
	Format               string               `json:"format"`
	Description          string               `json:"description"`
	Properties           map[string]*oaSchema `json:"properties"`
	Items                *oaSchema            `json:"items"`
	AllOf                []*oaSchema          `json:"allOf"`
	Ref                  string               `json:"$ref"`
	Required             []string             `json:"required"`
	AdditionalProperties json.RawMessage      `json:"additionalProperties"`
	IntOrString          bool                 `json:"x-kubernetes-int-or-string"`
	GVK                  []struct {
		Group   string `json:"group"`
		Version string `json:"version"`
		Kind    string `json:"kind"`
	} `json:"x-kubernetes-group-version-kind"`
}

type oaDoc struct {
	Components struct {
		Schemas map[string]*oaSchema `json:"schemas"`
	} `json:"components"`
}

func (s *Server) explain(ctx context.Context, _ *mcp.CallToolRequest, in explainInput) (*mcp.CallToolResult, any, error) {
	c, cancel, err := s.begin(ctx, "theseus_explain", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	r, err := resolveResource(c.cl, in.Resource)
	if err != nil {
		return fail(err)
	}
	var raw []byte
	err = runCtx(c.ctx, func() error {
		paths, err := c.cl.Discovery.OpenAPIV3().Paths()
		if err != nil {
			return err
		}
		key := "apis/" + r.GVR.Group + "/" + r.GVR.Version
		if r.GVR.Group == "" {
			key = "api/" + r.GVR.Version
		}
		gv, ok := paths[key]
		if !ok {
			return fmt.Errorf("the cluster publishes no OpenAPI v3 schema for %s", key)
		}
		raw, err = gv.Schema("application/json")
		return err
	})
	if err != nil {
		return fail(err)
	}
	out, err := explainSchema(raw, r.GVK.Group, r.GVK.Version, r.GVK.Kind, in.FieldPath)
	if err != nil {
		return fail(err)
	}
	return text(sanitize.Truncate(out, "explain a narrower field_path"))
}

// explainSchema renders the description of kind (or of a field under it)
// from an OpenAPI v3 document.
func explainSchema(raw []byte, group, version, kind, fieldPath string) (string, error) {
	var doc oaDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("parse OpenAPI schema: %w", err)
	}
	schemas := doc.Components.Schemas
	var root *oaSchema
	for _, s := range schemas {
		for _, g := range s.GVK {
			if g.Group == group && g.Version == version && g.Kind == kind {
				root = s
			}
		}
	}
	if root == nil {
		return "", fmt.Errorf("no schema for %s in the cluster's OpenAPI document", kind)
	}
	resolve := func(s *oaSchema) *oaSchema {
		for i := 0; s != nil && i < 10; i++ {
			switch {
			case s.Ref != "":
				next := schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
				if next == nil {
					return s
				}
				// the field's own description wins over the referenced type's, as in kubectl explain
				if s.Description != "" {
					cp := *next
					cp.Description = s.Description
					next = &cp
				}
				s = next
			case len(s.AllOf) == 1 && s.Properties == nil:
				desc := s.Description
				s = s.AllOf[0]
				if desc != "" {
					cp := *s
					cp.Description = desc
					s = &cp
				}
			default:
				return s
			}
		}
		return s
	}

	cur := resolve(root)
	var walked []string
	segs := strings.FieldsFunc(fieldPath, func(r rune) bool { return r == '.' })
	if len(segs) > 0 && strings.EqualFold(segs[0], kind) {
		segs = segs[1:]
	}
	for _, seg := range segs {
		for cur.Type == "array" && cur.Items != nil {
			cur = resolve(cur.Items)
		}
		next, ok := cur.Properties[seg]
		if !ok {
			return "", fmt.Errorf("field %q does not exist under %s; fields: %s",
				seg, strings.Join(append([]string{kind}, walked...), "."), strings.Join(sortedKeys(cur.Properties), ", "))
		}
		walked = append(walked, seg)
		cur = resolve(next)
	}

	var b strings.Builder
	gv := version
	if group != "" {
		gv = group + "/" + version
	}
	fmt.Fprintf(&b, "KIND:     %s\nVERSION:  %s\n", kind, gv)
	if len(walked) > 0 {
		fmt.Fprintf(&b, "FIELD:    %s <%s>\n", strings.Join(walked, "."), typeName(cur, resolve))
	}
	fmt.Fprintf(&b, "\nDESCRIPTION:\n%s\n", indent(dashIfEmpty(cur.Description), "    "))
	fields := cur
	for fields.Type == "array" && fields.Items != nil {
		fields = resolve(fields.Items)
	}
	if len(fields.Properties) > 0 {
		b.WriteString("\nFIELDS:\n")
		required := map[string]bool{}
		for _, r := range fields.Required {
			required[r] = true
		}
		for _, name := range sortedKeys(fields.Properties) {
			p := resolve(fields.Properties[name])
			req := ""
			if required[name] {
				req = " -required-"
			}
			fmt.Fprintf(&b, "  %s <%s>%s\n", name, typeName(p, resolve), req)
			if d := firstSentence(p.Description); d != "" {
				fmt.Fprintf(&b, "      %s\n", d)
			}
		}
	}
	return b.String(), nil
}

func typeName(s *oaSchema, resolve func(*oaSchema) *oaSchema) string {
	switch {
	case s.IntOrString:
		return "IntOrString"
	case s.Type == "array" && s.Items != nil:
		return "[]" + typeName(resolve(s.Items), resolve)
	case len(s.AdditionalProperties) > 0 && string(s.AdditionalProperties) != "false" && string(s.AdditionalProperties) != "true":
		var ap oaSchema
		if json.Unmarshal(s.AdditionalProperties, &ap) == nil {
			return "map[string]" + typeName(resolve(&ap), resolve)
		}
		return "map[string]Object"
	case s.Type == "object" || len(s.Properties) > 0:
		return "Object"
	case s.Type != "":
		return s.Type
	default:
		return "Object"
	}
}

func sortedKeys(m map[string]*oaSchema) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func firstSentence(s string) string {
	s = strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
	if i := strings.Index(s, ". "); i > 0 {
		s = s[:i+1]
	}
	return kube.OneLine(s, 160)
}

func indent(s, prefix string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "<empty>"
	}
	return s
}
