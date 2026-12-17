package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/fqix/kbx/internal/kube"
	"github.com/fqix/kbx/internal/sanitize"
)

// Helm 3 keeps each revision of a release in a Secret (the default driver) or
// a ConfigMap labeled owner=helm, its "release" key holding the release as
// gzipped JSON in base64. kbx reads those directly, so browsing releases needs
// no Helm library and works the same through a remote agent.

// HelmRelease is one revision of a release, as listed.
type HelmRelease struct {
	Name         string `json:"name"`
	Namespace    string `json:"namespace"`
	Revision     int    `json:"revision"`
	Status       string `json:"status"`
	Chart        string `json:"chart"`
	ChartVersion string `json:"chart_version"`
	AppVersion   string `json:"app_version"`
	Updated      string `json:"updated"` // RFC 3339
	Description  string `json:"description"`
}

// HelmReleaseDetail is one revision with what it installed.
type HelmReleaseDetail struct {
	HelmRelease
	FirstDeployed string            `json:"first_deployed"`
	Notes         string            `json:"notes"`
	Values        string            `json:"values"`         // user-supplied, YAML
	DefaultValues string            `json:"default_values"` // the chart's values.yaml, as parsed
	Manifest      string            `json:"manifest"`       // Secret values masked unless asked for
	Resources     []HelmResource    `json:"resources"`
	Hooks         []HelmHook        `json:"hooks"`
	History       []HelmRelease     `json:"history"` // newest first
	ChartInfo     map[string]string `json:"chart_info"`
}

// HelmResource is an object in a release's manifest.
type HelmResource struct {
	APIVersion string `json:"api_version"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"` // the release's when the manifest leaves it out
	Name       string `json:"name"`
	Resource   string `json:"resource"` // to open it, e.g. deployment.apps
}

// HelmHook is a hook of a release.
type HelmHook struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Events  []string `json:"events"`
	LastRun string   `json:"last_run"` // phase, e.g. Succeeded
}

// helmRecord is the part of Helm's release JSON kbx uses.
type helmRecord struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Version   int    `json:"version"`
	Info      struct {
		FirstDeployed time.Time `json:"first_deployed"`
		LastDeployed  time.Time `json:"last_deployed"`
		Description   string    `json:"description"`
		Status        string    `json:"status"`
		Notes         string    `json:"notes"`
	} `json:"info"`
	Chart struct {
		Metadata struct {
			Name        string   `json:"name"`
			Version     string   `json:"version"`
			AppVersion  string   `json:"appVersion"`
			Description string   `json:"description"`
			Home        string   `json:"home"`
			Sources     []string `json:"sources"`
			KubeVersion string   `json:"kubeVersion"`
			Type        string   `json:"type"`
		} `json:"metadata"`
		Values map[string]any `json:"values"`
	} `json:"chart"`
	Config   map[string]any `json:"config"`
	Manifest string         `json:"manifest"`
	Hooks    []struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		Events  []string `json:"events"`
		LastRun struct {
			Phase string `json:"phase"`
		} `json:"last_run"`
	} `json:"hooks"`
}

func (r *helmRecord) summary() HelmRelease {
	return HelmRelease{
		Name: r.Name, Namespace: r.Namespace, Revision: r.Version, Status: r.Info.Status,
		Chart: r.Chart.Metadata.Name, ChartVersion: r.Chart.Metadata.Version, AppVersion: r.Chart.Metadata.AppVersion,
		Updated: rfc3339(r.Info.LastDeployed), Description: r.Info.Description,
	}
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// decodeHelmRelease decodes the "release" value of Helm's storage: base64 of
// gzipped (or, from old versions, plain) JSON.
func decodeHelmRelease(data []byte) (*helmRecord, error) {
	raw, err := base64.StdEncoding.DecodeString(string(data))
	if err != nil {
		return nil, fmt.Errorf("decode release: %w", err)
	}
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("decompress release: %w", err)
		}
		if raw, err = io.ReadAll(io.LimitReader(zr, 64<<20)); err != nil {
			return nil, fmt.Errorf("decompress release: %w", err)
		}
	}
	var r helmRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("parse release: %w", err)
	}
	return &r, nil
}

// helmRecords reads the stored revisions in namespace ("" for all), optionally
// of one release, from Secrets and ConfigMaps. Revisions that cannot be read
// are skipped; the errors are returned when nothing could be read.
func helmRecords(ctx context.Context, kc kubernetes.Interface, namespace, name string) ([]*helmRecord, error) {
	sel := "owner=helm"
	if name != "" {
		sel += ",name=" + name
	}
	var (
		mu      sync.Mutex
		records []*helmRecord
		errs    []error
		wg      sync.WaitGroup
	)
	add := func(data []byte) {
		r, err := decodeHelmRelease(data)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			errs = append(errs, err)
			return
		}
		records = append(records, r)
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		list, err := kc.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			mu.Lock()
			errs = append(errs, fmt.Errorf("list secrets: %w", err))
			mu.Unlock()
			return
		}
		for _, s := range list.Items {
			if s.Type == "helm.sh/release.v1" {
				add(s.Data["release"])
			}
		}
	}()
	go func() {
		defer wg.Done()
		list, err := kc.CoreV1().ConfigMaps(namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return // the ConfigMap driver is rare; a missing permission here is not worth an error
		}
		for _, c := range list.Items {
			if v, ok := c.Data["release"]; ok {
				add([]byte(v))
			}
		}
	}()
	wg.Wait()
	if len(records) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return records, nil
}

// HelmReleases lists the latest revision of each release in namespace ("" for all).
func (s *BrowseService) HelmReleases(ctx context.Context, connID, namespace string) ([]HelmRelease, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	records, err := helmRecords(ctx, cl.Kube, namespace, "")
	if err != nil {
		return nil, err
	}
	latest := map[string]*helmRecord{}
	for _, r := range records {
		k := r.Namespace + "/" + r.Name
		if cur, ok := latest[k]; !ok || r.Version > cur.Version {
			latest[k] = r
		}
	}
	out := make([]HelmRelease, 0, len(latest))
	for _, r := range latest {
		out = append(out, r.summary())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// HelmRelease returns one revision of a release (0 for the latest) with its
// values, manifest, resources, hooks and history. Secret values in the
// manifest are masked unless showSecrets is set.
func (s *BrowseService) HelmRelease(ctx context.Context, connID, namespace, name string, revision int, showSecrets bool) (HelmReleaseDetail, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return HelmReleaseDetail{}, err
	}
	records, err := helmRecords(ctx, cl.Kube, namespace, name)
	if err != nil {
		return HelmReleaseDetail{}, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Version > records[j].Version })
	var r *helmRecord
	for _, x := range records {
		if x.Name == name && (revision == 0 || x.Version == revision) {
			r = x
			break
		}
	}
	if r == nil {
		if revision == 0 {
			return HelmReleaseDetail{}, fmt.Errorf("release %s not found in namespace %s", name, namespace)
		}
		return HelmReleaseDetail{}, fmt.Errorf("revision %d of release %s not found", revision, name)
	}
	d := HelmReleaseDetail{
		HelmRelease: r.summary(), FirstDeployed: rfc3339(r.Info.FirstDeployed), Notes: r.Info.Notes,
		Values: yamlOf(r.Config), DefaultValues: yamlOf(r.Chart.Values),
		Manifest: maskManifest(r.Manifest, showSecrets), Resources: manifestResources(r.Manifest, r.Namespace),
		Hooks: []HelmHook{}, History: []HelmRelease{},
		ChartInfo: map[string]string{
			"description": r.Chart.Metadata.Description, "home": r.Chart.Metadata.Home, "sources": strings.Join(r.Chart.Metadata.Sources, ", "),
			"kube_version": r.Chart.Metadata.KubeVersion, "type": r.Chart.Metadata.Type,
		},
	}
	for _, h := range r.Hooks {
		d.Hooks = append(d.Hooks, HelmHook{Name: h.Name, Kind: h.Kind, Events: h.Events, LastRun: h.LastRun.Phase})
	}
	for _, x := range records {
		if x.Name == name {
			d.History = append(d.History, x.summary())
		}
	}
	return d, nil
}

// HelmDiff compares two revisions of a release: their values, then their
// manifests (Secret values masked), as unified diffs.
func (s *BrowseService) HelmDiff(ctx context.Context, connID, namespace, name string, from, to int) (string, error) {
	a, err := s.HelmRelease(ctx, connID, namespace, name, from, false)
	if err != nil {
		return "", err
	}
	b, err := s.HelmRelease(ctx, connID, namespace, name, to, false)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	header := func(what string) string {
		return fmt.Sprintf("--- %s (revision %d)\n+++ %s (revision %d)\n", what, from, what, to)
	}
	if d := kube.UnifiedDiff(a.Values, b.Values, 3); d != "" {
		out.WriteString(header("values") + d)
	}
	if d := kube.UnifiedDiff(a.Manifest, b.Manifest, 3); d != "" {
		out.WriteString(header("manifest") + d)
	}
	return out.String(), nil
}

func yamlOf(v map[string]any) string {
	if len(v) == 0 {
		return ""
	}
	b, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Sprintf("# cannot render values: %v\n", err)
	}
	return string(b)
}

var docSeparator = regexp.MustCompile(`(?m)^---[ \t]*$`)

// maskManifest masks the values of the Secrets in a rendered manifest, keeping
// every other document as it is.
func maskManifest(manifest string, showSecrets bool) string {
	if showSecrets {
		return manifest
	}
	docs := docSeparator.Split(manifest, -1)
	for i, doc := range docs {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || m == nil {
			continue
		}
		obj := &unstructured.Unstructured{Object: m}
		if !sanitize.IsSecret(obj.GetAPIVersion(), obj.GetKind()) {
			continue
		}
		sanitize.Object(obj, false)
		b, err := yaml.Marshal(obj.Object)
		if err != nil {
			docs[i] = "\n# a Secret that could not be rendered was left out\n"
			continue
		}
		// keep the "# Source: ..." comments that precede the object
		var comments strings.Builder
		for _, line := range strings.Split(doc, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				comments.WriteString(line + "\n")
			}
		}
		docs[i] = "\n" + comments.String() + string(b)
	}
	return strings.Join(docs, "---")
}

// manifestResources lists the objects in a rendered manifest.
func manifestResources(manifest, namespace string) []HelmResource {
	out := []HelmResource{}
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			break // EOF, or a document kbx cannot parse: list what came before
		}
		obj := unstructured.Unstructured{Object: m}
		if obj.GetKind() == "" || obj.GetName() == "" {
			continue
		}
		ns := obj.GetNamespace()
		if ns == "" {
			ns = namespace // cluster-scoped kinds ignore it when opened
		}
		out = append(out, HelmResource{
			APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Namespace: ns, Name: obj.GetName(),
			Resource: kindResource(obj.GetAPIVersion(), obj.GetKind()),
		})
	}
	return out
}
