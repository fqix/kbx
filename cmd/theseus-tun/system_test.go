//go:build linux || windows

package main

import (
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/tunctl"
)

// TestSystem installs the service on this computer, connects it to a cluster
// that is made up, and removes it again. It changes the computer, so it only
// runs when THESEUS_TUN_SYSTEM_TEST is the path of a theseus-tun: as a user
// who may use sudo without a password on Linux, as an administrator on Windows.
func TestSystem(t *testing.T) {
	program := os.Getenv("THESEUS_TUN_SYSTEM_TEST")
	if program == "" {
		t.Skip("THESEUS_TUN_SYSTEM_TEST is not set")
	}
	if _, err := tunctl.Status(tunctl.Socket); err == nil {
		t.Fatal("the service is installed already")
	}
	clean := systemState(t)
	admin := func(args ...string) {
		t.Helper()
		if out, err := asAdmin(program, args...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v: %s\n%s", args, err, out, serviceLog())
		}
	}
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(serviceLog())
			_ = asAdmin(program, "uninstall").Run()
		}
	})
	admin(append([]string{"install"}, testUser(t)...)...)
	admin(append([]string{"install"}, testUser(t)...)...) // in place of the first
	waitFor(t, "the service", serviceRuns)
	installed := systemState(t)

	c := &madeUpCluster{kc: fake.NewClientset(
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-b"}},
		madeUpService("team-a"), madeUpPod("team-a"), madeUpService("team-b"), madeUpPod("team-b"))}
	n := devnet.New(devnet.Options{Namespace: "team-a", SearchDomain: true, Upstream: devnet.SystemDNS,
		Cluster: func(context.Context) (devnet.Cluster, error) { return c, nil }})
	zones, err := n.Zones(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	l, err := net.Listen("tcp4", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go n.ServeDNS(pc)
	go n.ServeDNSOverTCP(l)
	cfg := tunctl.Config{CIDR: devnet.DefaultCIDR, Routes: []netip.Prefix{netip.MustParsePrefix("10.213.0.0/16")}, Zones: zones,
		DNSPort: pc.LocalAddr().(*net.UDPAddr).Port, Search: "team-a.svc.cluster.local"}
	start := func() *tunctl.Session {
		t.Helper()
		s, skipped, err := tunctl.Start(tunctl.Socket, cfg, func(dst netip.AddrPort, c net.Conn) { _ = n.Connect(context.Background(), dst, c) })
		if err != nil || len(skipped) > 0 {
			t.Fatalf("start: skipped %q: %v", skipped, err)
		}
		return s
	}

	s := start()
	waitFor(t, "the cluster's names", func() bool { return get(devnet.CheckName, "80") == devnet.CheckReply })
	for name, want := range map[string]string{
		"order.team-a.svc.cluster.local": "team-a", "order.team-b.svc.cluster.local": "team-b",
		"order.team-a.svc": "team-a", "order.team-b": "team-b", "order": "team-a", "10.213.0.7": "team-b",
	} {
		if got := get(name, "8080"); got != want {
			t.Errorf("%s answered %q, want %q", name, got, want)
		}
	}
	if err := otherPrograms("order.team-b.svc", "order"); err != nil {
		t.Errorf("a program with the system's own resolver: %v", err)
	}
	if _, err := net.LookupHost("nothing.team-a.svc.cluster.local"); err == nil {
		t.Error("a Service that does not exist was found")
	}
	// many at once, with and without DNS
	for _, host := range []string{"order.team-a.svc.cluster.local", "10.213.0.6"} {
		for range 10 {
			var wg sync.WaitGroup
			var mu sync.Mutex
			var resolve, connect, answer []time.Duration
			for range 50 {
				wg.Go(func() {
					began := time.Now()
					ips, err := net.DefaultResolver.LookupNetIP(context.Background(), "ip4", host)
					resolved := time.Now()
					if err != nil {
						t.Errorf("DIAG resolve %s after %s: %v", host, time.Since(began), err)
						return
					}
					c, err := net.DialTimeout("tcp4", netip.AddrPortFrom(ips[0].Unmap(), 8080).String(), 15*time.Second)
					connected := time.Now()
					if err != nil {
						t.Errorf("DIAG connect %s after %s: %v", host, time.Since(resolved), err)
						return
					}
					defer c.Close()
					b, err := io.ReadAll(c)
					if string(b) != "team-a" {
						t.Errorf("DIAG read %s after %s: %q %v", host, time.Since(connected), b, err)
					}
					mu.Lock()
					defer mu.Unlock()
					resolve, connect, answer = append(resolve, resolved.Sub(began)), append(connect, connected.Sub(resolved)), append(answer, time.Since(connected))
				})
			}
			wg.Wait()
			top := func(d []time.Duration) []time.Duration {
				slices.Sort(d)
				for i := range d {
					d[i] = d[i].Round(time.Millisecond)
				}
				return []time.Duration{d[len(d)/2], d[len(d)-5], d[len(d)-3], d[len(d)-1]}
			}
			t.Logf("DIAG %s resolve %v connect %v answer %v", host, top(resolve), top(connect), top(answer))
		}
	}
	if t.Failed() {
		t.Logf("the service's log:\n%s", serviceLog())
	}
	if got := len(get("order.team-a.svc.cluster.local", "9000")); got != bigAnswer {
		t.Errorf("a large answer has %d bytes, want %d", got, bigAnswer)
	}

	// namespaces come and go
	if skipped, err := s.SetZones([]string{"cluster.local", "svc", "team-b", "com"}); err != nil || !slices.Equal(skipped, []string{"com"}) {
		t.Errorf("zones: %q %v", skipped, err)
	}
	waitFor(t, "a domain to be given back", func() bool { return get("order.team-a", "8080") == "" })
	if got := get("order.team-b", "8080"); got != "team-b" {
		t.Errorf("a domain that stays: %q", got)
	}
	// more than the system takes: what always works must be among those that are left
	many := []string{"cluster.local", "svc"}
	for i := range 400 {
		many = slices.Insert(many, 0, "a-"+strings.Repeat("x", i%20)+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	if _, err := s.SetZones(many); err != nil {
		t.Errorf("many domains: %v", err)
	}
	if got := get("order.team-b.svc.cluster.local", "8080"); got != "team-b" {
		t.Errorf("with many domains: %q", got)
	}

	s.Close()
	checkState(t, "after closing", installed)
	if got := get("order.team-a.svc.cluster.local", "8080"); got != "" {
		t.Errorf("still connected after closing: %q", got)
	}

	// killed in the middle, the service comes back and removes what it left
	s = start()
	waitFor(t, "the cluster's names", func() bool { return get(devnet.CheckName, "80") == devnet.CheckReply })
	killService(t)
	select {
	case <-s.Done():
	case <-time.After(10 * time.Second):
		t.Error("the session goes on without the service")
	}
	s.Close()
	waitFor(t, "the service to come back", serviceRuns)
	checkState(t, "after the service was killed", installed)

	// uninstalling in the middle
	s = start()
	admin("uninstall")
	s.Close()
	checkState(t, "after uninstalling", clean)
}

// checkState checks that the computer is as it was. It may take a moment, as
// other programs, such as systemd-resolved, notice what changed.
func checkState(t *testing.T, when, want string) {
	t.Helper()
	var now string
	for range 30 {
		if now = systemState(t); now == want {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("%s, the computer has\n%s\nand had\n%s", when, now, want)
}

func serviceRuns() bool {
	r, err := tunctl.Status(tunctl.Socket)
	return err == nil && r.Version == tunctl.Version && r.Interface == ""
}

// get returns what a server sends, or "".
func get(host, port string) string {
	s, _ := fetch(host, port)
	return s
}

func fetch(host, port string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(host, port))
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	b, err := io.ReadAll(c)
	return string(b), err
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s\n%s", what, systemState(t))
		}
	}
}

const bigAnswer = 20 << 20

// madeUpCluster has pods that send the name of their namespace, or on port
// 9000 a lot.
type madeUpCluster struct{ kc *fake.Clientset }

func (c *madeUpCluster) Kube() kubernetes.Interface { return c.kc }

func (c *madeUpCluster) PortForward(_ context.Context, pod kstream.Pod, port int, conn io.ReadWriteCloser) error {
	body := pod.Namespace
	if port == 9000 {
		body = strings.Repeat("x", bigAnswer)
	}
	_, err := io.WriteString(conn, body)
	return err
}

func madeUpService(ns string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "order"}, Spec: corev1.ServiceSpec{
		ClusterIP: "10.96.0.1", Selector: map[string]string{"app": "order"}, Ports: []corev1.ServicePort{{Name: "http", Port: 8080}, {Name: "big", Port: 9000}}}}
}

func madeUpPod(ns string) *corev1.Pod {
	ip := "10.213.0.6"
	if ns == "team-b" {
		ip = "10.213.0.7"
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "order-1", Labels: map[string]string{"app": "order"}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
}
