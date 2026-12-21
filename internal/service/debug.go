package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kstream"
)

// What a debug container may do, like the profiles of kubectl debug.
const (
	DebugGeneral    = "general"    // root, and may trace processes
	DebugRestricted = "restricted" // passes the restricted Pod Security Standard
	DebugPrivileged = "privileged"
)

// debugMain is the main process of a debug container; shells are run beside it.
// It waits for a line on its standard input, which endDebug sends. Ending it
// ends the container and with it the shells: those outlive their connection.
// A signal would not do: in the target's process namespace, process 1 is the
// target. After 6 hours it ends by itself, in case Theseus is gone. Without a
// target it is process 1 itself, which gets SIGTERM only if it handles it: the
// pod could not be deleted before its grace period is over.
const debugMain = `trap 'exit 0' TERM; (sleep 21600 && kill $$) 2>/dev/null & read x`

// debugStart is how long the image may take to be pulled and the container to
// run: images with tools can be large, and closing the tab cancels it.
const debugStart = 10 * time.Minute

// mirrorAnnotation marks the API server's copy of a static pod.
const mirrorAnnotation = "kubernetes.io/config.mirror"

// DebugRequest adds a debug container to a pod.
type DebugRequest struct {
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Image     string `json:"image"`   // needs sh; empty uses the image of node shells
	Target    string `json:"target"`  // the container whose processes it sees; empty for none
	Profile   string `json:"profile"` // DebugGeneral, DebugRestricted or DebugPrivileged
	Op        string `json:"op"`      // EventProgress steps while it starts
}

// StartDebug adds an ephemeral container to a running pod and waits until it
// runs; StartExec then opens shells in the container whose name it returns. The
// container ends on StopStream with the given ID, on Disconnect and on
// quitting, but stays listed in the pod: Kubernetes cannot remove it.
func (s *BrowseService) StartDebug(ctx context.Context, streamID string, r DebugRequest) (string, error) {
	if err := s.checkWritable(r.ConnID); err != nil {
		return "", err
	}
	cfg, err := s.core.load()
	if err != nil {
		return "", err
	}
	image := cmp.Or(strings.TrimSpace(r.Image), nodeShellImage(cfg))
	if strings.ContainsAny(image, " \t\n") {
		return "", fmt.Errorf("invalid image %q", image)
	}
	// registered before connecting, so that StopStream and Disconnect reach it from here on
	st := s.startStream(streamID, r.ConnID)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(st.ctx, cancel)()
	started := false
	defer func() {
		if !started {
			s.endStream(streamID, st)
		}
	}()
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		return "", err
	}
	pods := cl.Kube.CoreV1().Pods(r.Namespace)
	pod, err := pods.Get(ctx, r.Pod, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	name := "theseus-debug-" + hex.EncodeToString(suffix)
	ec, err := debugContainer(pod, name, image, r.Target, r.Profile)
	if err != nil {
		return "", err
	}
	patch, err := json.Marshal(map[string]any{"spec": map[string]any{"ephemeralContainers": []corev1.EphemeralContainer{ec}}})
	if err != nil {
		return "", err
	}
	// Disconnect and quitting cancel the stream under s.mu before they wait for the cleanups
	s.mu.Lock()
	if st.ctx.Err() != nil {
		s.mu.Unlock()
		return "", errDisconnected
	}
	st.conn.cleanups.Add(1)
	s.mu.Unlock()
	cleanup := func() {
		defer st.conn.cleanups.Done()
		endDebug(st.conn.ctx, cl, r.Namespace, r.Pod, name)
	}
	progress := s.core.progress(r.Op)
	progress("adding container " + name + " (" + image + ") to " + r.Pod)
	if _, err := pods.Patch(ctx, r.Pod, types.StrategicMergePatchType, patch, metav1.PatchOptions{FieldManager: fieldManager}, "ephemeralcontainers"); err != nil {
		if ctx.Err() != nil { // cancelled halfway: the API server may have added it
			go cleanup()
		} else {
			st.conn.cleanups.Done()
		}
		return "", debugRefused(err)
	}
	if err := waitDebug(ctx, cl, r.Namespace, r.Pod, name, progress); err != nil {
		go cleanup()
		return "", err
	}
	started = true
	go func() {
		<-st.ctx.Done()
		s.endStream(streamID, st)
		cleanup()
	}()
	return name, nil
}

// debugContainer builds the ephemeral container, or says why the pod cannot have it.
func debugContainer(pod *corev1.Pod, name, image, target, profile string) (corev1.EphemeralContainer, error) {
	none := corev1.EphemeralContainer{}
	switch {
	case pod.Annotations[mirrorAnnotation] != "":
		return none, errors.New("a static pod cannot have debug containers")
	case pod.DeletionTimestamp != nil:
		return none, errors.New("the pod is being deleted")
	case pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed:
		return none, errors.New("the pod has finished")
	case pod.Spec.NodeName == "":
		return none, errors.New("the pod is not on a node yet")
	}
	// the runtime refuses to join the processes of a container that does not run,
	// and the debug container would then stay in ContainerCreating
	if target != "" {
		st := containerStatus(pod, target)
		if st == nil || st.State.Running == nil {
			return none, fmt.Errorf("container %s is not running, so its processes cannot be shared; choose another container, or none", target)
		}
	}
	sec, err := debugSecurity(pod, target, profile)
	if err != nil {
		return none, err
	}
	// Kubernetes turns $$ in a command into $
	return corev1.EphemeralContainer{
		EphemeralContainerCommon: corev1.EphemeralContainerCommon{
			Name: name, Image: image, Command: []string{"sh", "-c", strings.ReplaceAll(debugMain, "$", "$$")}, Stdin: true, SecurityContext: sec,
			ImagePullPolicy: corev1.PullIfNotPresent, // as for node shells
		},
		TargetContainerName: target,
	}, nil
}

// nobody is the user of restricted debug containers when the target's is not known.
const nobody = 65534

func debugSecurity(pod *corev1.Pod, target, profile string) (*corev1.SecurityContext, error) {
	switch profile {
	// root also where the pod asks for another user: images with tools expect it
	case DebugGeneral:
		return &corev1.SecurityContext{RunAsUser: new(int64(0)), RunAsNonRoot: new(false),
			Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"SYS_PTRACE"}}}, nil
	case DebugPrivileged:
		return &corev1.SecurityContext{RunAsUser: new(int64(0)), RunAsNonRoot: new(false), Privileged: new(true)}, nil
	case DebugRestricted:
		// as the target's user, if it has one, it may see the target's files
		user := int64(nobody)
		if sc := pod.Spec.SecurityContext; sc != nil && sc.RunAsUser != nil && *sc.RunAsUser != 0 {
			user = *sc.RunAsUser
		}
		for _, c := range slices.Concat(pod.Spec.InitContainers, pod.Spec.Containers) {
			if sc := c.SecurityContext; c.Name == target && sc != nil && sc.RunAsUser != nil && *sc.RunAsUser != 0 {
				user = *sc.RunAsUser
			}
		}
		return &corev1.SecurityContext{RunAsUser: &user, RunAsNonRoot: new(true), AllowPrivilegeEscalation: new(false),
			Capabilities:   &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}, nil
	}
	return nil, fmt.Errorf("unknown debug profile %q", profile)
}

// debugRefused explains why the API server did not add the container.
func debugRefused(err error) error {
	se, ok := errors.AsType[*apierrors.StatusError](err)
	if !ok {
		return err
	}
	switch {
	case apierrors.IsForbidden(err) && strings.Contains(err.Error(), "violates PodSecurity"):
		return fmt.Errorf("%w. Choose the restricted permissions to pass the namespace's Pod Security level", err)
	case apierrors.IsForbidden(err) && strings.Contains(err.Error(), "pods/ephemeralcontainers"):
		return fmt.Errorf("%w. It needs the permission to patch pods/ephemeralcontainers, which the default admin and edit roles do not include", err)
	// a missing pod is named in the details, a missing subresource is not
	case apierrors.IsNotFound(err) && (se.ErrStatus.Details == nil || se.ErrStatus.Details.Name == ""):
		return fmt.Errorf("this cluster does not support ephemeral containers: %w", err)
	}
	return err
}

// containerStatus returns the status of any kind of container of the pod, or nil.
func containerStatus(p *corev1.Pod, name string) *corev1.ContainerStatus {
	all := slices.Concat(p.Status.InitContainerStatuses, p.Status.ContainerStatuses, p.Status.EphemeralContainerStatuses)
	if i := slices.IndexFunc(all, func(c corev1.ContainerStatus) bool { return c.Name == name }); i >= 0 {
		return &all[i]
	}
	return nil
}

const staysInPod = "the container stays listed in the pod until the pod is recreated"

// debugFailure returns why a container will not run, or nil.
func debugFailure(st *corev1.ContainerStatus) error {
	if st == nil {
		return nil
	}
	if t := st.State.Terminated; t != nil {
		return fmt.Errorf("the debug container stopped (%s, exit code %d) %s; its image needs sh", t.Reason, t.ExitCode, t.Message)
	}
	w := st.State.Waiting
	if w == nil {
		return nil
	}
	switch w.Reason {
	case "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "ErrImageNeverPull":
		return fmt.Errorf("the image cannot be pulled (%s: %s); %s", w.Reason, w.Message, staysInPod)
	case "CreateContainerConfigError", "CreateContainerError", "RunContainerError":
		return fmt.Errorf("the debug container cannot start (%s: %s); %s", w.Reason, w.Message, staysInPod)
	}
	return nil
}

// waitDebug waits until the container runs.
func waitDebug(ctx context.Context, cl *cluster.Clients, ns, pod, name string, progress func(string)) error {
	deadline := time.Now().Add(debugStart)
	last := ""
	for i := 1; time.Now().Before(deadline); i++ {
		p, err := cl.Kube.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
		if err != nil {
			return err
		}
		st := containerStatus(p, name)
		if st != nil && st.State.Running != nil {
			return nil
		}
		if err := debugFailure(st); err != nil {
			return err
		}
		state := "waiting for the kubelet"
		if st != nil && st.State.Waiting != nil && st.State.Waiting.Reason != "" {
			state = st.State.Waiting.Reason
		}
		if state != last {
			progress("container is " + state)
			last = state
		}
		// what the runtime refuses shows up only as an event
		if i%10 == 0 {
			if err := eventFailure(ctx, cl, ns, pod, name); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("the debug container did not start within %s; %s", debugStart, staysInPod)
}

// eventFailure returns why an ephemeral container does not start, from the
// latest event of the kubelet that says so, or nil.
func eventFailure(ctx context.Context, cl *cluster.Clients, ns, pod, name string) error {
	list, err := cl.Kube.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: fields.Set{"involvedObject.name": pod, "reason": "Failed"}.String()})
	if err != nil {
		return nil // waiting goes on without
	}
	var latest corev1.Event
	for _, e := range list.Items {
		if e.Message == "Error: ErrImagePull" || e.Message == "Error: ImagePullBackOff" {
			continue // another event tells the reason
		}
		if strings.Contains(e.InvolvedObject.FieldPath, "{"+name+"}") && !eventTime(e).Before(eventTime(latest)) {
			latest = e
		}
	}
	switch {
	case latest.Message == "":
		return nil
	case strings.HasPrefix(latest.Message, "Failed to pull image"):
		return fmt.Errorf("the image cannot be pulled (%s); %s", latest.Message, staysInPod)
	}
	return fmt.Errorf("the debug container cannot start: %s; %s", latest.Message, staysInPod)
}

// endDebug ends a debug container, also one that is still starting. conn is
// done once the connection is closed: it then has no longer than Disconnect waits.
func endDebug(conn context.Context, cl *cluster.Clients, ns, pod, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), debugStart)
	defer cancel()
	defer context.AfterFunc(conn, func() { time.AfterFunc(shutdownCleanup, cancel) })()
	for attempts := 0; attempts < 10; {
		p, err := cl.Kube.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return
		}
		if err == nil {
			st := containerStatus(p, name)
			if debugFailure(st) != nil { // it has stopped, or will not start
				return
			}
			if st != nil && st.State.Running != nil {
				// the line its main process waits for, see debugMain
				attempts++
				actx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = cl.Exec(actx, kstream.ExecOptions{Namespace: ns, Pod: pod, Container: name, Attach: true}, strings.NewReader("\n"), io.Discard, io.Discard, nil)
				cancel()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
}
