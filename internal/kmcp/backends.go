package kmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	logsdiscovery "github.com/containers/kubernetes-mcp-server/pkg/obs/logs/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/toolcfg"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/logs"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/traces"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// Loki, Tempo and Kiali are services in the cluster with an API of their own.
// The tools reach them through the service proxy of the API server, by way of
// the local proxy. These requests do not pass through guard: what they ask for
// is up to the backend, so connections with limits are refused beforehand.
// They use a token that only reaches services (localproxy.Manager.ServiceToken).
// The API server drops the credentials, so a backend that wants a login of its
// own cannot be used.

// operated are the resources of the operators that run a platform.
var operated = map[string]schema.GroupVersionResource{
	"loki":  {Group: "loki.grafana.com", Version: "v1", Resource: "lokistacks"},
	"tempo": {Group: "tempo.grafana.com", Version: "v1alpha1", Resource: "tempostacks"},
}

// backend says how to recognize a platform's service that answers queries.
type backend struct {
	label []string // values of app.kubernetes.io/name, or of app in older charts
	// values of app.kubernetes.io/component, best first; the other components
	// do not answer queries
	components []string
	ports      []int32  // best first
	portNames  []string // if none of ports is there
}

var backends = map[string]backend{
	"loki": {
		label:      []string{"loki", "loki-distributed"},
		components: []string{"query-frontend", "read", "single-binary", "", "gateway"},
		ports:      []int32{3100}, portNames: []string{"http-metrics", "http"},
	},
	"tempo": {
		label:      []string{"tempo", "tempo-distributed"},
		components: []string{"query-frontend", "", "gateway"},
		ports:      []int32{3200, 3100}, portNames: []string{"tempo-prom-metrics", "http-metrics", "http"},
	},
	"kiali": {
		label:      []string{"kiali"},
		components: []string{""},
		ports:      []int32{20001}, portNames: []string{"http", "tcp"},
	},
}

// service is a service that answers a platform's queries.
type service struct {
	Namespace, Name string
	Port            int32
}

// findServices looks for the services of a platform by the labels its charts
// set, one per namespace.
func findServices(ctx context.Context, kc kubernetes.Interface, platform string) ([]service, error) {
	b := backends[platform]
	type candidate struct {
		service
		rank int
	}
	var found []candidate
	for _, key := range []string{"app.kubernetes.io/name", "app"} {
		list, err := kc.CoreV1().Services("").List(ctx, metav1.ListOptions{LabelSelector: key + " in (" + strings.Join(b.label, ",") + ")"})
		if err != nil {
			return nil, fmt.Errorf("look for %s: %w", platform, err)
		}
		for i := range list.Items {
			svc := &list.Items[i]
			rank := slices.Index(b.components, svc.Labels["app.kubernetes.io/component"])
			port := b.port(svc)
			if rank < 0 || port == 0 {
				continue
			}
			if svc.Spec.ClusterIP == corev1.ClusterIPNone {
				rank += len(b.components) // the same pods have another service as a rule
			}
			found = append(found, candidate{service{svc.Namespace, svc.Name, port}, rank})
		}
		if len(found) > 0 {
			break
		}
	}
	slices.SortStableFunc(found, func(a, b candidate) int {
		if a.Namespace != b.Namespace {
			return strings.Compare(a.Namespace, b.Namespace)
		}
		return a.rank - b.rank
	})
	var out []service
	for _, c := range found {
		if len(out) == 0 || out[len(out)-1].Namespace != c.Namespace {
			out = append(out, c.service)
		}
	}
	return out, nil
}

func (b backend) port(svc *corev1.Service) int32 {
	for _, want := range b.ports {
		for _, p := range svc.Spec.Ports {
			if p.Port == want {
				return p.Port
			}
		}
	}
	for _, want := range b.portNames {
		for _, p := range svc.Spec.Ports {
			if p.Name == want {
				return p.Port
			}
		}
	}
	return 0
}

func listServices(platform string, services []service) string {
	if len(services) == 0 {
		return fmt.Sprintf("No %s service was found by its labels (app.kubernetes.io/name=%s).", platform, platform)
	}
	var b strings.Builder
	args := instanceArgs[platform]
	fmt.Fprintf(&b, "Services found in the cluster:\n")
	for _, s := range services {
		fmt.Fprintf(&b, "- %s: %s, %s: %s\n", args[0], s.Namespace, args[1], s.Name)
	}
	return b.String()
}

// proxied is the address of a service behind the API server.
func proxied(host, scheme, namespace, name string, port int32) string {
	if scheme != "" {
		name = scheme + ":" + name
	}
	return fmt.Sprintf("%s/api/v1/namespaces/%s/services/%s:%d/proxy", strings.TrimSuffix(host, "/"), namespace, name, port)
}

// withBackend tells a Loki or Tempo tool which address to use: the one of the
// service found in the cluster, or of the operator's instance args name.
func (t *Tool) withBackend(ctx context.Context, cl *client, args map[string]any, services []service) (context.Context, error) {
	names := instanceArgs[t.Platform]
	ns, _ := args[names[0]].(string)
	name, _ := args[names[1]].(string)
	url := ""
	switch i := slices.IndexFunc(services, func(s service) bool { return s.Namespace == ns && s.Name == name }); {
	case i >= 0:
		url = proxied(cl.rc.Host, "", ns, name, services[i].Port)
	case strings.HasSuffix(t.original, "_list_instances") || ns != "" && name != "" && cl.serves(operated[t.Platform]):
		// left to the tool
	case ns != "" || name != "":
		return nil, fmt.Errorf("there is no %s %s/%s. %s", t.Platform, ns, name, listServices(t.Platform, services))
	case len(services) == 1:
		url = proxied(cl.rc.Host, "", services[0].Namespace, services[0].Name, services[0].Port)
	case len(services) > 1:
		return nil, fmt.Errorf("the cluster has several %s; say which. %s", t.Platform, listServices(t.Platform, services))
	default:
		return nil, fmt.Errorf("%s If the operator runs one, name it with %s and %s; %s%s_list_instances lists them", listServices(t.Platform, services), names[0], names[1], prefix, t.Platform)
	}
	r := resolver{cl.rc.Host}
	if t.Platform == "loki" {
		return toolcfg.With(ctx, logs.ToolsetName, &logs.Config{AuthMode: auth.AuthModeKubeConfig, LokiURL: url, Resolver: r}), nil
	}
	return toolcfg.With(ctx, traces.ToolsetName, &traces.Config{AuthMode: auth.AuthModeKubeConfig, TempoURL: url, Resolver: r}), nil
}

// resolver gives the tools the addresses of the operators' instances.
type resolver struct{ host string }

func (r resolver) ResolveGatewayURL(_ context.Context, _ dynamic.Interface, namespace, stack, tenantsMode string) (string, error) {
	u, err := url.Parse(logsdiscovery.ServiceDNSGatewayURL(namespace, stack, tenantsMode))
	if err != nil {
		return "", err
	}
	name, _, _ := strings.Cut(u.Hostname(), ".")
	scheme := ""
	if u.Scheme == "https" {
		scheme = "https"
	}
	return proxied(r.host, scheme, namespace, name, 8080) + u.Path, nil
}

func (r resolver) ResolveEndpoint(_ context.Context, _ dynamic.Interface, namespace, name string) (string, error) {
	if strings.HasSuffix(name, "-gateway") {
		return proxied(r.host, "https", namespace, name, 8080), nil
	}
	return proxied(r.host, "", namespace, name, 3200), nil
}

// kialiNamespace is Theseus's own argument of the Kiali tools.
const kialiNamespace = "kialiNamespace"

// findKiali finds the Kiali to use, and takes the argument that names it out of args.
func findKiali(ctx context.Context, kc kubernetes.Interface, args map[string]any) (service, error) {
	services, err := findServices(ctx, kc, "kiali")
	if err != nil {
		return service{}, err
	}
	ns, _ := args[kialiNamespace].(string)
	delete(args, kialiNamespace)
	var in []string
	for _, s := range services {
		if s.Namespace == ns || ns == "" && len(services) == 1 {
			return s, nil
		}
		in = append(in, s.Namespace)
	}
	switch {
	case len(services) == 0:
		return service{}, errors.New(listServices("kiali", nil))
	case ns != "":
		return service{}, fmt.Errorf("there is no Kiali in %s; it runs in: %s", ns, strings.Join(in, ", "))
	}
	return service{}, fmt.Errorf("the cluster has several Kiali; say which with %s: %s", kialiNamespace, strings.Join(in, ", "))
}

// kialiChange says what Kiali is asked to change.
func kialiChange(s service, args map[string]any) *Result {
	take := func(key string) string {
		v, ok := args[key].(string)
		if ok {
			delete(args, key)
		}
		return v
	}
	what := fmt.Sprintf("%s %s/%s in %s (%s/%s)", take("action"), take("kind"), take("object"), take("namespace"), take("group"), take("version"))
	if c := take("meshCluster"); c != "" {
		what += " on mesh cluster " + c
	}
	what += fmt.Sprintf(", done by Kiali in %s", s.Namespace)
	return &Result{Blind: what, Body: take("data"), Args: args}
}

// kialiConfig points the tools to a Kiali, after finding out where below its address it answers.
func kialiConfig(ctx context.Context, c Cluster, rc *rest.Config, s service) (*config.Config, error) {
	var err error
	root := ""
	for _, r := range []string{"/kiali", ""} { // the default, and OpenShift's
		if _, err = c.Clients.Kube.CoreV1().Services(s.Namespace).ProxyGet("", s.Name, fmt.Sprint(s.Port), r+"/api/status", nil).DoRaw(ctx); err == nil {
			root = r
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("Kiali at %s/%s does not answer: %w", s.Namespace, s.Name, err)
	}
	// Kiali's tools take the certificate of the local proxy only as a file
	ca := filepath.Join(filepath.Dir(c.Kubeconfig), "kiali-ca-"+filepath.Base(c.Kubeconfig)+".pem")
	if err := writeCA(ca, rc.CAData); err != nil {
		return nil, err
	}
	toml := "[toolset_configs.kiali]\nurl = " + quote(proxied(rc.Host, "", s.Namespace, s.Name, s.Port)+root) + "\ncertificate_authority = " + quote(ca) + "\n"
	return config.ReadToml(ctx, []byte(toml))
}

var caFiles sync.Mutex

// writeCA writes the file unless it is there: another call may be reading it.
func writeCA(path string, pem []byte) error {
	caFiles.Lock()
	defer caFiles.Unlock()
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, pem) {
		return nil
	}
	return os.WriteFile(path, pem, 0o600)
}

// quote writes a TOML string: JSON's escapes are TOML's too.
func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
