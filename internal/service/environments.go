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
// connection names it, or from CreateEnvironment until DeleteEnvironment.

// defaultEnvironment is where the sidebar shows connections without an environment.
const defaultEnvironment = "default"

func inEnvironment(name string) func(model.Connection) bool {
	return func(c model.Connection) bool { return c.Env == name }
}

// newEnvironmentName checks the name of an environment to create.
func newEnvironmentName(cfg *store.Config, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("name is required")
	}
	if name == defaultEnvironment || slices.Contains(cfg.Environments, name) || slices.ContainsFunc(cfg.Connections, inEnvironment(name)) {
		return "", fmt.Errorf("an environment named %q already exists", name)
	}
	return name, nil
}

// Environments returns the environments the user created, in that order;
// connections may name others.
func (s *ConnectionService) Environments() ([]string, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	return cfg.Environments, nil
}

// CreateEnvironment adds an environment without connections.
func (s *ConnectionService) CreateEnvironment(name string) error {
	return s.core.update(func(cfg *store.Config) error {
		name, err := newEnvironmentName(cfg, name)
		if err != nil {
			return err
		}
		cfg.Environments = append(cfg.Environments, name)
		return nil
	})
}

// RenameEnvironment renames an environment and moves its connections along.
func (s *ConnectionService) RenameEnvironment(name, newName string) error {
	if strings.TrimSpace(newName) == name {
		return nil
	}
	return s.core.update(func(cfg *store.Config) error {
		newName, err := newEnvironmentName(cfg, newName)
		if err != nil {
			return err
		}
		if i := slices.Index(cfg.Environments, name); i >= 0 {
			cfg.Environments[i] = newName
		}
		for i := range cfg.Connections {
			if cfg.Connections[i].Env == name {
				cfg.Connections[i].Env = newName
			}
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
		return nil
	})
}
