package kmcp

import (
	"net/http"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	metricsv1beta1 "k8s.io/metrics/pkg/client/clientset/versioned/typed/metrics/v1beta1"

	"github.com/fqix/theseus/internal/cluster"
)

// client is what the tools use to reach the cluster: all of it goes through a
// guard, except for discovery, which uses what the connection already knows.
type client struct {
	kubernetes.Interface
	cl      *cluster.Clients
	rc      *rest.Config
	raw     clientcmd.ClientConfig
	dynamic dynamic.Interface
	metrics *metricsv1beta1.MetricsV1beta1Client
	ns      string
}

var _ api.KubernetesClient = (*client)(nil)

func newClient(c Cluster, g *guard) (*client, error) {
	raw := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(&clientcmd.ClientConfigLoadingRules{ExplicitPath: c.Kubeconfig}, nil)
	rc, err := raw.ClientConfig()
	if err != nil {
		return nil, err
	}
	rc.QPS, rc.Burst = 50, 100
	rc.Wrap(func(next http.RoundTripper) http.RoundTripper {
		if g.next == nil { // KubeVirt's tools make more clients of the same config
			g.next = next
		}
		return g
	})
	out := &client{cl: c.Clients, rc: rc, raw: raw, ns: c.Connection.DefaultNamespace}
	if out.ns == "" {
		out.ns = "default"
	}
	hc, err := rest.HTTPClientFor(rc)
	if err != nil {
		return nil, err
	}
	// guard reads the answers. rc itself accepts anything: KubeVirt's tools use
	// it for subresources that answer with nothing or with a picture.
	asJSON := rest.CopyConfig(rc)
	asJSON.ContentType, asJSON.AcceptContentTypes = "application/json", "application/json"
	if out.Interface, err = kubernetes.NewForConfigAndClient(asJSON, hc); err != nil {
		return nil, err
	}
	if out.dynamic, err = dynamic.NewForConfigAndClient(rc, hc); err != nil {
		return nil, err
	}
	out.metrics, err = metricsv1beta1.NewForConfigAndClient(asJSON, hc)
	return out, err
}

func (c *client) NamespaceOrDefault(ns string) string {
	if ns != "" {
		return ns
	}
	return c.ns
}

func (c *client) RESTConfig() *rest.Config                                   { return c.rc }
func (c *client) RESTMapper() meta.ResettableRESTMapper                      { return c.cl.Mapper }
func (c *client) DiscoveryClient() discovery.CachedDiscoveryInterface        { return c.cl.Discovery }
func (c *client) RawDiscoveryClient() discovery.DiscoveryInterface           { return c.cl.Discovery }
func (c *client) DynamicClient() dynamic.Interface                           { return c.dynamic }
func (c *client) MetricsV1beta1Client() *metricsv1beta1.MetricsV1beta1Client { return c.metrics }

func (c *client) ToRESTConfig() (*rest.Config, error)    { return c.rc, nil }
func (c *client) ToRESTMapper() (meta.RESTMapper, error) { return c.cl.Mapper, nil }
func (c *client) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	return c.cl.Discovery, nil
}
func (c *client) ToRawKubeConfigLoader() clientcmd.ClientConfig { return c.raw }

// serves reports whether the cluster has a resource.
func (c *client) serves(gvr schema.GroupVersionResource) bool {
	_, err := kindFor(c.cl.Mapper, gvr)
	return err == nil
}
