// Package kube holds Kubernetes helpers shared by theseus-mcp and the GUI:
// resolving resource names and fetching server-side tables.
package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/restmapper"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/remote"
)

// Resource is a resource type resolved against the cluster's discovery data.
type Resource struct {
	GVR        schema.GroupVersionResource
	GVK        schema.GroupVersionKind
	Namespaced bool
}

// APIPath returns the REST path for the resource, optionally in a namespace
// and for a single object.
func (r Resource) APIPath(namespace, name string) string {
	var b strings.Builder
	if r.GVR.Group == "" {
		b.WriteString("/api/" + r.GVR.Version)
	} else {
		b.WriteString("/apis/" + r.GVR.Group + "/" + r.GVR.Version)
	}
	if r.Namespaced && namespace != "" {
		b.WriteString("/namespaces/" + namespace)
	}
	b.WriteString("/" + r.GVR.Resource)
	if name != "" {
		b.WriteString("/" + name)
	}
	return b.String()
}

// Resolve maps a user-supplied resource ("po", "deployments.apps",
// "deployments.v1.apps", a CRD plural...) to its GVR. On a miss it refreshes
// discovery once, in case a CRD was just installed.
func Resolve(cl *cluster.Clients, arg string) (Resource, error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if arg == "" {
		return Resource{}, fmt.Errorf("resource is required")
	}
	r, err := tryResolve(cl, arg)
	if err != nil && meta.IsNoMatchError(err) {
		cl.Mapper.Reset()
		r, err = tryResolve(cl, arg)
	}
	if err != nil {
		return Resource{}, fmt.Errorf("unknown resource %q: %w", arg, err)
	}
	return r, nil
}

func tryResolve(cl *cluster.Clients, arg string) (Resource, error) {
	mapper := restmapper.NewShortcutExpander(cl.Mapper, cl.Discovery, nil)
	var gvr schema.GroupVersionResource
	var err error
	fullySpecified, gr := schema.ParseResourceArg(arg)
	if fullySpecified != nil {
		gvr, err = mapper.ResourceFor(*fullySpecified)
	}
	if fullySpecified == nil || err != nil {
		gvr, err = mapper.ResourceFor(gr.WithVersion(""))
	}
	if err != nil {
		return Resource{}, err
	}
	gvk, err := mapper.KindFor(gvr)
	if err != nil {
		return Resource{}, err
	}
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return Resource{}, err
	}
	return Resource{GVR: gvr, GVK: gvk, Namespaced: mapping.Scope.Name() == meta.RESTScopeNameNamespace}, nil
}

const tableAccept = "application/json;as=Table;v=v1;g=meta.k8s.io, application/json"

// ErrNoTable means the API server did not answer with a table (some aggregated
// APIs, such as metrics.k8s.io, do not serve one).
var ErrNoTable = errors.New("the server did not return a table")

// ListOptions narrows a table request.
type ListOptions struct {
	Limit         int
	Continue      string // the token of the page before
	LabelSelector string
	FieldSelector string
	Columns       remote.TableColumns // what the caller reads besides the default columns
}

// FetchTable asks the API server for the resource as a table (the columns
// kubectl get shows). name selects one object; ns "" means all namespaces.
func FetchTable(ctx context.Context, cl *cluster.Clients, r Resource, ns, name string, opts ListOptions) (*metav1.Table, error) {
	req := cl.Kube.Discovery().RESTClient().Get().AbsPath(r.APIPath(ns, name)).
		SetHeader("Accept", tableAccept).Param("includeObject", "Metadata")
	if name == "" {
		if opts.Limit > 0 {
			req = req.Param("limit", fmt.Sprint(opts.Limit))
		}
		if opts.Continue != "" {
			req = req.Param("continue", opts.Continue)
		}
		if opts.LabelSelector != "" {
			req = req.Param("labelSelector", opts.LabelSelector)
		}
		if opts.FieldSelector != "" {
			req = req.Param("fieldSelector", opts.FieldSelector)
		}
	}
	raw, err := req.Do(remote.WithTableColumns(ctx, opts.Columns)).Raw()
	if err != nil {
		return nil, err
	}
	var tbl metav1.Table
	if err := json.Unmarshal(raw, &tbl); err != nil || tbl.Kind != "Table" {
		return nil, fmt.Errorf("%w for %s", ErrNoTable, r.GVR.Resource)
	}
	return &tbl, nil
}

// RowMeta returns the namespace and name of a table row (requested with
// includeObject=Metadata).
func RowMeta(row metav1.TableRow) (namespace, name string) {
	m := RowObjectMeta(row)
	return m.Namespace, m.Name
}

// RowObjectMeta returns the metadata of a table row (requested with
// includeObject=Metadata); it is empty if the row carries no object.
func RowObjectMeta(row metav1.TableRow) metav1.ObjectMeta {
	var m metav1.PartialObjectMetadata
	if len(row.Object.Raw) > 0 && json.Unmarshal(row.Object.Raw, &m) == nil {
		return m.ObjectMeta
	}
	return metav1.ObjectMeta{}
}

// Cell formats a table cell like kubectl does; long text is cut to max runes.
func Cell(v any, max int) string {
	switch t := v.(type) {
	case nil:
		return "<none>"
	case string:
		if t == "" {
			return "<none>"
		}
		return OneLine(t, max)
	case float64:
		if t == float64(int64(t)) {
			return fmt.Sprint(int64(t))
		}
		return fmt.Sprint(t)
	default:
		b, _ := json.Marshal(t)
		return OneLine(string(b), max)
	}
}

// OneLine collapses whitespace and cuts s to max runes.
func OneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > max {
		return string([]rune(s)[:max]) + "..."
	}
	return s
}

// KindResource names a kind so that kube.Resolve finds it: the lowercase kind,
// which the REST mapper takes as the singular resource, with its group.
func KindResource(apiVersion, kind string) string {
	if kind == "" {
		return ""
	}
	gv, _ := schema.ParseGroupVersion(apiVersion)
	if gv.Group == "" {
		return strings.ToLower(kind)
	}
	return strings.ToLower(kind) + "." + gv.Group
}
