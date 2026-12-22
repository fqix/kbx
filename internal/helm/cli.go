package helm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/fqix/theseus/internal/remote"
)

// Changes run the helm command on this computer.

const cliTimeout = 10 * time.Minute

// ReleaseName matches what Helm accepts as a release name (a DNS-1123 label,
// at most 53 characters); names read from the cluster are checked before they
// reach helm's command line, where one starting with "-" would be a flag.
var ReleaseName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,51}[a-z0-9])?$`)

// Run runs helm with a kubeconfig, or none if it is empty, and returns its
// output. home is where to look for helm besides PATH.
func Run(ctx context.Context, home, kubeconfig string, args ...string) (string, error) {
	return run(ctx, home, kubeconfig, "", nil, args...)
}

// run is Run in a folder (empty: the current one) and with more environment.
func run(ctx context.Context, home, kubeconfig, dir string, env []string, args ...string) (string, error) {
	bin, err := findTool(home, "helm")
	if err != nil {
		return "", err
	}
	if kubeconfig != "" {
		args = append(args, "--kubeconfig", kubeconfig)
	}
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	remote.HideWindow(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	out := strings.TrimSpace(stdout.String())
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = out
		}
		return out, fmt.Errorf("helm %s: %s", args[0], firstLines(msg, 20))
	}
	if e := strings.TrimSpace(stderr.String()); e != "" && out == "" {
		out = e // helm writes some results (warnings, notes) to stderr
	}
	return out, nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…")
	}
	return strings.Join(lines, "\n")
}

// ErrNoTool is returned when a command line tool is not installed.
var ErrNoTool = errors.New("not found")

// findTool finds a command line tool: on PATH, else where package managers
// put it (a GUI app started from the Finder gets a minimal PATH).
func findTool(home, name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), "/snap/bin", "/usr/bin"} {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w on PATH or in the usual folders; install it first", name, ErrNoTool)
}

// InstallRequest is a release to install.
type InstallRequest struct {
	Name, Namespace string
	Chart           string // repo/chart, an oci:// or https:// address, or with Repo a name
	Repo            string // https:// address of a repository
	Version         string // empty is the latest
	Values          string // YAML
	CreateNamespace bool
	DryRun          bool // render, and validate with the API server
}

// Install installs a release and returns it, with the hooks at the end of its
// manifest: they run as well. Secret values in the manifest are
// masked unless showSecrets is set. Helm takes a folder over a chart of a
// repository, so it runs in an empty one.
func Install(ctx context.Context, home, kubeconfig string, r InstallRequest, showSecrets bool) (Detail, error) {
	dir, err := os.MkdirTemp("", "theseus-helm-")
	if err != nil {
		return Detail{}, err
	}
	defer os.RemoveAll(dir)
	cwd := filepath.Join(dir, "empty")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		return Detail{}, err
	}
	args := []string{"install", r.Name, r.Chart, "--namespace", r.Namespace, "--output", "json"}
	var env []string
	if r.Repo != "" {
		args = append(args, "--repo", r.Repo)
		// or helm wants the user's own repositories to be up to date as well
		env = []string{"HELM_REPOSITORY_CONFIG=" + filepath.Join(dir, "repositories.yaml")}
	}
	if r.Version != "" {
		args = append(args, "--version", r.Version)
	}
	if r.CreateNamespace {
		args = append(args, "--create-namespace")
	}
	if r.DryRun {
		args = append(args, "--dry-run=server")
	}
	if strings.TrimSpace(r.Values) != "" {
		values := filepath.Join(dir, "values.yaml")
		if err := os.WriteFile(values, []byte(r.Values), 0o600); err != nil {
			return Detail{}, err
		}
		args = append(args, "--values", values)
	}
	out, err := run(ctx, home, kubeconfig, cwd, env, args...)
	if err != nil {
		return Detail{}, err
	}
	i := strings.IndexByte(out, '{') // some versions print warnings first
	if i < 0 {
		return Detail{}, fmt.Errorf("helm install gave no release: %.200s", out)
	}
	var rec helmRecord
	if err := json.Unmarshal([]byte(out[i:]), &rec); err != nil {
		return Detail{}, fmt.Errorf("read helm's output: %w", err)
	}
	d := Detail{Release: rec.summary(), Notes: rec.Info.Notes, Manifest: maskManifest(rec.Manifest, showSecrets), Resources: manifestResources(rec.Manifest, r.Namespace)}
	for _, h := range rec.Hooks {
		d.Hooks = append(d.Hooks, Hook{Name: h.Name, Kind: h.Kind, Events: h.Events})
		d.Manifest += "\n---\n# hook: " + strings.Join(h.Events, ", ") + "\n" + strings.TrimSpace(maskManifest(h.Manifest, showSecrets)) + "\n"
	}
	return d, nil
}
