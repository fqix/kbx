package service

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// SSHHosts lists the concrete Host aliases in ~/.ssh/config and the files it
// includes; wildcard patterns are skipped.
func (s *ConnectionService) SSHHosts() ([]string, error) {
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
