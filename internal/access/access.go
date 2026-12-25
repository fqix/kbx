// Package access opens connections in a cluster that port forwarding cannot:
// those over UDP, and those to addresses that no pod has. A pod of
// theseus-relay does it, which is created when it is first needed, and
// deleted when it has not been for a while.
package access

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/intercept"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/relay"
)

const (
	// label is on the pods, with Options.ID as its value.
	label          = "theseus.fqix.io/network"
	userAnnotation = "theseus.fqix.io/created-by"

	// idle is how long a pod runs without Theseus, which deletes it otherwise.
	idle = 10 * time.Minute
	// Lifetime is the most that a pod runs, as for node shells. Another is created then.
	Lifetime     = 6 * time.Hour
	readyTimeout = 3 * time.Minute
	// deleteTimeout is how long deleting may take, until the pods are gone.
	deleteTimeout = 15 * time.Second
)

// retryAfter is how long a failure stands: programs send packets all the
// time, and each would create a pod. Shorter in tests.
var retryAfter = 30 * time.Second

// unusedFor is how long the pod stays when no connection uses it. It doubles
// each time that a pod is needed soon after one was deleted, up to
// unusedMost: a program that sends something every few minutes would
// otherwise have a pod created each time, and wait for it. Shorter in tests.
var (
	unusedFor  = 5 * time.Minute
	unusedMost = time.Hour
	// soon is what counts as soon.
	soon = 30 * time.Minute
)

// Cluster is the access to the cluster that an Access needs.
type Cluster interface {
	Kube() kubernetes.Interface
	// PortForward is as kstream.Forwarder's Forward.
	PortForward(ctx context.Context, pod kstream.Pod, port int, conn io.ReadWriteCloser) error
}

// Options configures an Access.
type Options struct {
	Cluster   func(context.Context) (Cluster, error) // asked each time a pod is needed
	Namespace string                                 // of the pod
	Image     string                                 // of theseus-relay
	User      string                                 // shown to others
	ID        string                                 // tells the pods of this Theseus from others'
	OnChange  func()                                 // called when Status has changed
}

// States of an Access.
const (
	Off      = "off"      // it has no pod: none was needed yet, or not for a while
	Starting = "starting" // its pod is created
	On       = "on"
	Failed   = "failed" // it is tried again when it is needed after a while
)

// Status is the state of an Access.
type Status struct {
	State string `json:"state"`
	Pod   string `json:"pod,omitempty"`
	Error string `json:"error,omitempty"` // when it has failed
}

// Access is the use of a cluster through a pod.
type Access struct {
	opts   Options
	ctx    context.Context
	cancel context.CancelFunc
	tasks  sync.WaitGroup

	mu       sync.Mutex
	status   Status
	session  *relay.GatewaySession
	starting chan struct{} // closed when the attempt that runs is over
	failedAt time.Time
	used     Cluster // that has a pod

	active  int // connections that are carried
	uses    int // so far
	unused  *time.Timer
	keep    time.Duration // the current unusedFor
	deleted time.Time     // when the last pod was deleted for not being used
}

// New creates an Access. Nothing happens in the cluster until Carry needs it.
func New(o Options) *Access {
	a := &Access{opts: o, status: Status{State: Off}, keep: unusedFor}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a
}

// Status returns the current state.
func (a *Access) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

func (a *Access) set(s Status) {
	a.mu.Lock()
	a.status = s
	a.mu.Unlock()
	if a.opts.OnChange != nil {
		a.opts.OnChange()
	}
}

// Carry connects to an address in the cluster, by "tcp" or "udp", and copies
// between that and conn until it ends. It closes conn. For UDP, conn carries
// packets as packets.Conn does.
func (a *Access) Carry(ctx context.Context, network, addr string, conn io.ReadWriteCloser) error {
	defer conn.Close()
	s, err := a.connected(ctx)
	if err != nil {
		return err
	}
	defer a.release()
	st, err := s.Dial(ctx, network, addr)
	if err != nil {
		return err
	}
	defer st.Close()
	defer context.AfterFunc(ctx, func() { conn.Close(); st.Close() })()
	relay.Pipe(conn, st)
	return nil
}

// release ends the use of the pod that connected began.
func (a *Access) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active--
	a.watchUnused()
}

// watchUnused has the pod deleted after a while if no connection uses it.
// a.mu is held.
func (a *Access) watchUnused() {
	s := a.session
	if s == nil || a.active > 0 || a.ctx.Err() != nil {
		return
	}
	if a.unused != nil {
		a.unused.Stop()
	}
	uses := a.uses
	a.unused = time.AfterFunc(a.keep, func() { a.reclaim(s, uses) })
}

// reclaim deletes the pod of a tunnel that nothing has used for a while.
// uses tells whether it was used after all.
func (a *Access) reclaim(s *relay.GatewaySession, uses int) {
	a.mu.Lock()
	if a.uses != uses || a.active > 0 || a.session != s || a.starting != nil || a.ctx.Err() != nil {
		a.mu.Unlock()
		return
	}
	// who needs a pod now waits until this one is gone
	gone := make(chan struct{})
	a.session, a.starting, a.status, a.deleted = nil, gone, Status{State: Off}, time.Now()
	a.tasks.Go(func() {
		s.Close()
		a.discard()
		a.mu.Lock()
		a.starting = nil
		a.mu.Unlock()
		close(gone)
	})
	a.mu.Unlock()
	if a.opts.OnChange != nil {
		a.opts.OnChange()
	}
}

// connected returns the tunnel to the pod, creating both if necessary. The
// pod is in use until release.
func (a *Access) connected(ctx context.Context) (*relay.GatewaySession, error) {
	for {
		a.mu.Lock()
		if a.session != nil {
			select {
			case <-a.session.Done():
				a.session = nil
			default:
				defer a.mu.Unlock()
				a.active++
				a.uses++
				if a.unused != nil {
					a.unused.Stop()
				}
				return a.session, nil
			}
		}
		if a.ctx.Err() != nil {
			a.mu.Unlock()
			return nil, errClosed
		}
		if a.starting == nil {
			if a.status.State == Failed && time.Since(a.failedAt) < retryAfter {
				defer a.mu.Unlock()
				return nil, errors.New(a.status.Error)
			}
			if !a.deleted.IsZero() {
				if time.Since(a.deleted) < soon {
					a.keep = min(2*a.keep, unusedMost)
				} else {
					a.keep = unusedFor
				}
			}
			a.deleted = time.Time{}
			a.starting = make(chan struct{})
			a.tasks.Go(a.start)
		}
		starting := a.starting
		a.mu.Unlock()
		select {
		case <-starting:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

var errClosed = errors.New("the network is not connected any more")

func (a *Access) start() {
	a.set(Status{State: Starting})
	ctx, cancel := context.WithTimeout(a.ctx, readyTimeout)
	defer cancel()
	s, pod, err := a.create(ctx)
	st := Status{State: On, Pod: pod}
	if err != nil {
		st = Status{State: Failed, Error: err.Error()}
		a.discard()
	}
	a.mu.Lock()
	a.session, a.failedAt = s, time.Now()
	starting := a.starting
	a.starting, a.status = nil, st
	a.watchUnused() // who needed it may have given up
	a.mu.Unlock()
	close(starting)
	if a.opts.OnChange != nil {
		a.opts.OnChange()
	}
}

// discard deletes a pod that is of no use. If that fails, the next attempt or Close does it.
func (a *Access) discard() {
	a.mu.Lock()
	cl := a.used
	a.mu.Unlock()
	if cl == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	_ = Remove(ctx, cl.Kube(), a.opts.Namespace, a.opts.ID)
}

func (a *Access) create(ctx context.Context) (*relay.GatewaySession, string, error) {
	cl, err := a.opts.Cluster(ctx)
	if err != nil {
		return nil, "", err
	}
	kc := cl.Kube()
	// one that has ended or lost its tunnel, or that Theseus could not delete before
	if err := Remove(ctx, kc, a.opts.Namespace, a.opts.ID); err != nil {
		return nil, "", err
	}
	token := rand.Text()
	spec := intercept.GatewaySpec(a.opts.Image, token, idle)
	spec.ActiveDeadlineSeconds = new(int64(Lifetime / time.Second))
	a.mu.Lock()
	a.used = cl
	a.mu.Unlock()
	pods := kc.CoreV1().Pods(a.opts.Namespace)
	p, err := pods.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: podName(a.opts.User), Labels: map[string]string{label: a.opts.ID},
		Annotations: map[string]string{userAnnotation: a.opts.User}}, Spec: spec}, metav1.CreateOptions{FieldManager: "theseus"})
	if err != nil {
		return nil, "", fmt.Errorf("create the relay's pod: %w", err)
	}
	for !ready(p) {
		if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
			return nil, "", fmt.Errorf("the relay's pod stopped (%s %s)", p.Status.Phase, p.Status.Message)
		}
		state, err := intercept.PodState(p)
		if err != nil {
			return nil, "", err
		}
		select {
		case <-ctx.Done():
			return nil, "", fmt.Errorf("the relay did not get ready (%s): %w", state, ctx.Err())
		case <-time.After(300 * time.Millisecond):
		}
		if p, err = pods.Get(ctx, p.Name, metav1.GetOptions{}); err != nil {
			return nil, "", err
		}
	}
	port, err := intercept.TunnelPort(p)
	if err != nil {
		return nil, "", err
	}
	near, far := net.Pipe()
	broken := make(chan error, 1)
	go func() {
		err := cl.PortForward(a.ctx, kstream.Pod{Namespace: p.Namespace, Name: p.Name, UID: p.UID}, port, far)
		_ = far.Close()
		broken <- err
	}()
	s, err := relay.ConnectGateway(ctx, near, token)
	if err != nil {
		select {
		case ferr := <-broken:
			err = errors.Join(ferr, err)
		default:
		}
		return nil, "", err
	}
	return s, p.Name, nil
}

func ready(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

var notInNames = regexp.MustCompile(`[^a-z0-9]+`)

// podName tells people whose pod it is. Two users may have the same name.
func podName(user string) string {
	user = strings.Trim(notInNames.ReplaceAllString(strings.ToLower(user), "-"), "-")
	if len(user) > 30 {
		user = strings.TrimRight(user[:30], "-")
	}
	if user != "" {
		user += "-"
	}
	return "theseus-network-" + user + strings.ToLower(rand.Text()[:5])
}

// Close ends the connections and deletes the pod. It returns when the pod is
// gone, or why it may not be.
func (a *Access) Close() error {
	a.mu.Lock()
	a.cancel() // under the lock, so that no task starts from here on
	if a.unused != nil {
		a.unused.Stop()
	}
	a.mu.Unlock()
	a.tasks.Wait()
	a.mu.Lock()
	s, cl := a.session, a.used
	a.mu.Unlock()
	if s != nil {
		s.Close()
	}
	if cl == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	return Remove(ctx, cl.Kube(), a.opts.Namespace, a.opts.ID)
}

// Remove deletes the pods with an ID and waits until they are gone.
func Remove(ctx context.Context, kc kubernetes.Interface, namespace, id string) error {
	pods := kc.CoreV1().Pods(namespace)
	for {
		l, err := pods.List(ctx, metav1.ListOptions{LabelSelector: label + "=" + id})
		if err != nil {
			return fmt.Errorf("look for relay pods in %s: %w", namespace, err)
		}
		if len(l.Items) == 0 {
			return nil
		}
		for _, p := range l.Items {
			if p.DeletionTimestamp != nil {
				continue
			}
			if err := pods.Delete(ctx, p.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64(0)), Preconditions: &metav1.Preconditions{UID: &p.UID}}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("delete pod %s/%s: %w", namespace, p.Name, err)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("pod %s/%s is still there: %w", namespace, l.Items[0].Name, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
}
