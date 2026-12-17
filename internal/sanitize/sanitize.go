// Package sanitize cleans Kubernetes objects before they are returned to MCP
// clients, and truncates oversized output with an explicit notice.
package sanitize

import (
	"fmt"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// MaxResponseBytes caps a single tool response (design doc §8.3).
const MaxResponseBytes = 64 * 1024

const lastApplied = "kubectl.kubernetes.io/last-applied-configuration"

// Object removes noise from obj in place: managedFields and the
// last-applied annotation. Unless showSecretValues is set, the values of a
// core/v1 Secret are replaced with their sizes.
func Object(obj *unstructured.Unstructured, showSecretValues bool) {
	unstructured.RemoveNestedField(obj.Object, "metadata", "managedFields")
	if ann := obj.GetAnnotations(); ann != nil {
		if _, ok := ann[lastApplied]; ok {
			delete(ann, lastApplied)
			if len(ann) == 0 {
				ann = nil
			}
			obj.SetAnnotations(ann)
		}
	}
	if !showSecretValues && IsSecret(obj.GetAPIVersion(), obj.GetKind()) {
		maskSecret(obj.Object)
	}
}

// IsSecret reports whether apiVersion/kind is a core/v1 Secret.
func IsSecret(apiVersion, kind string) bool {
	return apiVersion == "v1" && kind == "Secret"
}

func maskSecret(obj map[string]any) {
	if data, ok := obj["data"].(map[string]any); ok {
		for k, v := range data {
			// data values are base64; report the decoded size
			s, _ := v.(string)
			data[k] = fmt.Sprintf("***(%d bytes)", base64DecodedLen(s))
		}
	}
	if data, ok := obj["stringData"].(map[string]any); ok {
		for k, v := range data {
			s, _ := v.(string)
			data[k] = fmt.Sprintf("***(%d bytes)", len(s))
		}
	}
}

func base64DecodedLen(s string) int {
	n := len(s) / 4 * 3
	switch {
	case strings.HasSuffix(s, "=="):
		n -= 2
	case strings.HasSuffix(s, "="):
		n--
	}
	return n
}

// Truncate cuts s to MaxResponseBytes at a line boundary and appends a notice
// telling the caller the result is incomplete and how to narrow it.
func Truncate(s, hint string) string {
	if len(s) <= MaxResponseBytes {
		return s
	}
	cut := strings.LastIndexByte(s[:MaxResponseBytes], '\n')
	if cut <= 0 {
		cut = MaxResponseBytes
	}
	return s[:cut] + fmt.Sprintf("\n... (output truncated at %d KiB of %d KiB — the result is incomplete; %s)",
		cut/1024, len(s)/1024, hint)
}

var maskedRE = regexp.MustCompile(`^\*\*\*\(\d+ bytes\)$`)

// HasMaskedValues reports whether a Secret still holds values masked by
// Object, which must never be written back.
func HasMaskedValues(obj map[string]any) bool {
	for _, field := range []string{"data", "stringData"} {
		data, _ := obj[field].(map[string]any)
		for _, v := range data {
			if s, ok := v.(string); ok && maskedRE.MatchString(s) {
				return true
			}
		}
	}
	return false
}
