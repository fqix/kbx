package intercept

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/fqix/theseus/internal/relay"
)

const ns = "shop"

func init() { settle = 0 }

func order(change ...func(*corev1.Service)) *corev1.Service {
	s := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "order", Namespace: ns, ResourceVersion: "1", Annotations: map[string]string{"team": "a"}},
		Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Selector: map[string]string{"app": "order"}, Ports: []corev1.ServicePort{
			{Name: "http", Port: 80, TargetPort: intstr.FromString("web")}, {Name: "grpc", Port: 9090}}}}
	for _, c := range change {
		c(s)
	}
	return s
}

func pod(name string, port int32) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app": "order"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Ports: []corev1.ContainerPort{{Name: "web", ContainerPort: port}}}}}}
}

// cluster is a fake one; the user may do everything but the verbs in denied, such as "create roles".
func cluster(denied string, objs ...runtime.Object) *fake.Clientset {
	kc := fake.NewClientset(objs...)
	kc.PrependReactor("create", "selfsubjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		r := a.(k8stesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview).DeepCopy()
		r.Status.Allowed = r.Spec.ResourceAttributes.Verb+" "+r.Spec.ResourceAttributes.Resource != denied
		return true, r, nil
	})
	return kc
}

var testRelay = Relay{Image: "relay:1", User: "ann", Grace: 10 * time.Minute}

func selector(t *testing.T, kc kubernetes.Interface, namespace string) *corev1.Service {
	t.Helper()
	s, err := kc.CoreV1().Services(namespace).Get(t.Context(), "order", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCheck(t *testing.T) {
	for name, tt := range map[string]struct {
		svc  *corev1.Service
		pods []runtime.Object
		want string // in the error
	}{
		"fine":          {order(), []runtime.Object{pod("a", 8080), pod("b", 8080)}, ""},
		"headless":      {order(func(s *corev1.Service) { s.Spec.ClusterIP = "None" }), nil, "headless"},
		"no selector":   {order(func(s *corev1.Service) { s.Spec.Selector = nil }), nil, "no selector"},
		"external name": {order(func(s *corev1.Service) { s.Spec.Type = corev1.ServiceTypeExternalName }), nil, "ExternalName"},
		"sctp":          {order(func(s *corev1.Service) { s.Spec.Ports[1].Protocol = "SCTP" }), []runtime.Object{pod("a", 8080)}, "SCTP"},
		"local traffic": {order(func(s *corev1.Service) { s.Spec.ExternalTrafficPolicy = "Local" }), nil, "traffic policy"},
		"ours":          {order(func(s *corev1.Service) { s.Labels = relay.Selector("x") }), nil, "created by Theseus"},
		"port differs":  {order(), []runtime.Object{pod("a", 8080), pod("b", 8081)}, "8080 in some pods and 8081"},
		"no pods":       {order(), nil, "no pod of service order has the port"},
	} {
		p, err := Check(t.Context(), cluster("", append(tt.pods, tt.svc)...), ns, "order")
		switch {
		case tt.want == "" && err != nil, tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("%s: %v", name, err)
		case err == nil && (!p.Restores || p.Joins || !slices.Equal(p.Ports, []Port{{"http", 80, 8080, false}, {"grpc", 9090, 9090, false}})):
			t.Errorf("%s: plan %+v", name, p)
		}
	}
	for _, denied := range []string{"create roles", "create rolebindings", "patch services", "delete serviceaccounts"} {
		if p, err := Check(t.Context(), cluster(denied, order(), pod("a", 1)), ns, "order"); err != nil || p.Restores {
			t.Errorf("without %s: %+v, %v", denied, p, err)
		}
	}
}

func TestWarnings(t *testing.T) {
	p := pod("a", 1)
	p.Spec.InitContainers = []corev1.Container{{Name: "istio-proxy"}}
	plan, err := Check(t.Context(), cluster("", p, order(func(s *corev1.Service) {
		s.Annotations["argocd.argoproj.io/tracking-id"] = "x"
		s.Spec.SessionAffinity = corev1.ServiceAffinityClientIP
	}), &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Name: "deny", Namespace: ns}}), ns, "order")
	want := []Warning{{WarnGitOps, "Argo CD"}, {WarnNetworkPolicy, "deny"}, {Code: WarnServiceMesh}, {Code: WarnAffinity}}
	if err != nil || !slices.Equal(plan.Warnings, want) {
		t.Errorf("warnings %+v, %v", plan, err)
	}
}

func TestTakeAndRestore(t *testing.T) {
	ctx, kc := t.Context(), cluster("", order(), pod("a", 8080))
	p, err := Check(ctx, kc, ns, "order")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // again is fine, as after an error halfway
		if err := p.Create(ctx, kc, testRelay); err != nil {
			t.Fatal(err)
		}
	}
	if s := selector(t, kc, ns); s.Spec.Selector["app"] != "order" {
		t.Errorf("Create changed the selector: %v", s.Spec.Selector)
	}
	origin, err := kc.CoreV1().Services(ns).Get(ctx, "order-theseus-origin", metav1.GetOptions{})
	if err != nil || len(origin.Spec.Ports) != 2 || origin.Spec.Ports[0].Port != 8080 || origin.Spec.Ports[0].TargetPort.StrVal != "web" || origin.Spec.Selector["app"] != "order" {
		t.Errorf("origin %+v, %v", origin, err)
	}
	d, err := kc.AppsV1().Deployments(ns).Get(ctx, "order-theseus-relay", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(d.Spec.Template.Spec.Containers[0].Args, " "), "--ports 8080,9090 --tunnel-port 29990 --health-port 29991 --grace 10m0s --origin order-theseus-origin --service order --owner order-theseus-relay"; got != want {
		t.Errorf("args %s", got)
	}
	for range 2 {
		if err := Take(ctx, kc, ns, "order"); err != nil {
			t.Fatal(err)
		}
	}
	s := selector(t, kc, ns)
	if !maps.Equal(s.Spec.Selector, relay.Selector("order")) || s.Annotations["team"] != "a" {
		t.Errorf("after Take: %v %v", s.Spec.Selector, s.Annotations)
	}
	if p, err := Check(ctx, kc, ns, "order"); err != nil || !p.Joins || p.service.Spec.Selector["app"] != "order" {
		t.Errorf("a second user: %+v, %v", p, err)
	}
	if l, err := List(ctx, kc, ns); err != nil || len(l) != 1 || !l[0].Active || l[0].Broken || l[0].CreatedBy != "ann" {
		t.Errorf("list %+v, %v", l, err)
	}
	if err := Restore(ctx, kc, ns, "order"); err != nil {
		t.Fatal(err)
	}
	s = selector(t, kc, ns)
	if !maps.Equal(s.Spec.Selector, map[string]string{"app": "order"}) || !maps.Equal(s.Annotations, map[string]string{"team": "a"}) {
		t.Errorf("after Restore: %v %v", s.Spec.Selector, s.Annotations)
	}
	if err := Take(ctx, kc, ns, "order"); !errors.Is(err, ErrEnded) {
		t.Errorf("take without a relay: %v", err)
	}
}

func TestJoins(t *testing.T) {
	ctx, kc := t.Context(), cluster("", order(), pod("a", 8080))
	a, err := Check(ctx, kc, ns, "order")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Check(ctx, kc, ns, "order") // at the same time
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(a.Create(ctx, kc, testRelay), b.Create(ctx, kc, testRelay)); err != nil || !a.Created || b.Created {
		t.Errorf("created: %v and %v, %v", a.Created, b.Created, err)
	}
	s := selector(t, kc, ns)
	s.Spec.Ports = append(s.Spec.Ports, corev1.ServicePort{Name: "new", Port: 81})
	_, _ = kc.CoreV1().Services(ns).Update(ctx, s, metav1.UpdateOptions{})
	if _, err := Check(ctx, kc, ns, "order"); err == nil || !strings.Contains(err.Error(), "ports of service order have changed") {
		t.Errorf("a new port: %v", err)
	}
}

// When the Service cannot be put back, the relay stays in use.
func TestRestoreFails(t *testing.T) {
	ctx, kc := t.Context(), cluster("", order(), pod("a", 8080))
	p, err := Check(ctx, kc, ns, "order")
	if err == nil {
		err = errors.Join(p.Create(ctx, kc, testRelay), Take(ctx, kc, ns, "order"))
	}
	if err != nil {
		t.Fatal(err)
	}
	kc.PrependReactor("patch", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("refused by a webhook")
	})
	if err := Restore(ctx, kc, ns, "order"); err == nil {
		t.Error("restored")
	}
	if err := Look(ctx, kc, ns, "order"); err != nil {
		t.Errorf("the relay: %v", err)
	}
}

// kubectl apply and Helm add the Service's own labels to the relay's.
func TestMixed(t *testing.T) {
	ctx, kc := t.Context(), cluster("", order(), pod("a", 8080))
	p, err := Check(ctx, kc, ns, "order")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Create(ctx, kc, testRelay); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(Take(ctx, kc, ns, "order"), Repair(ctx, kc, ns, "order"), Look(ctx, kc, ns, "order")); err != nil {
		t.Fatal(err)
	}
	s := selector(t, kc, ns)
	s.Spec.Selector["app"], s.Spec.Selector["v"] = "order", "2"
	_, _ = kc.CoreV1().Services(ns).Update(ctx, s, metav1.UpdateOptions{})
	if l, err := List(ctx, kc, ns); err != nil || len(l) != 1 || !l[0].Broken {
		t.Errorf("list %+v, %v", l, err)
	}
	if err := Repair(ctx, kc, ns, "order"); err != nil {
		t.Fatal(err)
	}
	if s := selector(t, kc, ns); !maps.Equal(s.Spec.Selector, map[string]string{"app": "order", "v": "2"}) || s.Annotations[relay.SelectorAnnotation] != "" {
		t.Errorf("after: %v %v", s.Spec.Selector, s.Annotations)
	}
}

func TestTakeRefuses(t *testing.T) {
	setup := func() *fake.Clientset {
		kc := cluster("", order(), pod("a", 8080))
		p, err := Check(t.Context(), kc, ns, "order")
		if err == nil {
			err = p.Create(t.Context(), kc, testRelay)
		}
		if err != nil {
			t.Fatal(err)
		}
		return kc
	}
	kc := setup()
	s := selector(t, kc, ns)
	s.Spec.Selector = map[string]string{"app": "order", "v": "2"}
	_, _ = kc.CoreV1().Services(ns).Update(t.Context(), s, metav1.UpdateOptions{})
	if err := Take(t.Context(), kc, ns, "order"); !errors.Is(err, relay.ErrChanged) {
		t.Errorf("a changed service: %v", err)
	}
	kc = setup()
	sa, _ := kc.CoreV1().ServiceAccounts(ns).Get(t.Context(), "order-theseus-relay", metav1.GetOptions{})
	sa.Annotations[endingAnnotation] = "true"
	_, _ = kc.CoreV1().ServiceAccounts(ns).Update(t.Context(), sa, metav1.UpdateOptions{})
	if err := Take(t.Context(), kc, ns, "order"); !errors.Is(err, ErrEnded) {
		t.Errorf("a relay that ends: %v", err)
	}
}

// A Service whose relay is gone is found and can be restored.
func TestBroken(t *testing.T) {
	kc := cluster("", order(func(s *corev1.Service) {
		s.Spec.Selector = relay.Selector("order")
		s.Annotations[relay.SelectorAnnotation] = `{"app":"order"}`
	}))
	if l, err := List(t.Context(), kc, ""); err != nil || len(l) != 1 || !l[0].Broken {
		t.Errorf("list %+v, %v", l, err)
	}
	if err := Restore(t.Context(), kc, ns, "order"); err != nil {
		t.Fatal(err)
	}
	if s := selector(t, kc, ns); s.Spec.Selector["app"] != "order" {
		t.Errorf("selector %v", s.Spec.Selector)
	}
}

func TestLook(t *testing.T) {
	kc := cluster("", order(), pod("a", 8080))
	if err := Look(t.Context(), kc, ns, "order"); !errors.Is(err, ErrEnded) {
		t.Errorf("no relay: %v", err)
	}
	p, err := Check(t.Context(), kc, ns, "order")
	if err == nil {
		err = p.Create(t.Context(), kc, testRelay)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := Look(t.Context(), kc, ns, "order"); !errors.Is(err, relay.ErrChanged) {
		t.Errorf("not taken: %v", err)
	}
	if err := Take(t.Context(), kc, ns, "order"); err != nil {
		t.Fatal(err)
	}
	if err := Look(t.Context(), kc, ns, "order"); err != nil {
		t.Errorf("taken: %v", err)
	}
}

func TestReady(t *testing.T) {
	waiting := func(reason string) corev1.PodStatus {
		return corev1.PodStatus{Phase: corev1.PodPending, ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}}}
	}
	for name, tt := range map[string]struct {
		status corev1.PodStatus
		want   string // in the error
	}{
		"ready":    {corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}, ""},
		"no image": {waiting("ImagePullBackOff"), "cannot be pulled"},
		"starting": {waiting("ContainerCreating"), "ContainerCreating"},
	} {
		kc := cluster("", order(), pod("a", 8080))
		p, err := Check(t.Context(), kc, ns, "order")
		if err == nil {
			err = p.Create(t.Context(), kc, testRelay)
		}
		if err != nil {
			t.Fatal(err)
		}
		d, _ := kc.AppsV1().Deployments(ns).Get(t.Context(), "order-theseus-relay", metav1.GetOptions{})
		_, _ = kc.CoreV1().Pods(ns).Create(t.Context(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "r", Labels: relay.Selector("order")}, Spec: d.Spec.Template.Spec, Status: tt.status}, metav1.CreateOptions{})
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		got, err := Ready(ctx, kc, ns, "order", nil)
		cancel()
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil {
			if n, err := TunnelPort(got); n != 29990 || err != nil {
				t.Errorf("tunnel port %d, %v", n, err)
			}
		}
	}
}

func TestPreview(t *testing.T) {
	ctx, kc := t.Context(), cluster("", order())
	if _, err := New(ctx, kc, ns, "order", []Port{{Port: 80}}); err == nil {
		t.Error("the name of a service that exists was accepted")
	}
	p, err := New(ctx, kc, ns, "mine", []Port{{Port: 80}})
	if err == nil {
		err = p.Create(ctx, kc, testRelay)
	}
	if err != nil {
		t.Fatal(err)
	}
	s, err := kc.CoreV1().Services(ns).Get(ctx, "mine", metav1.GetOptions{})
	if err != nil || s.Spec.Selector[relay.Label] != "mine" || s.Spec.Ports[0].TargetPort.IntValue() != 80 {
		t.Errorf("service %+v, %v", s, err)
	}
	if _, err := Check(ctx, kc, ns, "mine"); err == nil {
		t.Error("a preview can be taken over")
	}
	if err := Restore(ctx, kc, ns, "mine"); err != nil {
		t.Error(err)
	}
}

// A port with both protocols, as for DNS.
func TestUDP(t *testing.T) {
	kc := cluster("", pod("a", 1), order(func(s *corev1.Service) {
		s.Spec.Ports = []corev1.ServicePort{{Name: "dns", Port: 53, Protocol: "UDP", TargetPort: intstr.FromInt32(5353)}, {Name: "dns-tcp", Port: 53, Protocol: "TCP", TargetPort: intstr.FromInt32(5353)}}
	}))
	p, err := Check(t.Context(), kc, ns, "order")
	if err == nil {
		err = p.Create(t.Context(), kc, testRelay)
	}
	if err != nil {
		t.Fatal(err)
	}
	s, _ := kc.CoreV1().Services(ns).Get(t.Context(), "order-theseus-origin", metav1.GetOptions{})
	if len(s.Spec.Ports) != 2 || s.Spec.Ports[0].Protocol != "UDP" || s.Spec.Ports[0].Name != "p5353-udp" || s.Spec.Ports[1].Name != "p5353" {
		t.Errorf("origin ports %+v", s.Spec.Ports)
	}
	d, _ := kc.AppsV1().Deployments(ns).Get(t.Context(), "order-theseus-relay", metav1.GetOptions{})
	if c := d.Spec.Template.Spec.Containers[0]; c.Args[1] != "5353/udp,5353" || len(c.Ports) != 4 || c.Ports[0].Protocol != "UDP" {
		t.Errorf("container %+v", c)
	}
}

func TestShorten(t *testing.T) {
	long := strings.Repeat("a", 60)
	a, b := relayName(long+"bcd"), relayName(long+"bce")
	if len(a) != 63 || a == b || relayName("order") != "order-theseus-relay" {
		t.Errorf("%s %s", a, b)
	}
}

// TestKind checks on a kind cluster (THESEUS_DRAFT_KIND is its context) that
// the API server takes the objects, also where pods are restricted, that the
// permission check is right, and that removing the owner removes the rest.
func TestKind(t *testing.T) {
	name := os.Getenv("THESEUS_DRAFT_KIND")
	if !strings.HasPrefix(name, "kind-") {
		t.Skip("THESEUS_DRAFT_KIND is not set")
	}
	rc, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: name}).ClientConfig()
	if err != nil {
		t.Fatal(err)
	}
	rc.WarningHandler = failOnWarning{t}
	kc := kubernetes.NewForConfigOrDie(rc)
	ctx, ns := t.Context(), "theseus-draft"
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, Labels: map[string]string{
		"pod-security.kubernetes.io/enforce": "restricted", "pod-security.kubernetes.io/warn": "restricted"}}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), ns, metav1.DeleteOptions{}) }()
	svc := order(func(s *corev1.Service) {
		s.Namespace, s.ResourceVersion, s.Spec.ClusterIP, s.Spec.Ports[0].TargetPort = ns, "", "", intstr.FromInt32(80)
	})
	if _, err := kc.CoreV1().Services(ns).Create(ctx, svc, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for round := range 2 { // the second finds what is left of the first
		p, err := Check(ctx, kc, ns, "order")
		if err != nil || !p.Restores {
			t.Fatalf("round %d: %+v, %v", round, p, err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			if err = p.Create(ctx, kc, testRelay); !errors.Is(err, ErrEnded) || time.Now().After(deadline) {
				break
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := Take(ctx, kc, ns, "order"); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			l, err := kc.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: relay.Label})
			if err == nil && len(l.Items) > 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the relay's pod was not admitted")
			}
		}
		if err := Restore(ctx, kc, ns, "order"); err != nil {
			t.Fatal(err)
		}
		if s := selector(t, kc, ns); !maps.Equal(s.Spec.Selector, map[string]string{"app": "order"}) || !maps.Equal(s.Annotations, map[string]string{"team": "a"}) {
			t.Errorf("after Restore: %v %v", s.Spec.Selector, s.Annotations)
		}
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		_, derr := kc.AppsV1().Deployments(ns).Get(ctx, "order-theseus-relay", metav1.GetOptions{})
		_, rerr := kc.RbacV1().Roles(ns).Get(ctx, "order-theseus-relay", metav1.GetOptions{})
		_, serr := kc.CoreV1().Services(ns).Get(ctx, "order-theseus-origin", metav1.GetOptions{})
		if apierrors.IsNotFound(derr) && apierrors.IsNotFound(rerr) && apierrors.IsNotFound(serr) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("left: %v %v %v", derr, rerr, serr)
		}
	}
}

type failOnWarning struct{ t *testing.T }

func (f failOnWarning) HandleWarningHeader(_ int, _, text string) { f.t.Errorf("warning: %s", text) }
