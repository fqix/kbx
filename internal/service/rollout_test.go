package service

import (
	"context"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
)

// Rollbacks are refused on read-only connections before the cluster is contacted.
func TestRollbackReadOnly(t *testing.T) {
	core, _ := newCore(t, nil)
	svc, b := NewConnectionService(core), NewBrowseService(core)
	c := direct("prod", model.AuthToken)
	c.Production = true
	id, err := svc.Save(SaveInput{Connection: c, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	ref := ObjectRef{ConnID: id, Resource: "deployments", Namespace: "ns", Name: "web"}
	for _, dryRun := range []bool{false, true} {
		if _, err := b.Rollback(context.Background(), ref, 1, dryRun); err == nil || !strings.Contains(err.Error(), "production") {
			t.Errorf("dry run %v: %v", dryRun, err)
		}
	}
}
