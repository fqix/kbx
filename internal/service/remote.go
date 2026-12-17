package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fqix/kbx/internal/agent"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
)

// RemoteService helps fill in remote connections: ssh hosts, Teleport nodes
// and the contexts of a remote kubeconfig.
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

// TshNode is a node listed by `tsh ls`.
type TshNode struct {
	Name     string `json:"name"`
	Hostname string `json:"hostname"`
}

// TshNodes lists the SSH nodes of the current tsh login (optionally another
// proxy / leaf cluster). It needs a valid tsh login.
func (s *RemoteService) TshNodes(proxy, cluster string) ([]TshNode, error) {
	args := []string{"ls", "--format=json"}
	if proxy != "" {
		args = append(args, "--proxy", proxy)
	}
	if cluster != "" {
		args = append(args, "--cluster", cluster)
	}
	out, err := s.core.run("tsh", args...)
	if err != nil {
		return nil, fmt.Errorf("tsh ls failed (is tsh logged in?): %w", err)
	}
	return parseTshNodes(out)
}

// parseTshNodes reads the JSON of `tsh ls --format=json`: a list of node
// resources (types.ServerV2) with metadata.name and spec.hostname, as defined in
// Teleport's api/types/types.pb.go (checked against branch/v16).
func parseTshNodes(data []byte) ([]TshNode, error) {
	var raw []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Spec struct {
			Hostname string `json:"hostname"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse tsh ls output: %w", err)
	}
	nodes := make([]TshNode, 0, len(raw))
	for _, r := range raw {
		nodes = append(nodes, TshNode{Name: r.Metadata.Name, Hostname: r.Spec.Hostname})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Hostname < nodes[j].Hostname })
	return nodes, nil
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
