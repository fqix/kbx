package helm

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"strings"
	"testing"
)

func TestHelmRecord(t *testing.T) {
	rel := `{"name":"web","namespace":"apps","version":3,"info":{"status":"deployed","notes":"hi","last_deployed":"2026-12-01T10:00:00Z"},
"chart":{"metadata":{"name":"nginx","version":"1.2.3","appVersion":"1.27"},"values":{"replicas":1}},
"config":{"replicas":2},
"manifest":"---\n# Source: nginx/templates/secret.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: web-auth\ndata:\n  password: c2VjcmV0\n---\n# Source: nginx/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"}`
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(rel))
	zw.Close()
	r, err := decodeHelmRelease([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	if err != nil {
		t.Fatal(err)
	}
	s := r.summary()
	if s.Name != "web" || s.Revision != 3 || s.Chart != "nginx" || s.AppVersion != "1.27" || s.Updated != "2026-12-01T10:00:00Z" {
		t.Errorf("summary: %+v", s)
	}
	m := maskManifest(r.Manifest, false)
	if strings.Contains(m, "c2VjcmV0") || !strings.Contains(m, "# Source: nginx/templates/secret.yaml") || !strings.Contains(m, "kind: Deployment") {
		t.Errorf("masked manifest:\n%s", m)
	}
	if maskManifest(r.Manifest, true) != r.Manifest {
		t.Error("showSecrets changed the manifest")
	}
	res := manifestResources(r.Manifest, "apps")
	if len(res) != 2 || res[0].Resource != "secret" || res[1].Resource != "deployment.apps" || res[1].Namespace != "apps" {
		t.Errorf("resources: %+v", res)
	}
	if yamlOf(r.Config) != "replicas: 2\n" {
		t.Errorf("values: %q", yamlOf(r.Config))
	}
}
