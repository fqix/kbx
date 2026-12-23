package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// An environment groups connections in the sidebar. It exists while a
// connection names it, and once the user created, edited or ordered it until
// DeleteEnvironment.

// defaultEnvironment is where the sidebar shows connections without an environment.
const defaultEnvironment = "default"

// Environment is an environment as the user edits it.
type Environment struct {
	Name string `json:"name"`
	model.EnvironmentSettings
}

func environmentOf(c model.Connection) string {
	if c.Env == "" {
		return defaultEnvironment
	}
	return c.Env
}

// envField is what a connection in the environment typed as name has in Env.
func envField(name string) string {
	if name = strings.TrimSpace(name); name == defaultEnvironment {
		return ""
	}
	return name
}

func inEnvironment(name string) func(model.Connection) bool {
	return func(c model.Connection) bool { return environmentOf(c) == name }
}

// environmentNames returns all environments in the sidebar's order: those with
// a place in the config, then the others in the order of their connections.
func environmentNames(cfg *store.Config) []string {
	names := slices.Clone(cfg.Environments)
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, c := range cfg.Connections {
		add(environmentOf(c))
	}
	add(defaultEnvironment)
	return names
}

// Environments returns all environments in the sidebar's order, always with the
// default one.
func (s *ConnectionService) Environments() ([]Environment, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	names := environmentNames(cfg)
	out := make([]Environment, 0, len(names))
	for _, name := range names {
		out = append(out, Environment{Name: name, EnvironmentSettings: cfg.EnvSettings[name]})
	}
	return out, nil
}

// SaveEnvironment creates an environment (empty name) or changes the one of
// that name; its connections move along when it is renamed. A production
// environment makes its connections production connections; when it stops being
// one, so do they.
func (s *ConnectionService) SaveEnvironment(name string, env Environment) error {
	return s.core.update(func(cfg *store.Config) error {
		names := environmentNames(cfg)
		env.Name = strings.TrimSpace(env.Name)
		switch {
		case env.Name == "":
			return errors.New("name is required")
		case env.Name != name && slices.Contains(names, env.Name):
			return fmt.Errorf("an environment named %q already exists", env.Name)
		case name == defaultEnvironment:
			return fmt.Errorf("environment %q cannot be changed", name)
		}
		if name == "" {
			names = append(names, env.Name)
		} else {
			i := slices.Index(names, name)
			if i < 0 {
				return fmt.Errorf("environment %q not found", name)
			}
			names[i] = env.Name
			ends := cfg.EnvSettings[name].Production && !env.Production
			for i := range cfg.Connections {
				if c := &cfg.Connections[i]; c.Env == name {
					c.Env = env.Name
					if ends {
						c.Production = false
					}
				}
			}
			delete(cfg.EnvSettings, name)
		}
		cfg.Environments = names
		if env.EnvironmentSettings != (model.EnvironmentSettings{}) {
			if cfg.EnvSettings == nil {
				cfg.EnvSettings = map[string]model.EnvironmentSettings{}
			}
			cfg.EnvSettings[env.Name] = env.EnvironmentSettings
		}
		return nil
	})
}

// DeleteEnvironment removes an environment that has no connections.
func (s *ConnectionService) DeleteEnvironment(name string) error {
	return s.core.update(func(cfg *store.Config) error {
		if slices.ContainsFunc(cfg.Connections, inEnvironment(name)) {
			return fmt.Errorf("environment %q still has connections", name)
		}
		cfg.Environments = slices.DeleteFunc(cfg.Environments, func(e string) bool { return e == name })
		delete(cfg.EnvSettings, name)
		return nil
	})
}

// OrderEnvironments puts the environments in the order of names; those it
// leaves out come last.
func (s *ConnectionService) OrderEnvironments(names []string) error {
	return s.core.update(func(cfg *store.Config) error {
		rest := environmentNames(cfg)
		var order []string
		for _, name := range names {
			if i := slices.Index(rest, name); i >= 0 {
				order, rest = append(order, name), slices.Delete(rest, i, i+1)
			}
		}
		cfg.Environments = append(order, rest...)
		return nil
	})
}

// MoveConnection puts a connection in an environment. One that leaves a
// production environment stays a production connection until the user changes it.
func (s *ConnectionService) MoveConnection(id, env string) error {
	return s.core.update(func(cfg *store.Config) error {
		c, ok := cfg.Connection(id)
		if !ok {
			return errNotFound
		}
		names := environmentNames(cfg)
		if !slices.Contains(names, env) {
			return fmt.Errorf("environment %q not found", env)
		}
		cfg.Environments = names // so that the environment it leaves stays, even without connections
		c.Env = envField(env)
		return nil
	})
}
