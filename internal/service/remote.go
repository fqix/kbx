package service

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fqix/kbx/internal/agent"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
)

// RemoteService helps fill in remote connections: ssh hosts and
// the contexts of a remote kubeconfig.
type RemoteService struct{ core *Core }

// NewRemoteService creates a RemoteService.
func NewRemoteService(c *Core) *RemoteService { return &RemoteService{core: c} }

// SSHHosts lists the concrete Host aliases in ~/.ssh/config and the files it
// includes; wildcard patterns are skipped.
func (s *RemoteService) SSHHosts() ([]string, error) {
	sshDir := filepath.Join(s.core.opts.Home, ".ssh")
	seen := map[string]bool{}
	if err := collectHosts(filepath.Join(sshDir, "config"), sshDir, seen, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	hosts := make([]string, 0, len(seen))
	for h := range seen {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	return hosts, nil
}

func collectHosts(path, sshDir string, seen map[string]bool, depth int) error {
	if depth > 8 {
		return nil // guard against Include loops
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(strings.ReplaceAll(sc.Text(), "=", " "))
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		switch strings.ToLower(fields[0]) {
		case "host":
			for _, h := range fields[1:] {
				if strings.HasPrefix(h, "#") {
					break
				}
				if !strings.ContainsAny(h, "*?!") {
					seen[h] = true
				}
			}
		case "include":
			for _, pat := range fields[1:] {
				if strings.HasPrefix(pat, "~/") {
					pat = filepath.Join(filepath.Dir(sshDir), pat[2:])
				} else if !filepath.IsAbs(pat) {
					pat = filepath.Join(sshDir, pat)
				}
				matches, _ := filepath.Glob(pat)
				for _, m := range matches {
					_ = collectHosts(m, sshDir, seen, depth+1) // unreadable includes are skipped, as ssh does
				}
			}
		}
	}
	return sc.Err()
}

// RemoteContexts starts the agent on the remote host of a (possibly unsaved)
// connection and lists the contexts of its kubeconfig. Progress is emitted
// with the given op ID; ssh prompts go to the askpass dialog.
func (s *RemoteService) RemoteContexts(ctx context.Context, op string, conn model.Connection, kubeconfig string) ([]agent.ContextInfo, error) {
	if s.core.opts.Dist == nil {
		return nil, errors.New("no kbx-agent packages found; remote modes are unavailable")
	}
	l, err := remote.NewLauncher(&conn, true, s.core.opts.LauncherEnv)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return remote.ListContexts(ctx, l, s.core.opts.Dist, kubeconfig, s.core.progress(op))
}

func (c *Core) run(name string, args ...string) ([]byte, error) {
	if c.opts.RunCommand == nil {
		return nil, errors.New("running commands is not available")
	}
	return c.opts.RunCommand(name, args...)
}
