//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const savedForwardNS = "theseus-it-saved-forward"

// TestSavedForwards saves a pod's port forward, which becomes its
// Deployment's, and checks that it reaches the pod that replaces it; a saved
// Service forward starts with the connection.
func TestSavedForwards(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: os.Getenv("HOME")})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()

	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = kc.CoreV1().Namespaces().Delete(ctx, savedForwardNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, savedForwardNS, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: savedForwardNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = kc.CoreV1().Namespaces().Delete(context.Background(), savedForwardNS, metav1.DeleteOptions{})
	})
	labels := map[string]string{"app": "echo"}
	if _, err := kc.AppsV1().Deployments(savedForwardNS).Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "echo"}, Spec: appsv1.DeploymentSpec{
		Replicas: new(int32(1)), Selector: &metav1.LabelSelector{MatchLabels: labels},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{Name: "echo", Image: echoImage, ImagePullPolicy: corev1.PullIfNotPresent,
				Ports:          []corev1.ContainerPort{{Name: "http", ContainerPort: 3000}},
				Env:            []corev1.EnvVar{{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}}},
				ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(3000)}}, PeriodSeconds: 1}}},
		}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.CoreV1().Services(savedForwardNS).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "echo"}, Spec: corev1.ServiceSpec{
		Selector: labels, Ports: []corev1.ServicePort{{Port: 80, TargetPort: intstr.FromString("http")}},
	}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// readyPod waits for one ready pod other than skip and returns its name
	readyPod := func(skip string) string {
		var name string
		waitUntil(t, "a ready echo pod", func() bool {
			pods, err := kc.CoreV1().Pods(savedForwardNS).List(ctx, metav1.ListOptions{LabelSelector: "app=echo"})
			if err != nil {
				return false
			}
			for _, p := range pods.Items {
				if p.Name == skip || p.DeletionTimestamp != nil {
					continue
				}
				for _, c := range p.Status.Conditions {
					if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
						name = p.Name
						return true
					}
				}
			}
			return false
		})
		return name
	}
	// a new TCP connection each time, so the forward picks the pod again
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	podBehind := func(addr string) string {
		t.Helper()
		resp, err := client.Get("http://" + addr + "/")
		if err != nil {
			t.Fatalf("GET %s: %v", addr, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		var echo struct{ Pod string }
		_ = json.Unmarshal(body, &echo)
		return echo.Pod
	}
	freePort := func() int {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return ln.Addr().(*net.TCPAddr).Port
	}

	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			pod := readyPod("")
			if conn.Mode == model.ModeSSHKubectl {
				f := service.SavedForward{ConnID: conn.ID, Namespace: savedForwardNS, Kind: "Service", Name: "echo", Port: 80, LocalPort: freePort()}
				if _, err := b.SaveForward(ctx, f, ""); err == nil || !strings.Contains(err.Error(), "read-only") {
					t.Errorf("ssh-kubectl: %v", err)
				}
				return
			}
			// a pod's forward, saved while it runs, is saved as its Deployment
			v, err := b.StartPortForward(ctx, service.PortForwardRequest{ConnID: conn.ID, Namespace: savedForwardNS, Kind: "Pod", Name: pod, Port: 3000})
			if err != nil {
				t.Fatal(err)
			}
			saved, err := b.SaveForward(ctx, service.SavedForward{ConnID: conn.ID, Namespace: savedForwardNS, Kind: "Pod", Name: pod, Port: 3000, LocalPort: v.LocalPort}, v.ID)
			if err != nil || saved.Kind != "Deployment" || saved.Name != "echo" {
				t.Fatalf("saved %+v %v", saved, err)
			}
			if again, err := b.StartSavedForward(ctx, saved.ID); err != nil || again.ID != v.ID {
				t.Fatalf("the running forward should count as started: %+v %v", again, err)
			}
			b.StopPortForward(v.ID)

			// started from the saved one, it reaches the pod that replaces the first
			w, err := b.StartSavedForward(ctx, saved.ID)
			if err != nil || w.Address != v.Address || w.Kind != "Deployment" {
				t.Fatalf("start saved: %+v %v", w, err)
			}
			if got := podBehind(w.Address); got != pod {
				t.Fatalf("forwarded to %q, want %s", got, pod)
			}
			if err := kc.CoreV1().Pods(savedForwardNS).Delete(ctx, pod, metav1.DeleteOptions{}); err != nil {
				t.Fatal(err)
			}
			next := readyPod(pod)
			if got := podBehind(w.Address); got != next {
				t.Fatalf("after the pod was replaced, forwarded to %q, want %s", got, next)
			}

			// a saved Service forward set to start with the connection starts once
			svc, err := b.SaveForward(ctx, service.SavedForward{ConnID: conn.ID, Namespace: savedForwardNS, Kind: "Service", Name: "echo", Port: 80, LocalPort: freePort(), AutoStart: true}, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := b.AutoStartForwards(ctx, conn.ID); err != nil {
				t.Fatal(err)
			}
			addr := fmt.Sprintf("127.0.0.1:%d", svc.LocalPort)
			if got := podBehind(addr); got != next {
				t.Fatalf("service forward reached %q, want %s", got, next)
			}
			running := 0
			for _, f := range b.PortForwards() {
				if f.ConnID == conn.ID {
					running++
				}
			}
			if running != 2 {
				t.Fatalf("%d forwards run, want 2: %+v", running, b.PortForwards())
			}

			// once the connection is production, they refuse new connections; an open one goes on
			kept := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}, Timeout: 10 * time.Second}
			defer kept.CloseIdleConnections()
			get := func(c *http.Client) error {
				resp, err := c.Get("http://" + addr + "/")
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				_, err = io.Copy(io.Discard, resp.Body)
				return err
			}
			if err := get(kept); err != nil {
				t.Fatal(err)
			}
			env := "live-" + conn.Mode
			setProduction := func(on bool) {
				t.Helper()
				if err := conns.SaveEnvironment(env, service.Environment{Name: env, EnvironmentSettings: model.EnvironmentSettings{Production: on}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := conns.SaveEnvironment("", service.Environment{Name: env}); err != nil {
				t.Fatal(err)
			}
			if err := conns.MoveConnection(conn.ID, env); err != nil {
				t.Fatal(err)
			}
			setProduction(true)
			if err := get(client); err == nil {
				t.Error("a new connection got through on production")
			}
			refused := func(f service.PortForwardView) bool {
				return f.LocalPort == svc.LocalPort && strings.Contains(f.LastError, "read-only")
			}
			if fs := b.PortForwards(); !slices.ContainsFunc(fs, refused) {
				t.Errorf("the forward should say why: %+v", fs)
			}
			if err := get(kept); err != nil {
				t.Errorf("the open connection should go on: %v", err)
			}
			setProduction(false)
			if got := podBehind(addr); got != next {
				t.Errorf("writable again, forwarded to %q, want %s", got, next)
			}
			if fs := b.PortForwards(); slices.ContainsFunc(fs, refused) {
				t.Errorf("writable again, the refusal should be gone: %+v", fs)
			}

			// disconnecting stops them; the saved ones stay, to start again
			if err := b.Disconnect(ctx, conn.ID); err != nil {
				t.Fatal(err)
			}
			if fs := b.PortForwards(); len(fs) != 0 {
				t.Fatalf("still running after disconnect: %+v", fs)
			}
			if err := b.AutoStartForwards(ctx, conn.ID); err != nil || podBehind(addr) != next {
				t.Fatalf("auto-start after reconnecting: %v", err)
			}
			for _, id := range []string{saved.ID, svc.ID} {
				if err := b.DeleteSavedForward(id); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range b.PortForwards() {
				b.StopPortForward(f.ID)
			}
		})
	}
}
