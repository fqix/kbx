package kmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

type mode int

const (
	reading    mode = iota // changes are refused, whatever the connection allows
	previewing             // the API server validates changes and stores nothing
	writing
)

// guard is the transport of a tool's client. It checks every request against
// the policy, masks Secrets, and turns changes into dry runs for a preview.
type guard struct {
	next http.RoundTripper
	c    Cluster
	mode mode

	changes []kube.Change
	blind   string                                // the change without a dry run that ended a preview,
	body    string                                // and what it would have sent
	stored  map[string]*unstructured.Unstructured // what the objects would be after the dry runs so far, by path
}

// Subresources that open a connection into the cluster or run something there.
var deniedSubresources = []string{"exec", "attach", "portforward", "proxy", "console"}

// API groups whose objects honor dryRun. An aggregated API server, such as the
// one behind subresources.kubevirt.io, is free to ignore it and do the change.
var dryRunGroups = []string{"", "tekton.dev", "kubevirt.io", "clone.kubevirt.io"}

var errBlind = errors.New("this change has no dry run")

// request is what an API path is about.
type request struct {
	gvr             schema.GroupVersionResource
	namespace, name string
	sub             string
}

// parsePath takes a path of the resource API apart.
//
//	/api/v1/[namespaces/{ns}/]{resource}[/{name}[/{sub}...]]
//	/apis/{group}/{version}/[namespaces/{ns}/]{resource}[/{name}[/{sub}...]]
func parsePath(path string) (request, bool) {
	var r request
	segs := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case len(segs) >= 3 && segs[0] == "api":
		r.gvr.Version, segs = segs[1], segs[2:]
	case len(segs) >= 4 && segs[0] == "apis":
		r.gvr.Group, r.gvr.Version, segs = segs[1], segs[2], segs[3:]
	default:
		return r, false
	}
	if segs[0] == "watch" || slices.Contains(segs, "..") || slices.Contains(segs, "") {
		return r, false
	}
	if segs[0] == "namespaces" && len(segs) >= 3 {
		r.namespace, segs = segs[1], segs[2:]
	}
	r.gvr.Resource = segs[0]
	if len(segs) > 1 {
		r.name = segs[1]
	}
	r.sub = strings.Join(segs[min(2, len(segs)):], "/")
	return r, true
}

func (g *guard) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := g.roundTrip(req)
	if err != nil && req.Body != nil {
		req.Body.Close() // which a RoundTripper has to do also when it fails
	}
	return res, err
}

func (g *guard) roundTrip(req *http.Request) (*http.Response, error) {
	r, ok := parsePath(req.URL.Path)
	if !ok {
		return nil, denied("the tool may not access %s", req.URL.Path)
	}
	read := req.Method == http.MethodGet
	if err := g.check(r, read); err != nil {
		return nil, err
	}
	if req.Header.Get("Upgrade") != "" || slices.Contains(deniedSubresources, strings.Split(r.sub, "/")[0]) {
		return nil, denied("the tool may not open connections into the cluster (%s/%s)", r.gvr.Resource, r.sub)
	}
	if read {
		if r.gvr.Group == "" && r.gvr.Resource == "secrets" {
			return g.secrets(req)
		}
		return g.next.RoundTrip(req)
	}
	if g.mode == reading {
		return nil, denied("the tool only reads, but tried to change %s", r.gvr.Resource)
	}
	return g.change(req, r)
}

// check applies the limits of the connection to a request.
func (g *guard) check(r request, read bool) error {
	group := strings.TrimPrefix(r.gvr.Group, "subresources.") // KubeVirt's subresources are in a group of their own
	pr := policy.Resource{Resource: r.gvr.Resource, Group: group, Namespaced: r.namespace != "" || g.namespaced(r.gvr)}
	check := g.c.Policy.CheckResource
	if !read {
		check = g.c.Policy.CheckWrite
	}
	if err := check(g.c.Connection, pr, r.namespace); err != nil {
		return err
	}
	if r.sub == "" {
		return nil
	}
	pr.Resource += "/" + r.sub
	return check(g.c.Connection, pr, r.namespace)
}

// namespaced reports whether a resource lives in namespaces, for requests
// that name none. A resource the cluster does not have counts as cluster-scoped.
func (g *guard) namespaced(gvr schema.GroupVersionResource) bool {
	gvk, err := kindFor(g.c.Clients.Mapper, gvr)
	if err != nil {
		return false
	}
	m, err := g.c.Clients.Mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	return err == nil && m.Scope.Name() == "namespace"
}

// kindFor looks again when the cluster does not have the resource: its CRD may
// have been installed since, and the mapper does not notice.
func kindFor(m meta.ResettableRESTMapper, gvr schema.GroupVersionResource) (schema.GroupVersionKind, error) {
	gvk, err := m.KindFor(gvr)
	if meta.IsNoMatchError(err) {
		m.Reset()
		gvk, err = m.KindFor(gvr)
	}
	return gvk, err
}

func denied(format string, args ...any) error {
	return &policy.Error{Code: policy.CodeDenied, Msg: fmt.Sprintf(format, args...)}
}

// secrets reads Secrets and masks their values.
func (g *guard) secrets(req *http.Request) (*http.Response, error) {
	if g.c.Policy.ShowSecretValues(g.c.Connection) {
		return g.next.RoundTrip(req)
	}
	if req.URL.Query().Get("watch") != "" {
		return nil, denied("the tool may not watch Secrets")
	}
	req = req.Clone(req.Context())
	req.Header.Set("Accept", "application/json") // the only form that is masked
	resp, err := g.next.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp, err
	}
	obj, err := readObject(resp)
	if err != nil {
		return nil, err
	}
	switch {
	case sanitize.IsSecret(obj.GetAPIVersion(), obj.GetKind()):
		sanitize.Object(obj, false)
	case obj.GetKind() == "SecretList":
		items, _ := obj.Object["items"].([]any)
		for _, it := range items {
			m, ok := it.(map[string]any)
			if !ok {
				return nil, errors.New("the API server returned a list of Secrets that cannot be masked")
			}
			m["apiVersion"], m["kind"] = "v1", "Secret" // left out in lists
			sanitize.Object(&unstructured.Unstructured{Object: m}, false)
		}
	default:
		return nil, fmt.Errorf("the API server returned a %s for Secrets, which cannot be masked", obj.GetKind())
	}
	return withObject(resp, obj)
}

// change does or previews a change and notes it.
func (g *guard) change(req *http.Request, r request) (*http.Response, error) {
	body, err := peek(req)
	if err != nil {
		return nil, err
	}
	if g.mode == writing {
		resp, err := g.next.RoundTrip(req)
		if err == nil && resp.StatusCode < 300 {
			name := r.name
			if r.sub != "" {
				name += "/" + r.sub
			}
			g.changes = append(g.changes, kube.Change{Kind: r.gvr.Resource, Namespace: r.namespace, Name: name, Action: "changed (" + req.Method + ")"})
			if r.sub == "" { // what the tool shows as its result
				obj, err := readObject(resp)
				if err != nil {
					return nil, err
				}
				unstructured.RemoveNestedField(obj.Object, "metadata", "managedFields")
				return withObject(resp, obj)
			}
		}
		return resp, err
	}
	if r.sub != "" || !slices.Contains(dryRunGroups, r.gvr.Group) {
		g.blind = fmt.Sprintf("%s %s/%s", req.Method, r.gvr.Resource, r.name)
		if r.sub != "" {
			g.blind += "/" + r.sub
		}
		if r.namespace != "" {
			g.blind += " in " + r.namespace
		}
		g.body = strings.TrimSpace(string(body))
		return nil, errBlind
	}
	req = req.Clone(req.Context())
	q := req.URL.Query()
	q.Set("dryRun", "All")
	req.URL.RawQuery = q.Encode()
	path := req.URL.Path
	var before *unstructured.Unstructured
	if r.name != "" {
		if before = g.stored[path]; before == nil {
			if before, err = g.get(req.Context(), req); err != nil {
				return nil, err
			}
		}
	}
	resp, err := g.next.RoundTrip(req)
	if err != nil || resp.StatusCode >= 300 {
		return resp, err // the tool reports what the API server says
	}
	ch := kube.Change{Kind: r.gvr.Resource, Namespace: r.namespace, Name: r.name, DryRun: true}
	if before != nil && before.GetKind() != "" {
		ch.Kind = before.GetKind()
	}
	if req.Method == http.MethodDelete {
		ch.Action = "deleted"
		g.changes = append(g.changes, ch)
		return resp, nil
	}
	after, err := readObject(resp)
	if err != nil {
		return nil, err
	}
	if g.stored == nil {
		g.stored = map[string]*unstructured.Unstructured{}
	}
	shown := after.DeepCopy()
	if r.name == "" {
		// a generated name is another one when the change is made
		if ch.Name = after.GetName(); after.GetGenerateName() != "" {
			ch.Name = after.GetGenerateName() + "*"
			shown.SetName("")
		}
	} else {
		g.stored[path] = after
	}
	ch.Kind = after.GetKind()
	if ch.Diff, err = kube.ObjectDiff(before, shown, false); err != nil {
		return nil, err
	}
	switch {
	case before == nil:
		ch.Action = "created"
	case ch.Diff == "":
		ch.Action = "unchanged"
	default:
		ch.Action = "configured"
	}
	g.changes = append(g.changes, ch)
	return withObject(resp, after)
}

// get reads the object a change is about; nil when there is none yet.
func (g *guard) get(ctx context.Context, change *http.Request) (*unstructured.Unstructured, error) {
	u := *change.URL
	u.RawQuery = ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header = change.Header.Clone() // with the credentials
	req.Header.Del("Content-Type")
	req.Header.Set("Accept", "application/json")
	resp, err := g.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusOK {
		return readObject(resp)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	return nil, fmt.Errorf("read %s to compare it with the change: %s", u.Path, resp.Status)
}

// peek reads the body of a request and puts it back.
func peek(req *http.Request) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	b, err := io.ReadAll(req.Body)
	req.Body.Close()
	req.Body = io.NopCloser(bytes.NewReader(b))
	return b, err
}

func readObject(resp *http.Response) (*unstructured.Unstructured, error) {
	defer resp.Body.Close()
	var obj map[string]any
	d := json.NewDecoder(resp.Body)
	d.UseNumber()
	if err := d.Decode(&obj); err != nil {
		return nil, fmt.Errorf("read the API server's answer (%s): %w", resp.Header.Get("Content-Type"), err)
	}
	return &unstructured.Unstructured{Object: obj}, nil
}

func withObject(resp *http.Response, obj *unstructured.Unstructured) (*http.Response, error) {
	b, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, err
	}
	resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
	resp.Header.Del("Content-Length")
	resp.Header.Set("Content-Type", "application/json")
	return resp, nil
}
