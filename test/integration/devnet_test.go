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
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/access"
	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/devnet"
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
			hc := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for _, u := range urls {
				if err := getEcho(ctx, hc, u); err != nil {
					t.Errorf("%s: %s: %v (%+v)", conn.Mode, u, err, dev.Status().Failures)
				}
			}
			dev.Stop()
		}
	})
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
