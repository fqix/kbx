package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/sanitize"
)

// fieldManager names Theseus in managedFields.
const fieldManager = "theseus"

// Change is the effect of a write on one object; see kube.Change.
type Change = kube.Change

// writeOptions refuses writes to read-only connections and keeps Secret values in diffs
// out of the UI unless shown on purpose.
func (s *BrowseService) writeOptions(connID string, dryRun, showSecrets bool) (kube.WriteOptions, error) {
	cfg, err := s.core.load()
	if err != nil {
		return kube.WriteOptions{}, err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return kube.WriteOptions{}, fmt.Errorf("connection %s not found", connID)
	}
	if c.ReadOnly() {
		return kube.WriteOptions{}, readOnlyError(c)
	}
	return kube.WriteOptions{DryRun: dryRun, FieldManager: fieldManager, ShowSecrets: showSecrets}, nil
}

// readOnlyError says why a connection is read-only, and what to do about it.
func readOnlyError(c *model.Connection) error {
	if c.Mode == model.ModeSSHKubectl {
		return fmt.Errorf("%s runs kubectl get on an SSH host, which is read-only; use another connection mode to change it from Theseus", c.Name)
	}
	return fmt.Errorf("%s is marked production, which is read-only; clear the mark in its settings to change it from Theseus", c.Name)
}

// Apply creates or updates the objects in a manifest (server-side apply).
// Objects without a namespace go to namespace.
func (s *BrowseService) Apply(ctx context.Context, connID, manifest, namespace string, dryRun bool) ([]Change, error) {
	o, err := s.writeOptions(connID, dryRun, false)
	if err != nil {
		return nil, err
	}
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	return kube.Apply(ctx, cl, manifest, namespace, o)
}

// Edit changes an object: original is the YAML the user was shown, edited
// their change of it. Only the fields they changed are sent.
func (s *BrowseService) Edit(ctx context.Context, ref ObjectRef, original, edited string, dryRun bool) (Change, error) {
	before, err := kube.DecodeObject(original)
	if err != nil {
		return Change{}, fmt.Errorf("original: %w", err)
	}
	after, err := kube.DecodeObject(edited)
	if err != nil {
		return Change{}, err
	}
	switch {
	case after.GetName() != before.GetName():
		return Change{}, fmt.Errorf("the name changed from %s to %s; renaming is not possible, create a new object instead", before.GetName(), after.GetName())
	case after.GetNamespace() != before.GetNamespace():
		return Change{}, errors.New("the namespace changed; moving objects is not possible")
	case after.GroupVersionKind() != before.GroupVersionKind():
		return Change{}, errors.New("apiVersion and kind cannot be changed")
	}
	if sanitize.IsSecret(after.GetAPIVersion(), after.GetKind()) && sanitize.HasMaskedValues(after.Object) {
		return Change{}, errors.New("the Secret still has masked values; show the values before editing it")
	}
	o, err := s.writeOptions(ref.ConnID, dryRun, true)
	if err != nil {
		return Change{}, err
	}
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	return kube.Edit(ctx, cl, r, ref.Namespace, before, after, o)
}

// Scale sets an object's replicas.
func (s *BrowseService) Scale(ctx context.Context, ref ObjectRef, replicas int32, dryRun bool) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, dryRun, false)
	if err != nil {
		return Change{}, err
	}
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	return kube.Scale(ctx, cl, r, ref.Namespace, ref.Name, replicas, o)
}

// Restart rolls a Deployment, StatefulSet or DaemonSet.
func (s *BrowseService) Restart(ctx context.Context, ref ObjectRef) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	return kube.Restart(ctx, cl, r, ref.Namespace, ref.Name, o)
}

// Delete deletes an object.
func (s *BrowseService) Delete(ctx context.Context, ref ObjectRef) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Change{}, err
	}
	return kube.Delete(ctx, cl, r, ref.Namespace, ref.Name, o)
}
