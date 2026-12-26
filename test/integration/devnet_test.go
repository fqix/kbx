//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/access"
	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/devnet"
	"github.com/fqix/theseus/internal/kubeimport"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/packets"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/tunctl"
)

const devnetNS = "theseus-it-devnet"

type devnetCluster struct{ *cluster.Clients }

func (c devnetCluster) Kube() kubernetes.Interface { return c.Clients.Kube }

// TestDevNetwork reaches Services and pods by the names and addresses that
// programs in the cluster use, without the virtual interface. Where
// theseus-tun is installed, it does the same as any program would.
func TestDevNetwork(t *testing.T) {
	c, err := secret.NewCipher(make([]byte, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(t.TempDir(), c)
	core := service.NewCore(service.Options{Store: st, Home: t.TempDir()})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	podIP, clusterIP := setupDevnetNS(ctx, t)
	urls := []string{
		"http://web:8080/", "http://web." + devnetNS + ":8080/", "http://web." + devnetNS + ".svc:8080/",
		"http://web." + devnetNS + ".svc.cluster.local:8080/", "http://web-0.pods." + devnetNS + ":3000/",
	}

	cfg, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	f := cluster.NewFactory(cfg, cluster.Options{Secrets: st})
	defer f.Close()
	for _, conn := range cfg.Connections {
		t.Run(string(conn.Mode), func(t *testing.T) {
			cl, err := f.Get(conn.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := cl.Warm(ctx); err != nil {
				t.Fatal(err)
			}
			n := devnet.New(devnet.Options{Namespace: devnetNS, Upstream: devnet.SystemDNS,
				Cluster: func(context.Context) (devnet.Cluster, error) { return devnetCluster{cl}, nil }})
			zones, err := n.Zones(ctx)
			if err != nil || !strings.Contains(strings.Join(zones, " "), devnetNS) {
				t.Fatalf("zones %v: %v", zones, err)
			}
			hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				host, port, _ := net.SplitHostPort(addr)
				ip, err := netip.ParseAddr(host)
				if err != nil {
					if ip, err = answer(ctx, n, host); err != nil {
						return nil, err
					}
				}
				ours, theirs := tcpPair(t)
				go func() {
					_ = n.Connect(context.Background(), "tcp", netip.MustParseAddrPort(net.JoinHostPort(ip.String(), port)), theirs)
				}()
				return ours, nil
			}}}
			for _, u := range append(urls, "http://"+podIP+":3000/", "http://"+clusterIP+":8080/") {
				if err := getEcho(ctx, hc, u); err != nil {
					t.Errorf("%s: %v (%+v)", u, err, n.Errors())
				}
			}
		})
	}

	// what port forwarding cannot carry: UDP, and a Service without a selector
	t.Run("relay", func(t *testing.T) {
		cl, err := f.Get(cfg.Connections[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		a := access.New(access.Options{Namespace: devnetNS, Image: env(t, "THESEUS_IT_RELAY_IMAGE"), User: "It's me", ID: "it",
			Cluster: func(context.Context) (access.Cluster, error) { return devnetCluster{cl}, nil }})
		n := devnet.New(devnet.Options{Namespace: devnetNS, Upstream: devnet.SystemDNS, Relay: a.Carry,
			Cluster: func(context.Context) (devnet.Cluster, error) { return devnetCluster{cl}, nil }})
		if _, err := n.Zones(ctx); err != nil {
			t.Fatal(err)
		}
		dns, err := answer(ctx, n, "kube-dns.kube-system.svc")
		if err != nil {
			t.Fatal(err)
		}
		q := dnsmessage.Message{Header: dnsmessage.Header{ID: 1, RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName("web." + devnetNS + ".svc.cluster.local."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
		b, _ := q.Pack()
		for range 3 {
			begin := time.Now()
			ours, theirs := tcpPair(t)
			go func() { _ = n.Connect(ctx, "udp", netip.AddrPortFrom(dns, 53), theirs) }()
			_ = ours.SetDeadline(time.Now().Add(time.Minute))
			p, buf := packets.Conn{Conn: ours}, make([]byte, packets.MaxSize)
			_, _ = p.Write(b)
			size, err := p.Read(buf)
			var m dnsmessage.Message
			if err == nil {
				err = m.Unpack(buf[:size])
			}
			if err != nil || len(m.Answers) != 1 || netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A).String() != clusterIP {
				t.Errorf("DNS over UDP: %+v, %v (%+v)", m, err, n.Errors())
			}
			ours.Close()
			t.Logf("answered after %s", time.Since(begin))
		}
		ip, err := answer(ctx, n, "outside")
		if err != nil {
			t.Fatal(err)
		}
		hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
			ours, theirs := tcpPair(t)
			go func() { _ = n.Connect(ctx, "tcp", netip.AddrPortFrom(ip, 3000), theirs) }()
			return ours, nil
		}}}
		for deadline := time.Now().Add(20 * time.Second); ; { // the nodes may not know the new Service yet
			if err = getEcho(ctx, hc, "http://outside:3000/"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("a Service without a selector: %v (%+v)", err, n.Errors())
			}
		}
		if st := a.Status(); st.State != access.On || !strings.HasPrefix(st.Pod, "theseus-network-it-s-me-") {
			t.Errorf("status %+v", st)
		}
		if err := a.Close(); err != nil {
			t.Error(err)
		}
		if l, err := cl.Kube.CoreV1().Pods(devnetNS).List(ctx, metav1.ListOptions{LabelSelector: "theseus.fqix.io/network"}); err != nil || len(l.Items) != 0 {
			t.Errorf("left: %d pods, %v", len(l.Items), err)
		}
	})

	t.Run("theseus-tun", func(t *testing.T) {
		if r, err := tunctl.Status(tunctl.Socket); err != nil || r.Version != tunctl.Version {
			t.Skipf("theseus-tun is not installed: %+v %v", r, err)
		}
		b := service.NewBrowseService(core)
		defer b.ServiceShutdown()
		dev := service.NewDevService(core, b)
		for _, conn := range cfg.Connections {
			if err := dev.Start(ctx, service.DevNetwork{ConnID: conn.ID, Namespace: devnetNS}); err != nil {
				t.Fatalf("%s: %v", conn.Mode, err)
			}
			st := dev.Status()
			t.Logf("%s: networks %+v, left out %+v, missing %+v", conn.Mode, st.Networks, st.LeftOut, st.Missing)
			if len(st.Networks) != 2 || st.Networks[0].Kind != "pods" || st.Networks[1].Kind != "services" || len(st.LeftOut) != 0 || len(st.Missing) != 0 {
				t.Errorf("%s: networks %+v, left out %+v, missing %+v", conn.Mode, st.Networks, st.LeftOut, st.Missing)
			}
			hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for _, u := range append(urls, "http://"+podIP+":3000/", "http://"+clusterIP+":8080/") {
				if err := getEchoSoon(ctx, hc, u); err != nil {
					t.Errorf("%s: %s: %v (%+v)", conn.Mode, u, err, dev.Status().Failures)
				}
			}
			dev.Stop()
		}
	})
}

// TestDevNetworkLimited uses the cluster network as users who may only see one
// namespace, with and without the permission to forward ports and to create pods.
func TestDevNetworkLimited(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	kc := hostClient(t)
	podIP, clusterIP := setupDevnetNS(ctx, t)
	c, err := secret.NewCipher(make([]byte, secret.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(t.TempDir(), c)
	core := service.NewCore(service.Options{Store: st, Home: t.TempDir()})
	if err := service.NewAppService(core).SaveSettings(model.AppSettings{RelayImage: env(t, "THESEUS_IT_RELAY_IMAGE")}); err != nil {
		t.Fatal(err)
	}
	conns := service.NewConnectionService(core)
	cands, err := kubeimport.ParseFile(env(t, "THESEUS_IT_HOST_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	see := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods", "services"}, Verbs: []string{"get", "list"}}
	forward := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods/portforward"}, Verbs: []string{"create"}}
	relay := rbacv1.PolicyRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"create", "delete"}}
	for name, rules := range map[string][]rbacv1.PolicyRule{"see": {see}, "forward": {see, forward}, "relay": {see, forward, relay}} {
		meta := metav1.ObjectMeta{Name: name, Namespace: devnetNS}
		_, err1 := kc.CoreV1().ServiceAccounts(devnetNS).Create(ctx, &corev1.ServiceAccount{ObjectMeta: meta}, metav1.CreateOptions{})
		_, err2 := kc.RbacV1().Roles(devnetNS).Create(ctx, &rbacv1.Role{ObjectMeta: meta, Rules: rules}, metav1.CreateOptions{})
		_, err3 := kc.RbacV1().RoleBindings(devnetNS).Create(ctx, &rbacv1.RoleBinding{ObjectMeta: meta, RoleRef: rbacv1.RoleRef{Kind: "Role", Name: name},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: devnetNS}}}, metav1.CreateOptions{})
		tok, err4 := kc.CoreV1().ServiceAccounts(devnetNS).CreateToken(ctx, name, &authv1.TokenRequest{}, metav1.CreateOptions{})
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		for _, x := range cands {
			if x.ContextName == env(t, "THESEUS_IT_HOST_CONTEXT") {
				conn := x.Connection
				conn.Name, conn.Cluster.Auth = name, model.AuthConfig{Type: model.AuthToken}
				if _, err := conns.Save(service.SaveInput{Connection: conn, Token: tok.Status.Token}); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	cfg, err := st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	dev := service.NewDevService(core, b)
	if s := dev.Status(); s.Service != "ready" {
		t.Skipf("theseus-tun is not installed: %s", s.Service)
	}
	for _, conn := range cfg.Connections {
		t.Run(conn.Name, func(t *testing.T) {
			if err := dev.Start(ctx, service.DevNetwork{ConnID: conn.ID, Namespace: devnetNS}); err != nil {
				t.Fatal(err)
			}
			defer dev.Stop()
			s := dev.Status()
			t.Logf("networks %+v, left out %+v, missing %+v", s.Networks, s.LeftOut, s.Missing)
			if len(s.Networks) != 2 || s.Networks[0].Kind != "services" || s.Networks[1] != (service.DevRoute{Network: podIP + "/32", Kind: "pod"}) || len(s.LeftOut) != 2 {
				t.Errorf("networks %+v, left out %+v", s.Networks, s.LeftOut)
			}
			if want := map[string]int{"see": 3, "forward": 2, "relay": 0}[conn.Name]; len(s.Missing) != want {
				t.Errorf("missing %+v, want %d", s.Missing, want)
			}
			hc := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for _, u := range []string{"http://web:8080/", "http://web." + devnetNS + ".svc:8080/", "http://" + podIP + ":3000/", "http://" + clusterIP + ":8080/"} {
				get := getEcho
				if conn.Name != "see" {
					get = getEchoSoon
				}
				if err := get(ctx, hc, u); (err == nil) != (conn.Name != "see") {
					t.Errorf("%s: %v (%+v)", u, err, dev.Status().Failures)
				}
			}
			// UDP fails without the relay, but nothing else does
			u, err := net.Dial("udp4", podIP+":3000")
			if err != nil {
				t.Fatal(err)
			}
			defer u.Close()
			_, _ = u.Write([]byte("x"))
			want := map[string]string{"see": access.Failed, "forward": access.Failed, "relay": access.On}[conn.Name]
			for deadline := time.Now().Add(20 * time.Second); dev.Status().Relay.State != want && time.Now().Before(deadline); {
				time.Sleep(100 * time.Millisecond)
			}
			if r := dev.Status().Relay; r.State != want {
				t.Errorf("relay: %+v, want %s", r, want)
			}
			dev.Stop()
			for _, l := range dev.Status().Left {
				t.Errorf("left: %+v", l)
			}
		})
	}
}

func answer(ctx context.Context, n *devnet.Network, host string) (netip.Addr, error) {
	q := dnsmessage.Message{Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(host + "."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
	b, err := q.Pack()
	if err != nil {
		return netip.Addr{}, err
	}
	var m dnsmessage.Message
	if err := m.Unpack(n.Answer(ctx, "udp", b)); err != nil {
		return netip.Addr{}, err
	}
	if len(m.Answers) != 1 {
		return netip.Addr{}, fmt.Errorf("no address for %s: %v", host, m.RCode)
	}
	return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A), nil
}

func tcpPair(t *testing.T) (a, b net.Conn) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if a, err = net.Dial("tcp", l.Addr().String()); err != nil {
		t.Fatal(err)
	}
	if b, err = l.Accept(); err != nil {
		t.Fatal(err)
	}
	return a, b
}

// getEchoSoon is getEcho for a network that was just connected: on Linux, Go
// looks only every 5 seconds which domains complete a bare name.
func getEchoSoon(ctx context.Context, hc *http.Client, url string) error {
	var err error
	for range 7 {
		var dns *net.DNSError
		if err = getEcho(ctx, hc, url); !errors.As(err, &dns) {
			break
		}
		time.Sleep(time.Second)
	}
	return err
}

func getEcho(ctx context.Context, hc *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	var echo struct{ Path, Host string }
	if err := json.Unmarshal(b, &echo); err != nil || resp.StatusCode != http.StatusOK || echo.Path != "/" {
		return fmt.Errorf("%s: %s", resp.Status, b)
	}
	return nil
}

func setupDevnetNS(ctx context.Context, t *testing.T) (podIP, clusterIP string) {
	t.Helper()
	kc := hostClient(t)
	_ = kc.CoreV1().Namespaces().Delete(ctx, devnetNS, metav1.DeleteOptions{})
	for range 60 { // wait for a previous run's namespace to go
		if _, err := kc.CoreV1().Namespaces().Get(ctx, devnetNS, metav1.GetOptions{}); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: devnetNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), devnetNS, metav1.DeleteOptions{}) })
	// a pod as a StatefulSet makes them, with its own name
	if _, err := kc.CoreV1().Pods(devnetNS).Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-0", Labels: map[string]string{"app": "web"}},
		Spec: corev1.PodSpec{Hostname: "web-0", Subdomain: "pods", Containers: []corev1.Container{
			{Name: "echo", Image: echoImage, ImagePullPolicy: corev1.PullNever, Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 3000}}}}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	svc, err := kc.CoreV1().Services(devnetNS).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: corev1.ServiceSpec{Selector: map[string]string{"app": "web"}, Ports: []corev1.ServicePort{{Port: 8080, TargetPort: intstr.FromString("http")}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 60 {
		p, err := kc.CoreV1().Pods(devnetNS).Get(ctx, "web-0", metav1.GetOptions{})
		if err == nil && len(p.Status.ContainerStatuses) == 1 && p.Status.ContainerStatuses[0].Ready {
			// a Service whose addresses are given by hand
			_, serr := kc.CoreV1().Services(devnetNS).Create(ctx, &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "outside"}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 3000}}}}, metav1.CreateOptions{})
			port, ready := int32(3000), true
			_, eerr := kc.DiscoveryV1().EndpointSlices(devnetNS).Create(ctx, &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Name: "outside-1", Labels: map[string]string{discoveryv1.LabelServiceName: "outside"}},
				AddressType: discoveryv1.AddressTypeIPv4, Endpoints: []discoveryv1.Endpoint{{Addresses: []string{p.Status.PodIP}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}}, Ports: []discoveryv1.EndpointPort{{Port: &port}}}, metav1.CreateOptions{})
			if err := errors.Join(serr, eerr); err != nil {
				t.Fatal(err)
			}
			return p.Status.PodIP, svc.Spec.ClusterIP
		}
		time.Sleep(time.Second)
	}
	t.Fatal("the web pod did not become ready")
	return "", ""
}
