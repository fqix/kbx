package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

// EventForwards says that the list of port forwards, or one's state, changed.
const EventForwards = "theseus:forwards"

// ForwardsEvent is emitted with EventForwards.
type ForwardsEvent struct{}

// PortForwardRequest forwards a local port to a port of a pod, or of a
// Service or workload (to a ready pod behind it, picked again for each
// connection).
type PortForwardRequest struct {
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"` // Pod, Service, Deployment, StatefulSet or DaemonSet
	Name      string `json:"name"`
	Port      int    `json:"port"`       // the Service's port, or the pod's container port
	LocalPort int    `json:"local_port"` // 0 picks a free one
}

// PortForwardView is a running port forward.
type PortForwardView struct {
	ID          string `json:"id"`
	ConnID      string `json:"conn_id"`
	Namespace   string `json:"namespace"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Port        int    `json:"port"`
	LocalPort   int    `json:"local_port"`
	Address     string `json:"address"` // 127.0.0.1:<local port>
	Connections int    `json:"connections"`
	LastError   string `json:"last_error,omitempty"`
	Started     string `json:"started"`         // RFC 3339
	Saved       string `json:"saved,omitempty"` // the saved forward it was started from
}

type forward struct {
	view   PortForwardView
	ln     net.Listener
	cancel context.CancelFunc
	active atomic.Int32
	mu     sync.Mutex // guards view.LastError and view.Saved
}

var forwardSeq atomic.Int64

// StartPortForward listens on 127.0.0.1 and forwards each connection to the
// pod or Service port until StopPortForward.
func (s *BrowseService) StartPortForward(ctx context.Context, r PortForwardRequest) (PortForwardView, error) {
	return s.startForward(ctx, r, "")
}

var forwardKinds = []string{"Pod", "Service", "Deployment", "StatefulSet", "DaemonSet"}

func (s *BrowseService) startForward(ctx context.Context, r PortForwardRequest, saved string) (PortForwardView, error) {
	if err := s.checkWritable(r.ConnID); err != nil {
		return PortForwardView{}, err
	}
	if !slices.Contains(forwardKinds, r.Kind) {
		return PortForwardView{}, fmt.Errorf("port forward works for pods, services and workloads, not %s", r.Kind)
	}
	if r.Port <= 0 || r.Port > 65535 || r.LocalPort < 0 || r.LocalPort > 65535 {
		return PortForwardView{}, errors.New("ports must be between 1 and 65535")
	}
	lc := s.live(r.ConnID)
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		return PortForwardView{}, err
	}
	// check the target now, so a typo fails here rather than on the first connection
	if _, _, err := forwardTarget(ctx, cl.Kube, r); err != nil {
		return PortForwardView{}, err
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(r.LocalPort)))
	if err != nil {
		return PortForwardView{}, fmt.Errorf("listen on local port %d: %w", r.LocalPort, err)
	}
	local := ln.Addr().(*net.TCPAddr).Port
	fctx, cancel := context.WithCancel(context.Background())
	f := &forward{ln: ln, cancel: cancel, view: PortForwardView{
		ID: fmt.Sprintf("pf-%d", forwardSeq.Add(1)), ConnID: r.ConnID, Namespace: r.Namespace, Kind: r.Kind, Name: r.Name,
		Port: r.Port, LocalPort: local, Address: ln.Addr().String(), Started: time.Now().UTC().Format(time.RFC3339), Saved: saved,
	}}
	s.mu.Lock()
	if lc.ctx.Err() != nil {
		s.mu.Unlock()
		f.stop()
		return PortForwardView{}, errDisconnected
	}
	if s.forwards == nil {
		s.forwards = map[string]*forward{}
	}
	s.forwards[f.view.ID] = f
	s.mu.Unlock()
	s.core.opts.Emit(EventForwards, ForwardsEvent{})

	fail := func(err error) {
		f.mu.Lock()
		f.view.LastError = err.Error()
		f.mu.Unlock()
		s.core.opts.Emit(EventForwards, ForwardsEvent{})
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return // closed by StopPortForward or Disconnect
			}
			go func() {
				f.active.Add(1)
				s.core.opts.Emit(EventForwards, ForwardsEvent{})
				defer func() {
					f.active.Add(-1)
					s.core.opts.Emit(EventForwards, ForwardsEvent{})
				}()
				// a fresh client each time: the connection may have been edited or its session restarted
				cl, err := s.clients(fctx, r.ConnID)
				if err != nil {
					conn.Close()
					fail(err)
					return
				}
				pod, port, err := forwardTarget(fctx, cl.Kube, r)
				if err != nil {
					conn.Close()
					fail(err)
					return
				}
				if err := cl.PortForward(fctx, r.Namespace, pod, port, conn); err != nil && fctx.Err() == nil {
					fail(err)
				}
			}()
		}
	}()
	return f.snapshot(), nil
}

func (f *forward) snapshot() PortForwardView {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.view
	v.Connections = int(f.active.Load())
	return v
}

// PortForwards lists the running port forwards, oldest first.
func (s *BrowseService) PortForwards() []PortForwardView {
	s.mu.Lock()
	out := make([]PortForwardView, 0, len(s.forwards))
	for _, f := range s.forwards {
		out = append(out, f.snapshot())
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Started+out[i].ID < out[j].Started+out[j].ID })
	return out
}

// StopPortForward stops a port forward and closes its connections; unknown IDs are ignored.
func (s *BrowseService) StopPortForward(id string) {
	s.mu.Lock()
	f, ok := s.forwards[id]
	delete(s.forwards, id)
	s.mu.Unlock()
	if ok {
		f.stop()
		s.core.opts.Emit(EventForwards, ForwardsEvent{})
	}
}

func (f *forward) stop() {
	f.ln.Close()
	f.cancel()
}

// forwardTarget picks the pod and its port for a request: the pod itself, a
// ready pod of the workload, or a ready pod selected by the Service with the
// Service port's target port.
func forwardTarget(ctx context.Context, kc kubernetes.Interface, r PortForwardRequest) (pod string, port int, err error) {
	switch r.Kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		p, err := workloadPod(ctx, kc, r.Namespace, r.Kind, r.Name)
		if err != nil {
			return "", 0, err
		}
		return p, r.Port, nil
	}
	if r.Kind == "Pod" {
		p, err := kc.CoreV1().Pods(r.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
		if err != nil {
			return "", 0, err
		}
		if p.Status.Phase != corev1.PodRunning {
			return "", 0, fmt.Errorf("pod %s is %s, not running", r.Name, p.Status.Phase)
		}
		return r.Name, r.Port, nil
	}
	svc, err := kc.CoreV1().Services(r.Namespace).Get(ctx, r.Name, metav1.GetOptions{})
	if err != nil {
		return "", 0, err
	}
	var sp *corev1.ServicePort
	for i := range svc.Spec.Ports {
		if int(svc.Spec.Ports[i].Port) == r.Port {
			sp = &svc.Spec.Ports[i]
		}
	}
	if sp == nil {
		return "", 0, fmt.Errorf("service %s has no port %d", r.Name, r.Port)
	}
	if len(svc.Spec.Selector) == 0 {
		return "", 0, fmt.Errorf("service %s has no selector, so it has no pods to forward to", r.Name)
	}
	pods, err := kc.CoreV1().Pods(r.Namespace).List(ctx, metav1.ListOptions{LabelSelector: labels.SelectorFromSet(svc.Spec.Selector).String()})
	if err != nil {
		return "", 0, err
	}
	p := pickPod(pods.Items)
	if p == nil {
		return "", 0, fmt.Errorf("service %s has no running pods", r.Name)
	}
	target, err := targetPort(*sp, p)
	if err != nil {
		return "", 0, err
	}
	return p.Name, target, nil
}

// pickPod prefers a ready pod, then any running one.
func pickPod(pods []corev1.Pod) *corev1.Pod {
	var running *corev1.Pod
	for i := range pods {
		p := &pods[i]
		if p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil {
			continue
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				return p
			}
		}
		if running == nil {
			running = p
		}
	}
	return running
}

// targetPort resolves a Service port's targetPort (a number, a container port
// name, or unset for the same number) on a pod.
func targetPort(sp corev1.ServicePort, p *corev1.Pod) (int, error) {
	switch {
	case sp.TargetPort.Type == intstr.Int && sp.TargetPort.IntVal == 0:
		return int(sp.Port), nil
	case sp.TargetPort.Type == intstr.Int:
		return int(sp.TargetPort.IntVal), nil
	}
	for _, c := range p.Spec.Containers {
		for _, cp := range c.Ports {
			if cp.Name == sp.TargetPort.StrVal {
				return int(cp.ContainerPort), nil
			}
		}
	}
	return 0, fmt.Errorf("pod %s has no container port named %q", p.Name, sp.TargetPort.StrVal)
}

// workloadPod picks a ready pod of a Deployment, StatefulSet or DaemonSet, as
// `kubectl port-forward deploy/name` does.
func workloadPod(ctx context.Context, kc kubernetes.Interface, ns, kind, name string) (string, error) {
	var sel *metav1.LabelSelector
	apps := kc.AppsV1()
	switch kind {
	case "Deployment":
		d, err := apps.Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		sel = d.Spec.Selector
	case "StatefulSet":
		st, err := apps.StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		sel = st.Spec.Selector
	default:
		ds, err := apps.DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		sel = ds.Spec.Selector
	}
	selector, err := metav1.LabelSelectorAsSelector(sel)
	if err != nil {
		return "", err
	}
	pods, err := kc.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return "", err
	}
	p := pickPod(pods.Items)
	if p == nil {
		return "", fmt.Errorf("%s %s has no running pods", kind, name)
	}
	return p.Name, nil
}
