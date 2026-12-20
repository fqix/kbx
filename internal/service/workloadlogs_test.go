package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// logAPI is an API server with the StatefulSet d/web and the pods of the test.
type logAPI struct {
	mu     sync.Mutex
	pods   []corev1.Pod
	open   map[string]int    // followed logs, by pod
	drop   map[string]func() // ends the followed log of a pod
	reads  []string          // the log requests
	broken map[string]bool   // pods whose log cannot be read
	abort  map[string]bool   // pods whose log breaks off after its first line, once
}

func logPod(name, id string, age time.Duration) corev1.Pod {
	isCtrl := true
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "d", CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
			OwnerReferences: []metav1.OwnerReference{{UID: "u1", Controller: &isCtrl}}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "main", ContainerID: id,
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}
}

func (a *logAPI) set(pods ...corev1.Pod) {
	a.mu.Lock()
	a.pods = pods
	a.mu.Unlock()
}

func (a *logAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.open {
		n += c
	}
	return n
}

func (a *logAPI) requests(pod string) (out []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.reads {
		if strings.HasPrefix(r, pod+"?") {
			out = append(out, r)
		}
	}
	return out
}

func (a *logAPI) end(pod string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.drop[pod]()
}

func (a *logAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch path := r.URL.Path; {
	case path == "/api":
		fmt.Fprint(w, `{"kind":"APIVersions","versions":["v1"]}`)
	case path == "/apis":
		fmt.Fprint(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[{"name":"apps","versions":[{"groupVersion":"apps/v1","version":"v1"}],"preferredVersion":{"groupVersion":"apps/v1","version":"v1"}}]}`)
	case path == "/api/v1":
		fmt.Fprint(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list","watch"]}]}`)
	case path == "/apis/apps/v1":
		fmt.Fprint(w, `{"kind":"APIResourceList","groupVersion":"apps/v1","resources":[{"name":"statefulsets","namespaced":true,"kind":"StatefulSet","verbs":["get","list","watch"]}]}`)
	case path == "/apis/apps/v1/namespaces/d/statefulsets/web":
		fmt.Fprint(w, `{"kind":"StatefulSet","apiVersion":"apps/v1","metadata":{"name":"web","namespace":"d","uid":"u1"},"spec":{"selector":{"matchLabels":{"app":"web"}}}}`)
	case path == "/api/v1/namespaces/d/pods":
		if got := r.URL.Query().Get("labelSelector"); got != "app=web" {
			http.Error(w, "selector "+got, http.StatusBadRequest)
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		_ = json.NewEncoder(w).Encode(corev1.PodList{TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"}, Items: a.pods})
	case strings.HasSuffix(path, "/log"):
		pod := strings.Split(path, "/")[6]
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		a.mu.Lock()
		a.reads = append(a.reads, pod+"?"+r.URL.RawQuery)
		n, broken := len(a.reads), a.broken[pod]
		follow := r.URL.Query().Get("follow") == "true"
		if !broken && follow {
			a.open[pod]++
			a.drop[pod] = cancel
		}
		a.mu.Unlock()
		if broken {
			http.Error(w, "no such container", http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, "line of %s, request %d\n", pod, n)
		a.mu.Lock()
		abort := a.abort[pod]
		delete(a.abort, pod)
		if abort && follow {
			a.open[pod]--
		}
		a.mu.Unlock()
		if abort {
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		if follow {
			w.(http.Flusher).Flush()
			<-ctx.Done()
			a.mu.Lock()
			a.open[pod]--
			a.mu.Unlock()
		}
	default:
		http.NotFound(w, r)
	}
}

// logEvents collects the events of one followed log.
type logEvents struct {
	mu     sync.Mutex
	text   string
	status WorkloadLogStatus
	done   bool
}

func (l *logEvents) emit(_ string, data any) {
	e, ok := data.(LogEvent)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text += e.Text
	l.done = l.done || e.Done
	if e.Workload != nil {
		l.status = *e.Workload
	}
}

func (l *logEvents) get() (string, WorkloadLogStatus, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text, l.status, l.done
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// not restored: a follower that is stopping may still read it
func init() { workloadLogPoll = 50 * time.Millisecond }

func newLogTest(t *testing.T, pods ...corev1.Pod) (*BrowseService, *logAPI, *logEvents, WorkloadLogOptions) {
	t.Helper()
	api := &logAPI{pods: pods, open: map[string]int{}, drop: map[string]func(){}, broken: map[string]bool{}, abort: map[string]bool{}}
	srv := httptest.NewServer(api)
	core, st := newCore(t, nil)
	events := &logEvents{}
	core.opts.Emit = events.emit
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "c1", Mode: model.ModeDirect,
			Cluster: &model.ClusterAccess{Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: ref}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	b := NewBrowseService(core)
	t.Cleanup(func() {
		b.StopStream("s")
		eventually(t, "the logs to close", func() bool { return api.count() == 0 })
		b.ServiceShutdown()
		srv.Close()
	})
	return b, api, events, WorkloadLogOptions{ConnID: "c1", Resource: "statefulsets.v1.apps", Namespace: "d", Name: "web", Container: "main"}
}

func TestFollowWorkloadLogs(t *testing.T) {
	foreign := logPod("foreign", "x1", time.Hour) // matches the selector but belongs to something else
	foreign.OwnerReferences = nil
	b, api, events, o := newLogTest(t, logPod("web-0", "a1", time.Hour), foreign)
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	has := func(s string) func() bool {
		return func() bool { text, _, _ := events.get(); return strings.Contains(text, s) }
	}
	following := func(n int) func() bool {
		return func() bool { _, st, _ := events.get(); return st == WorkloadLogStatus{Following: n} }
	}
	eventually(t, "the first pod", has("[web-0] line of web-0"))

	// a pod that comes later
	api.set(logPod("web-0", "a1", time.Hour), logPod("web-1", "b1", 0))
	eventually(t, "the new pod", has("[web-1] line of web-1"))
	eventually(t, "two followed", following(2))

	// the container of web-0 crashes, waits, and is started again
	api.end("web-0")
	crashed := logPod("web-0", "a1", time.Hour)
	crashed.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
	crashed.Status.ContainerStatuses[0].LastTerminationState.Terminated = &corev1.ContainerStateTerminated{ContainerID: "a1"}
	api.set(crashed, logPod("web-1", "b1", 0))
	eventually(t, "one followed", following(1))
	time.Sleep(4 * workloadLogPoll) // several lists of pods
	if got := api.requests("web-0"); len(got) != 1 {
		t.Fatalf("the log of the crashed container was read again: %q", got)
	}
	api.set(logPod("web-0", "a2", time.Hour), logPod("web-1", "b1", 0))
	eventually(t, "the restarted container", func() bool { return len(api.requests("web-0")) == 2 })
	eventually(t, "two followed again", following(2))

	// the connection of web-1's log drops while its container runs on, a while
	// after the last line: the time before the drop counts too
	time.Sleep(1100 * time.Millisecond)
	api.end("web-1")
	eventually(t, "web-1 to be followed again", func() bool { return len(api.requests("web-1")) == 2 })
	q, _ := url.ParseQuery(strings.TrimPrefix(api.requests("web-1")[1], "web-1?"))
	if since, _ := strconv.Atoi(q.Get("sinceSeconds")); since < 2 || q.Has("tailLines") {
		t.Errorf("the log should go on from its last line: %v", q)
	}
	eventually(t, "two followed in the end", following(2))

	if got := api.requests("foreign"); len(got) != 0 {
		t.Errorf("read the log of a pod of something else: %q", got)
	}
	b.StopStream("s")
	eventually(t, "the end", func() bool { _, _, done := events.get(); return done })
	if n := api.count(); n != 0 {
		eventually(t, "the logs to close", func() bool { return api.count() == 0 })
	}
}

func TestFollowWorkloadLogsLimit(t *testing.T) {
	var pods []corev1.Pod
	for i := range maxWorkloadLogs + 2 {
		pods = append(pods, logPod(fmt.Sprintf("web-%d", i), fmt.Sprintf("id%d", i), time.Duration(i)*time.Minute))
	}
	b, api, events, o := newLogTest(t, pods...)
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	status := func(want WorkloadLogStatus) func() bool {
		return func() bool { _, st, _ := events.get(); return st == want && api.count() == want.Following }
	}
	eventually(t, "the limit", status(WorkloadLogStatus{Following: maxWorkloadLogs, Waiting: 2}))
	if got := api.requests(pods[maxWorkloadLogs].Name); len(got) != 0 {
		t.Errorf("the oldest pods should wait: %q", got)
	}
	// a container that ends makes room for the next
	pods[0].Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: "id0"}}
	api.set(pods...)
	api.end("web-0")
	eventually(t, "one to move up", status(WorkloadLogStatus{Following: maxWorkloadLogs, Waiting: 1}))
}

func TestFollowWorkloadLogsError(t *testing.T) {
	b, api, events, o := newLogTest(t, logPod("web-0", "a1", time.Hour), logPod("web-1", "b1", 0))
	api.mu.Lock()
	api.broken["web-0"] = true
	api.mu.Unlock()
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the error", func() bool {
		text, st, _ := events.get()
		return strings.Contains(text, "[web-1]") && st.Following == 1 && strings.HasPrefix(st.Error, "web-0: ")
	})
	api.mu.Lock()
	api.broken["web-0"] = false
	api.mu.Unlock()
	eventually(t, "the error to clear", func() bool { _, st, _ := events.get(); return st == WorkloadLogStatus{Following: 2} })

	o.Name = "gone"
	if err := b.FollowWorkloadLogs(context.Background(), "s2", o); err == nil {
		t.Error("a workload that does not exist should fail")
	}
}

// Logs that cannot be read must not keep the others waiting.
func TestFollowWorkloadLogsFailingFirst(t *testing.T) {
	pods := []corev1.Pod{logPod("good", "good", time.Hour)}
	for i := range maxWorkloadLogs {
		pods = append(pods, logPod(fmt.Sprintf("bad-%d", i), fmt.Sprintf("bad%d", i), time.Minute))
	}
	b, api, events, o := newLogTest(t, pods...)
	for _, p := range pods[1:] {
		api.broken[p.Name] = true
	}
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the pod whose log works", func() bool { text, _, _ := events.get(); return strings.Contains(text, "[good] line") })
}

// The log of a container that has exited is read on if it broke off.
func TestFollowWorkloadLogsBrokenOff(t *testing.T) {
	done := logPod("web-0", "a1", time.Hour)
	done.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: "a1"}}
	b, api, _, o := newLogTest(t, done)
	api.abort["web-0"] = true
	failed := make(chan string, 16)
	b.core.opts.Emit = func(_ string, data any) {
		if e, ok := data.(LogEvent); ok && e.Workload != nil && e.Workload.Error != "" {
			failed <- e.Workload.Error
		}
	}
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the log to be read on", func() bool { return len(api.requests("web-0")) == 2 })
	select {
	case msg := <-failed:
		if !strings.HasPrefix(msg, "web-0: ") {
			t.Errorf("error: %q", msg)
		}
	case <-time.After(5 * time.Second):
		t.Error("the status should say that the log broke off")
	}
}

func TestScanLogLongLine(t *testing.T) {
	lines := make(chan string, 16)
	text := strings.Repeat("x", maxLogLine+10) + "\nnext\n"
	if err := scanLog(logStream{rc: io.NopCloser(strings.NewReader(text))}, false, lines); err != nil {
		t.Fatal(err)
	}
	close(lines)
	var got []int
	last := ""
	for l := range lines {
		got, last = append(got, len(l)), l
	}
	if !slices.Equal(got, []int{maxLogLine, 10, 4}) || last != "next" {
		t.Errorf("line lengths %v, last %q", got, last)
	}
}

func TestSaveWorkloadLogs(t *testing.T) {
	b, api, _, o := newLogTest(t, logPod("web-0", "a1", time.Hour), logPod("web-1", "b1", 0))
	path := filepath.Join(t.TempDir(), "out.log")
	b.core.opts.SaveFile = func(_, name string) (string, error) {
		if name != "web-main.log" {
			t.Errorf("suggested name %q", name)
		}
		return path, nil
	}
	api.broken["web-0"] = true
	if got, err := b.SaveWorkloadLogs(context.Background(), o); err != nil || got != path {
		t.Fatalf("save: %q %v", got, err)
	}
	data, _ := os.ReadFile(path)
	if text := string(data); !strings.Contains(text, "[web-1] line of web-1") || !strings.Contains(text, "[web-0] Theseus: cannot read the log") {
		t.Errorf("saved log: %q", text)
	}
	api.broken["web-1"] = true
	if _, err := b.SaveWorkloadLogs(context.Background(), o); err == nil {
		t.Error("should fail when no log can be read")
	}
}

// Without pods the status still has to come, so that the view can say so.
func TestFollowWorkloadLogsNoPods(t *testing.T) {
	b, api, events, o := newLogTest(t)
	statuses := make(chan WorkloadLogStatus, 16)
	b.core.opts.Emit = func(name string, data any) {
		events.emit(name, data)
		if e, ok := data.(LogEvent); ok && e.Workload != nil {
			statuses <- *e.Workload
		}
	}
	if err := b.FollowWorkloadLogs(context.Background(), "s", o); err != nil {
		t.Fatal(err)
	}
	select {
	case st := <-statuses:
		if st != (WorkloadLogStatus{}) {
			t.Errorf("status: %+v", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no status")
	}
	api.set(logPod("web-0", "a1", 0))
	eventually(t, "the first pod", func() bool { text, _, _ := events.get(); return strings.Contains(text, "[web-0]") })
}
