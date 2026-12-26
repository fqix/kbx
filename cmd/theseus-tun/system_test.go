package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	hostOS "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/packets"
	"github.com/fqix/theseus/internal/tunctl"
)

// TestSystem installs the service on this computer, connects it to a cluster
// that is made up, and removes it again. It changes the computer, so it only
// runs when THESEUS_TUN_SYSTEM_TEST is the path of a theseus-tun: as a user
// who may use sudo without a password on Linux and macOS, as an administrator on Windows.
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

	addrs := devnet.NewAddresses(devnet.DefaultCIDR)
	n, cfg := serveCluster(t, "", addrs, "team-a", "team-b")
	start := func(n *devnet.Network, cfg tunctl.Config) *tunctl.Session {
		t.Helper()
		s, skipped, err := tunctl.Start(context.Background(), tunctl.Socket, cfg, func(o tunctl.Open, c net.Conn) { _ = n.Connect(context.Background(), o.Network(), o.Dst, c) })
		if err != nil || len(skipped) > 0 {
			t.Fatalf("start: skipped %q: %v", skipped, err)
		}
		return s
	}

	s := start(n, cfg)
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
	var noPort sync.Once
	var noPorts atomic.Int32
	for _, host := range []string{"order.team-a.svc.cluster.local", "10.213.0.6"} {
		for range 50 {
			var wg sync.WaitGroup
			for range 50 {
				wg.Go(func() {
					began := time.Now()
					got, err := fetch(host, "8080")
					if noLocalPort(err) {
						// it did not get as far as the interface: say how the ports stand, and try once more
						noPorts.Add(1)
						noPort.Do(func() { t.Logf("the system had no local port for a connection to %s: %v\n%s", host, err, portState()) })
						began = time.Now()
						got, err = fetch(host, "8080")
					}
					if got != "team-a" || err != nil {
						t.Errorf("one of many to %s answered %q after %s: %v", host, got, time.Since(began), err)
					}
				})
			}
			wg.Wait()
		}
	}
	if n := noPorts.Load(); n > 5 { // now and then is the system's own trouble; more would be ours
		t.Errorf("the system had no local port for %d of 5000 connections", n)
	} else if n > 0 {
		t.Logf("the system had no local port for %d of 5000 connections, which were made again", n)
	}
	// from the same port again, as the system does when it has used them all
	from := &net.TCPAddr{}
	for i := range 5 {
		c, err := (&net.Dialer{Timeout: 5 * time.Second, LocalAddr: from}).Dial("tcp4", "10.213.0.6:8080")
		if err != nil {
			t.Errorf("connection %d from port %d: %v", i+1, from.Port, err)
			break
		}
		from.Port = c.LocalAddr().(*net.TCPAddr).Port
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if b, err := io.ReadAll(c); string(b) != "team-a" || err != nil {
			t.Errorf("connection %d from port %d answered %q: %v", i+1, from.Port, b, err)
		}
		c.Close()
		time.Sleep(200 * time.Millisecond) // until it has ended
	}
	if t.Failed() {
		t.Logf("the service's log:\n%s", serviceLog())
	}
	if got := len(get("order.team-a.svc.cluster.local", "9000")); got != bigAnswer {
		t.Errorf("a large answer has %d bytes, want %d", got, bigAnswer)
	}

	// UDP, by several programs at once
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			for _, m := range []string{"a", strings.Repeat("b", 1200), strings.Repeat("c", 6000)} {
				if got, err := echo("echo.team-a.svc", "5300", fmt.Sprint(i, m)); got != "echo.team-a.svc.cluster.local.:5300 "+fmt.Sprint(i, m) {
					t.Errorf("udp, %d bytes: got %.60q, %v", len(m), got, err)
				}
			}
		})
	}
	wg.Wait()
	// what goes to all computers in a network is not for the cluster; the system
	// sends that to the last address of the network that it has for the interface
	if got := interfaceNetwork(t, s.Interface, cfg.CIDR.Addr().Next()); got != cfg.CIDR {
		t.Errorf("the interface has the network %s, want %s", got, cfg.CIDR)
	}
	_, _ = echo("198.19.255.255", "137", "who is there?")
	if l := n.Errors(); len(l) > 0 {
		t.Errorf("connections failed: %+v", l)
	}

	// namespaces come and go
	if skipped, err := s.SetZones(context.Background(), []string{"cluster.local", "svc", "team-b", "com"}); err != nil || !slices.Equal(skipped, []string{"com"}) {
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
	if _, err := s.SetZones(context.Background(), many); err != nil {
		t.Errorf("many domains: %v", err)
	}
	if got := get("order.team-b.svc.cluster.local", "8080"); got != "team-b" {
		t.Errorf("with many domains: %q", got)
	}

	takeOver(t, s)

	s.Close()
	checkState(t, "after closing", installed)
	if got := get("order.team-a.svc.cluster.local", "8080"); got != "" {
		t.Errorf("still connected after closing: %q", got)
	}

	// another cluster, and back: names must not lead to the one before
	other, otherCfg := serveCluster(t, "other ", addrs, "team-c", "team-a")
	for _, v := range []struct {
		n     *devnet.Network
		cfg   tunctl.Config
		names map[string]string
	}{
		{other, otherCfg, map[string]string{"order": "other team-c", "order.team-a.svc": "other team-a", "order.team-b.svc": ""}},
		{n, cfg, map[string]string{"order": "team-a", "order.team-a.svc": "team-a", "order.team-b.svc": "team-b", "order.team-c.svc": ""}},
		{other, otherCfg, map[string]string{"order": "other team-c", "order.team-a.svc": "other team-a"}},
	} {
		s = start(v.n, v.cfg)
		waitFor(t, "the cluster's names", func() bool { return get(devnet.CheckName, "80") == devnet.CheckReply })
		for name, want := range v.names {
			ok := func() bool { return get(name, "8080") == want }
			if name == "order" { // on Linux, Go looks only every 5 seconds which domains to search
				waitFor(t, "the bare name in the other cluster", ok)
			} else if !ok() {
				t.Errorf("after changing over, %s answered %q, want %q", name, get(name, "8080"), want)
			}
		}
		if err := otherPrograms("order"); err != nil {
			t.Errorf("after changing over, a program with the system's own resolver: %v", err)
		}
		s.Close()
		checkState(t, "after changing over", installed)
	}

	allNamesAtOnce(t, start)
	checkState(t, "after connecting many times", installed)

	// killed in the middle, the service comes back and removes what it left
	s = start(n, cfg)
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
	s = start(n, cfg)
	admin("uninstall")
	s.Close()
	checkState(t, "after uninstalling", clean)
}

// allNamesAtOnce connects again and again: as soon as CheckName is found, which
// is when Theseus says that it is connected, every other name must be found too.
// A domain that is given back afterwards must be gone soon.
func allNamesAtOnce(t *testing.T, start func(*devnet.Network, tunctl.Config) *tunctl.Session) {
	t.Helper()
	var namespaces, names []string
	for i := range 30 {
		ns := fmt.Sprintf("many-%d", i)
		namespaces, names = append(namespaces, ns), append(names, "order."+ns)
	}
	names = append(names, "order.many-0.svc", "order.many-0.svc.cluster.local")
	n, cfg := serveCluster(t, "", devnet.NewAddresses(devnet.DefaultCIDR), namespaces...)
	found := func(name string) bool {
		_, err := net.LookupHost(name)
		return err == nil
	}
	for i := range 20 {
		s := start(n, cfg)
		began := time.Now()
		for !found(devnet.CheckName) {
			if time.Since(began) > 20*time.Second {
				t.Fatalf("connection %d: the cluster's names are not found\n%s", i+1, systemState(t))
			}
			time.Sleep(5 * time.Millisecond)
		}
		first := time.Since(began)
		var missing []string
		for _, name := range names {
			if !found(name) {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			for time.Since(began) < 20*time.Second && !found(missing[0]) {
				time.Sleep(5 * time.Millisecond)
			}
			t.Errorf("connection %d: %s was found after %s, but not %q, the first of them only after %s", i+1, devnet.CheckName, first, missing, time.Since(began))
		}
		if _, err := s.SetZones(context.Background(), slices.DeleteFunc(slices.Clone(cfg.Zones), func(z string) bool { return z == "many-1" || z == "many-7" })); err != nil {
			t.Error(err)
		}
		for began := time.Now(); found("order.many-7"); time.Sleep(20 * time.Millisecond) {
			if time.Since(began) > 5*time.Second {
				t.Errorf("connection %d: a domain that was given back is still used", i+1)
				break
			}
		}
		s.Close()
		waitFor(t, "the cluster's names to be gone", func() bool { return !found(devnet.CheckName) }) // or the next connection finds the ones of this one
	}
}

// takeOver has the service take over networks while it is connected, and give them back.
func takeOver(t *testing.T, s *tunctl.Session) {
	t.Helper()
	if got := get("10.214.0.9", "8080"); got != "" { // which macOS remembers as a route of its own
		t.Errorf("a network that was not taken over yet answered %q", got)
	}
	existing, err := routes(0)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.214.0.0/16"), netip.MustParsePrefix("10.215.0.1/32")}
	used := slices.IndexFunc(existing, func(p netip.Prefix) bool {
		return tunctl.ValidateNetwork(p) == nil && !p.Overlaps(devnet.DefaultCIDR) && !p.Overlaps(netip.MustParsePrefix("10.212.0.0/14"))
	})
	if used >= 0 { // the computer's own network
		want = append(want, existing[used])
	}
	check := func(when string, skipped []tunctl.SkippedRoute, err error) {
		t.Helper()
		if err != nil || len(skipped) != len(want)-2 || len(skipped) > 0 && (skipped[0].Network != want[2] || !skipped[0].Used.IsValid()) {
			t.Errorf("%s: skipped %+v, %v", when, skipped, err)
		}
	}
	skipped, err := s.SetRoutes(context.Background(), want)
	check("taking networks over", skipped, err)
	for _, ip := range []string{"10.214.0.9", "10.215.0.1"} {
		if got := get(ip, "8080"); got != "team-a" {
			t.Errorf("%s answered %q", ip, got)
		}
	}
	// those that are used by now must not be taken for someone else's
	skipped, err = s.SetRoutes(context.Background(), want)
	check("the same networks again", skipped, err)
	if got := get("10.214.0.9", "8080"); got != "team-a" {
		t.Errorf("the same networks again: got %q", got)
	}
	if skipped, err := s.SetRoutes(context.Background(), nil); err != nil || len(skipped) != 0 {
		t.Errorf("giving networks back: %+v %v", skipped, err)
	}
	for _, ip := range []string{"10.214.0.9", "10.215.0.1"} {
		if got := get(ip, "8080"); got != "" {
			t.Errorf("%s, which was given back, answered %q", ip, got)
		}
	}
	if got := get("10.213.0.6", "8080"); got != "team-a" {
		t.Errorf("a network that stays: %q", got)
	}
}

// serveCluster makes up a cluster whose pods say its name and their namespace,
// and answers DNS queries for it. The first namespace is the current one.
func serveCluster(t *testing.T, name string, addrs *devnet.Addresses, namespaces ...string) (*devnet.Network, tunctl.Config) {
	t.Helper()
	c := &madeUpCluster{name: name, kc: fake.NewClientset()}
	for _, ns := range namespaces {
		for _, o := range []runtime.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, madeUpService(ns), madeUpPod(ns), madeUpUDPService(ns), madeUpPodAt(ns, "10.214.0.9"), madeUpPodAt(ns, "10.215.0.1")} {
			if err := c.kc.Tracker().Add(o); err != nil {
				t.Fatal(err)
			}
		}
	}
	n := devnet.New(devnet.Options{Namespace: namespaces[0], SearchDomain: hostOS.GOOS != "darwin", Upstream: devnet.SystemDNS, Addresses: addrs, Scope: name, Relay: answerPackets,
		Cluster: func(context.Context) (devnet.Cluster, error) { return c, nil }})
	zones, err := n.Zones(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	pc, l := listenDNS(t)
	go n.ServeDNS(pc)
	go n.ServeDNSOverTCP(l)
	return n, tunctl.Config{CIDR: addrs.CIDR, Routes: []netip.Prefix{netip.MustParsePrefix("10.213.0.0/16")}, Zones: zones,
		DNSPort: pc.LocalAddr().(*net.UDPAddr).Port, Search: namespaces[0] + ".svc.cluster.local"}
}

// answerPackets is a relay that sends each packet back, after where it went.
func answerPackets(_ context.Context, network, addr string, conn io.ReadWriteCloser) error {
	if network != "udp" {
		return fmt.Errorf("%s to %s does not need a relay", network, addr)
	}
	c, buf := packets.Conn{Conn: conn.(net.Conn)}, make([]byte, packets.MaxSize)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil
		}
		if _, err := c.Write(append([]byte(addr+" "), buf[:n]...)); err != nil {
			return nil
		}
	}
}

// echo sends a packet and returns the answer. It tries again, as UDP may lose some.
func echo(host, port, m string) (string, error) {
	c, err := net.DialTimeout("udp4", net.JoinHostPort(host, port), 5*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	buf := make([]byte, packets.MaxSize)
	for range 3 {
		if _, err = io.WriteString(c, m); err != nil {
			return "", err
		}
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		var n int
		if n, err = c.Read(buf); err == nil {
			return string(buf[:n]), nil
		}
	}
	return "", err
}

// interfaceNetwork returns the network that the system has for an address of an interface.
func interfaceNetwork(t *testing.T, name string, addr netip.Addr) netip.Prefix {
	t.Helper()
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr() == addr {
			return p.Masked()
		}
	}
	t.Fatalf("interface %s does not have the address %s: %v", name, addr, addrs)
	return netip.Prefix{}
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
type madeUpCluster struct {
	name string
	kc   *fake.Clientset
}

func (c *madeUpCluster) Kube() kubernetes.Interface { return c.kc }

func (c *madeUpCluster) PortForward(_ context.Context, pod kstream.Pod, port int, conn io.ReadWriteCloser) error {
	body := c.name + pod.Namespace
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

func madeUpUDPService(ns string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "echo"}, Spec: corev1.ServiceSpec{
		ClusterIP: "10.96.0.2", Selector: map[string]string{"app": "order"}, Ports: []corev1.ServicePort{{Name: "echo", Port: 5300, Protocol: corev1.ProtocolUDP}}}}
}

func madeUpPod(ns string) *corev1.Pod {
	ip := "10.213.0.6"
	if ns == "team-b" {
		ip = "10.213.0.7"
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "order-1", Labels: map[string]string{"app": "order"}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
}

// madeUpPodAt is a pod of no Service.
func madeUpPodAt(ns, ip string) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "at-" + ip}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip}}
}
