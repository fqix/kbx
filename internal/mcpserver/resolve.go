package mcpserver

import (
	"fmt"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/kube"
	"github.com/fqix/kbx/internal/policy"
)

// resolved is a resource type resolved against the cluster's discovery data.
type resolved = kube.Resource

func policyResource(r resolved) policy.Resource {
	return policy.Resource{Resource: r.GVR.Resource, Group: r.GVR.Group, Namespaced: r.Namespaced}
}

// resolveResource resolves a user-supplied resource and points the model at
// kbx_api_resources when it is unknown.
func resolveResource(cl *cluster.Clients, arg string) (resolved, error) {
	r, err := kube.Resolve(cl, arg)
	if err != nil {
		return r, fmt.Errorf("%w; use kbx_api_resources to find it", err)
	}
	return r, nil
}
