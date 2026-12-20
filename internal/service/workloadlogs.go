package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/model"
)

const (
	maxWorkloadLogs = 20 // containers of a workload followed at once
	// Each followed log is an ssh session of its own that kubectlSessions in
	// internal/remote does not count; sshd allows 10 per connection by default.
	maxWorkloadLogsKubectl = 3

	workloadLogTail    = 100  // lines of each container that was there at the start
	workloadLogTailNew = 1000 // lines of one that came later: what it logged before Theseus noticed it
)

// workloadLogPoll is how often the pods of a followed workload are listed.
var workloadLogPoll = 5 * time.Second // shorter in tests

// WorkloadLogOptions selects the logs of a workload's pods.
type WorkloadLogOptions struct {
	ConnID        string `json:"conn_id"`
	Resource      string `json:"resource"`
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	Container     string `json:"container"`
	AllContainers bool   `json:"all_containers"`
	Timestamps    bool   `json:"timestamps"`
}

// WorkloadLogStatus tells how many containers of a workload are followed.
type WorkloadLogStatus struct {
	Following int    `json:"following"`
	Waiting   int    `json:"waiting"`         // not followed, because too many others are
	Error     string `json:"error,omitempty"` // why pods cannot be listed or a log cannot be read; it is tried again
}

// logSource is one run of a container in a pod of a workload. A restarted
// container is a new one, with a log of its own.
type logSource struct {
	pod, container string
	id             string // the container ID
	label          string
	running        bool
}

// logSources lists the containers that have a log, those of the newest pods first.
func logSources(pods []corev1.Pod, o WorkloadLogOptions) []logSource {
	pods = slices.Clone(pods)
	slices.SortFunc(pods, func(a, b corev1.Pod) int {
		return cmp.Or(b.CreationTimestamp.Compare(a.CreationTimestamp.Time), strings.Compare(a.Name, b.Name))
	})
	var out []logSource
	for _, p := range pods {
		for _, c := range slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses) {
			if !o.AllContainers && c.Name != o.Container {
				continue
			}
			// the run whose log the kubelet serves
			id := ""
			switch {
			case c.State.Running != nil:
				id = c.ContainerID
			case c.State.Terminated != nil:
				id = c.State.Terminated.ContainerID
			case c.LastTerminationState.Terminated != nil: // waiting to be restarted
				id = c.LastTerminationState.Terminated.ContainerID
			}
			if id == "" {
				continue
			}
			label := p.Name
			if o.AllContainers {
				label += "/" + c.Name
			}
			out = append(out, logSource{pod: p.Name, container: c.Name, id: id, label: label, running: c.State.Running != nil})
		}
	}
	return out
}

// workloadPodLister returns a function that lists the pods of the workload.
func (s *BrowseService) workloadPodLister(ctx context.Context, o WorkloadLogOptions) (*cluster.Clients, func(context.Context) ([]corev1.Pod, error), error) {
	cl, _, ri, err := s.object(ctx, ObjectRef{ConnID: o.ConnID, Resource: o.Resource, Namespace: o.Namespace, Name: o.Name})
	if err != nil {
		return nil, nil, err
	}
	obj, err := ri.Get(ctx, o.Name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, err
	}
	sel, keep, err := workloadPods(obj)
	if err != nil {
		return nil, nil, err
	}
	return cl, func(ctx context.Context) ([]corev1.Pod, error) {
		list, err := cl.Kube.CoreV1().Pods(o.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return nil, fmt.Errorf("list pods: %w", err)
		}
		if keep == nil {
			return list.Items, nil
		}
		return slices.DeleteFunc(list.Items, func(p corev1.Pod) bool { return !keep(p.ObjectMeta) }), nil
	}, nil
}

// FollowWorkloadLogs streams the logs of all pods of a workload as EventLog
// events with the given stream ID until StopStream, each line prefixed with
// [pod] or [pod/container]. It picks up new pods and restarted containers. It
// returns once the pods have been found.
func (s *BrowseService) FollowWorkloadLogs(ctx context.Context, stream string, o WorkloadLogOptions) error {
	// registered before anything else, so that StopStream reaches it
	st := s.startStream(stream, o.ConnID)
	cfg, err := s.core.load()
	if err != nil {
		s.endStream(stream, st)
		return err
	}
	limit := maxWorkloadLogs
	for _, c := range cfg.Connections {
		if c.ID == o.ConnID && c.Mode == model.ModeSSHKubectl {
			limit = maxWorkloadLogsKubectl
		}
	}
	cl, list, err := s.workloadPodLister(st.ctx, o)
	var pods []corev1.Pod
	if err == nil {
		pods, err = list(st.ctx)
	}
	if err != nil {
		s.endStream(stream, st)
		return err
	}
	emit := func(e LogEvent) { e.Stream = stream; s.core.opts.Emit(EventLog, e) }
	f := &logFollower{
		cl: cl, o: o, limit: limit, lines: make(chan string, 256), runs: map[string]*logRun{},
		report: func(ws WorkloadLogStatus) { emit(LogEvent{Workload: &ws}) },
	}
	go f.run(st.ctx, pods, list)
	go func() {
		defer s.endStream(stream, st)
		batchLines(f.lines, func(text string) { emit(LogEvent{Text: text}) })
		emit(LogEvent{Done: true})
	}()
	return nil
}

// logFollower follows the logs of a workload's pods.
type logFollower struct {
	cl     *cluster.Clients
	o      WorkloadLogOptions
	limit  int
	lines  chan string
	report func(WorkloadLogStatus)
	wg     sync.WaitGroup

	mu       sync.Mutex
	runs     map[string]*logRun // by container ID; those that ended too, so that they are not read again
	current  []logSource        // of the last list of pods
	waiting  int
	listErr  error
	reported *WorkloadLogStatus // nil before the first report
}

// logRun is the state of following one logSource.
type logRun struct {
	open   bool
	tail   int64
	last   time.Time // when the last of it arrived, by the wall clock: the other one may stop while the computer sleeps
	ended  time.Time // when its log ended
	broken bool      // it ended with an error, so there may be more
	err    error     // why it could not be opened, or broke off; kept until it is open
}

// run follows the logs until ctx is done, then closes lines.
func (f *logFollower) run(ctx context.Context, pods []corev1.Pod, list func(context.Context) ([]corev1.Pod, error)) {
	defer close(f.lines)
	defer f.wg.Wait()
	tick := time.NewTicker(workloadLogPoll)
	defer tick.Stop()
	tail := int64(workloadLogTail)
	for {
		f.follow(ctx, logSources(pods, f.o), tail)
		tail = workloadLogTailNew
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			p, err := list(ctx)
			f.update(ctx, func() { f.listErr = err })
			if err == nil {
				pods = p
				break
			}
		}
	}
}

// follow starts following the sources that are not followed yet, as far as the
// limit allows. tail applies to those seen for the first time.
func (f *logFollower) follow(ctx context.Context, sources []logSource, tail int64) {
	f.update(ctx, func() {
		// those that failed go last, so that they do not keep the others waiting
		failed := func(src logSource) int {
			if r := f.runs[src.id]; r != nil && r.err != nil {
				return 1
			}
			return 0
		}
		slices.SortStableFunc(sources, func(a, b logSource) int { return failed(a) - failed(b) })
		f.current, f.waiting = sources, 0
		open := 0
		for _, r := range f.runs {
			if r.open {
				open++
			}
		}
		for _, src := range sources {
			r := f.runs[src.id]
			if r == nil {
				r = &logRun{tail: tail}
				f.runs[src.id] = r
			}
			opts := &corev1.PodLogOptions{Container: src.container, Follow: true, Timestamps: f.o.Timestamps}
			switch {
			case r.open:
				continue
			case r.ended.IsZero():
				opts.TailLines = &r.tail
			case (src.running || r.broken) && time.Since(r.ended) >= workloadLogPoll:
				// The connection was lost, not the container: its status would say
				// so by now. Go on from the last line, not from when the loss was
				// noticed; a line or two may come twice.
				opts.SinceSeconds = new(int64(max(0, time.Now().Round(0).Sub(r.last)).Seconds()) + 1)
			default:
				continue
			}
			if open >= f.limit {
				f.waiting++
				continue
			}
			open++
			r.open = true
			f.wg.Go(func() { f.read(ctx, src, r, opts) })
		}
	})
}

// read follows one log to its end.
func (f *logFollower) read(ctx context.Context, src logSource, r *logRun, opts *corev1.PodLogOptions) {
	in := &timedReader{last: r.last}
	if in.last.IsZero() {
		in.last = time.Now().Round(0)
	}
	rc, err := f.cl.Kube.CoreV1().Pods(f.o.Namespace).GetLogs(src.pod, opts).Stream(ctx)
	if err != nil {
		f.update(ctx, func() { r.open, r.err = false, err })
		return
	}
	f.update(ctx, func() { r.err = nil })
	in.ReadCloser = rc
	err = scanLog(logStream{container: src.label, rc: in}, true, f.lines)
	f.update(ctx, func() { r.open, r.last, r.ended, r.broken, r.err = false, in.last, time.Now(), err != nil, err })
}

// timedReader remembers when data last arrived.
type timedReader struct {
	io.ReadCloser
	last time.Time
}

func (t *timedReader) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if n > 0 {
		t.last = time.Now().Round(0)
	}
	return n, err
}

// update changes the state and reports the status if that changed it.
func (f *logFollower) update(ctx context.Context, change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
	ws := WorkloadLogStatus{Waiting: f.waiting}
	for _, r := range f.runs {
		if r.open && r.err == nil { // not while one that failed is tried again
			ws.Following++
		}
	}
	if f.listErr != nil {
		ws.Error = f.listErr.Error()
	}
	for _, src := range f.current {
		if r := f.runs[src.id]; ws.Error == "" && r.err != nil {
			ws.Error = src.label + ": " + r.err.Error()
		}
	}
	if (f.reported == nil || ws != *f.reported) && ctx.Err() == nil {
		f.reported = &ws
		f.report(ws)
	}
}

// SaveWorkloadLogs asks where to save and writes the whole logs of the
// workload's pods there, one after another. A log that cannot be read, e.g. of
// a container that is gone, gets a line that says so. It returns the path, or
// "" when the user cancelled.
func (s *BrowseService) SaveWorkloadLogs(ctx context.Context, o WorkloadLogOptions) (string, error) {
	if s.core.opts.SaveFile == nil {
		return "", errors.New("saving files is not available")
	}
	name := o.Name
	if !o.AllContainers && o.Container != "" {
		name += "-" + o.Container
	}
	path, err := s.core.opts.SaveFile("Save the logs", name+".log")
	if err != nil || path == "" {
		return "", err
	}
	cl, list, err := s.workloadPodLister(ctx, o)
	if err != nil {
		return "", err
	}
	pods, err := list(ctx)
	if err != nil {
		return "", err
	}
	sources := logSources(pods, o)
	if len(sources) == 0 {
		return "", errors.New("no pod has a log")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	lines := make(chan string, 256)
	errc := make(chan error, 1)
	go func() {
		defer close(lines)
		var failed error
		read := 0
		for _, src := range sources {
			rc, err := cl.Kube.CoreV1().Pods(o.Namespace).GetLogs(src.pod, &corev1.PodLogOptions{Container: src.container, Timestamps: o.Timestamps}).Stream(ctx)
			if err == nil {
				err = scanLog(logStream{container: src.label, rc: rc}, true, lines)
			}
			if err != nil {
				failed = fmt.Errorf("read the log of %s: %w", src.label, err)
				lines <- "[" + src.label + "] Theseus: cannot read the log: " + err.Error()
				continue
			}
			read++
		}
		if read > 0 && ctx.Err() == nil {
			failed = nil
		}
		errc <- failed
	}()
	return writeLines(path, f, lines, errc)
}
