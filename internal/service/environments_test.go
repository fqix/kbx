package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/fqix/theseus/internal/model"
)

// envTest is a ConnectionService with helpers to check its environments.
type envTest struct {
	*testing.T
	*ConnectionService
}

func newEnvTest(t *testing.T) envTest {
	core, _ := newCore(t, nil)
	return envTest{t, NewConnectionService(core)}
}

func (e envTest) ok(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e envTest) fails(err error, text string) {
	e.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		e.Fatalf("want an error with %q, got %v", text, err)
	}
}

func (e envTest) want(names ...string) {
	e.Helper()
	envs, err := e.Environments()
	e.ok(err)
	var got []string
	for _, env := range envs {
		got = append(got, env.Name)
	}
	if !slices.Equal(got, names) {
		e.Fatalf("environments = %v; want %v", got, names)
	}
}

// connect saves a new connection in env and returns its ID.
func (e envTest) connect(name, env string) string {
	e.Helper()
	c := direct(name, model.AuthToken)
	c.Env = env
	id, err := e.Save(SaveInput{Connection: c, Token: "t"})
	e.ok(err)
	return id
}

func (e envTest) conn(id string) model.Connection {
	e.Helper()
	list, err := e.List()
	e.ok(err)
	i := slices.IndexFunc(list, func(c ConnectionView) bool { return c.ID == id })
	if i < 0 {
		e.Fatalf("no connection %s", id)
	}
	return list[i].Connection
}

func environment(name, color string, production bool) Environment {
	return Environment{Name: name, EnvironmentSettings: model.EnvironmentSettings{Color: color, Production: production}}
}

func TestEnvironments(t *testing.T) {
	e := newEnvTest(t)
	e.want("default")
	a := e.connect("a", " dev ") // named by a connection only
	e.want("dev", "default")

	e.ok(e.SaveEnvironment("", environment(" qa ", "", false)))
	e.want("dev", "default", "qa")
	e.fails(e.SaveEnvironment("", environment(" ", "", false)), "name is required")
	for _, name := range []string{"qa", "dev", "default"} {
		e.fails(e.SaveEnvironment("", environment(name, "", false)), "already exists")
	}

	e.fails(e.SaveEnvironment("qa", environment("dev", "", false)), "already exists")
	e.fails(e.SaveEnvironment("gone", environment("new", "", false)), "not found")
	e.fails(e.SaveEnvironment("default", environment("new", "", false)), "cannot be changed")
	e.fails(e.SaveEnvironment("default", environment("default", "red", false)), "cannot be changed")
	e.ok(e.SaveEnvironment("qa", environment("staging", "blue", false)))
	e.ok(e.SaveEnvironment("dev", environment("test", "", false)))
	e.want("test", "default", "staging")
	if env := e.conn(a).Env; env != "test" {
		t.Fatalf("the connection should move along, it is in %q", env)
	}
	if envs, _ := e.Environments(); envs[2].Color != "blue" {
		t.Fatalf("the color was not kept: %+v", envs)
	}

	e.fails(e.DeleteEnvironment("test"), "still has connections")
	e.ok(e.DeleteEnvironment("staging"))
	e.want("test", "default")
	e.ok(e.SaveEnvironment("", environment("staging", "", false)))
	if envs, _ := e.Environments(); envs[2].Color != "" {
		t.Fatalf("a deleted environment left its color: %+v", envs)
	}
}

func TestOrderEnvironments(t *testing.T) {
	e := newEnvTest(t)
	e.connect("a", "dev")
	if c := e.conn(e.connect("b", " default ")); c.Env != "" {
		t.Fatalf("the default environment is the empty one, not %q", c.Env)
	}
	e.connect("c", "prod")
	e.want("dev", "default", "prod")
	e.ok(e.OrderEnvironments([]string{"prod", "gone", "dev", "prod"}))
	e.want("prod", "dev", "default")
	e.connect("d", "qa") // a new one comes last
	e.want("prod", "dev", "default", "qa")
}

func TestMoveConnection(t *testing.T) {
	e := newEnvTest(t)
	a := e.connect("a", "dev")
	e.connect("b", "qa")
	e.fails(e.MoveConnection("gone", "qa"), "not found")
	e.fails(e.MoveConnection(a, "gone"), "not found")
	e.ok(e.MoveConnection(a, "qa"))
	if env := e.conn(a).Env; env != "qa" {
		t.Fatalf("the connection is in %q", env)
	}
	e.want("dev", "qa", "default") // dev stays, though empty
	e.ok(e.MoveConnection(a, "default"))
	if env := e.conn(a).Env; env != "" {
		t.Fatalf("the default environment is the empty one, not %q", env)
	}
}

// All connections of a production environment are production, however they got there.
func TestProductionEnvironment(t *testing.T) {
	e := newEnvTest(t)
	a, b := e.connect("a", "live"), e.connect("b", "dev")
	production := func(id string, want bool) {
		t.Helper()
		if c := e.conn(id); c.Production != want || c.ReadOnly() != want {
			t.Fatalf("%s: production = %v, read-only = %v; want %v", c.Name, c.Production, c.ReadOnly(), want)
		}
	}
	e.ok(e.SaveEnvironment("live", environment("live", "red", true)))
	production(a, true)
	production(b, false)

	// it cannot be turned off for one connection
	c := e.conn(a)
	c.Production = false
	_, err := e.Save(SaveInput{Connection: c})
	e.ok(err)
	production(a, true)

	production(e.connect("c", "live"), true)
	e.ok(e.MoveConnection(b, "live"))
	production(b, true)
	e.ok(e.MoveConnection(b, "dev")) // never made writable by moving it
	production(b, true)

	e.ok(e.SaveEnvironment("live", environment("prod", "red", true)))
	production(a, true)
	e.ok(e.SaveEnvironment("prod", environment("prod", "red", false)))
	production(a, false)
	production(b, true) // no longer in it

	// a connection's own mark stays when the environment never was production
	e.ok(e.SaveEnvironment("dev", environment("dev", "green", false)))
	production(b, true)
}
