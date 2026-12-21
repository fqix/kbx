package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

func debugPod() *corev1.Pod {
	run := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	return &corev1.Pod{
		TypeMeta:   metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "d"},
		Spec: corev1.PodSpec{NodeName: "n", Containers: []corev1.Container{
			{Name: "app", SecurityContext: &corev1.SecurityContext{RunAsUser: new(int64(1000))}}, {Name: "crash"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "app", State: run},
			{Name: "crash", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}},
	}
}

func TestDebugContainer(t *testing.T) {
	ec, err := debugContainer(debugPod(), "dbg", "img", "app", DebugGeneral)
	if err != nil || ec.Name != "dbg" || ec.Image != "img" || ec.TargetContainerName != "app" || !ec.Stdin || ec.TTY {
		t.Fatalf("%+v %v", ec, err)
	}
	if sc := ec.SecurityContext; *sc.RunAsUser != 0 || *sc.RunAsNonRoot || sc.Privileged != nil || len(sc.Capabilities.Add) != 1 || sc.Capabilities.Add[0] != "SYS_PTRACE" {
		t.Errorf("general: %+v", sc)
	}
	ec, _ = debugContainer(debugPod(), "dbg", "img", "", DebugPrivileged)
	if sc := ec.SecurityContext; !*sc.Privileged || *sc.RunAsUser != 0 {
		t.Errorf("privileged: %+v", sc)
	}

	// restricted: the user of the target, else of the pod, else nobody; never root
	podUser := debugPod()
	podUser.Spec.SecurityContext = &corev1.PodSecurityContext{RunAsUser: new(int64(2000))}
	root := debugPod()
	root.Spec.Containers[0].SecurityContext.RunAsUser = new(int64(0))
	for _, c := range []struct {
		pod    *corev1.Pod
		target string
		want   int64
	}{{debugPod(), "app", 1000}, {podUser, "app", 1000}, {podUser, "", 2000}, {debugPod(), "", nobody}, {root, "app", nobody}} {
		ec, err := debugContainer(c.pod, "dbg", "img", c.target, DebugRestricted)
		if err != nil {
			t.Fatal(err)
		}
		sc := ec.SecurityContext
		if *sc.RunAsUser != c.want || !*sc.RunAsNonRoot || *sc.AllowPrivilegeEscalation || sc.Capabilities.Drop[0] != "ALL" || len(sc.Capabilities.Add) != 0 || sc.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
			t.Errorf("restricted, target %q: want user %d, got %+v", c.target, c.want, sc)
		}
	}

	for name, c := range map[string]struct {
		change  func(*corev1.Pod)
		target  string
		profile string
		want    string
	}{
		"static":     {func(p *corev1.Pod) { p.Annotations = map[string]string{mirrorAnnotation: "x"} }, "app", DebugGeneral, "static pod"},
		"deleted":    {func(p *corev1.Pod) { p.DeletionTimestamp = new(metav1.Now()) }, "app", DebugGeneral, "being deleted"},
		"finished":   {func(p *corev1.Pod) { p.Status.Phase = corev1.PodSucceeded }, "", DebugGeneral, "finished"},
		"no node":    {func(p *corev1.Pod) { p.Spec.NodeName = "" }, "", DebugGeneral, "not on a node"},
		"crashing":   {func(*corev1.Pod) {}, "crash", DebugGeneral, "not running"},
		"no target":  {func(*corev1.Pod) {}, "nope", DebugGeneral, "not running"},
		"no profile": {func(*corev1.Pod) {}, "app", "", "unknown debug profile"},
	} {
		p := debugPod()
		c.change(p)
		if _, err := debugContainer(p, "dbg", "img", c.target, c.profile); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// debugAPI is an API server with the pod d/p. state is what the container gets
// once it is added; refuse, if set, answers the patch instead.
type debugAPI struct {
	mu      sync.Mutex
	pod     *corev1.Pod
	state   corev1.ContainerState
	refuse  *metav1.Status
	events  []corev1.Event
	failing int  // requests for the pod to refuse
	told    bool // attached to, which is how the container is ended
}

func (a *debugAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	const path = "/api/v1/namespaces/d/pods/p"
	switch {
	case r.URL.Path == path && r.Method == http.MethodGet && a.failing > 0:
		a.failing--
		http.Error(w, "try again", http.StatusInternalServerError)
		return
	case r.URL.Path == path && r.Method == http.MethodGet:
	case r.URL.Path == path+"/ephemeralcontainers" && r.Method == http.MethodPatch:
		if a.refuse != nil {
			w.WriteHeader(int(a.refuse.Code))
			_ = json.NewEncoder(w).Encode(a.refuse)
			return
		}
		var patch corev1.Pod
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &patch); err != nil || r.Header.Get("Content-Type") != "application/strategic-merge-patch+json" {
			http.Error(w, "bad patch", http.StatusBadRequest)
			return
		}
		a.pod.Spec.EphemeralContainers = append(a.pod.Spec.EphemeralContainers, patch.Spec.EphemeralContainers...)
		for _, c := range patch.Spec.EphemeralContainers {
			a.pod.Status.EphemeralContainerStatuses = append(a.pod.Status.EphemeralContainerStatuses, corev1.ContainerStatus{Name: c.Name, State: a.state})
		}
	case r.URL.Path == path+"/attach": // the line cannot be sent here, but it ends the container
		a.told = true
		a.pod.Status.EphemeralContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}
		http.Error(w, "no", http.StatusForbidden)
		return
	case r.URL.Path == "/api/v1/namespaces/d/events":
		_ = json.NewEncoder(w).Encode(corev1.EventList{TypeMeta: metav1.TypeMeta{Kind: "EventList", APIVersion: "v1"}, Items: a.events})
		return
	default:
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(a.pod)
}

func (a *debugAPI) ended() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.told
}

func newDebugTest(t *testing.T, production bool) (*BrowseService, *debugAPI, DebugRequest) {
	t.Helper()
	api := &debugAPI{pod: debugPod(), state: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	core, st := newCore(t, func(o *Options) { o.Emit = func(string, any) {} })
	ref := store.NewSecretRef()
	if err := st.PutSecret(ref, []byte("t")); err != nil {
		t.Fatal(err)
	}
	if err := core.update(func(cfg *store.Config) error {
		cfg.Connections = append(cfg.Connections, model.Connection{ID: "c1", Name: "fake", Mode: model.ModeDirect, Production: production,
			Cluster: &model.ClusterAccess{Server: srv.URL, Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: ref}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return NewBrowseService(core), api, DebugRequest{ConnID: "c1", Namespace: "d", Pod: "p", Target: "app", Profile: DebugGeneral}
}

func TestStartDebug(t *testing.T) {
	ctx := context.Background()
	b, api, r := newDebugTest(t, false)
	name, err := b.StartDebug(ctx, "s", r)
	if err != nil {
		t.Fatal(err)
	}
	if ec := api.pod.Spec.EphemeralContainers; len(ec) != 1 || ec[0].Name != name || ec[0].Image != model.DefaultNodeShellImage || ec[0].ImagePullPolicy != corev1.PullIfNotPresent {
		t.Fatalf("added %+v", ec)
	}
	if list, err := b.Containers(ctx, "c1", "d", "p"); err != nil || len(list) != 3 || list[2] != (ContainerInfo{Name: name, Debug: true}) {
		t.Errorf("containers: %+v %v", list, err)
	}
	if api.ended() {
		t.Fatal("ended too early")
	}
	b.StopStream("s")
	eventually(t, "the container to be told to end", api.ended)
	if list, _ := b.Containers(ctx, "c1", "d", "p"); len(list) != 2 {
		t.Errorf("a container that ended is still offered: %+v", list)
	}

	// quitting waits until it is told
	b, api, r = newDebugTest(t, false)
	if _, err := b.StartDebug(ctx, "s", r); err != nil {
		t.Fatal(err)
	}
	if err := b.ServiceShutdown(); err != nil || !api.ended() {
		t.Errorf("shutdown: %v, told %v", err, api.ended())
	}
}

func TestStartDebugRefused(t *testing.T) {
	ctx := context.Background()
	b, api, r := newDebugTest(t, true)
	if _, err := b.StartDebug(ctx, "s", r); err == nil || !strings.Contains(err.Error(), "production") || len(api.pod.Spec.EphemeralContainers) != 0 {
		t.Errorf("production: %v", err)
	}

	b, api, r = newDebugTest(t, false)
	for want, st := range map[string]*metav1.Status{
		"admin and edit roles":       {Code: 403, Reason: metav1.StatusReasonForbidden, Message: `pods "p" is forbidden: User "u" cannot patch resource "pods/ephemeralcontainers"`},
		"restricted permissions":     {Code: 403, Reason: metav1.StatusReasonForbidden, Message: `pods "p" is forbidden: violates PodSecurity "baseline:latest"`},
		"does not support ephemeral": {Code: 404, Reason: metav1.StatusReasonNotFound, Message: "the server could not find the requested resource", Details: &metav1.StatusDetails{}},
		`pods "p" not found`:         {Code: 404, Reason: metav1.StatusReasonNotFound, Message: `pods "p" not found`, Details: &metav1.StatusDetails{Name: "p", Kind: "pods"}},
	} {
		st.TypeMeta, st.Status = metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, "Failure"
		api.refuse = st
		_, err := b.StartDebug(ctx, "s", r)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), st.Message) {
			t.Errorf("want %q, got %v", want, err)
		}
		if strings.Contains(st.Message, "not found") && strings.Contains(err.Error(), "support") {
			t.Errorf("a missing pod is not a missing feature: %v", err)
		}
	}
	api.refuse = nil
	api.state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ErrImagePull", Message: "denied"}}
	if _, err := b.StartDebug(ctx, "s", r); err == nil || !strings.Contains(err.Error(), "cannot be pulled (ErrImagePull: denied)") {
		t.Errorf("image: %v", err)
	}
	r.Image = "two words"
	if _, err := b.StartDebug(ctx, "s", r); err == nil || !strings.Contains(err.Error(), "invalid image") {
		t.Errorf("image name: %v", err)
	}
	if err := b.ServiceShutdown(); err != nil || api.ended() {
		t.Errorf("shutdown: %v, told %v", err, api.ended())
	}
}

// Closing the tab while the image is pulled ends the container once it runs.
func TestDebugStoppedWhileStarting(t *testing.T) {
	b, api, r := newDebugTest(t, false)
	defer b.ServiceShutdown()
	api.state = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}}
	errc := make(chan error, 1)
	go func() { _, err := b.StartDebug(context.Background(), "s", r); errc <- err }()
	eventually(t, "the container to be added", func() bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		return len(api.pod.Status.EphemeralContainerStatuses) == 1
	})
	b.StopStream("s")
	if err := <-errc; err == nil {
		t.Fatal("should have been cancelled")
	}
	api.mu.Lock()
	api.pod.Status.EphemeralContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	api.mu.Unlock()
	eventually(t, "the container to be told to end", api.ended)
}

// Kubernetes expands $(VAR) in commands and turns $$ into $, so the script has
// to be escaped to reach the shell as it is.
func TestDebugMainEscaped(t *testing.T) {
	ec, err := debugContainer(debugPod(), "dbg", "img", "app", DebugGeneral)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(ec.Command[2], "$$", "$"); got != debugMain || !strings.Contains(got, "kill $$") || !strings.HasPrefix(got, "trap ") {
		t.Errorf("the shell would get %q", got)
	}
}

// The kubelet reports a failed pull twice, and only once says why.
func TestDebugEventFailure(t *testing.T) {
	b, api, _ := newDebugTest(t, false)
	defer b.ServiceShutdown()
	cl, err := b.clients(context.Background(), "c1")
	if err != nil {
		t.Fatal(err)
	}
	event := func(container, msg string, ago time.Duration) corev1.Event {
		return corev1.Event{InvolvedObject: corev1.ObjectReference{Name: "p", FieldPath: "spec.ephemeralContainers{" + container + "}"}, Reason: "Failed", Message: msg,
			LastTimestamp: metav1.NewTime(time.Now().Add(-ago))}
	}
	failure := func(events ...corev1.Event) string {
		api.mu.Lock()
		api.events = events
		api.mu.Unlock()
		if err := eventFailure(context.Background(), cl, "d", "p", "dbg"); err != nil {
			return err.Error()
		}
		return ""
	}
	if got := failure(event("dbg", `Failed to pull image "x": denied`, 2*time.Second), event("dbg", "Error: ErrImagePull", time.Second)); !strings.Contains(got, "the image cannot be pulled") || !strings.Contains(got, "denied") {
		t.Errorf("image: %q", got)
	}
	if got := failure(event("dbg", "older", time.Minute), event("dbg", "Error: invalid target container", time.Second), event("other", "newest", 0)); !strings.Contains(got, "cannot start: Error: invalid target container") {
		t.Errorf("target: %q", got)
	}
	if got := failure(event("other", "not ours", 0), event("dbg", "Error: ErrImagePull", 0)); got != "" {
		t.Errorf("nothing that says why: %q", got)
	}
}

// A request that fails while the container is ended must not leave it running.
func TestDebugEndRetries(t *testing.T) {
	b, api, r := newDebugTest(t, false)
	defer b.ServiceShutdown()
	if _, err := b.StartDebug(context.Background(), "s", r); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	api.failing = 2
	api.mu.Unlock()
	b.StopStream("s")
	eventually(t, "the container to be told to end", api.ended)
}
