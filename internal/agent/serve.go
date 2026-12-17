package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/fqix/kbx/internal/kstream"
	"github.com/fqix/kbx/internal/model"
	"golang.org/x/net/http2"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Serve reads the session config, prints the ready line, then serves h2c on in/out until in is closed.
func Serve(in io.Reader, out io.Writer, logw io.Writer) error {
	logger := log.New(logw, "kbx-agent: ", log.LstdFlags)
	br := bufio.NewReader(in)
	line, err := br.ReadBytes('\n')
	if err != nil {
		return fmt.Errorf("read session config: %w", err)
	}
	var cfg SessionConfig
	if err := json.Unmarshal(line, &cfg); err != nil {
		fmt.Fprintf(out, "%s invalid session config\n", ErrorPrefix)
		return fmt.Errorf("parse session config: %w", err)
	}
	if cfg.Protocol != ProtocolVersion {
		fmt.Fprintf(out, "%s protocol version mismatch: local %d, agent %d\n", ErrorPrefix, cfg.Protocol, ProtocolVersion)
		return fmt.Errorf("protocol version mismatch: %d", cfg.Protocol)
	}
	h := NewHandler(cfg, logger)
	if _, err := fmt.Fprintf(out, "%s %d\n", ReadyPrefix, ProtocolVersion); err != nil {
		return fmt.Errorf("write ready line: %w", err)
	}
	conn := NewStreamConn(br, out, nil)
	(&http2.Server{}).ServeConn(conn, &http2.ServeConnOpts{Handler: h})
	logger.Print("session ended")
	return nil
}

// route is how the agent serves one context.
type route struct {
	proxy    http.Handler
	rc       *rest.Config // nil if the context failed to initialize
	readOnly bool
	err      string
}

// NewHandler builds the routes from the session config. A context that fails to initialize only affects its own requests.
func NewHandler(cfg SessionConfig, logger *log.Logger) http.Handler {
	routes := make(map[string]*route, len(cfg.Contexts))
	for _, c := range cfg.Contexts {
		rt := &route{readOnly: c.ReadOnly}
		rc, h, err := newContextProxy(c, logger)
		if err != nil {
			logger.Printf("context %s failed to initialize: %v", c.ID, err)
			rt.err = err.Error()
			h = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeStatus(w, http.StatusBadGateway, "KbxContextError", rt.err)
			})
		}
		rt.proxy, rt.rc = h, rc
		routes[c.ID] = rt
	}
	// stream returns the context for an exec or port-forward request, or writes why there is none.
	stream := func(w http.ResponseWriter, r *http.Request) *route {
		rt, ok := routes[r.PathValue("id")]
		switch {
		case !ok:
			writeStatus(w, http.StatusNotFound, "KbxUnknownContext", "unknown connection: "+r.PathValue("id"))
		case rt.rc == nil:
			writeStatus(w, http.StatusBadGateway, "KbxContextError", rt.err)
		case rt.readOnly:
			writeStatus(w, http.StatusForbidden, "KbxReadOnly", "read-only connection: exec and port-forward are not allowed")
		default:
			return rt
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kbx/v1/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintln(w, "ok")
	})
	mux.HandleFunc(PathPrefix+"{id}/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		rt, ok := routes[r.PathValue("id")]
		if !ok {
			writeStatus(w, http.StatusNotFound, "KbxUnknownContext", "unknown connection: "+r.PathValue("id"))
			return
		}
		rt.proxy.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST "+ExecPath+"{id}", func(w http.ResponseWriter, r *http.Request) {
		if rt := stream(w, r); rt != nil {
			serveExec(w, r, func(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error {
				logger.Printf("context %s: exec in %s/%s", r.PathValue("id"), o.Namespace, o.Pod)
				return kstream.Exec(ctx, rt.rc, o, stdin, stdout, stderr, resize)
			})
		}
	})
	mux.HandleFunc("POST "+PortForwardPath+"{id}", func(w http.ResponseWriter, r *http.Request) {
		if rt := stream(w, r); rt != nil {
			servePortForward(w, r, func(ctx context.Context, ns, pod string, port int, conn io.ReadWriteCloser) error {
				return kstream.PortForward(ctx, rt.rc, ns, pod, port, conn)
			})
		}
	})
	return mux
}

// newContextProxy returns the context's REST config and the reverse proxy to its API server.
func newContextProxy(c ContextConfig, logger *log.Logger) (*rest.Config, http.Handler, error) {
	rc, err := restConfigFor(c)
	if err != nil {
		return nil, nil, err
	}
	transport, err := rest.TransportFor(rc)
	if err != nil {
		return nil, nil, fmt.Errorf("create transport: %w", err)
	}
	host := rc.Host
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	target, err := url.Parse(host)
	if err != nil {
		return nil, nil, fmt.Errorf("parse server address %q: %w", rc.Host, err)
	}
	prefix := PathPrefix + c.ID
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, prefix)
			if pr.In.URL.RawPath != "" {
				pr.Out.URL.RawPath = strings.TrimPrefix(pr.In.URL.RawPath, prefix)
			}
			pr.SetURL(target)
			// Credentials are added only by the agent's transport.
			pr.Out.Header.Del("Authorization")
		},
		Transport:     transport,
		FlushInterval: -1, // forward watches and log streams immediately
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			logger.Printf("context %s: proxying %s failed: %v", c.ID, r.URL.Path, err)
			writeStatus(w, http.StatusBadGateway, "KbxUpstreamError", err.Error())
		},
	}
	if !c.ReadOnly {
		return rc, rp, nil
	}
	return rc, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reason := ReadOnlyViolation(r, strings.TrimPrefix(r.URL.Path, prefix)); reason != "" {
			writeStatus(w, http.StatusForbidden, "KbxReadOnly", "read-only connection: "+reason)
			return
		}
		rp.ServeHTTP(w, r)
	}), nil
}

func restConfigFor(c ContextConfig) (*rest.Config, error) {
	switch c.Source {
	case model.CredRemoteKubeconfig:
		rules := clientcmd.NewDefaultClientConfigLoadingRules()
		if c.Kubeconfig != "" {
			rules.ExplicitPath = expandHome(c.Kubeconfig)
		}
		overrides := &clientcmd.ConfigOverrides{CurrentContext: c.Context}
		rc, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
		if err != nil {
			return nil, fmt.Errorf("load remote kubeconfig: %w", err)
		}
		return rc, nil
	case model.CredKbx:
		if c.Server == "" {
			return nil, errors.New("missing server address")
		}
		return &rest.Config{
			Host:        c.Server,
			BearerToken: c.Token,
			TLSClientConfig: rest.TLSClientConfig{
				CAData:     c.CAData,
				ServerName: c.TLSServerName,
				Insecure:   c.Insecure,
				CertData:   c.CertData,
				KeyData:    c.KeyData,
			},
		}, nil
	default:
		return nil, fmt.Errorf("unknown credential source %q", c.Source)
	}
}

// ListContexts lists the contexts in the remote kubeconfig, without credentials.
func ListContexts(kubeconfig string) ([]ContextInfo, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if kubeconfig != "" {
		rules.ExplicitPath = expandHome(kubeconfig)
	}
	raw, err := rules.Load()
	if err != nil {
		return nil, fmt.Errorf("load remote kubeconfig: %w", err)
	}
	infos := make([]ContextInfo, 0, len(raw.Contexts))
	for name, ctx := range raw.Contexts {
		info := ContextInfo{Name: name, Cluster: ctx.Cluster, Namespace: ctx.Namespace, Current: name == raw.CurrentContext}
		if cl, ok := raw.Clusters[ctx.Cluster]; ok {
			info.Server = cl.Server
		}
		infos = append(infos, info)
	}
	return infos, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func writeStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":       "Status",
		"apiVersion": "v1",
		"metadata":   map[string]any{},
		"status":     "Failure",
		"message":    msg,
		"reason":     reason,
		"code":       code,
	})
}
