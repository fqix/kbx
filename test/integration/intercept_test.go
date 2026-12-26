//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/intercept"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/relay"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const interceptNS = "theseus-it-intercept"

// theseus is one of several users.
type theseus struct {
	dev    *service.DevService
	browse *service.BrowseService
	conns  *service.ConnectionService
	st     *store.Store
	connID string
	port   int // of the program on the computer, which answers with the user's name
	// stopProgram stops that program
	stopProgram func()
}

func newTheseus(t *testing.T, name string, viaSSH bool) theseus {
	t.Helper()
	c, err := secret.NewCipher(make([]byte, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(t.TempDir(), c)
	core := service.NewCore(service.Options{Store: st, Home: t.TempDir()})
	u := theseus{st: st, conns: service.NewConnectionService(core), browse: service.NewBrowseService(core)}
	if viaSSH {
		_, err = u.conns.Save(tunnelConnection(t))
	} else {
		_, err = u.conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, "")
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	u.connID = cfg.Connections[0].ID
	u.dev = service.NewDevService(core, u.browse)
	t.Cleanup(func() { _ = u.browse.ServiceShutdown() })
	if err := service.NewAppService(core).SaveSettings(model.AppSettings{RelayImage: env(t, "THESEUS_IT_RELAY_IMAGE")}); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, name) }))
	u.stopProgram = sync.OnceFunc(s.Close)
	t.Cleanup(u.stopProgram)
	a, _ := url.Parse(s.URL)
	u.port, _ = strconv.Atoi(a.Port())
	return u
}

func (u theseus) request(svc, kind, value string) service.InterceptRequest {
	r := service.InterceptRequest{ConnID: u.connID, Namespace: interceptNS, Service: svc, Kind: kind, User: value,
		Ports: []service.InterceptPort{{Port: 8080, Local: u.port}}}
	if kind == service.InterceptHeader {
		r.Header, r.Value = service.DefaultRouteHeader, value
	}
	return r
}

func (u theseus) start(ctx context.Context, t *testing.T, svc, kind, value string) service.InterceptView {
	t.Helper()
	if err := u.dev.AllowIntercepts(u.connID, true); err != nil {
		t.Fatal(err)
	}
	v, err := u.dev.StartIntercept(ctx, u.request(svc, kind, value))
	if err != nil {
		t.Fatal(err)
	}
	if v.State != "on" || !v.Restores {
		t.Errorf("started: %+v", v)
	}
	return v
}

func (u theseus) markProduction(t *testing.T) {
	t.Helper()
	cfg, err := u.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Connections[0].Production = true
	if err := u.st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
}

func (u theseus) state(id string) (string, string) {
	for _, v := range u.dev.Intercepts() {
		if v.ID == id {
			return v.State, v.Error
		}
	}
	return "", ""
}

// TestIntercept sends requests to Services to this computer, and checks that
// the Services are back to normal however that ends.
func TestIntercept(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	kc := hostClient(t)
	names := []string{"header", "all", "restart", "changed", "production", "crash", "limited", "forced", "revoked", "race", "applied"}
	setupInterceptNS(ctx, t, kc, names)

	// ask sends a request to a Service, by way of the API server
	ask := func(svc, value string) string {
		r := kc.CoreV1().RESTClient().Get().Namespace(interceptNS).Resource("services").Name(svc + ":8080").SubResource("proxy").Timeout(20 * time.Second)
		if value != "" {
			r.SetHeader(service.DefaultRouteHeader, value)
		}
		b, err := r.DoRaw(ctx)
		if err != nil {
			return err.Error()
		}
		if strings.Contains(string(b), `"path"`) {
			return "pod"
		}
		return string(b)
	}
	until := func(t *testing.T, what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(40 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %s", what)
			}
		}
	}
	answers := func(t *testing.T, svc, value, want string) {
		t.Helper()
		got := ""
		until(t, svc+" answered by "+want, func() bool { got = ask(svc, value); return got == want })
	}
	normal := func(t *testing.T, svc string) {
		t.Helper()
		s, err := kc.CoreV1().Services(interceptNS).Get(ctx, svc, metav1.GetOptions{})
		if err != nil || !maps.Equal(s.Spec.Selector, map[string]string{"app": svc}) || len(s.Annotations) > 0 {
			t.Errorf("service %s is not back to normal: %v %v %v", svc, s.Spec.Selector, s.Annotations, err)
		}
	}
	clean := func(t *testing.T, svc string) {
		t.Helper()
		until(t, "nothing left of the relay of "+svc, func() bool {
			_, serr := kc.CoreV1().Services(interceptNS).Get(ctx, svc+"-theseus-origin", metav1.GetOptions{})
			_, derr := kc.AppsV1().Deployments(interceptNS).Get(ctx, svc+"-theseus-relay", metav1.GetOptions{})
			_, rerr := kc.RbacV1().Roles(interceptNS).Get(ctx, svc+"-theseus-relay", metav1.GetOptions{})
			return apierrors.IsNotFound(serr) && apierrors.IsNotFound(derr) && apierrors.IsNotFound(rerr)
		})
	}

	t.Run("group", func(t *testing.T) { // which waits for the parallel ones
		t.Run("header", func(t *testing.T) {
			t.Parallel()
			ann, bob := newTheseus(t, "ann", false), newTheseus(t, "bob", true)
			if _, err := ann.dev.StartIntercept(ctx, ann.request("header", service.InterceptHeader, "ann")); err == nil {
				t.Error("started although it is not allowed")
			}
			a, b := ann.start(ctx, t, "header", service.InterceptHeader, "ann"), bob.start(ctx, t, "header", service.InterceptHeader, "bob")
			for value, want := range map[string]string{"": "pod", "ann": "ann", "bob": "bob", "eve": "pod"} {
				answers(t, "header", value, want)
			}
			if l, err := bob.dev.TakenServices(ctx, bob.connID, interceptNS); err != nil || !strings.Contains(fmt.Sprintf("%+v", l), "User:ann") {
				t.Errorf("taken services: %+v %v", l, err)
			}
			if err := ann.dev.StopIntercept(a.ID); err != nil {
				t.Error(err)
			}
			if r, err := bob.dev.TestIntercept(ctx, b.ID); err != nil || !r.Reached || r.Status != "200 OK" {
				t.Errorf("test request: %+v, %v", r, err)
			}
			until(t, "the counts", func() bool {
				v := bob.dev.Intercepts()
				return len(v) == 1 && v[0].Hits >= 2 && v[0].Others >= 2
			})
			answers(t, "header", "ann", "pod")
			answers(t, "header", "bob", "bob")
			if err := bob.dev.StopIntercept(b.ID); err != nil {
				t.Error(err)
			}
			normal(t, "header")
			clean(t, "header")
		})
		t.Run("all, then disconnect", func(t *testing.T) {
			t.Parallel()
			ann, bob := newTheseus(t, "ann", false), newTheseus(t, "bob", false)
			ann.start(ctx, t, "all", service.InterceptAll, "ann")
			answers(t, "all", "", "ann")
			_ = bob.dev.AllowIntercepts(bob.connID, true)
			if _, err := bob.dev.StartIntercept(ctx, bob.request("all", service.InterceptAll, "bob")); err == nil || !strings.Contains(err.Error(), "ann already receives all") {
				t.Errorf("a second user: %v", err)
			}
			answers(t, "all", "bob", "ann")
			v := bob.start(ctx, t, "all", service.InterceptHeader, "bob")
			answers(t, "all", "bob", "bob")
			answers(t, "all", "", "ann")
			if err := bob.dev.StopIntercept(v.ID); err != nil {
				t.Error(err)
			}
			ann.stopProgram()
			answers(t, "all", "", "pod")
			begin := time.Now()
			if err := ann.browse.Disconnect(ctx, ann.connID); err != nil {
				t.Error(err)
			}
			normal(t, "all")
			t.Logf("disconnected after %s", time.Since(begin))
			clean(t, "all")
		})
		t.Run("the relay's pod is replaced", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			v := ann.start(ctx, t, "restart", service.InterceptAll, "ann")
			answers(t, "restart", "", "ann")
			if err := kc.CoreV1().Pods(interceptNS).DeleteCollection(ctx, metav1.DeleteOptions{}, metav1.ListOptions{LabelSelector: relay.Label + "=restart"}); err != nil {
				t.Fatal(err)
			}
			for begin := time.Now(); time.Since(begin) < 15*time.Second; time.Sleep(100 * time.Millisecond) {
				// the API server, which asks here, finds no pod until the relay has put the Service
				// back; nodes go on sending requests to a pod that is being deleted
				if got := ask("restart", ""); got != "ann" && got != "pod" && time.Since(begin) > time.Second {
					t.Errorf("after %s: %s", time.Since(begin), got)
				}
			}
			until(t, "connected again", func() bool {
				st, msg := ann.state(v.ID)
				t.Log(st, msg, ask("restart", ""))
				return st == "on" && ask("restart", "") == "ann"
			})
			if st, msg := ann.state(v.ID); st != "on" {
				t.Errorf("%s: %s", st, msg)
			}
			if err := ann.dev.StopIntercept(v.ID); err != nil {
				t.Error(err)
			}
			normal(t, "restart")
		})
		t.Run("somebody else changes the service", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			v := ann.start(ctx, t, "changed", service.InterceptAll, "ann")
			if _, err := kc.CoreV1().Services(interceptNS).Patch(ctx, "changed", types.JSONPatchType, []byte(`[{"op":"replace","path":"/spec/selector","value":{"app":"changed","v":"2"}}]`), metav1.PatchOptions{}); err != nil {
				t.Fatal(err)
			}
			until(t, "ended", func() bool { st, _ := ann.state(v.ID); return st == "ended" })
			if _, msg := ann.state(v.ID); !strings.Contains(msg, "something else changed") {
				t.Errorf("why: %s", msg)
			}
			if err := ann.dev.StopIntercept(v.ID); err != nil || len(ann.dev.Intercepts()) != 0 {
				t.Errorf("dismissed: %v %+v", err, ann.dev.Intercepts())
			}
			clean(t, "changed") // the relay does not wait for ann to come back
			s, err := kc.CoreV1().Services(interceptNS).Get(ctx, "changed", metav1.GetOptions{})
			if err != nil || s.Spec.Selector["v"] != "2" {
				t.Errorf("the other's change is gone: %v %v", s.Spec.Selector, err)
			}
		})
		// kubectl apply and helm upgrade keep the relay's label in the selector, with which no pod is left
		t.Run("the service is applied again", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			v := ann.start(ctx, t, "applied", service.InterceptAll, "ann")
			answers(t, "applied", "", "ann")
			if _, err := kc.CoreV1().Services(interceptNS).Patch(ctx, "applied", types.StrategicMergePatchType, []byte(`{"spec":{"selector":{"app":"applied"}}}`), metav1.PatchOptions{}); err != nil {
				t.Fatal(err)
			}
			begin := time.Now()
			answers(t, "applied", "", "pod")
			t.Logf("answered by the pod after %s", time.Since(begin))
			if d := time.Since(begin); d > 5*time.Second {
				t.Errorf("no answer for %s", d)
			}
			until(t, "ended", func() bool { st, _ := ann.state(v.ID); return st == "ended" })
			normal(t, "applied")
			// the relay does not wait for ann to come back: if it did, whoever came next
			// would leave the Service with the relay when they stop
			clean(t, "applied")
			normal(t, "applied")
		})
		t.Run("the connection becomes production", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			v := ann.start(ctx, t, "production", service.InterceptAll, "ann")
			ann.markProduction(t)
			until(t, "ended", func() bool { st, _ := ann.state(v.ID); return st == "ended" })
			normal(t, "production")
			if _, err := ann.dev.StartIntercept(ctx, ann.request("production", service.InterceptAll, "ann")); err == nil {
				t.Error("started on a production connection")
			}
			if err := ann.dev.RestoreService(ctx, ann.connID, interceptNS, "production", true); err == nil {
				t.Error("restored on a production connection")
			}
		})
		t.Run("the user does not allow it any more", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			ann.start(ctx, t, "revoked", service.InterceptAll, "ann")
			if err := ann.dev.AllowIntercepts(ann.connID, false); err != nil || len(ann.dev.Intercepts()) != 0 {
				t.Errorf("%v, left: %+v", err, ann.dev.Intercepts())
			}
			normal(t, "revoked")
			clean(t, "revoked")
		})
		t.Run("two users start at once", func(t *testing.T) {
			t.Parallel()
			users := map[string]theseus{"ann": newTheseus(t, "ann", false), "bob": newTheseus(t, "bob", false)}
			type result struct {
				name string
				v    service.InterceptView
				err  error
			}
			results := make(chan result, len(users))
			for name, u := range users {
				_ = u.dev.AllowIntercepts(u.connID, true)
				go func() {
					v, err := u.dev.StartIntercept(ctx, u.request("race", service.InterceptAll, name))
					results <- result{name, v, err}
				}()
			}
			a, b := <-results, <-results
			if a.err != nil {
				a, b = b, a
			}
			if a.err != nil || b.err == nil {
				t.Fatalf("%v, %v", a.err, b.err)
			}
			time.Sleep(6 * time.Second) // when the relay would have been removed
			answers(t, "race", "", a.name)
			if st, msg := users[a.name].state(a.v.ID); st != "on" {
				t.Errorf("%s: %s %s", a.name, st, msg)
			}
			if err := users[a.name].dev.StopIntercept(a.v.ID); err != nil {
				t.Error(err)
			}
			normal(t, "race")
		})
		t.Run("another user restores", func(t *testing.T) {
			t.Parallel()
			ann, bob := newTheseus(t, "ann", false), newTheseus(t, "bob", false)
			v := ann.start(ctx, t, "forced", service.InterceptAll, "ann")
			if err := bob.dev.RestoreService(ctx, bob.connID, interceptNS, "forced", false); err == nil || !strings.Contains(err.Error(), "ann is connected") {
				t.Errorf("without force: %v", err)
			}
			if err := bob.dev.RestoreService(ctx, bob.connID, interceptNS, "forced", true); err != nil {
				t.Fatal(err)
			}
			normal(t, "forced")
			until(t, "ended", func() bool { st, _ := ann.state(v.ID); return st == "ended" })
			clean(t, "forced")
			normal(t, "forced")
		})
		t.Run("preview", func(t *testing.T) {
			t.Parallel()
			ann := newTheseus(t, "ann", false)
			_ = ann.dev.AllowIntercepts(ann.connID, true)
			if _, err := ann.dev.StartIntercept(ctx, ann.request("all", service.InterceptPreview, "ann")); err == nil {
				t.Error("previewed as a service that exists")
			}
			v := ann.start(ctx, t, "preview", service.InterceptPreview, "ann")
			answers(t, "preview", "", "ann")
			if err := ann.dev.StopIntercept(v.ID); err != nil {
				t.Error(err)
			}
			until(t, "the service is gone", func() bool {
				_, err := kc.CoreV1().Services(interceptNS).Get(ctx, "preview", metav1.GetOptions{})
				return apierrors.IsNotFound(err)
			})
		})
		t.Run("preview with UDP", func(t *testing.T) {
			t.Parallel()
			node := env(t, "THESEUS_IT_NODE")
			ann := newTheseus(t, "ann", true)
			pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer pc.Close()
			go func() {
				buf := make([]byte, 2000)
				for {
					n, from, err := pc.ReadFrom(buf)
					if err != nil {
						return
					}
					_, _ = pc.WriteTo(append([]byte("ann got "), buf[:n]...), from)
				}
			}()
			_ = ann.dev.AllowIntercepts(ann.connID, true)
			r := ann.request("udp", service.InterceptPreview, "ann")
			r.Ports = append(r.Ports, service.InterceptPort{Port: 8080, Local: pc.LocalAddr().(*net.UDPAddr).Port, UDP: true})
			v, err := ann.dev.StartIntercept(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			answers(t, "udp", "", "ann") // the same port with TCP
			s, err := kc.CoreV1().Services(interceptNS).Get(ctx, "udp", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			until(t, "an answer over UDP", func() bool {
				out, _ := exec.Command("podman", "exec", node, "bash", "-c", "exec 3<>/dev/udp/"+s.Spec.ClusterIP+"/8080; printf hello >&3; timeout 1 head -c 13 <&3").CombinedOutput()
				return string(out) == "ann got hello"
			})
			if err := ann.dev.StopIntercept(v.ID); err != nil {
				t.Error(err)
			}
		})
		// the parts below Theseus, which cannot be killed here, and with a short time of grace
		t.Run("Theseus crashes", func(t *testing.T) {
			t.Parallel()
			end := joinRelay(ctx, t, hostConfig(t), "crash", true)
			answers(t, "crash", "", "raw")
			end()
			for begin := time.Now(); time.Since(begin) < 12*time.Second; time.Sleep(50 * time.Millisecond) {
				if got := ask("crash", ""); got != "pod" {
					t.Errorf("%s after the crash: %s", time.Since(begin), got)
				}
			}
			clean(t, "crash")
			normal(t, "crash")
		})
		t.Run("without the permission to create roles", func(t *testing.T) {
			t.Parallel()
			rc := hostConfig(t)
			rc.Impersonate = rest.ImpersonationConfig{UserName: "theseus-it-developer"}
			end := joinRelay(ctx, t, rc, "limited", false)
			answers(t, "limited", "", "raw")
			end()
			answers(t, "limited", "", "pod")
			time.Sleep(8 * time.Second) // more than the time of grace
			if got := ask("limited", ""); got != "pod" {
				t.Errorf("after the time of grace: %s", got)
			}
			if err := intercept.Restore(ctx, kubernetes.NewForConfigOrDie(rc), interceptNS, "limited"); err != nil {
				t.Fatal(err)
			}
			normal(t, "limited")
			clean(t, "limited")
		})
	})
}

func hostConfig(t *testing.T) *rest.Config {
	t.Helper()
	rc, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		&clientcmd.ClientConfigLoadingRules{ExplicitPath: env(t, "THESEUS_IT_HOST_KUBECONFIG")},
		&clientcmd.ConfigOverrides{CurrentContext: env(t, "THESEUS_IT_HOST_CONTEXT")}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	return rc
}

// joinRelay takes a Service over without a Theseus. The function it returns
// breaks the connection.
func joinRelay(ctx context.Context, t *testing.T, rc *rest.Config, svc string, restores bool) func() {
	t.Helper()
	kc := kubernetes.NewForConfigOrDie(rc)
	p, err := intercept.Check(ctx, kc, interceptNS, svc)
	if err != nil {
		t.Fatal(err)
	}
	if p.Restores != restores {
		t.Fatalf("restores by itself: %v", p.Restores)
	}
	if err := p.Create(ctx, kc, intercept.Relay{Image: env(t, "THESEUS_IT_RELAY_IMAGE"), User: "it", Grace: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	pod, err := intercept.Ready(ctx, kc, interceptNS, svc, func(s string) { t.Log(s) })
	if err != nil {
		t.Fatal(err)
	}
	port, err := intercept.TunnelPort(pod)
	if err != nil {
		t.Fatal(err)
	}
	near, far := net.Pipe()
	fctx, end := context.WithCancel(ctx)
	fw := kstream.NewForwarder(rc)
	t.Cleanup(fw.Close)
	go func() {
		_ = fw.Forward(fctx, kstream.Pod{Namespace: interceptNS, Name: pod.Name, UID: pod.UID}, port, far)
	}()
	s, err := relay.Connect(ctx, near, relay.Claim{ID: "1", User: "it", Ports: []relay.Port{p.Ports[0].Relayed()}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "raw") }))
	t.Cleanup(srv.Close)
	go func() {
		_ = s.Serve(func(relay.Port) (net.Conn, error) { return net.Dial("tcp", srv.Listener.Addr().String()) })
	}()
	if err := intercept.Take(ctx, kc, interceptNS, svc); err != nil {
		t.Fatal(err)
	}
	return end
}

// setupInterceptNS creates a pod and a Service for each name, and a user who
// may do what a developer needs but not create roles.
func setupInterceptNS(ctx context.Context, t *testing.T, kc kubernetes.Interface, names []string) {
	t.Helper()
	_ = kc.CoreV1().Namespaces().Delete(ctx, interceptNS, metav1.DeleteOptions{})
	for range 90 { // wait for a previous run's namespace to go
		if _, err := kc.CoreV1().Namespaces().Get(ctx, interceptNS, metav1.GetOptions{}); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: interceptNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), interceptNS, metav1.DeleteOptions{}) })
	_, err := kc.RbacV1().RoleBindings(interceptNS).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "developer"},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "edit"},
		Subjects: []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: "theseus-it-developer"}}}, metav1.CreateOptions{})
	for _, n := range names {
		l := map[string]string{"app": n}
		_, perr := kc.CoreV1().Pods(interceptNS).Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: n, Labels: l}, Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: "echo", Image: echoImage, ImagePullPolicy: corev1.PullNever, Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 3000}}}}}}, metav1.CreateOptions{})
		_, serr := kc.CoreV1().Services(interceptNS).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: n},
			Spec: corev1.ServiceSpec{Selector: l, Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromString("http")}}}}, metav1.CreateOptions{})
		err = errors.Join(err, perr, serr)
	}
	if err != nil {
		t.Fatal(err)
	}
	for range 60 {
		l, err := kc.CoreV1().Pods(interceptNS).List(ctx, metav1.ListOptions{})
		ready := 0
		for _, p := range l.Items {
			if len(p.Status.ContainerStatuses) == 1 && p.Status.ContainerStatuses[0].Ready {
				ready++
			}
		}
		if err == nil && ready == len(names) {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatal("the pods did not become ready")
}
