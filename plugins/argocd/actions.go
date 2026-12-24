package main

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	refreshAnnotation = "argocd.argoproj.io/refresh" // Argo CD removes it when it has refreshed
	followFor         = 40 * time.Second             // less than timeout_secs of the manifest
	blockedByWindow   = "Sync operation blocked by sync window"
)

var pause = func() { time.Sleep(2 * time.Second) } // replaced in tests

func get(t theseus, conn string, m meta) (app, error) {
	var a app
	err := t.call("kube.get", map[string]any{"connection": conn, "resource": applications, "namespace": m.Namespace, "name": m.Name}, &a)
	return a, err
}

func patch(t theseus, conn string, m meta, p map[string]any) error {
	return t.call("kube.patch", map[string]any{"connection": conn, "resource": applications, "namespace": m.Namespace, "name": m.Name, "patch": p}, nil)
}

func progress(t theseus, text string) {
	_ = t.call("ui.progress", map[string]any{"text": text}, nil) // only for show
}

// syncApp asks Argo CD's controller for a sync, the way "argocd app sync" does:
// by writing the operation into the Application. It uses the application's own
// sync options and does not prune. Argo CD's server refuses a sync outside the
// project's sync windows; the controller would keep it waiting and run it when
// the window opens, so such a sync is taken back.
func syncApp(t theseus, conn string, m meta) (any, error) {
	a, err := get(t, conn, m)
	if err != nil {
		return nil, err
	}
	switch {
	case a.Metadata.DeletionTimestamp != nil:
		return nil, errors.New("the application is being deleted")
	case a.Operation != nil || a.Status.OperationState.running():
		return nil, errors.New("another operation of this application is in progress")
	}
	op := map[string]any{"syncStrategy": map[string]any{"hook": map[string]any{}}}
	operation := map[string]any{"initiatedBy": map[string]any{"username": "theseus"}, "sync": op}
	if p := a.Spec.SyncPolicy; p != nil {
		if len(p.SyncOptions) > 0 {
			op["syncOptions"] = p.SyncOptions
		}
		if p.Retry != nil {
			operation["retry"] = p.Retry
		}
	}
	// with the version that was read, so that an operation started meanwhile is not replaced
	if err := patch(t, conn, m, map[string]any{
		"metadata": map[string]any{"resourceVersion": a.Metadata.ResourceVersion}, "operation": operation, "status": map[string]any{"operationState": nil},
	}); err != nil {
		return nil, err
	}
	progress(t, "asked Argo CD to sync "+m.Name)
	last := ""
	for start := now(); now().Sub(start) < followFor; pause() {
		a, err := get(t, conn, m)
		if err != nil {
			return nil, fmt.Errorf("the sync was started, but the application can no longer be read: %w", err)
		}
		o := a.Status.OperationState
		if o == nil || o.Phase == "" {
			continue // the controller has not taken it up yet
		}
		if line := o.Phase + ": " + o.Message; line != last && o.Message != "" {
			progress(t, line)
			last = line
		}
		switch {
		case o.running() && strings.HasPrefix(o.Message, blockedByWindow):
			err := patch(t, conn, m, map[string]any{
				"metadata": map[string]any{"resourceVersion": a.Metadata.ResourceVersion}, "status": map[string]any{"operationState": map[string]any{"phase": "Terminating"}},
			})
			if err != nil {
				return nil, fmt.Errorf("a sync window of the project blocks this sync now, and it could not be canceled: Argo CD runs it when the window allows it: %w", err)
			}
			return nil, errors.New("a sync window of the project does not allow a sync now; the sync was canceled")
		case failed(o):
			return nil, fmt.Errorf("the sync failed: %s", o.Message)
		case !o.running():
			return map[string]string{"message": "Synced: " + o.Message}, nil
		}
	}
	return map[string]string{"message": "The sync was started and still runs. Follow it in the application's details."}, nil
}

func refresh(t theseus, conn string, m meta) (any, error) {
	if err := patch(t, conn, m, map[string]any{"metadata": map[string]any{"annotations": map[string]any{refreshAnnotation: "normal"}}}); err != nil {
		return nil, err
	}
	return map[string]string{"message": "Argo CD was asked to compare the application with Git again."}, nil
}
