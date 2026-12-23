package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/fqix/theseus/internal/helm"
	"github.com/fqix/theseus/internal/localproxy"
	"github.com/fqix/theseus/internal/model"
)

// Helm changes (uninstall, rollback, upgrade, install) run the helm command
// on this computer against the connection's local proxy (see internal/localproxy),
// so no credentials are written anywhere.
// Charts and repositories are helm's own (helm repo add ...).

// runHelm runs helm; with a connection it gets a kubeconfig for it.
func (s *BrowseService) runHelm(ctx context.Context, connID string, args ...string) (string, error) {
	kubeconfig := ""
	if connID != "" {
		var err error
		if kubeconfig, err = s.toolKubeconfig(ctx, connID); err != nil {
			return "", err
		}
	}
	return helm.Run(ctx, s.core.opts.Home, kubeconfig, args...)
}

// toolKubeconfig returns a kubeconfig for local tools that points at the
// connection's local proxy.
func (s *BrowseService) toolKubeconfig(ctx context.Context, connID string) (string, error) {
	lc := s.live(connID)
	if _, err := s.clients(ctx, connID); err != nil { // fail here rather than on the tool's first request
		return "", err
	}
	s.mu.Lock() // so that Disconnect stops the proxy, or comes first
	defer s.mu.Unlock()
	if lc.ctx.Err() != nil {
		return "", errDisconnected
	}
	return s.proxy.Kubeconfig(connID)
}

// connection returns the settings of a connection, for the local proxy.
func (s *BrowseService) connection(connID string) (*model.Connection, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	c, ok := cfg.Connection(connID)
	if !ok {
		return nil, localproxy.ErrNoConnection
	}
	return c, nil
}

// helmWrite refuses Helm changes on read-only connections and odd release names.
func (s *BrowseService) helmWrite(connID, name string) error {
	if !helm.ReleaseName.MatchString(name) {
		return fmt.Errorf("invalid release name %q", name)
	}
	_, err := s.writeOptions(connID, false, false)
	return err
}

// HelmUninstall uninstalls a release.
func (s *BrowseService) HelmUninstall(ctx context.Context, connID, namespace, name string, keepHistory bool) (string, error) {
	if err := s.helmWrite(connID, name); err != nil {
		return "", err
	}
	args := []string{"uninstall", name, "--namespace", namespace}
	if keepHistory {
		args = append(args, "--keep-history")
	}
	return s.runHelm(ctx, connID, args...)
}

// HelmRollback rolls a release back to a revision.
func (s *BrowseService) HelmRollback(ctx context.Context, connID, namespace, name string, revision int) (string, error) {
	if err := s.helmWrite(connID, name); err != nil {
		return "", err
	}
	if revision <= 0 {
		return "", fmt.Errorf("invalid revision %d", revision)
	}
	return s.runHelm(ctx, connID, "rollback", name, strconv.Itoa(revision), "--namespace", namespace)
}

// HelmUpgradeRequest upgrades a release, or installs one (Install).
type HelmUpgradeRequest struct {
	ConnID          string `json:"conn_id"`
	Namespace       string `json:"namespace"`
	Name            string `json:"name"`
	Chart           string `json:"chart"`   // repo/chart, an oci:// reference or a URL
	Version         string `json:"version"` // empty is the latest
	Values          string `json:"values"`  // YAML; replaces the release's values
	Install         bool   `json:"install"`
	CreateNamespace bool   `json:"create_namespace"`
	DryRun          bool   `json:"dry_run"` // render and validate with the API server, change nothing
}

// HelmUpgrade upgrades (or installs) a release with a chart and values, and
// returns helm's output: with DryRun, the rendered manifest.
func (s *BrowseService) HelmUpgrade(ctx context.Context, r HelmUpgradeRequest) (string, error) {
	if r.Namespace == "" || r.Chart == "" {
		return "", fmt.Errorf("a release needs a name, a namespace and a chart")
	}
	if strings.HasPrefix(r.Chart, "-") || strings.HasPrefix(r.Version, "-") {
		return "", fmt.Errorf("invalid chart %q or version %q", r.Chart, r.Version)
	}
	if err := s.helmWrite(r.ConnID, r.Name); err != nil {
		return "", err
	}
	args := []string{"upgrade", r.Name, r.Chart, "--namespace", r.Namespace}
	if r.Install {
		args = []string{"install", r.Name, r.Chart, "--namespace", r.Namespace}
		if r.CreateNamespace {
			args = append(args, "--create-namespace")
		}
	}
	if r.Version != "" {
		args = append(args, "--version", r.Version)
	}
	if strings.TrimSpace(r.Values) != "" {
		dir, err := os.MkdirTemp("", "theseus-values-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		f := filepath.Join(dir, "values.yaml")
		if err := os.WriteFile(f, []byte(r.Values), 0o600); err != nil {
			return "", err
		}
		args = append(args, "--values", f)
	}
	if r.DryRun {
		args = append(args, "--dry-run=server")
	}
	return s.runHelm(ctx, r.ConnID, args...)
}

// HelmChart is a chart version in a repository.
type HelmChart struct {
	Name        string `json:"name"` // repo/chart
	Version     string `json:"version"`
	AppVersion  string `json:"app_version"`
	Description string `json:"description"`
}

// HelmSearch searches the added repositories (helm search repo); with
// versions, every version of the charts matching query is listed.
func (s *BrowseService) HelmSearch(ctx context.Context, query string, versions bool) ([]HelmChart, error) {
	args := []string{"search", "repo", query, "--output", "json"}
	if versions {
		args = append(args, "--versions")
	}
	out, err := s.runHelm(ctx, "", args...)
	if err != nil {
		if strings.Contains(err.Error(), "no repositories configured") {
			return []HelmChart{}, nil
		}
		return nil, err
	}
	var charts []HelmChart
	if err := json.Unmarshal([]byte(out), &charts); err != nil {
		return nil, fmt.Errorf("read helm search output: %w", err)
	}
	return charts, nil
}

// HelmShowValues returns a chart's default values.
func (s *BrowseService) HelmShowValues(ctx context.Context, chart, version string) (string, error) {
	args := []string{"show", "values", chart}
	if version != "" {
		args = append(args, "--version", version)
	}
	return s.runHelm(ctx, "", args...)
}

// HelmRepo is a chart repository.
type HelmRepo struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// HelmRepos lists the added chart repositories.
func (s *BrowseService) HelmRepos(ctx context.Context) ([]HelmRepo, error) {
	out, err := s.runHelm(ctx, "", "repo", "list", "--output", "json")
	if err != nil {
		if strings.Contains(err.Error(), "no repositories") {
			return []HelmRepo{}, nil
		}
		return nil, err
	}
	var repos []HelmRepo
	if err := json.Unmarshal([]byte(out), &repos); err != nil {
		return nil, fmt.Errorf("read helm repo list output: %w", err)
	}
	return repos, nil
}

// HelmRepoAdd adds a chart repository.
func (s *BrowseService) HelmRepoAdd(ctx context.Context, name, url string) (string, error) {
	return s.runHelm(ctx, "", "repo", "add", name, url)
}

// HelmRepoRemove removes a chart repository.
func (s *BrowseService) HelmRepoRemove(ctx context.Context, name string) (string, error) {
	return s.runHelm(ctx, "", "repo", "remove", name)
}

// HelmRepoUpdate refreshes the charts of all repositories.
func (s *BrowseService) HelmRepoUpdate(ctx context.Context) (string, error) {
	return s.runHelm(ctx, "", "repo", "update")
}
