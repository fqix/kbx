package devnet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/fqix/theseus/internal/kstream"
)

type fakeCluster struct {
	kc      *fake.Clientset
	forward func(pod kstream.Pod, port int) error
	went    []string // where the connections went
}

func (c *fakeCluster) Kube() kubernetes.Interface { return c.kc }

func (c *fakeCluster) PortForward(_ context.Context, pod kstream.Pod, port int, _ io.ReadWriteCloser) error {
	c.went = append(c.went, fmt.Sprintf("%s:%d", pod.Name, port))
	if c.forward != nil {
		return c.forward(pod, port)
	}
	return nil
}

func service(ns, name string, mod func(*corev1.Service)) *corev1.Service {
	s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec: corev1.ServiceSpec{ClusterIP: "10.96.0.1", Selector: map[string]string{"app": name}, Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromInt32(3000)}}}}
	if mod != nil {
		mod(s)
	}
	return s
}

func pod(ns, name, app, ip string, mod func(*corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID("uid-" + name), Labels: map[string]string{"app": app}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
	if mod != nil {
		mod(p)
	}
	return p
}

func namespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

// newNetwork has the current namespace "shop"; "dev" and "app" are named like public domains.
func newNetwork(t *testing.T, public ...string) (*Network, *fakeCluster, *atomic.Int32) {
	t.Helper()
	c := &fakeCluster{kc: fake.NewClientset(
		namespace("shop"), namespace("dev"), namespace("app"), namespace("backend"),
		service("shop", "order", nil), pod("shop", "order-1", "order", "10.244.0.5", nil), pod("shop", "order-2", "order", "10.244.0.6", nil),
		service("dev", "order", nil), pod("dev", "order-dev", "order", "10.244.0.7", nil),
		service("backend", "mysql", func(s *corev1.Service) {
			s.Spec.ClusterIP, s.Spec.Ports = corev1.ClusterIPNone, nil
		}),
		pod("backend", "mysql-0", "mysql", "10.244.0.8", func(p *corev1.Pod) { p.Spec.Hostname, p.Spec.Subdomain = "mysql-0", "mysql" }),
		service("backend", "outside", func(s *corev1.Service) { s.Spec.ClusterIP, s.Spec.Selector = "10.96.0.9", nil }),
	)}
	var asked atomic.Int32
	n := New(Options{Namespace: "shop", PublicNamespaces: public,
		Cluster: func(context.Context) (Cluster, error) { return c, nil },
		Upstream: func(_ context.Context, network string, q []byte) ([]byte, error) {
			asked.Add(1)
			if network == "tcp" { // an answer too long for UDP
				return make([]byte, 5000), nil
			}
			return append([]byte("upstream:"), q...), nil
		}})
	if _, err := n.Zones(context.Background()); err != nil {
		t.Fatal(err)
	}
	return n, c, &asked
}

// resolve asks for a name as programs do: an address, "none" when the name
// does not exist, "empty" without an answer of this type, or "upstream".
func resolve(t *testing.T, n *Network, name string, typ dnsmessage.Type) string {
	t.Helper()
	q := dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name + "."), Type: typ, Class: dnsmessage.ClassINET}}}
	b, err := q.Pack()
	if err != nil {
		t.Fatal(err)
	}
	b = n.Answer(context.Background(), "udp", b)
	if strings.HasPrefix(string(b), "upstream:") {
		return "upstream"
	}
	var m dnsmessage.Message
	if err := m.Unpack(b); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	switch {
	case m.ID != 7 || !m.Response:
		t.Fatalf("%s: %+v", name, m.Header)
	case m.RCode == dnsmessage.RCodeServerFailure:
		return "failed"
	case m.RCode == dnsmessage.RCodeNameError:
		return "none"
	case len(m.Answers) == 0:
		return "empty"
	}
	return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A).String()
}

func TestNames(t *testing.T) {
	n, _, _ := newNetwork(t)
	const a = dnsmessage.TypeA
	order := resolve(t, n, "order", a)
	if ip, err := netip.ParseAddr(order); err != nil || !DefaultCIDR.Contains(ip) {
		t.Fatalf("order is %s", order)
	}
	mysql, mysql0 := resolve(t, n, "mysql.backend", a), resolve(t, n, "mysql-0.mysql.backend", a)
	if mysql == mysql0 || mysql == order {
		t.Errorf("not different: %s %s %s", order, mysql, mysql0)
	}
	dev := resolve(t, n, "order.dev.svc", a)
	if dev == order || !strings.HasPrefix(dev, "198.19.") {
		t.Errorf("order.dev.svc is %s", dev)
	}
	for name, want := range map[string]string{
		"order":                                   order,
		"ORDER.shop":                              order,
		"order.shop.svc":                          order,
		"order.shop.svc.cluster.local":            order,
		"order.dev.svc.cluster.local":             dev,
		"mysql-0.mysql.backend.svc":               mysql0,
		"mysql-0.mysql.backend.svc.cluster.local": mysql0,
		"nope":                              "none",
		"nope.shop":                         "upstream", // the namespace may also be a domain in the company
		"nope.shop.svc":                     "none",
		"mysql-1.mysql.backend.svc":         "none",
		"order.nowhere.svc.cluster.local":   "none",
		"order.svc":                         "none",
		"svc":                               "none",
		"cluster.local":                     "none",
		"10-244-0-5.shop.pod.cluster.local": "none",
		"_http._tcp.order.shop.svc":         "none",
		"order.dev":                         "upstream", // could pass for a public site
		"order.nowhere":                     "upstream",
		"www.example.com":                   "upstream",
		"a.b.c.example.com":                 "upstream",
	} {
		if got := resolve(t, n, name, a); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	// no IPv6: empty, so that programs go on with the IPv4 address
	if got := resolve(t, n, "order", dnsmessage.TypeAAAA); got != "empty" {
		t.Errorf("AAAA: %s", got)
	}

	// the user picked dev
	n, _, _ = newNetwork(t, "dev")
	if got := resolve(t, n, "order.dev", a); !strings.HasPrefix(got, "198.19.") {
		t.Errorf("order.dev when picked: %s", got)
	}
	if got := resolve(t, n, "web.dev", a); got != "upstream" {
		t.Errorf("web.dev when dev is picked: %s", got)
	}
	if got := resolve(t, n, CheckName, a); got != "198.19.0.2" {
		t.Errorf("%s: %s", CheckName, got)
	}
	n.opts.Hosts = []string{"order.dev"}
	if got := resolve(t, n, "order.dev", a); got != "upstream" {
		t.Errorf("the API server's name: %s", got)
	}
	if n.Answer(context.Background(), "udp", []byte("junk")) != nil {
		t.Error("answered junk")
	}
}

func TestZones(t *testing.T) {
	ctx := context.Background()
	n, c, _ := newNetwork(t)
	z, err := n.Zones(ctx)
	if want := []string{"backend", "cluster.local", "order", "shop", "svc"}; err != nil || !slices.Equal(z, want) {
		t.Errorf("%v %v, want %v", z, err, want)
	}
	n, _, _ = newNetwork(t, "dev")
	if z, _ = n.Zones(ctx); !slices.Contains(z, "dev") || slices.Contains(z, "app") {
		t.Errorf("with dev picked: %v", z)
	}
	// a user who may not list namespaces has the current and the picked ones
	c.kc.PrependReactor("list", "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "namespaces"}, "", errors.New("no"))
	})
	n = New(Options{Namespace: "shop", PublicNamespaces: []string{"dev"}, Cluster: func(context.Context) (Cluster, error) { return c, nil }})
	z, err = n.Zones(ctx)
	if want := []string{"cluster.local", "dev", "order", "shop", "svc"}; err != nil || !slices.Equal(z, want) {
		t.Errorf("without namespaces: %v %v, want %v", z, err, want)
	}
}

type nopConn struct{ closed atomic.Bool }

func (*nopConn) Read([]byte) (int, error)    { return 0, io.EOF }
func (*nopConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *nopConn) Close() error              { c.closed.Store(true); return nil }

func TestConnect(t *testing.T) {
	ctx := context.Background()
	n, c, _ := newNetwork(t)
	connect := func(addr string, port uint16) error {
		t.Helper()
		var conn nopConn
		err := n.Connect(ctx, "tcp", netip.AddrPortFrom(netip.MustParseAddr(addr), port), &conn)
		if !conn.closed.Load() {
			t.Error("the connection was left open")
		}
		return err
	}
	a := func(name string) string { return resolve(t, n, name, dnsmessage.TypeA) }
	for _, x := range []struct {
		addr string
		port uint16
		want string // where it goes, or the error
	}{
		{a("order"), 8080, "order-1:3000"},
		{a("order"), 8080, "order-2:3000"}, // in turn
		{a("order.dev.svc"), 8080, "order-dev:3000"},
		{a("mysql.backend"), 3306, "mysql-0:3306"}, // headless: any port of the pod
		{a("mysql-0.mysql.backend"), 3306, "mysql-0:3306"},
		{"10.244.0.7", 3000, "order-dev:3000"}, // a pod's own address
		{a("order"), 81, "service order has no port 81"},
		{a("outside.backend"), 8080, "service outside has no selector"},
		{"10.244.9.9", 80, "no running pod or service has the address 10.244.9.9"},
	} {
		c.went = nil
		err := connect(x.addr, x.port)
		if got := strings.Join(c.went, ","); err == nil && got != x.want || err != nil && !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s:%d went to %q: %v; want %s", x.addr, x.port, got, err, x.want)
		}
	}
	if e := n.Errors(); len(e) != 3 || e[2].Target != "order.shop:81" || !strings.Contains(e[2].Error, "no port 81") {
		t.Errorf("errors: %+v", e)
	}
	if l := n.Connections(); len(l) != 0 {
		t.Errorf("connections left: %+v", l)
	}
}

// A Service's own address, and a pod that was replaced since it was listed.
func TestConnectAgain(t *testing.T) {
	ctx := context.Background()
	c := &fakeCluster{kc: fake.NewClientset(service("shop", "order", nil), pod("shop", "old", "order", "10.244.0.5", nil))}
	n := New(Options{Namespace: "shop", Cluster: func(context.Context) (Cluster, error) { return c, nil }})
	dst := netip.MustParseAddrPort("10.96.0.1:8080")
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err != nil {
		t.Fatal(err)
	}
	c.forward = func(p kstream.Pod, _ int) error {
		if p.Name == "old" {
			return &kstream.ConnectError{Pod: p, Err: errors.New("not found")}
		}
		if l := n.Connections(); len(l) != 1 || l[0].Pod != "new" || l[0].Target != dst.String() {
			t.Errorf("connections: %+v", l)
		}
		return nil
	}
	pods := c.kc.CoreV1().Pods("shop")
	if err := errors.Join(pods.Delete(ctx, "old", metav1.DeleteOptions{}), func() error {
		_, err := pods.Create(ctx, pod("shop", "new", "order", "10.244.0.6", nil), metav1.CreateOptions{})
		return err
	}()); err != nil {
		t.Fatal(err)
	}
	c.went = nil
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err != nil || strings.Join(c.went, ",") != "old:3000,new:3000" {
		t.Errorf("went to %v: %v", c.went, err)
	}
	// the same pod is not tried twice
	c.forward = func(p kstream.Pod, _ int) error { return &kstream.ConnectError{Pod: p, Err: errors.New("down")} }
	c.went = nil
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err == nil || len(c.went) != 1 {
		t.Errorf("went to %v: %v", c.went, err)
	}
}

// Connections to a pod's own address do not each ask the cluster where it is.
func TestByIPAsksOnce(t *testing.T) {
	ctx := context.Background()
	n, c, _ := newNetwork(t)
	c.kc.ClearActions()
	for _, dst := range []string{"10.244.0.7:3000", "10.96.0.9:80", "10.244.9.9:80"} {
		for range 20 {
			_ = n.Connect(ctx, "tcp", netip.MustParseAddrPort(dst), &nopConn{})
		}
	}
	// two at most for the owner of each address, and two for the Services and pods of backend
	if l := len(c.kc.Actions()); l > 8 {
		t.Errorf("%d requests for 60 connections: %v", l, c.kc.Actions())
	}
	// a pod that takes over the address in another namespace is found
	if err := c.kc.CoreV1().Pods("dev").Delete(ctx, "order-dev", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.kc.CoreV1().Pods("backend").Create(ctx, pod("backend", "moved", "x", "10.244.0.7", nil), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	c.forward = func(p kstream.Pod, _ int) error {
		if p.Name == "order-dev" {
			return &kstream.ConnectError{Pod: p, Err: errors.New("not found")}
		}
		return nil
	}
	c.went = nil
	if err := n.Connect(ctx, "tcp", netip.MustParseAddrPort("10.244.0.7:3000"), &nopConn{}); err != nil || strings.Join(c.went, ",") != "order-dev:3000,moved:3000" {
		t.Errorf("went to %v: %v", c.went, err)
	}
}

// Many queries at once list a namespace only once.
func TestCache(t *testing.T) {
	n, c, _ := newNetwork(t)
	time.Sleep(10 * time.Millisecond)
	c.kc.ClearActions()
	done := make(chan string)
	for range 50 {
		go func() { done <- resolve(t, n, "mysql.backend.svc", dnsmessage.TypeA) }()
	}
	first := <-done
	for range 49 {
		if got := <-done; got != first {
			t.Errorf("%s and %s", got, first)
		}
	}
	if l := len(c.kc.Actions()); l != 2 {
		t.Errorf("%d requests, want 2: %v", l, c.kc.Actions())
	}
	// a Service created a moment ago is found
	if _, err := c.kc.CoreV1().Services("backend").Create(context.Background(), service("backend", "redis", nil), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(cacheMissFor)
	if got := resolve(t, n, "redis.backend", dnsmessage.TypeA); !strings.HasPrefix(got, "198.19.") {
		t.Errorf("a new Service: %s", got)
	}
	// and a cluster that does not answer is an error, not a missing name
	c.kc.PrependReactor("list", "services", func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("down") })
	if got := resolve(t, n, "order.dev.svc", dnsmessage.TypeA); got != "failed" {
		t.Errorf("cluster down: %s", got)
	}
}

// A login or a slow server does not end with the query that waited for it.
func TestCacheOutlivesQuery(t *testing.T) {
	n, c, _ := newNetwork(t)
	asked, answer := make(chan context.Context, 1), make(chan struct{})
	n.opts.Cluster = func(ctx context.Context) (Cluster, error) {
		asked <- ctx
		<-answer
		return c, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := n.namespace(ctx, "backend", cacheFor); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if err := (<-asked).Err(); err != nil {
		t.Errorf("the request ended with the query: %v", err)
	}
	close(answer)
	in, err := n.namespace(context.Background(), "backend", cacheFor)
	if err != nil || in.services["mysql"] == nil {
		t.Errorf("%v %v", in, err)
	}
	if len(asked) != 0 {
		t.Error("asked twice")
	}
}

// Programs keep addresses for a while: in the next cluster they must not mean another Service.
func TestAddressesOfAnotherCluster(t *testing.T) {
	a := NewAddresses(DefaultCIDR)
	first, _, _ := newNetwork(t)
	first.opts.Addresses, first.opts.Scope = a, "one"
	second, c, _ := newNetwork(t)
	second.opts.Addresses, second.opts.Scope = a, "two"
	old := resolve(t, first, "order", dnsmessage.TypeA)
	if now := resolve(t, second, "order", dnsmessage.TypeA); now == old {
		t.Errorf("both clusters use %s", now)
	}
	err := second.Connect(context.Background(), "tcp", netip.AddrPortFrom(netip.MustParseAddr(old), 8080), &nopConn{})
	if err == nil || !strings.Contains(err.Error(), "another cluster") || len(c.went) != 0 {
		t.Errorf("%v, went to %v", err, c.went)
	}
	if again := resolve(t, first, "order", dnsmessage.TypeA); again != old {
		t.Errorf("order was %s and is now %s", old, again)
	}
}

// Users who may not look in the whole cluster find addresses in the current namespace.
func TestByIPForbidden(t *testing.T) {
	n, c, _ := newNetwork(t)
	c.kc.PrependReactor("list", "*", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() == "" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: a.GetResource().Resource}, "", errors.New("no"))
		}
		return false, nil, nil
	})
	for addr, want := range map[string]string{"10.244.0.5:3000": "order-1:3000", "10.96.0.1:8080": "order-2:3000", "10.244.0.7:3000": "no running pod or service has the address"} {
		c.went = nil
		n.turn.Store(1)
		err := n.Connect(context.Background(), "tcp", netip.MustParseAddrPort(addr), &nopConn{})
		if got := strings.Join(c.went, ","); err == nil && got != want || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s went to %q: %v", addr, got, err)
		}
	}
}

func TestServeDNSOverTCP(t *testing.T) {
	n, _, _ := newNetwork(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go n.ServeDNSOverTCP(l)
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", l.Addr().String())
	}}
	if ips, err := r.LookupHost(context.Background(), "order.shop.svc.cluster.local"); err != nil || len(ips) != 1 {
		t.Errorf("%v %v", ips, err)
	}
	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("www.example.com."), Type: dnsmessage.TypeTXT, Class: dnsmessage.ClassINET}}}
	b, _ := q.Pack()
	if err := writeMessage(c, b); err != nil {
		t.Fatal(err)
	}
	if b, err := readMessage(c); err != nil || len(b) != 5000 {
		t.Errorf("%d bytes: %v", len(b), err)
	}
}

func TestServeDNS(t *testing.T) {
	n, _, _ := newNetwork(t)
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go n.ServeDNS(pc)
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp4", pc.LocalAddr().String())
	}}
	ips, err := r.LookupHost(context.Background(), "order.shop.svc.cluster.local")
	if err != nil || len(ips) != 1 || !strings.HasPrefix(ips[0], "198.19.") {
		t.Errorf("%v %v", ips, err)
	}
}

// What port forwarding cannot carry goes through the relay, by the name that the cluster knows.
func TestRelayed(t *testing.T) {
	ctx := context.Background()
	n, c, _ := newNetwork(t)
	for _, s := range []*corev1.Service{
		service("backend", "dns", func(s *corev1.Service) {
			s.Spec.Ports = []corev1.ServicePort{{Port: 53, Protocol: corev1.ProtocolUDP}}
		}),
		service("backend", "other", func(s *corev1.Service) {
			s.Spec.Type, s.Spec.ExternalName, s.Spec.Selector, s.Spec.Ports, s.Spec.ClusterIP = corev1.ServiceTypeExternalName, "db.example.com", nil, nil, ""
		}),
	} {
		if _, err := c.kc.CoreV1().Services("backend").Create(ctx, s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	var went []string
	n.opts.Relay = func(_ context.Context, network, addr string, _ io.ReadWriteCloser) error {
		went = append(went, network+" "+addr)
		return nil
	}
	for _, tt := range []struct {
		network, name string
		port          uint16
		want          string // where it goes, or the error
	}{
		{"udp", "dns.backend", 53, "udp dns.backend.svc.cluster.local.:53"},
		{"tcp", "dns.backend", 53, "pod"}, // as before: the pods may have it
		{"udp", "order", 8080, "service order has no port 8080 for UDP"},
		{"udp", "mysql-0.mysql.backend", 53, "udp mysql-0.mysql.backend.svc.cluster.local.:53"},
		{"tcp", "outside.backend", 8080, "tcp outside.backend.svc.cluster.local.:8080"},
		{"tcp", "outside.backend", 1, "service outside has no port 1 for TCP"},
		{"tcp", "other.backend", 5432, "tcp other.backend.svc.cluster.local.:5432"},
		{"udp", "10.244.0.5", 5000, "udp 10.244.0.5:5000"},
		{"tcp", "10.244.0.5", 5000, "pod"},
		{"tcp", "10.96.0.9", 8080, "tcp outside.backend.svc.cluster.local.:8080"},
		{"tcp", "10.50.0.1", 22, "tcp 10.50.0.1:22"}, // such as a database next to the cluster
	} {
		ip := tt.name
		if _, err := netip.ParseAddr(ip); err != nil {
			ip = resolve(t, n, tt.name, dnsmessage.TypeA)
		}
		went = nil
		err := n.Connect(ctx, tt.network, netip.AddrPortFrom(netip.MustParseAddr(ip), tt.port), &nopConn{})
		got := strings.Join(went, ",")
		if got == "" {
			got = "pod"
			if err != nil && strings.Contains(tt.want, " has no port ") {
				got = err.Error()
			}
		}
		if got != tt.want {
			t.Errorf("%s %s:%d went to %s, want %s (%v)", tt.network, tt.name, tt.port, got, tt.want, err)
		}
	}

	// an address from before, when another Theseus gave it out
	went = nil
	if err := n.Connect(ctx, "udp", netip.MustParseAddrPort("198.19.200.1:53"), &nopConn{}); err == nil || len(went) != 0 || !strings.Contains(err.Error(), "no name has this address") {
		t.Errorf("an unknown virtual address: %v %v", err, went)
	}
	// a pod with a name of its own but without the Service for it
	if _, err := c.kc.CoreV1().Pods("backend").Create(ctx, pod("backend", "db-0", "db", "10.244.0.9", func(p *corev1.Pod) { p.Spec.Hostname, p.Spec.Subdomain = "db-0", "db" }), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	n.cache = memo[string, contents]{load: n.list}
	ip := resolve(t, n, "db-0.db.backend", dnsmessage.TypeA)
	if err := n.Connect(ctx, "udp", netip.AddrPortFrom(netip.MustParseAddr(ip), 53), &nopConn{}); err != nil || strings.Join(went, ",") != "udp 10.244.0.9:53" {
		t.Errorf("a pod without a Service: %v %v", err, went)
	}

	// the cluster is away for a moment, which says nothing about the pod
	dst := netip.AddrPortFrom(netip.MustParseAddr("10.244.0.7"), 3000)
	c.forward = func(p kstream.Pod, _ int) error {
		return &kstream.ConnectError{Pod: p, Err: errors.New("dial tcp 10.0.0.1:6443: connect: connection refused")}
	}
	went = nil
	for range 2 {
		if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err == nil || len(went) != 0 {
			t.Errorf("without the cluster: %v %v", err, went)
		}
	}

	// a program that only listens on the pod's address
	c.forward = func(kstream.Pod, int) error {
		return errors.New("port 3000 of pod: failed to connect to localhost:3000: connection refused")
	}
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err == nil || len(went) != 0 {
		t.Errorf("the first time: %v %v", err, went)
	}
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err != nil || strings.Join(went, ",") != "tcp 10.244.0.7:3000" {
		t.Errorf("the second time: %v %v", err, went)
	}
	// without a relay, port forwarding is tried again
	n.opts.Relay = func(context.Context, string, string, io.ReadWriteCloser) error {
		return errors.New("not allowed to create pods")
	}
	c.forward = nil
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err == nil {
		t.Error("no error from the relay")
	}
	if err := n.Connect(ctx, "tcp", dst, &nopConn{}); err != nil {
		t.Errorf("after the relay failed: %v", err)
	}
}
