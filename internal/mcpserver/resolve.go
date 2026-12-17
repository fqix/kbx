package mcpserver

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/restmapper"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/policy"
)

// resolved is a resource type resolved against the cluster's discovery data.
type resolved struct {
	GVR        schema.GroupVersionResource
	GVK        schema.GroupVersionKind
	Namespaced bool
}

func (r resolved) policyResource() policy.Resource {
	return policy.Resource{Resource: r.GVR.Resource, Group: r.GVR.Group, Namespaced: r.Namespaced}
}

// apiPath returns the REST path for the resource, optionally in a namespace
// and for a single object.
func (r resolved) apiPath(namespace, name string) string {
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

// resolveResource maps a user-supplied resource ("po", "deployments.apps",
// "deployments.v1.apps", a CRD plural...) to its GVR. On a miss it refreshes
// discovery once, in case a CRD was just installed.
func resolveResource(cl *cluster.Clients, arg string) (resolved, error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if arg == "" {
		return resolved{}, fmt.Errorf("resource is required")
	}
	r, err := tryResolve(cl, arg)
	if err != nil && meta.IsNoMatchError(err) {
		cl.Mapper.Reset()
		r, err = tryResolve(cl, arg)
	}
	if err != nil {
		return resolved{}, fmt.Errorf("unknown resource %q; use kbx_api_resources to find it: %w", arg, err)
	}
	return r, nil
}

func tryResolve(cl *cluster.Clients, arg string) (resolved, error) {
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
		return resolved{}, err
	}
	gvk, err := mapper.KindFor(gvr)
	if err != nil {
		return resolved{}, err
	}
	mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return resolved{}, err
	}
	return resolved{GVR: gvr, GVK: gvk, Namespaced: mapping.Scope.Name() == meta.RESTScopeNameNamespace}, nil
}
