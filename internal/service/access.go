package service

import (
	"context"
	"slices"

	authv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/cluster"
)

// checkListAccess sets Allowed on each type: whether the connection may list
// it, by one SelfSubjectRulesReview in the connection's default namespace
// (rules from cluster role bindings apply there too). A review that fails or
// is incomplete (some authorizers cannot list their rules) leaves types
// without a matching rule allowed.
func (s *BrowseService) checkListAccess(ctx context.Context, cl *cluster.Clients, connID string, types []ResourceType) {
	for i := range types {
		types[i].Allowed = true
	}
	ns := "default"
	if cfg, err := s.core.load(); err == nil {
		if c, ok := cfg.Connection(connID); ok && c.DefaultNamespace != "" {
			ns = c.DefaultNamespace
		}
	}
	rr, err := cl.Kube.AuthorizationV1().SelfSubjectRulesReviews().Create(ctx, &authv1.SelfSubjectRulesReview{
		Spec: authv1.SelfSubjectRulesReviewSpec{Namespace: ns},
	}, metav1.CreateOptions{})
	if err != nil || rr.Status.Incomplete {
		return
	}
	for i := range types {
		types[i].Allowed = canListByRules(rr.Status.ResourceRules, types[i].Group, types[i].Name)
	}
}

// canListByRules reports whether a rule grants list on a resource.
func canListByRules(rules []authv1.ResourceRule, group, resource string) bool {
	for _, r := range rules {
		if len(r.ResourceNames) > 0 { // a list is not about named objects
			continue
		}
		if (slices.Contains(r.Verbs, "list") || slices.Contains(r.Verbs, "*")) &&
			(slices.Contains(r.APIGroups, group) || slices.Contains(r.APIGroups, "*")) &&
			(slices.Contains(r.Resources, resource) || slices.Contains(r.Resources, "*")) {
			return true
		}
	}
	return false
}
