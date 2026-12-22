package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/helm"
	"github.com/fqix/theseus/internal/localproxy"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// Changes of Helm releases. They run the helm command on this computer, which
// reaches the cluster through a local proxy and never sees the credentials.

// beginHelm begins a Helm change. A chart can create objects of any kind
// anywhere, so a connection with limits is refused.
func (s *Server) beginHelm(ctx context.Context, tool, conn, name, namespace string) (*call, string, string, context.CancelFunc, error) {
	if !helm.ReleaseName.MatchString(name) {
		return nil, "", "", nil, fmt.Errorf("invalid release name %q", name)
	}
	c, cancel, err := s.begin(ctx, tool, conn, 0)
	if err != nil {
		return nil, "", "", nil, err
	}
	secrets := resolved{Namespaced: true}
	secrets.GVR.Resource = "secrets"
	ns := c.namespace(secrets, namespace, false)
	kubeconfig, err := func() (string, error) {
		if err := c.pol.CheckWrite(c.conn, policy.Resource{Resource: "secrets", Namespaced: true}, ns); err != nil { // Helm's records
			return "", err
		}
		if c.pol.Limited(c.conn) {
			return "", &policy.Error{Code: policy.CodeDenied, Msg: fmt.Sprintf("connection %s is limited to namespaces or may not access some resources, and a chart can contain anything; use theseus_apply", c.conn.Name)}
		}
		return s.proxy.Kubeconfig(c.conn.ID)
	}()
	if err != nil {
		cancel()
		return nil, "", "", nil, err
	}
	return c, ns, kubeconfig, cancel, nil
}

// connection returns the settings of a connection, for the local proxy.
func (s *Server) connection(id string) (*model.Connection, error) {
	cfg, err := s.opts.Config.LoadConfig()
	if err != nil {
		return nil, err
	}
	c, ok := cfg.Connection(id)
	if !ok {
		return nil, localproxy.ErrNoConnection
	}
	return c, nil
}

// clients returns the clients of a connection, for the local proxy.
func (s *Server) clients(ctx context.Context, id string) (*cluster.Clients, error) {
	s.mu.Lock()
	cl, err := s.factory.Get(id)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, sessionSetupTimeout)
	defer cancel()
	return cl, cl.Warm(wctx)
}

// ---- theseus_helm_install

type helmInstallInput struct {
	Connection      string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Name            string `json:"name" jsonschema:"release name"`
	Chart           string `json:"chart" jsonschema:"repo/chart of a repository helm knows on the user's computer, an oci:// or https:// address, or with repo the chart's name"`
	Repo            string `json:"repo,omitempty" jsonschema:"https:// address of the chart repository"`
	Version         string `json:"version,omitempty" jsonschema:"chart version; default the latest"`
	Values          string `json:"values,omitempty" jsonschema:"values as YAML, over the chart's own"`
	Namespace       string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	CreateNamespace bool   `json:"create_namespace,omitempty" jsonschema:"create the namespace if it does not exist"`
	DryRun          bool   `json:"dry_run,omitempty" jsonschema:"render the chart and validate it with the API server without storing anything"`
}

func (s *Server) helmInstall(ctx context.Context, _ *mcp.CallToolRequest, in helmInstallInput) (*mcp.CallToolResult, any, error) {
	if err := checkChart(in.Chart, in.Repo, in.Version); err != nil {
		return fail(err)
	}
	c, ns, kubeconfig, cancel, err := s.beginHelm(ctx, "theseus_helm_install", in.Connection, in.Name, in.Namespace)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	if d, err := helm.Get(c.ctx, c.cl.Kube, ns, in.Name, 0, false); err == nil { // helm's dry run does not notice
		return fail(fmt.Errorf("release %s already exists in %s, status %s", in.Name, ns, d.Status))
	}
	show := c.pol.ShowSecretValues(c.conn)
	// not c.ctx: fetching a chart and its hooks take longer than a request
	d, err := helm.Install(ctx, s.opts.Home, kubeconfig, helm.InstallRequest{
		Name: in.Name, Namespace: ns, Chart: in.Chart, Repo: in.Repo, Version: in.Version, Values: in.Values, CreateNamespace: in.CreateNamespace, DryRun: in.DryRun,
	}, show)
	if err != nil {
		return fail(err)
	}
	var b strings.Builder
	// the chart's own name says nothing about where it comes from
	from := in.Chart
	if in.Repo != "" {
		from += " of " + in.Repo
	}
	did := "installed, status " + d.Status
	if in.DryRun {
		did = "would be installed (dry run, nothing stored)"
		if in.CreateNamespace {
			did += ", creating the namespace if it is missing"
		}
	}
	fmt.Fprintf(&b, "Release %s in %s from %s: chart %s %s %s\n", d.Name, ns, from, d.Chart, d.ChartVersion, did)
	b.WriteString(renderResources(d.Resources, d.Hooks))
	switch {
	case in.DryRun:
		b.WriteString("\nManifest:\n" + strings.TrimSpace(d.Manifest) + "\n")
	case show && d.Notes != "":
		b.WriteString("\nNotes:\n" + strings.TrimSpace(d.Notes) + "\n")
	default:
		b.WriteString("Check it with theseus_health in this namespace. The chart's notes may hold secrets and are not shown.\n")
	}
	return text(sanitize.Truncate(b.String(), "the rest of the manifest is left out"))
}

// checkChart refuses what helm would read as a flag or from this computer's disk.
func checkChart(chart, repo, version string) error {
	switch {
	case chart == "":
		return errors.New("chart is required")
	case strings.HasPrefix(chart, "-") || strings.HasPrefix(version, "-") || strings.ContainsAny(chart+repo+version, " \t\r\n"):
		return fmt.Errorf("invalid chart %q or version %q", chart, version)
	case repo != "" && !strings.HasPrefix(repo, "https://"):
		return errors.New("repo must be an https:// address")
	case strings.HasPrefix(chart, "oci://") || strings.HasPrefix(chart, "https://"):
		return nil
	case strings.ContainsAny(chart, `\:~`) || strings.HasPrefix(chart, "/") || strings.HasPrefix(chart, "."):
		return errors.New("charts on disk are not supported: use repo/chart, an oci:// or https:// address, or repo")
	case repo == "" && !strings.Contains(chart, "/"):
		return fmt.Errorf("%q names no repository: use repo/chart, or set repo", chart)
	}
	return nil
}

func renderResources(rs []helm.Resource, hooks []helm.Hook) string {
	var rows [][]string
	for _, r := range rs {
		rows = append(rows, []string{r.Kind, r.Name, r.Namespace})
	}
	for _, h := range hooks {
		rows = append(rows, []string{h.Kind + " (hook: " + strings.Join(h.Events, ", ") + ")", h.Name, ""})
	}
	if len(rows) == 0 {
		return "It has no objects.\n"
	}
	return fmt.Sprintf("%d objects:\n", len(rows)) + renderTable([]string{"KIND", "NAME", "NAMESPACE"}, rows)
}

// ---- theseus_helm_uninstall

type helmUninstallInput struct {
	Connection  string `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Name        string `json:"name" jsonschema:"release name"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	KeepHistory bool   `json:"keep_history,omitempty" jsonschema:"keep Helm's records, so that the release can be rolled back"`
	DryRun      bool   `json:"dry_run,omitempty" jsonschema:"show what would be deleted without doing it"`
}

func (s *Server) helmUninstall(ctx context.Context, _ *mcp.CallToolRequest, in helmUninstallInput) (*mcp.CallToolResult, any, error) {
	c, ns, kubeconfig, cancel, err := s.beginHelm(ctx, "theseus_helm_uninstall", in.Connection, in.Name, in.Namespace)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	d, err := helm.Get(c.ctx, c.cl.Kube, ns, in.Name, 0, false)
	if err != nil {
		return fail(err)
	}
	what := fmt.Sprintf("Release %s in %s: chart %s %s, revision %d", in.Name, ns, d.Chart, d.ChartVersion, d.Revision)
	if in.DryRun {
		return text(sanitize.Truncate(what+" would be uninstalled (dry run, nothing deleted), which deletes its "+renderResources(d.Resources, nil), "the list is cut off"))
	}
	args := []string{"uninstall", in.Name, "--namespace", ns}
	if in.KeepHistory {
		args = append(args, "--keep-history")
	}
	out, err := helm.Run(ctx, s.opts.Home, kubeconfig, args...)
	if err != nil {
		return fail(err)
	}
	return text(what + " was uninstalled\n" + out + "\n")
}
