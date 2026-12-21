package service

import (
	"context"

	"github.com/fqix/theseus/internal/kube"
)

// Revision is one entry of a workload's rollout history; see kube.Revision.
type Revision = kube.Revision

// RolloutHistory lists the revisions of a Deployment, StatefulSet or DaemonSet,
// oldest first. It works on read-only connections too.
func (s *BrowseService) RolloutHistory(ctx context.Context, ref ObjectRef) ([]Revision, error) {
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return nil, err
	}
	return kube.History(ctx, cl, r, ref.Namespace, ref.Name)
}

// RolloutRevision returns the pod template of one revision as YAML.
func (s *BrowseService) RolloutRevision(ctx context.Context, ref ObjectRef, revision int64) (string, error) {
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return "", err
	}
	return kube.RevisionYAML(ctx, cl, r, ref.Namespace, ref.Name, revision)
}

// RolloutDiff returns how the pod template changed from one revision to another.
func (s *BrowseService) RolloutDiff(ctx context.Context, ref ObjectRef, from, to int64) (string, error) {
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return "", err
	}
	return kube.RevisionDiff(ctx, cl, r, ref.Namespace, ref.Name, from, to)
}

// Rollback puts back the pod template of a revision (0: the one before the
// current), like `kubectl rollout undo`. With dryRun the API server only
// validates it; the diff shows what would change either way.
func (s *BrowseService) Rollback(ctx context.Context, ref ObjectRef, revision int64, dryRun bool) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, dryRun, false)
	if err != nil {
		return Change{}, err
	}
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	return kube.Rollback(ctx, cl, r, ref.Namespace, ref.Name, revision, o)
}
