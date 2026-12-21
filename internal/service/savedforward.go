package service

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// SavedForward is a port forward the user keeps; see model.SavedForward.
type SavedForward = model.SavedForward

// SavedForwards lists the saved port forwards of all connections.
func (s *BrowseService) SavedForwards() ([]SavedForward, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	return cfg.PortForwards, nil
}

// SaveForward keeps a port forward, or updates the saved one with the same
// ID. A pod that a Deployment, StatefulSet or DaemonSet manages is saved as
// that workload, since its own name changes when it is recreated. The local
// port must be fixed. running, if not empty, is the running port forward it
// was made from, which then counts as started from it. It returns what was saved.
func (s *BrowseService) SaveForward(ctx context.Context, f SavedForward, running string) (SavedForward, error) {
	if err := s.checkWritable(f.ConnID); err != nil {
		return SavedForward{}, err
	}
	if !slices.Contains(forwardKinds, f.Kind) {
		return SavedForward{}, fmt.Errorf("port forward works for pods, services and workloads, not %s", f.Kind)
	}
	if f.Namespace == "" || f.Name == "" {
		return SavedForward{}, errors.New("namespace and name are required")
	}
	if f.Port <= 0 || f.Port > 65535 || f.LocalPort <= 0 || f.LocalPort > 65535 {
		return SavedForward{}, errors.New("ports must be between 1 and 65535, and the local port fixed")
	}
	if f.Kind == "Pod" {
		cl, err := s.clients(ctx, f.ConnID)
		if err != nil {
			return SavedForward{}, err
		}
		if f.Kind, f.Name, err = podWorkload(ctx, cl.Kube, f.Namespace, f.Name); err != nil {
			return SavedForward{}, err
		}
	}
	err := s.core.update(func(cfg *store.Config) error {
		if _, ok := cfg.Connection(f.ConnID); !ok {
			return errNotFound
		}
		for _, x := range cfg.PortForwards {
			if x.ID != f.ID && x.LocalPort == f.LocalPort {
				return fmt.Errorf("local port %d is already used by the saved forward to %s %s", f.LocalPort, x.Kind, x.Name)
			}
		}
		if i := slices.IndexFunc(cfg.PortForwards, func(x SavedForward) bool { return x.ID == f.ID }); f.ID != "" && i >= 0 {
			cfg.PortForwards[i] = f
			return nil
		}
		f.ID = rand.Text()
		cfg.PortForwards = append(cfg.PortForwards, f)
		return nil
	})
	if err != nil {
		return SavedForward{}, err
	}
	s.markSaved(func(v PortForwardView) bool { return v.ID == running }, f.ID)
	s.core.opts.Emit(EventForwards, ForwardsEvent{})
	return f, nil
}

// markSaved sets which saved forward the running ones that match came from.
func (s *BrowseService) markSaved(match func(PortForwardView) bool, saved string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, fw := range s.forwards {
		fw.mu.Lock()
		if match(fw.view) {
			fw.view.Saved = saved
		}
		fw.mu.Unlock()
	}
}

// DeleteSavedForward forgets a saved port forward; one that runs goes on until stopped.
func (s *BrowseService) DeleteSavedForward(id string) error {
	err := s.core.update(func(cfg *store.Config) error {
		cfg.PortForwards = slices.DeleteFunc(cfg.PortForwards, func(f SavedForward) bool { return f.ID == id })
		return nil
	})
	if err == nil {
		s.markSaved(func(v PortForwardView) bool { return v.Saved == id }, "")
		s.core.opts.Emit(EventForwards, ForwardsEvent{})
	}
	return err
}

// StartSavedForward starts a saved port forward, or returns it if it runs already.
func (s *BrowseService) StartSavedForward(ctx context.Context, id string) (PortForwardView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return PortForwardView{}, err
	}
	i := slices.IndexFunc(cfg.PortForwards, func(f SavedForward) bool { return f.ID == id })
	if i < 0 {
		return PortForwardView{}, errors.New("saved port forward not found")
	}
	return s.startSaved(ctx, cfg.PortForwards[i])
}

func (s *BrowseService) startSaved(ctx context.Context, f SavedForward) (PortForwardView, error) {
	s.savedMu.Lock()
	defer s.savedMu.Unlock()
	for _, v := range s.PortForwards() {
		if v.Saved == f.ID {
			return v, nil
		}
	}
	return s.startForward(ctx, PortForwardRequest{ConnID: f.ConnID, Namespace: f.Namespace, Kind: f.Kind, Name: f.Name, Port: f.Port, LocalPort: f.LocalPort}, f.ID)
}

// AutoStartForwards starts the saved port forwards of a connection that are
// set to start with it and are not running. It goes on after a failure and
// returns all of them.
func (s *BrowseService) AutoStartForwards(ctx context.Context, connID string) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range cfg.PortForwards {
		if f.ConnID != connID || !f.AutoStart {
			continue
		}
		if _, err := s.startSaved(ctx, f); err != nil {
			errs = append(errs, fmt.Errorf("%s %s port %d: %w", f.Kind, f.Name, f.Port, err))
		}
	}
	return errors.Join(errs...)
}

// podWorkload returns the Deployment, StatefulSet or DaemonSet that manages a
// pod, or the pod itself when none does.
func podWorkload(ctx context.Context, kc kubernetes.Interface, ns, pod string) (kind, name string, err error) {
	p, err := kc.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}
	ctrl := metav1.GetControllerOf(p)
	switch {
	case ctrl == nil:
		return "Pod", pod, nil
	case ctrl.Kind == "StatefulSet" || ctrl.Kind == "DaemonSet":
		return ctrl.Kind, ctrl.Name, nil
	case ctrl.Kind == "ReplicaSet":
		rs, err := kc.AppsV1().ReplicaSets(ns).Get(ctx, ctrl.Name, metav1.GetOptions{})
		if err != nil {
			return "", "", err
		}
		if d := metav1.GetControllerOf(rs); d != nil && d.Kind == "Deployment" {
			return "Deployment", d.Name, nil
		}
	}
	return "Pod", pod, nil // e.g. a Job's pod, or a ReplicaSet of its own
}
