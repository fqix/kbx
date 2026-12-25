package access

import (
	"context"
	"errors"
	"io"
	"net"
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
	k8stesting "k8s.io/client-go/testing"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/relay"
)

// cluster runs a relay in this process for each pod.
type cluster struct {
	kc      *fake.Clientset
	created atomic.Int32
	status  corev1.PodStatus // of new pods
	mu      sync.Mutex
	gateway *relay.Gateway
	conns   []io.Closer
}

func newCluster() *cluster {
	c := &cluster{kc: fake.NewClientset(), status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}}
	c.kc.PrependReactor("create", "pods", func(a k8stesting.Action) (bool, runtime.Object, error) {
		p := a.(k8stesting.CreateAction).GetObject().(*corev1.Pod)
		p.Status = c.status
		c.created.Add(1)
		c.mu.Lock()
		c.gateway = relay.NewGateway(p.Spec.Containers[0].Args[1])
		c.mu.Unlock()
		return false, nil, nil
	})
	return c
}

func (c *cluster) Kube() kubernetes.Interface { return c.kc }

func (c *cluster) PortForward(ctx context.Context, _ kstream.Pod, _ int, conn io.ReadWriteCloser) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	c.mu.Lock()
	g := c.gateway
	c.conns = append(c.conns, conn)
	c.mu.Unlock()
	go func() { _ = g.ServeTunnels(l) }()
	to, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { conn.Close(); to.Close() })()
	relay.Pipe(conn, to)
	return nil
}

func (c *cluster) pods(t *testing.T) int {
	t.Helper()
	l, err := c.kc.CoreV1().Pods("shop").List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return len(l.Items)
}

func newAccess(c *cluster) *Access {
	return New(Options{Namespace: "shop", Image: "relay:1", User: "ann", ID: "me", Cluster: func(context.Context) (Cluster, error) { return c, nil }})
}

func ask(t *testing.T, a *Access, addr string) (string, error) {
	t.Helper()
	near, far := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- a.Carry(t.Context(), "tcp", addr, far) }()
	b, _ := io.ReadAll(near)
	return string(b), <-done
}

func hello(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "hello")
			c.Close()
		}
	}()
	return l.Addr().String()
}

func TestAccess(t *testing.T) {
	c, addr := newCluster(), hello(t)
	a := newAccess(c)
	if a.Status().State != Off || c.created.Load() != 0 {
		t.Error("a pod was created before it was needed")
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if got, err := ask(t, a, addr); got != "hello" || err != nil {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
	wg.Wait()
	if n := c.created.Load(); n != 1 || a.Status().State != On {
		t.Errorf("%d pods were created, %+v", n, a.Status())
	}

	// the tunnel breaks: another pod takes the place of the first
	c.mu.Lock()
	c.conns[0].Close()
	c.mu.Unlock()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if got, _ := ask(t, a, addr); got == "hello" && c.created.Load() == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("does not connect again: %+v", a.Status())
		}
	}
	if n := c.pods(t); n != 1 {
		t.Errorf("%d pods", n)
	}
	if err := a.Close(); err != nil || c.pods(t) != 0 {
		t.Errorf("close: %v, %d pods left", err, c.pods(t))
	}
	if _, err := ask(t, a, addr); !errors.Is(err, errClosed) || c.pods(t) != 0 {
		t.Errorf("after Close: %v", err)
	}
}

func TestUnused(t *testing.T) {
	defer func(d time.Duration) { unusedFor = d }(unusedFor)
	unusedFor = 50 * time.Millisecond
	c, addr := newCluster(), hello(t)
	a := newAccess(c)
	gone := func() {
		t.Helper()
		deleting := func() bool { a.mu.Lock(); defer a.mu.Unlock(); return a.starting != nil }
		for deadline := time.Now().Add(5 * time.Second); a.Status().State != Off || deleting(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the pod is still there: %+v", a.Status())
			}
		}
		if n := c.pods(t); n != 0 {
			t.Fatalf("%d pods are still there", n)
		}
	}

	// it stays as long as a connection is open, also without traffic
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	near, far := net.Pipe()
	go func() { _ = a.Carry(t.Context(), "tcp", l.Addr().String(), far) }()
	open, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * unusedFor)
	if a.Status().State != On || c.pods(t) != 1 {
		t.Errorf("with an open connection: %+v, %d pods", a.Status(), c.pods(t))
	}
	near.Close()
	open.Close()
	gone()

	// needed again: another pod, which stays for longer than the first
	if got, err := ask(t, a, addr); got != "hello" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	if n := c.created.Load(); n != 2 || a.keep != 2*unusedFor {
		t.Errorf("%d pods were created, the last is kept for %s", n, a.keep)
	}
	gone()

	// a program that gives up while the pod is created does not leave it behind
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := a.Carry(ctx, "tcp", addr, &net.TCPConn{}); !errors.Is(err, context.Canceled) {
		t.Errorf("gave up: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); c.created.Load() < 3; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no pod was created")
		}
	}
	gone()

	// after a long time without one, it does not stay for longer any more
	a.mu.Lock()
	a.deleted = time.Now().Add(-2 * soon)
	a.mu.Unlock()
	if got, err := ask(t, a, addr); got != "hello" || err != nil || a.keep != unusedFor {
		t.Errorf("after a long time: %q, %v, kept for %s", got, err, a.keep)
	}
	gone()

	// many at the moment that it is deleted
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			if got, err := ask(t, a, addr); got != "hello" || err != nil {
				t.Errorf("request %d: %q, %v", i, got, err)
			}
		})
	}
	wg.Wait()
	if err := a.Close(); err != nil || c.pods(t) != 0 {
		t.Errorf("close: %v, %d pods left", err, c.pods(t))
	}
}

func TestFailure(t *testing.T) {
	c := newCluster()
	c.status = corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}}}
	a := newAccess(c)
	for range 3 { // which does not create a pod each time
		if _, err := ask(t, a, "x:1"); err == nil || !strings.Contains(err.Error(), "cannot be pulled") {
			t.Errorf("got %v", err)
		}
	}
	if c.created.Load() != 1 || c.pods(t) != 0 || a.Status().State != Failed {
		t.Errorf("%d created, %d left, %+v", c.created.Load(), c.pods(t), a.Status())
	}
	if err := a.Close(); err != nil {
		t.Error(err)
	}
}

func TestPodName(t *testing.T) {
	for user, want := range map[string]string{"ann": "theseus-network-ann-", "Jörg M.": "theseus-network-j-rg-m-", "": "theseus-network-", strings.Repeat("a", 50): "theseus-network-" + strings.Repeat("a", 30) + "-"} {
		if got := podName(user); len(got) != len(want)+5 || !strings.HasPrefix(got, want) {
			t.Errorf("%q: %s", user, got)
		}
	}
}
