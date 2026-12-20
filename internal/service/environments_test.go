package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
)

func TestEnvironments(t *testing.T) {
	core, _ := newCore(t, nil)
	svc := NewConnectionService(core)
	want := func(envs ...string) {
		t.Helper()
		got, err := svc.Environments()
		if err != nil || !slices.Equal(got, envs) {
			t.Fatalf("environments = %v, %v; want %v", got, err, envs)
		}
	}
	fails := func(err error, text string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), text) {
			t.Fatalf("want an error with %q, got %v", text, err)
		}
	}
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	conn := direct("a", model.AuthToken)
	conn.Env = "dev" // named by a connection only
	_, err := svc.Save(SaveInput{Connection: conn, Token: "t"})
	ok(err)
	want()

	ok(svc.CreateEnvironment(" qa "))
	want("qa")
	fails(svc.CreateEnvironment(" "), "name is required")
	fails(svc.CreateEnvironment("qa"), "already exists")
	fails(svc.CreateEnvironment("dev"), "already exists")
	fails(svc.CreateEnvironment("default"), "already exists")

	fails(svc.RenameEnvironment("qa", "dev"), "already exists")
	ok(svc.RenameEnvironment("qa", "qa "))
	ok(svc.RenameEnvironment("qa", "staging"))
	want("staging")
	ok(svc.RenameEnvironment("dev", "test"))
	want("staging")
	if list, _ := svc.List(); list[0].Env != "test" {
		t.Fatalf("the connection should move along, it is in %q", list[0].Env)
	}

	fails(svc.DeleteEnvironment("test"), "still has connections")
	ok(svc.DeleteEnvironment("staging"))
	want()
}
