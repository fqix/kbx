package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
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

// syncApp asks Argo CD's controller for a sync, the way "argocd app sync" does.
// It uses the application's own sync options and does not prune.
func syncApp(t theseus, conn string, m meta) (any, error) {
	return operate(t, conn, m, "sync", func(a app) (map[string]any, error) {
		op := map[string]any{"sync": map[string]any{"syncStrategy": map[string]any{"hook": map[string]any{}}}}
		if a.Spec.SyncPolicy != nil && a.Spec.SyncPolicy.Retry != nil {
			op["retry"] = a.Spec.SyncPolicy.Retry
		}
		return op, nil
	})
}

// earlier returns the deployments one can go back to, the latest first.
func earlier(a app) ([]deployment, error) {
	if a.Spec.SyncPolicy.automatic() {
		return nil, errors.New("automatic sync is on, and would deploy the version in Git again: turn it off first")
	}
	var out []deployment
	h := a.Status.History // of syncs that succeeded
	last := len(h) - 2    // before what is deployed
	if failed(a.Status.OperationState) {
		last++ // a failed sync may have left only a part of what was deployed
	}
	for i := last; i >= 0; i-- {
		if len(h[i].sources()) > 0 {
			out = append(out, h[i])
		}
	}
	if len(out) == 0 {
		return nil, errors.New("Argo CD keeps no earlier deployment of this application")
	}
	return out, nil
}

type option struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

func rollbackOptions(a app) (any, error) {
	ds, err := earlier(a)
	if err != nil {
		return nil, err
	}
	now := a.Status.History[len(a.Status.History)-1]
	var out []option
	for _, d := range ds {
		detail := "deployed " + age(d.DeployedAt)
		if d.InitiatedBy.Automated {
			detail += " automatically"
		} else if u := d.InitiatedBy.Username; u != "" {
			detail += " by " + u
		}
		if d.ID == now.ID {
			detail += ", the last that succeeded"
		}
		if from := fmt.Sprint(d.sources()); from != fmt.Sprint(now.sources()) { // it goes back to another source, too
			detail += ", from " + strings.Trim(from, "[]")
		} else if !d.sameSettings(now) {
			detail += ", with other source settings than now" // such as parameters of Helm
		}
		out = append(out, option{Value: strconv.FormatInt(d.ID, 10), Label: revision(d.Revision, d.Revisions), Detail: detail})
	}
	return map[string]any{"options": out}, nil
}

// rollback deploys an earlier deployment again, as Argo CD's server does it: a
// sync to its revision and source, without hooks and without pruning.
func rollback(t theseus, conn string, m meta, id string) (any, error) {
	return operate(t, conn, m, "rollback", func(a app) (map[string]any, error) {
		ds, err := earlier(a)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(ds, func(d deployment) bool { return strconv.FormatInt(d.ID, 10) == id })
		if i < 0 {
			return nil, errors.New("Argo CD no longer keeps the chosen deployment")
		}
		d := ds[i]
		op := map[string]any{"syncStrategy": map[string]any{"apply": map[string]any{}}}
		if len(d.Sources) > 0 {
			op["sources"], op["revisions"] = d.Sources, d.Revisions
		} else {
			op["source"], op["revision"] = d.Source, d.Revision
		}
		return map[string]any{"sync": op}, nil
	})
}

// operate writes an operation into the Application, for Argo CD's controller to
// run, and follows it for a while. Argo CD's server refuses a sync outside the
// project's sync windows; the controller would keep it waiting and run it when
// the window opens, so such an operation is taken back.
func operate(t theseus, conn string, m meta, what string, build func(app) (map[string]any, error)) (any, error) {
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
	operation, err := build(a)
	if err != nil {
		return nil, err
	}
	operation["initiatedBy"] = map[string]any{"username": "theseus"}
	if p := a.Spec.SyncPolicy; p != nil && len(p.SyncOptions) > 0 {
		operation["sync"].(map[string]any)["syncOptions"] = p.SyncOptions
	}
	// with the version that was read, so that an operation started meanwhile is not replaced
	if err := patch(t, conn, m, map[string]any{
		"metadata": map[string]any{"resourceVersion": a.Metadata.ResourceVersion}, "operation": operation, "status": map[string]any{"operationState": nil},
	}); err != nil {
		return nil, err
	}
	progress(t, "asked Argo CD for a "+what+" of "+m.Name)
	last := ""
	for start := now(); now().Sub(start) < followFor; pause() {
		a, err := get(t, conn, m)
		if err != nil {
			return nil, fmt.Errorf("the %s was started, but the application can no longer be read: %w", what, err)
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
				return nil, fmt.Errorf("a sync window of the project blocks the %s now, and it could not be canceled: Argo CD runs it when the window allows it: %w", what, err)
			}
			return nil, fmt.Errorf("a sync window of the project does not allow a %s now; it was canceled", what)
		case failed(o):
			return nil, fmt.Errorf("the %s failed: %s", what, o.Message)
		case !o.running():
			done := "Synced: " + o.Message
			if what == "rollback" {
				done = "Rolled back: " + o.Message + ". Git was not changed: the next sync deploys its version again."
			}
			return map[string]string{"message": done}, nil
		}
	}
	return map[string]string{"message": "The " + what + " was started and still runs. Follow it in the application's details."}, nil
}

// refresh asks Argo CD to compare the application with Git again; a hard one
// also generates the manifests again instead of taking them from its cache.
func refresh(t theseus, conn string, m meta, kind string) (any, error) {
	if err := patch(t, conn, m, map[string]any{"metadata": map[string]any{"annotations": map[string]any{refreshAnnotation: kind}}}); err != nil {
		return nil, err
	}
	msg := "Argo CD was asked to compare the application with Git again."
	if kind == "hard" {
		msg = "Argo CD was asked to generate the manifests again, without its cache, and to compare the application with them."
	}
	return map[string]string{"message": msg}, nil
}
