//go:build integration

package integration

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/service"
	"github.com/fqix/kbx/internal/store"
)

const streamNS = "kbx-it-stream"

// Images already on the kind node: a shell with builtins only (no sleep, so
// the container waits on its open stdin) and an HTTP echo server.
const (
	shellImage = "docker.io/kindest/local-path-helper:v20260131-7181c60a"
	echoImage  = "registry.k8s.io/gateway-api/conformance/echo-basic:v0.1.0"
)

// termSink collects terminal events per stream.
type termSink struct {
	mu  sync.Mutex
	out map[string]*strings.Builder
	end map[string]service.TermEvent
}

func (s *termSink) emit(name string, data any) {
	e, ok := data.(service.TermEvent)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out[e.Stream] == nil {
		s.out[e.Stream] = &strings.Builder{}
	}
	if e.Data != "" {
		b, _ := base64.StdEncoding.DecodeString(e.Data)
		s.out[e.Stream].Write(b)
	}
	if e.Done {
		s.end[e.Stream] = e
	}
}

// waitEnd waits for a terminal to end and returns its output and end event.
func (s *termSink) waitEnd(t *testing.T, stream string) (string, service.TermEvent) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		e, ok := s.end[stream]
		out := ""
		if s.out[stream] != nil {
			out = s.out[stream].String()
		}
		s.mu.Unlock()
		if ok {
			return out, e
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("terminal %s did not end", stream)
	return "", service.TermEvent{}
}

// TestStreams covers exec, port-forward, live usage and Helm releases over a
// direct, an ssh-remote and an ssh-tunnel connection, and through a SOCKS5 proxy.
func TestStreams(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	sink := &termSink{out: map[string]*strings.Builder{}, end: map[string]service.TermEvent{}}
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Dist: dist, Home: t.TempDir(), Emit: sink.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "KBX_IT_HOST_KUBECONFIG"), []string{env(t, "KBX_IT_HOST_CONTEXT")}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: model.Connection{
		Name: "ssh", Mode: model.ModeSSHRemote, SSH: sshTarget(t),
		Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	socks := tunnelConnection(t)
	socks.Connection.Name, socks.Connection.Mode, socks.Connection.SSH = "socks5", model.ModeDirect, nil
	socks.Connection.Cluster.ProxyURL = "socks5://" + socksProxy(t)
	if _, err := conns.Save(socks); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	setupStreamNS(ctx, t)
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), streamNS, metav1.DeleteOptions{}) })

	for _, conn := range list {
		t.Run(conn.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()

			// a command with input and an exit code
			stream := "exec-" + conn.ID
			req := service.ExecRequest{ConnID: conn.ID, Namespace: streamNS, Pod: "probe", Container: "shell", Cols: 100, Rows: 30,
				Command: []string{"sh", "-c", "read line; echo got-$line; exit 3"}}
			if err := b.StartExec(ctx, stream, req); err != nil {
				t.Fatal(err)
			}
			if err := b.ExecInput(stream, "hello\r"); err != nil {
				t.Fatal(err)
			}
			out, end := sink.waitEnd(t, stream)
			if !strings.Contains(out, "got-hello") || end.Code != 3 || end.Error != "" {
				t.Fatalf("exec: code %d, error %q, output %q", end.Code, end.Error, out)
			}

			// the default shell, resized while it runs
			stream = "shell-" + conn.ID
			req.Command = nil
			if err := b.StartExec(ctx, stream, req); err != nil {
				t.Fatal(err)
			}
			if err := b.ExecResize(stream, 120, 40); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond)
			if err := b.ExecInput(stream, "echo answer-$((6*7)) cols-$COLUMNS\rexit\r"); err != nil {
				t.Fatal(err)
			}
			out, end = sink.waitEnd(t, stream)
			if !strings.Contains(out, "answer-42") || end.Code != 0 || end.Error != "" {
				t.Fatalf("shell: code %d, error %q, output %q", end.Code, end.Error, out)
			}

			// a missing container fails with an error event, not a hang
			stream = "bad-" + conn.ID
			req.Container = "nope"
			if err := b.StartExec(ctx, stream, req); err != nil {
				t.Fatal(err)
			}
			if _, end = sink.waitEnd(t, stream); end.Error == "" {
				t.Fatalf("exec in a missing container: %+v", end)
			}

			// port forwards to the pod and, by a named target port, to the service
			for _, pf := range []service.PortForwardRequest{
				{ConnID: conn.ID, Namespace: streamNS, Kind: "Pod", Name: "probe", Port: 3000},
				{ConnID: conn.ID, Namespace: streamNS, Kind: "Service", Name: "echo", Port: 80},
			} {
				v, err := b.StartPortForward(ctx, pf)
				if err != nil {
					t.Fatalf("%s port forward: %v", pf.Kind, err)
				}
				for i := 0; i < 2; i++ { // a second connection reuses the forward
					resp, err := http.Get(fmt.Sprintf("http://%s/kbx-%d", v.Address, i))
					if err != nil {
						t.Fatalf("%s forward: %v", pf.Kind, err)
					}
					body, _ := io.ReadAll(resp.Body)
					resp.Body.Close()
					var echo struct{ Path string }
					_ = json.Unmarshal(body, &echo)
					if resp.StatusCode != 200 || echo.Path != fmt.Sprintf("/kbx-%d", i) {
						t.Fatalf("%s forward: %d %s", pf.Kind, resp.StatusCode, body)
					}
				}
				if fs := b.PortForwards(); len(fs) != 1 || fs[0].ID != v.ID {
					t.Fatalf("forwards: %+v", fs)
				}
				b.StopPortForward(v.ID)
				if _, err := http.Get("http://" + v.Address); err == nil {
					t.Fatalf("%s forward still answers after stop", pf.Kind)
				}
			}
			if _, err := b.StartPortForward(ctx, service.PortForwardRequest{ConnID: conn.ID, Namespace: streamNS, Kind: "Service", Name: "echo", Port: 81}); err == nil {
				t.Fatal("a forward to a port the service does not have started")
			}

			// run.sh installs metrics-server: node usage is there, with what nodes can allocate
			u, err := b.Usage(ctx, conn.ID, "nodes", "")
			if err != nil || !u.Available || u.Items["k8s-control-plane"].CPU <= 0 || u.Allocatable["k8s-control-plane"].Memory <= 0 {
				t.Fatalf("usage: %+v %v", u, err)
			}

			testHelm(ctx, t, b, conn.ID)
			t.Logf("OK: %s: exec, shell, port forwards, usage and Helm work", conn.Mode)
		})
	}

	// production connections refuse exec and port-forward
	direct := list[0]
	for _, c := range list {
		if c.Mode == model.ModeDirect {
			direct = c
		}
	}
	prod := direct.Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if err := b.StartExec(ctx, "prod", service.ExecRequest{ConnID: direct.ID, Namespace: streamNS, Pod: "probe", Container: "shell"}); err == nil || !strings.Contains(err.Error(), "production") {
		t.Fatalf("exec on production: %v", err)
	}
	if _, err := b.StartPortForward(ctx, service.PortForwardRequest{ConnID: direct.ID, Namespace: streamNS, Kind: "Pod", Name: "probe", Port: 3000}); err == nil {
		t.Fatal("port forward on production started")
	}
}

func setupStreamNS(ctx context.Context, t *testing.T) {
	t.Helper()
	kc := hostClient(t)
	_ = kc.CoreV1().Namespaces().Delete(ctx, streamNS, metav1.DeleteOptions{})
	for i := 0; i < 60; i++ { // wait for a previous run's namespace to go
		if _, err := kc.CoreV1().Namespaces().Get(ctx, streamNS, metav1.GetOptions{}); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: streamNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "probe", Labels: map[string]string{"app": "probe"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "shell", Image: shellImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sh", "-c", "read x"}, Stdin: true},
			{Name: "echo", Image: echoImage, ImagePullPolicy: corev1.PullNever, Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 3000}}},
		}},
	}
	if _, err := kc.CoreV1().Pods(streamNS).Create(ctx, pod, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "echo"},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "probe"},
			Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}}},
	}
	if _, err := kc.CoreV1().Services(streamNS).Create(ctx, svc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// two revisions of a Helm release, stored the way Helm stores them
	for rev, status := range map[int]string{1: "superseded", 2: "deployed"} {
		rel := fmt.Sprintf(`{"name":"demo","namespace":%q,"version":%d,"info":{"status":%q,"last_deployed":"2026-12-0%dT10:00:00Z","notes":"hello"},
"chart":{"metadata":{"name":"demo","version":"0.%d.0","appVersion":"1.0"},"values":{"replicas":1}},"config":{"replicas":%d},
"manifest":"---\n# Source: demo/templates/svc.yaml\napiVersion: v1\nkind: Service\nmetadata:\n  name: echo\n---\napiVersion: v1\nkind: Secret\nmetadata:\n  name: demo\ndata:\n  token: c2VjcmV0LXRva2Vu\n"}`,
			streamNS, rev, status, rev, rev, rev)
		var gz bytes.Buffer
		zw := gzip.NewWriter(&gz)
		zw.Write([]byte(rel))
		zw.Close()
		sec := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("sh.helm.release.v1.demo.v%d", rev),
				Labels: map[string]string{"owner": "helm", "name": "demo", "status": status, "version": fmt.Sprint(rev)}},
			Type: "helm.sh/release.v1",
			Data: map[string][]byte{"release": []byte(base64.StdEncoding.EncodeToString(gz.Bytes()))},
		}
		if _, err := kc.CoreV1().Secrets(streamNS).Create(ctx, sec, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 60; i++ {
		p, err := kc.CoreV1().Pods(streamNS).Get(ctx, "probe", metav1.GetOptions{})
		if err == nil && len(p.Status.ContainerStatuses) == 2 && p.Status.ContainerStatuses[0].Ready && p.Status.ContainerStatuses[1].Ready {
			time.Sleep(2 * time.Second) // the kubelet may not know the containers for exec yet
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("probe pod did not become ready")
}

func testHelm(ctx context.Context, t *testing.T, b *service.BrowseService, connID string) {
	t.Helper()
	rels, err := b.HelmReleases(ctx, connID, streamNS)
	if err != nil || len(rels) != 1 || rels[0].Name != "demo" || rels[0].Revision != 2 || rels[0].Status != "deployed" || rels[0].ChartVersion != "0.2.0" {
		t.Fatalf("helm releases: %+v %v", rels, err)
	}
	d, err := b.HelmRelease(ctx, connID, streamNS, "demo", 0, false)
	if err != nil || d.Revision != 2 || len(d.History) != 2 || d.Values != "replicas: 2\n" || d.Notes != "hello" || len(d.Resources) != 2 || d.Resources[0].Resource != "service" {
		t.Fatalf("helm release: %+v %v", d, err)
	}
	if strings.Contains(d.Manifest, "c2VjcmV0LXRva2Vu") {
		t.Fatal("the manifest shows a Secret value")
	}
	if d, err = b.HelmRelease(ctx, connID, streamNS, "demo", 1, true); err != nil || d.Revision != 1 || !strings.Contains(d.Manifest, "c2VjcmV0LXRva2Vu") {
		t.Fatalf("helm revision 1 with secrets: %+v %v", d, err)
	}
	diff, err := b.HelmDiff(ctx, connID, streamNS, "demo", 1, 2)
	if err != nil || !strings.Contains(diff, "-replicas: 1") || !strings.Contains(diff, "+replicas: 2") {
		t.Fatalf("helm diff: %v\n%s", err, diff)
	}
	// a Related lookup for a Service lists its pods too
	rel, err := b.Related(ctx, service.ObjectRef{ConnID: connID, Resource: "services", Namespace: streamNS, Name: "echo"})
	if err != nil || len(rel) != 1 || !hasRow(rel[0].Table, "probe") {
		t.Fatalf("service related: %+v %v", rel, err)
	}
}
