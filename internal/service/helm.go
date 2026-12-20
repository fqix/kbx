package service

import (
	"context"

	"github.com/fqix/theseus/internal/helm"
)

// Helm releases as the GUI shows them; see package helm.
type (
	HelmRelease       = helm.Release
	HelmReleaseDetail = helm.Detail
	HelmResource      = helm.Resource
	HelmHook          = helm.Hook
)

// HelmReleases lists the latest revision of each release in namespace ("" for all).
func (s *BrowseService) HelmReleases(ctx context.Context, connID, namespace string) ([]HelmRelease, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	return helm.List(ctx, cl.Kube, namespace)
}

// HelmRelease returns one revision of a release (0 for the latest) with its
// values, manifest, resources, hooks and history. Secret values in the
// manifest are masked unless showSecrets is set.
func (s *BrowseService) HelmRelease(ctx context.Context, connID, namespace, name string, revision int, showSecrets bool) (HelmReleaseDetail, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return HelmReleaseDetail{}, err
	}
	return helm.Get(ctx, cl.Kube, namespace, name, revision, showSecrets)
}

// HelmDiff compares two revisions of a release: their values, then their
// manifests (Secret values masked), as unified diffs.
func (s *BrowseService) HelmDiff(ctx context.Context, connID, namespace, name string, from, to int) (string, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return "", err
	}
	return helm.Diff(ctx, cl.Kube, namespace, name, from, to)
}
