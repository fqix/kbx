// Package relay is what theseus-relay does in the cluster: it stands in for
// the pods of a Service, passes some of the requests to the computers of the
// users who asked for them and the rest to the pods, and puts the Service
// back when nobody is connected any more.
//
// It is part of a small image, so it does without client-go.
package relay

import (
	"encoding/json"
	"errors"
	"maps"
)

const (
	// Label is on everything that Theseus creates for a Service, and selects
	// the relay's pods. Its value is the Service's name.
	Label = "theseus.fqix.io/relay"
	// SelectorAnnotation keeps the selector that a Service had, as JSON.
	SelectorAnnotation = "theseus.fqix.io/original-selector"
)

// Selector selects the relay's pods for a Service.
func Selector(service string) map[string]string { return map[string]string{Label: service} }

// Mixed reports whether a selector is the relay's with more in it. It is what
// kubectl apply, Helm and Argo CD make of it when they bring back a Service's
// own selector: they add its labels and do not know about ours. No pod has
// them all, so nothing answers until ours is taken out.
func Mixed(service string, selector map[string]string) bool {
	return selector[Label] == service && len(selector) > 1
}

// ErrChanged says that a Service does not point to its relay, or no longer:
// someone else changed it, and it is not ours to restore.
var ErrChanged = errors.New("the service does not point to the relay any more")

type patchOp struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

// annotationPath is SelectorAnnotation in a JSON patch, where / is ~1.
const annotationPath = "/metadata/annotations/theseus.fqix.io~1original-selector"

// RestorePatch returns the JSON patch that gives a Service its own selector
// back. The API server refuses all of it if the selector has changed since.
func RestorePatch(service string, selector, annotations map[string]string) ([]byte, error) {
	if Mixed(service, selector) {
		theirs := maps.Clone(selector)
		delete(theirs, Label)
		ops := []patchOp{{Op: "test", Path: "/spec/selector", Value: selector}, {Op: "replace", Path: "/spec/selector", Value: theirs}}
		if _, ok := annotations[SelectorAnnotation]; ok {
			ops = append(ops, patchOp{Op: "remove", Path: annotationPath})
		}
		return json.Marshal(ops)
	}
	if !maps.Equal(selector, Selector(service)) {
		return nil, ErrChanged
	}
	var original map[string]string
	if err := json.Unmarshal([]byte(annotations[SelectorAnnotation]), &original); err != nil || len(original) == 0 {
		return nil, errors.New("the service's original selector is not known: its annotation " + SelectorAnnotation + " is missing or damaged")
	}
	return json.Marshal([]patchOp{
		{Op: "test", Path: "/spec/selector", Value: selector},
		{Op: "test", Path: annotationPath, Value: annotations[SelectorAnnotation]},
		{Op: "replace", Path: "/spec/selector", Value: original},
		{Op: "remove", Path: annotationPath},
	})
}
