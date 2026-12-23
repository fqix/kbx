// Package helm reads Helm 3 releases straight from the cluster: each revision
// is stored in a Secret (the default driver) or a ConfigMap labeled
// owner=helm, its "release" key holding the release as gzipped JSON in
// base64. Reading them needs no Helm library. The GUI and theseus-mcp both use it.
package helm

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

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/sanitize"
)

// Release is one revision of a release, as listed.
type Release struct {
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

// Detail is one revision with what it installed.
type Detail struct {
	Release
	FirstDeployed string            `json:"first_deployed"`
	Notes         string            `json:"notes"`
	Values        string            `json:"values"`         // user-supplied, YAML
	DefaultValues string            `json:"default_values"` // the chart's values.yaml, as parsed
	Manifest      string            `json:"manifest"`       // Secret values masked unless asked for
	Resources     []Resource        `json:"resources"`
	Hooks         []Hook            `json:"hooks"`
	History       []Release         `json:"history"` // newest first
	ChartInfo     map[string]string `json:"chart_info"`
}

// Resource is an object in a release's manifest.
type Resource struct {
	APIVersion string `json:"api_version"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"` // the release's when the manifest leaves it out
	Name       string `json:"name"`
	Resource   string `json:"resource"` // to open it, e.g. deployment.apps
}

// Hook is a hook of a release.
type Hook struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Events  []string `json:"events"`
	LastRun string   `json:"last_run"` // phase, e.g. Succeeded
}

// helmRecord is the part of Helm's release JSON Theseus uses.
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
		Name     string   `json:"name"`
		Kind     string   `json:"kind"`
		Events   []string `json:"events"`
		Manifest string   `json:"manifest"`
		LastRun  struct {
			Phase string `json:"phase"`
		} `json:"last_run"`
	} `json:"hooks"`
}

func (r *helmRecord) summary() Release {
	return Release{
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
func records(ctx context.Context, kc kubernetes.Interface, namespace, name string) ([]*helmRecord, error) {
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
		for line := range strings.SplitSeq(doc, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				comments.WriteString(line + "\n")
			}
		}
		docs[i] = "\n" + comments.String() + string(b)
	}
	return strings.Join(docs, "---")
}

// manifestResources lists the objects in a rendered manifest.
func manifestResources(manifest, namespace string) []Resource {
	out := []Resource{}
	dec := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			break // EOF, or a document Theseus cannot parse: list what came before
		}
		obj := unstructured.Unstructured{Object: m}
		if obj.GetKind() == "" || obj.GetName() == "" {
			continue
		}
		ns := obj.GetNamespace()
		if ns == "" {
			ns = namespace // cluster-scoped kinds ignore it when opened
		}
		out = append(out, Resource{
			APIVersion: obj.GetAPIVersion(), Kind: obj.GetKind(), Namespace: ns, Name: obj.GetName(),
			Resource: kube.KindResource(obj.GetAPIVersion(), obj.GetKind()),
		})
	}
	return out
}

// List returns the latest revision of each release in namespace ("" for all).
func List(ctx context.Context, kc kubernetes.Interface, namespace string) ([]Release, error) {
	recs, err := records(ctx, kc, namespace, "")
	if err != nil {
		return nil, err
	}
	latest := map[string]*helmRecord{}
	for _, r := range recs {
		k := r.Namespace + "/" + r.Name
		if cur, ok := latest[k]; !ok || r.Version > cur.Version {
			latest[k] = r
		}
	}
	out := make([]Release, 0, len(latest))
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

// Get returns one revision of a release (0 for the latest) with its values,
// manifest, resources, hooks and history. Secret values in the manifest are
// masked unless showSecrets is set.
func Get(ctx context.Context, kc kubernetes.Interface, namespace, name string, revision int, showSecrets bool) (Detail, error) {
	recs, err := records(ctx, kc, namespace, name)
	if err != nil {
		return Detail{}, err
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].Version > recs[j].Version })
	var r *helmRecord
	for _, x := range recs {
		if x.Name == name && (revision == 0 || x.Version == revision) {
			r = x
			break
		}
	}
	if r == nil {
		if revision == 0 {
			return Detail{}, fmt.Errorf("release %s not found in namespace %s", name, namespace)
		}
		return Detail{}, fmt.Errorf("revision %d of release %s not found", revision, name)
	}
	d := Detail{
		Release: r.summary(), FirstDeployed: rfc3339(r.Info.FirstDeployed), Notes: r.Info.Notes,
		Values: yamlOf(r.Config), DefaultValues: yamlOf(r.Chart.Values),
		Manifest: maskManifest(r.Manifest, showSecrets), Resources: manifestResources(r.Manifest, r.Namespace),
		Hooks: []Hook{}, History: []Release{},
		ChartInfo: map[string]string{
			"description": r.Chart.Metadata.Description, "home": r.Chart.Metadata.Home, "sources": strings.Join(r.Chart.Metadata.Sources, ", "),
			"kube_version": r.Chart.Metadata.KubeVersion, "type": r.Chart.Metadata.Type,
		},
	}
	for _, h := range r.Hooks {
		d.Hooks = append(d.Hooks, Hook{Name: h.Name, Kind: h.Kind, Events: h.Events, LastRun: h.LastRun.Phase})
	}
	for _, x := range recs {
		if x.Name == name {
			d.History = append(d.History, x.summary())
		}
	}
	return d, nil
}

// Diff compares two revisions of a release: their values, then their
// manifests (Secret values masked), as unified diffs.
func Diff(ctx context.Context, kc kubernetes.Interface, namespace, name string, from, to int) (string, error) {
	a, err := Get(ctx, kc, namespace, name, from, false)
	if err != nil {
		return "", err
	}
	b, err := Get(ctx, kc, namespace, name, to, false)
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
