package service

import (
	"context"
	"fmt"

	"github.com/fqix/theseus/internal/kube"
)

// ManifestSchema returns, as JSON, a JSON Schema for manifests of the given
// types, built from the connection's OpenAPI v3 documents: the YAML editor
// uses it for completion, hover and validation. Types the cluster doesn't
// publish are left out.
func (s *BrowseService) ManifestSchema(ctx context.Context, connID string, types []kube.TypeRef) (string, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return "", err
	}
	paths, err := cl.Discovery.OpenAPIV3().Paths()
	if err != nil {
		return "", fmt.Errorf("list OpenAPI v3 documents: %w", err)
	}
	raw, err := kube.ManifestSchema(func(path string) ([]byte, error) {
		gv, ok := paths[path]
		if !ok {
			return nil, nil
		}
		return gv.Schema("application/json")
	}, types)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
