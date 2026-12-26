package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/intercept"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/relay"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/update"
)

// EventIntercepts says that DevService's Intercepts changed.
const EventIntercepts = "theseus:intercepts"

// InterceptsEvent is emitted with EventIntercepts.
type InterceptsEvent struct{}

// Kinds of an intercept.
const (
	InterceptHeader  = "header"  // the requests with a header; the others go to the pods
	InterceptAll     = "all"     // every connection to the Service
	InterceptPreview = "preview" // a new Service that leads only to this computer
)

const (
	// DefaultRouteHeader is the header that tells whose computer gets a request.
	DefaultRouteHeader = "X-Theseus-Route"

	// relayGrace is how long a relay waits for somebody to connect again
	// before it puts the Service back.
	relayGrace = 10 * time.Minute
	// relayReady is how long a relay may take to start: its image has to be pulled.
	relayReady = 3 * time.Minute
	// leaveTimeout bounds what is done in the cluster in the end.
	leaveTimeout = 20 * time.Second
)

// Shorter in tests.
var (
	interceptCheckEvery = 5 * time.Second // whether the Service and the connection are as they were
	interceptRetryMax   = 10 * time.Second
)

// InterceptPort is a port of a Service and what gets its connections.
type InterceptPort struct {
	Port  int  `json:"port"`  // of the Service
	Local int  `json:"local"` // on this computer
	UDP   bool `json:"udp,omitempty"`
}

// InterceptRequest asks for requests to a Service to be sent to this computer.
type InterceptRequest struct {
	ConnID    string          `json:"conn_id"`
	Namespace string          `json:"namespace"`
	Service   string          `json:"service"` // for InterceptPreview a new name
	Kind      string          `json:"kind"`    // InterceptHeader, InterceptAll or InterceptPreview
	Ports     []InterceptPort `json:"ports"`
	User      string          `json:"user"`             // shown to others; see InterceptOptions
	Header    string          `json:"header,omitempty"` // for InterceptHeader
	Value     string          `json:"value,omitempty"`  // for InterceptHeader
	Op        string          `json:"op,omitempty"`     // EventProgress steps while it starts
}

// InterceptView is an intercept of this Theseus.
type InterceptView struct {
	ID string `json:"id"`
	InterceptRequest
	// State is starting, on, reconnecting (the pods get all requests
	// meanwhile), stopping, or ended, which it did by itself.
	State string `json:"state"`
	Error string `json:"error,omitempty"` // why it reconnects or has ended
	Lost  string `json:"lost,omitempty"`  // while it reconnects: since when, in RFC 3339
	// Hits are the requests, connections and UDP packets that came here, and
	// Others those of everybody that went to the pods, since the relay started.
	Hits   int `json:"hits"`
	Others int `json:"others"`
	// Silent is a port of this computer where no program listened, or 0.
	Silent   int    `json:"silent,omitempty"`
	Restores bool   `json:"restores"` // the relay puts the Service back by itself
	Started  string `json:"started"`  // RFC 3339
}

// InterceptOptions are the defaults for a request.
type InterceptOptions struct {
	Allowed bool   `json:"allowed"` // the user has allowed intercepts for the connection
	User    string `json:"user"`
	Value   string `json:"value"` // of the header, from the user's name
	Header  string `json:"header"`
	Image   string `json:"image"` // of the relay
}

// interceptor holds the intercepts of a DevService.
type interceptor struct {
	mu   sync.Mutex
	runs map[string]*interceptRun // by ID
}

// interceptRun is an intercept from Start until it is dismissed.
type interceptRun struct {
	view   InterceptView // guarded by interceptor.mu
	cancel context.CancelFunc
	done   chan struct{} // closed when everything is undone
	claim  relay.Claim
	local  map[relay.Port]int // the ports of this computer by those of the pods
	cl     *cluster.Clients
	plan   *intercept.Plan
	tunnel *tunnel // the current one; guarded by interceptor.mu
}

// InterceptOptions returns the defaults for a connection.
func (s *DevService) InterceptOptions(connID string) (InterceptOptions, error) {
	cfg, err := s.core.load()
	if err != nil {
		return InterceptOptions{}, err
	}
	o := InterceptOptions{Allowed: slices.Contains(cfg.Intercepts, connID), Header: DefaultRouteHeader, Image: s.core.relayImage(cfg.App)}
	o.User = localUser()
	o.Value = headerValue(o.User)
	return o, nil
}

// headerValue makes a value for the header of a name, which may have spaces
// and any letters.
func headerValue(user string) string {
	v := strings.Trim(notInValues.ReplaceAllString(user, "-"), "-")
	if v == "" { // the same each time, for scripts that have it
		host, _ := os.Hostname()
		v = "user-" + accessID(user + "@" + host)[:6]
	}
	return v
}

var notInValues = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// localUser is the name of the user on this computer, or "".
func localUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username[strings.LastIndex(u.Username, `\`)+1:] // Windows has the domain before it
}

// relayImage is the image of the relay: the one of the settings, or ours. One
// without a tag gets that of this version, or the newest for a development
// build, so that a copy in another registry need not be set again after an
// update.
func (c *Core) relayImage(a model.AppSettings) string {
	image := cmp.Or(a.RelayImage, model.RelayRepository)
	if strings.ContainsAny(image[strings.LastIndex(image, "/")+1:], ":@") {
		return image // names its tag or digest
	}
	if update.IsRelease(c.opts.Version) {
		return image + ":" + c.opts.Version
	}
	return image + ":latest"
}

// AllowIntercepts sets whether requests of a connection's cluster may be sent
// to this computer. That changes Services that others use too, so it is off
// until the user allows it. Turning it off stops those of the connection.
func (s *DevService) AllowIntercepts(connID string, on bool) error {
	if on {
		if err := s.browse.checkWritable(connID); err != nil {
			return err
		}
	}
	if err := s.core.update(func(cfg *store.Config) error {
		cfg.Intercepts = slices.DeleteFunc(cfg.Intercepts, func(id string) bool { return id == connID })
		if on {
			cfg.Intercepts = append(cfg.Intercepts, connID)
		}
		return nil
	}); err != nil || on {
		return err
	}
	var errs []error
	for _, v := range s.Intercepts() {
		if v.ConnID == connID && v.Kind != InterceptPreview && v.State != "ended" {
			errs = append(errs, s.StopIntercept(v.ID))
		}
	}
	return errors.Join(errs...)
}

// checkIntercepts refuses what is not allowed for a connection. A preview
// changes nothing that was in the cluster, so it only must not be read-only.
func (s *DevService) checkIntercepts(connID, kind string) (*store.Config, error) {
	if err := s.browse.checkWritable(connID); err != nil {
		return nil, err
	}
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	if kind != InterceptPreview && !slices.Contains(cfg.Intercepts, connID) {
		return nil, errors.New("sending requests to this computer is not allowed for this connection yet")
	}
	return cfg, nil
}

// PlanIntercept checks a Service and returns what sending its requests to
// this computer comes to, for the user to confirm.
func (s *DevService) PlanIntercept(ctx context.Context, connID, namespace, service string) (*intercept.Plan, error) {
	if err := s.browse.checkWritable(connID); err != nil {
		return nil, err
	}
	cl, err := s.browse.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	return intercept.Check(ctx, cl.Kube, namespace, service)
}

// Intercepts returns the intercepts of this Theseus, the oldest first.
func (s *DevService) Intercepts() []InterceptView {
	i := &s.intercepts
	i.mu.Lock()
	defer i.mu.Unlock()
	out := make([]InterceptView, 0, len(i.runs))
	for _, r := range i.runs {
		out = append(out, r.view)
	}
	slices.SortFunc(out, func(a, b InterceptView) int { return strings.Compare(a.Started+a.ID, b.Started+b.ID) })
	return out
}

func (r InterceptRequest) check() error {
	if errs := validation.IsDNS1035Label(r.Service); len(errs) > 0 && r.Kind == InterceptPreview {
		return fmt.Errorf("%q cannot be the name of a service: %s", r.Service, strings.Join(errs, "; "))
	}
	switch r.Kind {
	case InterceptAll, InterceptPreview:
		if r.Header != "" || r.Value != "" {
			return errors.New("a header is only for requests with that header")
		}
	case InterceptHeader:
		if len(validation.IsHTTPHeaderName(r.Header)) > 0 {
			return fmt.Errorf("%q is not the name of a header", r.Header)
		}
		// also part of the baggage header, where these mean something
		if r.Value == "" || strings.ContainsFunc(r.Value, func(c rune) bool { return c <= ' ' || c > '~' || strings.ContainsRune(`",;=\`, c) }) {
			return errors.New("the value of the header must be letters, digits and signs, without spaces, quotes, commas, semicolons and equals signs")
		}
	default:
		return fmt.Errorf("unknown kind %q", r.Kind)
	}
	if len(r.Ports) == 0 {
		return errors.New("choose a port")
	}
	seen := map[relay.Port]bool{}
	for _, p := range r.Ports {
		if p.Port < 1 || p.Port > 65535 || p.Local < 1 || p.Local > 65535 {
			return errors.New("ports must be between 1 and 65535")
		}
		if p.UDP && r.Kind == InterceptHeader {
			return errors.New("only HTTP requests have a header, not UDP packets")
		}
		k := relay.Port{Number: p.Port, UDP: p.UDP}
		if seen[k] {
			return fmt.Errorf("port %s is given twice", k)
		}
		seen[k] = true
	}
	return nil
}

// StartIntercept sends requests to a Service to this computer until
// StopIntercept. It returns when that works. Being stopped meanwhile is not
// an error.
func (s *DevService) StartIntercept(ctx context.Context, r InterceptRequest) (InterceptView, error) {
	if err := r.check(); err != nil {
		return InterceptView{}, err
	}
	cfg, err := s.checkIntercepts(r.ConnID, r.Kind)
	if err != nil {
		return InterceptView{}, err
	}
	if r.Kind == InterceptAll {
		for _, p := range s.LocalPorts(ctx, r.Ports) {
			if p.State == LocalFree {
				return InterceptView{}, fmt.Errorf("no program listens on port %d of this computer; start it first, as it gets the requests of everybody", p.Port)
			}
		}
	}
	lc := s.browse.live(r.ConnID)
	rctx, cancel := context.WithCancel(lc.ctx)
	id := rand.Text()
	run := &interceptRun{cancel: cancel, done: make(chan struct{}), local: map[relay.Port]int{},
		claim: relay.Claim{ID: id, User: r.User, Header: r.Header, Value: r.Value},
		view:  InterceptView{ID: id, InterceptRequest: r, State: "starting", Started: time.Now().UTC().Format(time.RFC3339Nano)}}

	i := &s.intercepts
	i.mu.Lock()
	for _, o := range i.runs {
		v := o.view
		if v.State != "ended" && v.ConnID == r.ConnID && v.Namespace == r.Namespace && v.Service == r.Service {
			i.mu.Unlock()
			cancel()
			return InterceptView{}, fmt.Errorf("service %s already sends requests to this computer; stop that first", r.Service)
		}
	}
	s.browse.mu.Lock()
	if lc.ctx.Err() != nil {
		s.browse.mu.Unlock()
		i.mu.Unlock()
		cancel()
		return InterceptView{}, errDisconnected
	}
	lc.cleanups.Add(1) // Disconnect and quitting wait until the Service is put back
	s.browse.mu.Unlock()
	if i.runs == nil {
		i.runs = map[string]*interceptRun{}
	}
	i.runs[id] = run
	i.mu.Unlock()
	s.emitIntercepts()

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(rctx, stop)()
	tunnel, err := s.startIntercept(sctx, rctx, cfg, run)
	if err != nil {
		stopped := rctx.Err() != nil
		s.setIntercept(run, "stopping", nil)
		lerr := run.leave()
		s.endIntercept(run, lerr) // which keeps it in the list if that failed
		lc.cleanups.Done()
		if stopped {
			err = nil
		}
		return InterceptView{}, errors.Join(err, lerr)
	}
	i.mu.Lock()
	run.view.State = "on"
	view := run.view
	i.mu.Unlock()
	s.emitIntercepts()
	go func() {
		defer lc.cleanups.Done()
		why := s.keepIntercept(rctx, run, tunnel)
		// also when it ended by itself: a relay that is not told waits for this user to come
		// back, and whoever uses it meanwhile leaves the Service with it when they stop
		if !errors.Is(why, errEndedElsewhere) && !errors.Is(why, relay.ErrVersion) { // which leave no relay to tell
			s.setIntercept(run, "stopping", why)
			why = errors.Join(why, run.leave())
		}
		s.endIntercept(run, why)
	}()
	return view, nil
}

// startIntercept creates the relay if there is none, connects to it and points the Service to it.
func (s *DevService) startIntercept(ctx, rctx context.Context, cfg *store.Config, run *interceptRun) (*tunnel, error) {
	r := run.view.InterceptRequest
	progress := s.core.progress(r.Op)
	cl, err := s.browse.clients(ctx, r.ConnID)
	if err != nil {
		return nil, err
	}
	progress("checking service " + r.Namespace + "/" + r.Service)
	var plan *intercept.Plan
	if r.Kind == InterceptPreview {
		var ports []intercept.Port
		for _, p := range r.Ports {
			name := "port-" + strings.ReplaceAll(relay.Port{Number: p.Port, UDP: p.UDP}.String(), "/", "-")
			ports = append(ports, intercept.Port{Name: name, Port: p.Port, UDP: p.UDP})
		}
		plan, err = intercept.New(ctx, cl.Kube, r.Namespace, r.Service, ports)
	} else {
		plan, err = intercept.Check(ctx, cl.Kube, r.Namespace, r.Service)
	}
	if err != nil {
		return nil, err
	}
	for _, p := range r.Ports {
		k := slices.IndexFunc(plan.Ports, func(x intercept.Port) bool { return x.Port == p.Port && x.UDP == p.UDP })
		if k < 0 {
			return nil, fmt.Errorf("service %s has no port %d", r.Service, p.Port)
		}
		target := plan.Ports[k].Relayed()
		if other, ok := run.local[target]; ok && other != p.Local {
			return nil, fmt.Errorf("two of the ports of service %s are the same port %s of its pods, so they cannot go to different ports of this computer", r.Service, target)
		}
		if _, ok := run.local[target]; !ok {
			run.claim.Ports = append(run.claim.Ports, target)
		}
		run.local[target] = p.Local
	}
	// again: connecting may have waited for a login
	if _, err := s.checkIntercepts(r.ConnID, r.Kind); err != nil {
		return nil, err
	}
	s.intercepts.mu.Lock()
	run.cl, run.plan = cl, plan
	s.intercepts.mu.Unlock()
	progress("creating the relay")
	if err := plan.Create(ctx, cl.Kube, intercept.Relay{Image: s.core.relayImage(cfg.App), User: r.User, Grace: relayGrace}); err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, relayReady)
	defer cancel()
	return s.connectIntercept(wctx, rctx, run, cl, progress)
}

// tunnel is a connection to a relay.
type tunnel struct {
	*relay.Session
	uid  string
	done chan error // gets why it ended
}

// connectIntercept connects to the relay and points the Service to it. The
// tunnel lasts until it breaks or rctx ends.
func (s *DevService) connectIntercept(ctx, rctx context.Context, run *interceptRun, cl *cluster.Clients, progress func(string)) (*tunnel, error) {
	r := run.view.InterceptRequest
	pod, err := intercept.Ready(ctx, cl.Kube, r.Namespace, r.Service, progress)
	if err != nil {
		return nil, err
	}
	port, err := intercept.TunnelPort(pod)
	if err != nil {
		return nil, err
	}
	conn := forwardConn(rctx, cl, podID(pod), port)
	session, err := relay.Connect(ctx, conn, run.claim)
	if err != nil {
		return nil, conn.explain(err)
	}
	t := &tunnel{Session: session, uid: string(pod.UID), done: make(chan error, 1)}
	s.intercepts.mu.Lock()
	run.view.Restores, run.tunnel = intercept.Restores(pod), t
	s.intercepts.mu.Unlock()
	go func() {
		err := session.Serve(func(port relay.Port) (net.Conn, error) { return s.dialLocal(run, port) })
		t.done <- conn.explain(err)
	}()
	if r.Kind != InterceptPreview {
		if _, err = s.checkIntercepts(r.ConnID, r.Kind); err == nil {
			err = intercept.Take(ctx, cl.Kube, r.Namespace, r.Service)
		}
		if err != nil {
			t.Close()
			return nil, err
		}
	}
	return t, nil
}

// dialLocal connects to the program on this computer.
func (s *DevService) dialLocal(run *interceptRun, port relay.Port) (net.Conn, error) {
	local, ok := run.local[port]
	if !ok {
		return nil, fmt.Errorf("port %s is not sent here", port)
	}
	network, host := "tcp", "localhost" // by name, as some programs only listen on ::1
	if port.UDP {
		network, host = "udp", "127.0.0.1" // connecting tells nothing with UDP
	}
	var err error
	if port.UDP && udpState(local) == LocalFree {
		err = errors.New("not in use")
	}
	var c net.Conn
	if err == nil {
		c, err = net.DialTimeout(network, net.JoinHostPort(host, strconv.Itoa(local)), 3*time.Second)
	}
	silent := 0
	if err != nil {
		silent = local
	}
	s.intercepts.mu.Lock()
	changed := run.view.Silent != silent
	run.view.Silent = silent
	s.intercepts.mu.Unlock()
	if changed {
		s.emitIntercepts()
	}
	return c, err
}

// keepIntercept looks after an intercept until it ends, connecting again when
// the tunnel breaks. It returns why it ended when it was not asked to.
func (s *DevService) keepIntercept(ctx context.Context, run *interceptRun, t *tunnel) error {
	r := run.view.InterceptRequest
	check := time.NewTicker(interceptCheckEvery)
	defer check.Stop()
	defer func() {
		if t != nil {
			t.Close()
		}
	}()
	for {
		var broken error
		select {
		case <-ctx.Done():
			return nil
		case broken = <-t.done:
			if ctx.Err() != nil {
				return nil
			}
		case <-check.C:
			if _, err := s.checkIntercepts(r.ConnID, r.Kind); err != nil {
				return err
			}
			s.countIntercept(run, t)
			if err := s.lookIntercept(ctx, run, t); err != nil {
				return err
			}
			continue
		}
		t = nil
		s.setIntercept(run, "reconnecting", broken)
		next, err := s.reconnect(ctx, run)
		if ctx.Err() != nil {
			t = next
			return nil
		}
		if err != nil {
			return err
		}
		t = next
		s.setIntercept(run, "on", nil)
	}
}

// counts returns how many requests came to this computer, and to the pods.
func (t *tunnel) counts(id string) (hits, others int, err error) {
	st, err := t.Status()
	for _, u := range st.Users {
		if u.ID == id {
			hits = u.Hits
		}
	}
	return hits, st.Others, err
}

// countIntercept updates how many requests came here, and whether a program
// listens again on ports where none did.
func (s *DevService) countIntercept(run *interceptRun, t *tunnel) {
	hits, others, err := t.counts(run.claim.ID)
	if err != nil {
		return // the tunnel breaks soon
	}
	s.intercepts.mu.Lock()
	v := &run.view
	missing := v.Silent != 0
	s.intercepts.mu.Unlock()
	if missing {
		for _, p := range s.LocalPorts(context.Background(), v.Ports) {
			missing = missing && p.State != LocalFree
		}
	}
	s.intercepts.mu.Lock()
	changed := v.Hits != hits || v.Others != others || missing
	v.Hits, v.Others = hits, others
	if missing { // they all listen now
		v.Silent = 0
	}
	s.intercepts.mu.Unlock()
	if changed {
		s.emitIntercepts()
	}
}

// lookIntercept finds out whether somebody else ended the intercept. Trouble
// with the cluster is not that.
func (s *DevService) lookIntercept(ctx context.Context, run *interceptRun, t *tunnel) error {
	r := run.view.InterceptRequest
	if r.Kind == InterceptPreview {
		return nil // when it is removed, the tunnel breaks
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cl, err := s.browse.clients(ctx, r.ConnID)
	if err != nil {
		return nil
	}
	err = intercept.Look(ctx, cl.Kube, r.Namespace, r.Service)
	switch {
	case errors.Is(err, intercept.ErrEnded):
		return errEndedElsewhere
	case errors.Is(err, relay.ErrChanged):
		// as if it had been restored, except that nothing answers until this is done
		if err := intercept.Repair(ctx, cl.Kube, r.Namespace, r.Service); err != nil {
			return nil // tried again
		}
		// a relay that stops puts the Service back first; the tunnel breaks soon and another pod takes over
		pod, perr := intercept.Ready(ctx, cl.Kube, r.Namespace, r.Service, nil)
		if perr != nil || string(pod.UID) != t.uid {
			return nil
		}
		return errors.New("something else changed the service's selector, such as Helm or Argo CD; the service sends its requests where that says")
	}
	return nil
}

var errEndedElsewhere = errors.New("the relay was removed, so the service sends all requests to its pods again")

// reconnect connects to the relay again, for as long as there is one.
func (s *DevService) reconnect(ctx context.Context, run *interceptRun) (*tunnel, error) {
	r := run.view.InterceptRequest
	for wait := interceptRetryMax / 16; ; wait = min(2*wait, interceptRetryMax) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		if _, err := s.checkIntercepts(r.ConnID, r.Kind); err != nil {
			return nil, err
		}
		t, err := func() (*tunnel, error) {
			// each time: the connection may have been edited or its session started again
			cctx, cancel := context.WithTimeout(ctx, relayReady)
			defer cancel()
			cl, err := s.browse.clients(cctx, r.ConnID)
			if err != nil {
				return nil, err
			}
			s.intercepts.mu.Lock()
			run.cl = cl
			s.intercepts.mu.Unlock()
			return s.connectIntercept(cctx, ctx, run, cl, nil)
		}()
		switch _, refused := errors.AsType[*relay.RefusedError](err); {
		case err == nil:
			return t, nil
		case errors.Is(err, intercept.ErrEnded):
			return nil, errEndedElsewhere
		case refused, errors.Is(err, relay.ErrChanged), errors.Is(err, relay.ErrVersion):
			return nil, err
		}
		s.setIntercept(run, "reconnecting", err)
	}
}

// leave ends this user's part, also of an intercept that did not start. The
// relay puts the Service back when nobody else takes part, so quitting does
// not have to wait for that; if it may not, Theseus does.
func (run *interceptRun) leave() error {
	if run.plan == nil { // nothing was created
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), leaveTimeout)
	defer cancel()
	r := run.view.InterceptRequest
	kc := run.cl.Kube
	failed := func(err error) error {
		if err == nil {
			return nil
		}
		return fmt.Errorf("service %s/%s may not be back to normal: %w", r.Namespace, r.Service, err)
	}
	wait := 10 * time.Second // it may start again
	if run.tunnel == nil {
		wait = time.Second // it never ran
	}
	wctx, stop := context.WithTimeout(ctx, wait)
	defer stop()
	pod, err := intercept.Ready(wctx, kc, r.Namespace, r.Service, nil)
	if errors.Is(err, intercept.ErrEnded) {
		return nil
	}
	if err != nil && !errors.Is(err, intercept.ErrNotReady) {
		return failed(err)
	}
	if err != nil {
		// nobody is served by a relay that does not run, but the Service may point to it
		if run.plan.Created || r.Kind != InterceptPreview && intercept.Look(ctx, kc, r.Namespace, r.Service) == nil {
			return failed(intercept.Restore(ctx, kc, r.Namespace, r.Service))
		}
		return nil
	}
	port, err := intercept.TunnelPort(pod)
	if err != nil {
		return failed(err)
	}
	lctx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	conn := forwardConn(lctx, run.cl, podID(pod), port)
	ending, err := relay.Leave(lctx, conn, run.claim.ID, run.plan.Created)
	switch {
	case err != nil && intercept.Restores(pod):
		return fmt.Errorf("the relay could not be told (%w); it puts service %s/%s back within %s", conn.explain(err), r.Namespace, r.Service, relayGrace)
	case err != nil:
		return failed(conn.explain(err))
	case !ending: // others are connected
		return nil
	case !intercept.Restores(pod):
		return failed(intercept.Restore(ctx, kc, r.Namespace, r.Service))
	}
	for { // so that the user sees it when it does not work
		err := intercept.Look(ctx, kc, r.Namespace, r.Service)
		switch {
		case errors.Is(err, relay.ErrChanged), errors.Is(err, intercept.ErrEnded), r.Kind == InterceptPreview && err == nil:
			return nil
		case ctx.Err() != nil:
			return failed(errors.New("the relay has not put it back yet"))
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// StopIntercept ends an intercept and returns when the Service is back to
// normal, or forgets one that has ended by itself. Unknown IDs are ignored.
func (s *DevService) StopIntercept(id string) error {
	i := &s.intercepts
	i.mu.Lock()
	run := i.runs[id]
	i.mu.Unlock()
	if run == nil {
		return nil
	}
	over := false
	select {
	case <-run.done:
		over = true // and the user has seen why
	default:
		run.cancel()
		<-run.done
	}
	i.mu.Lock()
	msg := run.view.Error
	if over || msg == "" {
		delete(i.runs, id)
		msg = ""
	}
	i.mu.Unlock()
	s.emitIntercepts()
	if msg != "" { // it stays in the list
		return errors.New(msg)
	}
	return nil
}

func (s *DevService) setIntercept(run *interceptRun, state string, why error) {
	s.intercepts.mu.Lock()
	if state != "reconnecting" {
		run.view.Lost = ""
	} else if run.view.Lost == "" {
		run.view.Lost = time.Now().UTC().Format(time.RFC3339)
	}
	run.view.State, run.view.Error = state, ""
	if why != nil {
		run.view.Error = why.Error()
	}
	s.intercepts.mu.Unlock()
	s.emitIntercepts()
}

// StopIntercepts ends all intercepts, and returns when the Services are back to normal.
func (s *DevService) StopIntercepts() error {
	views := s.Intercepts()
	errs := make([]error, len(views))
	var wg sync.WaitGroup
	for i, v := range views {
		wg.Go(func() { errs[i] = s.StopIntercept(v.ID) })
	}
	wg.Wait()
	return errors.Join(errs...)
}

// InterceptTest is what became of a test request.
type InterceptTest struct {
	Reached bool   `json:"reached"` // it came to this computer
	Status  string `json:"status"`  // of the answer, such as "200 OK"; empty if it is not HTTP
}

// TestIntercept sends an HTTP request to the first TCP port of an intercept
// where others in the cluster would, and tells whether it came here.
func (s *DevService) TestIntercept(ctx context.Context, id string) (InterceptTest, error) {
	s.intercepts.mu.Lock()
	run := s.intercepts.runs[id]
	var v InterceptView
	var t *tunnel
	if run != nil {
		v, t = run.view, run.tunnel
	}
	s.intercepts.mu.Unlock()
	k := slices.IndexFunc(v.Ports, func(p InterceptPort) bool { return !p.UDP })
	if run == nil || v.State != "on" || k < 0 {
		return InterceptTest{}, errors.New("there is nothing to test")
	}
	if err := s.browse.checkWritable(v.ConnID); err != nil {
		return InterceptTest{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cl, err := s.browse.clients(ctx, v.ConnID)
	if err != nil {
		return InterceptTest{}, err
	}
	pod, err := intercept.Ready(ctx, cl.Kube, v.Namespace, v.Service, nil)
	if err != nil {
		return InterceptTest{}, err
	}
	i := slices.IndexFunc(run.plan.Ports, func(p intercept.Port) bool { return p.Port == v.Ports[k].Port && !p.UDP })
	before, _, err := t.counts(run.claim.ID)
	if err != nil {
		return InterceptTest{}, err
	}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
			return forwardConn(ctx, cl, podID(pod), run.plan.Ports[i].Target), nil
		}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s.%s:%d/", v.Service, v.Namespace, v.Ports[k].Port), nil)
	if err != nil {
		return InterceptTest{}, err
	}
	if v.Kind == InterceptHeader {
		req.Header.Set(v.Header, v.Value)
	}
	var out InterceptTest
	res, reqErr := hc.Do(req)
	if reqErr == nil {
		_ = res.Body.Close()
		out.Status = res.Status
	}
	after, _, err := t.counts(run.claim.ID)
	s.intercepts.mu.Lock()
	out.Reached = err == nil && after > before && run.view.Silent == 0
	s.intercepts.mu.Unlock()
	if !out.Reached && reqErr != nil {
		return out, reqErr
	}
	s.countIntercept(run, t)
	return out, nil
}

// endIntercept ends a run. It stays in the list only when it ended by itself.
func (s *DevService) endIntercept(run *interceptRun, why error) {
	run.cancel()
	s.intercepts.mu.Lock()
	run.view.State, run.view.Error = "ended", ""
	if why != nil {
		run.view.Error = why.Error()
	} else {
		delete(s.intercepts.runs, run.view.ID)
	}
	s.intercepts.mu.Unlock()
	close(run.done)
	s.emitIntercepts()
}

// TakenService is a Service with a relay, of this or another Theseus.
type TakenService struct {
	intercept.Taken
	Users  []relay.User `json:"users"`           // who is connected
	Others int          `json:"others"`          // requests and connections that went to the pods
	Error  string       `json:"error,omitempty"` // why the relay does not tell
}

// TakenServices returns the Services with a relay in a namespace, or in all
// of them with "".
func (s *DevService) TakenServices(ctx context.Context, connID, namespace string) ([]TakenService, error) {
	if err := s.browse.checkWritable(connID); err != nil { // asking the relays takes port forwarding
		return nil, err
	}
	cl, err := s.browse.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	l, err := intercept.List(ctx, cl.Kube, namespace)
	if err != nil {
		return nil, err
	}
	out := make([]TakenService, len(l))
	var wg sync.WaitGroup
	for k, t := range l {
		out[k] = TakenService{Taken: t, Users: []relay.User{}}
		if t.Broken {
			continue
		}
		wg.Go(func() {
			sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			st, err := relayStatus(sctx, cl, t.Namespace, t.Service)
			if err != nil {
				out[k].Error = err.Error()
				return
			}
			out[k].Users, out[k].Others = st.Users, st.Others
		})
	}
	wg.Wait()
	return out, nil
}

func relayStatus(ctx context.Context, cl *cluster.Clients, namespace, service string) (relay.Status, error) {
	pod, err := intercept.Ready(ctx, cl.Kube, namespace, service, nil)
	if err != nil {
		return relay.Status{}, err
	}
	port, err := intercept.TunnelPort(pod)
	if err != nil {
		return relay.Status{}, err
	}
	conn := forwardConn(ctx, cl, podID(pod), port)
	st, err := relay.AskStatus(ctx, conn)
	return st, conn.explain(err)
}

// RestoreService gives a Service back to its pods and removes its relay. If
// somebody is connected to it, or that cannot be found out, it only does so with force.
func (s *DevService) RestoreService(ctx context.Context, connID, namespace, service string, force bool) error {
	if err := s.browse.checkWritable(connID); err != nil {
		return err
	}
	cl, err := s.browse.clients(ctx, connID)
	if err != nil {
		return err
	}
	if !force {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		st, err := relayStatus(sctx, cl, namespace, service)
		switch {
		case errors.Is(err, intercept.ErrEnded): // the relay is gone, which leaves the Service broken
		case err != nil:
			return fmt.Errorf("it cannot be found out whether somebody uses the relay: %w", err)
		case len(st.Users) > 0:
			return fmt.Errorf("%s is connected to the relay", st.Users[0].User)
		}
	}
	return intercept.Restore(ctx, cl.Kube, namespace, service)
}

// podConn is a connection to a port of a pod.
type podConn struct {
	net.Conn
	mu     sync.Mutex
	err    error
	failed chan struct{} // closed when the forwarding has ended
}

// forwardConn connects to a port of a pod by port forwarding, until ctx ends.
func forwardConn(ctx context.Context, cl *cluster.Clients, pod kstream.Pod, port int) *podConn {
	near, far := net.Pipe()
	c := &podConn{Conn: near, failed: make(chan struct{})}
	go func() {
		err := cl.PortForward(ctx, pod, port, far)
		_ = far.Close() // it is open after a ConnectError
		c.mu.Lock()
		c.err = err
		c.mu.Unlock()
		close(c.failed)
	}()
	return c
}

// explain returns why the forwarding failed, if it did, instead of an error
// that only says that the connection is closed.
func (c *podConn) explain(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*relay.RefusedError](err); ok || errors.Is(err, relay.ErrVersion) {
		return err
	}
	select {
	case <-c.failed:
	case <-time.After(100 * time.Millisecond):
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return cmp.Or(c.err, err)
}

func (s *DevService) emitIntercepts() {
	s.core.opts.Emit(EventIntercepts, InterceptsEvent{})
	s.watched()
}
