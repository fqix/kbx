package service

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/store"
)

// Cordon marks a node unschedulable, or schedulable again with on=false.
func (s *BrowseService) Cordon(ctx context.Context, connID, node string, on bool) (Change, error) {
	o, err := s.writeOptions(connID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return Change{}, err
	}
	return kube.Cordon(ctx, cl, node, on, o)
}

// DrainRequest drains a node; Op ties the EventProgress steps to the call.
type DrainRequest struct {
	ConnID         string `json:"conn_id"`
	Node           string `json:"node"`
	Op             string `json:"op"`
	Force          bool   `json:"force"`
	DeleteEmptyDir bool   `json:"delete_empty_dir"`
	TimeoutSeconds int    `json:"timeout_seconds"` // 0 is 5 minutes
}

// Drain cordons a node and evicts its pods (see kube.Drain), reporting each step.
func (s *BrowseService) Drain(ctx context.Context, r DrainRequest) (Change, error) {
	o, err := s.writeOptions(r.ConnID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		return Change{}, err
	}
	return kube.Drain(ctx, cl, r.Node, kube.DrainOptions{
		Force: r.Force, DeleteEmptyDir: r.DeleteEmptyDir, Timeout: time.Duration(r.TimeoutSeconds) * time.Second,
	}, o, s.core.progress(r.Op))
}

// TriggerCronJob runs a CronJob now.
func (s *BrowseService) TriggerCronJob(ctx context.Context, ref ObjectRef) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, err := s.clients(ctx, ref.ConnID)
	if err != nil {
		return Change{}, err
	}
	return kube.TriggerCronJob(ctx, cl, ref.Namespace, ref.Name, o)
}

// SuspendCronJob suspends a CronJob, or resumes it with on=false.
func (s *BrowseService) SuspendCronJob(ctx context.Context, ref ObjectRef, on bool) (Change, error) {
	o, err := s.writeOptions(ref.ConnID, false, false)
	if err != nil {
		return Change{}, err
	}
	cl, err := s.clients(ctx, ref.ConnID)
	if err != nil {
		return Change{}, err
	}
	return kube.SuspendCronJob(ctx, cl, ref.Namespace, ref.Name, on, o)
}

const (
	nodeShellNS    = "kube-system"
	nodeShellLabel = "theseus.fqix.io/node-shell"
)

// NodeShellRequest opens a root shell on a node.
type NodeShellRequest struct {
	ConnID string `json:"conn_id"`
	Node   string `json:"node"`
	Op     string `json:"op"` // EventProgress steps while the pod starts
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
	Image  string `json:"image,omitempty"` // empty: the default node shell image
}

// StartNodeShell starts a privileged pod on a node that shares the host's
// namespaces, and opens a terminal in it that enters the host with nsenter
// (see StartExec for the events). The pod is deleted when the terminal ends,
// also when StopStream or quitting ends it while the pod still starts.
func (s *BrowseService) StartNodeShell(ctx context.Context, streamID string, r NodeShellRequest) error {
	if err := s.checkWritable(r.ConnID); err != nil {
		return err
	}
	image := strings.TrimSpace(r.Image)
	if err := checkImage(image); err != nil {
		return err
	}
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	image = cmp.Or(image, nodeShellImage(cfg))
	// registered before connecting, so that StopStream and Disconnect reach it from here on
	st := s.startStream(streamID, r.ConnID)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(st.ctx, cancel)()
	cl, err := s.clients(ctx, r.ConnID)
	if err != nil {
		s.endStream(streamID, st)
		return err
	}
	progress := s.core.progress(r.Op)
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	name := fmt.Sprintf("theseus-node-shell-%s", hex.EncodeToString(suffix))
	privileged := true
	pod := &corev1.Pod{
		Name: name, Namespace: nodeShellNS, Labels: map[string]string{nodeShellLabel: r.Node},
		Spec: corev1.PodSpec{
			NodeName: r.Node, HostPID: true, HostNetwork: true, HostIPC: true,
			RestartPolicy: corev1.RestartPolicyNever,
			Tolerations:   []corev1.Toleration{{Operator: corev1.TolerationOpExists}},
			// a forgotten pod (Theseus crashed) goes away after 6 hours
			ActiveDeadlineSeconds:         new(int64(6 * 3600)),
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{{
				Name: "shell", Image: image, Command: []string{"sleep", "21600"},
				// also for a latest tag: an image on the node runs without asking a registry that may limit pulls
				ImagePullPolicy: corev1.PullIfNotPresent,
				SecurityContext: &corev1.SecurityContext{Privileged: &privileged},
				Stdin:           true, TTY: true,
			}},
		},
	}
	// Disconnect and quitting cancel the stream under s.mu before they wait for the cleanups
	s.mu.Lock()
	if st.ctx.Err() != nil {
		s.mu.Unlock()
		s.endStream(streamID, st)
		return errDisconnected
	}
	st.conn.cleanups.Add(1)
	s.mu.Unlock()
	cleanup := func() {
		defer st.conn.cleanups.Done()
		dctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = cl.Kube.CoreV1().Pods(nodeShellNS).Delete(dctx, name, metav1.DeleteOptions{GracePeriodSeconds: new(int64(0))})
	}
	progress("creating pod " + nodeShellNS + "/" + name + " on " + r.Node)
	if _, err := cl.Kube.CoreV1().Pods(nodeShellNS).Create(ctx, pod, metav1.CreateOptions{FieldManager: fieldManager}); err != nil {
		s.endStream(streamID, st)
		if ctx.Err() != nil { // cancelled halfway: the API server may have created it
			cleanup()
		} else {
			st.conn.cleanups.Done()
		}
		return fmt.Errorf("create the node shell pod: %w", err)
	}
	if err := waitRunning(ctx, s, r.ConnID, name, progress); err != nil {
		s.endStream(streamID, st)
		cleanup()
		return err
	}
	progress("entering the host")
	s.startTerminal(streamID, st, cl, ExecRequest{ConnID: r.ConnID, Namespace: nodeShellNS, Pod: name, Container: "shell", Cols: r.Cols, Rows: r.Rows,
		Command: []string{"nsenter", "-t", "1", "-m", "-u", "-i", "-n", "-p", "--", "sh", "-c", "if command -v bash >/dev/null 2>&1; then exec bash -l; else exec sh -l; fi"}}, cleanup)
	return nil
}

// nodeShellImage is the default node shell image.
func nodeShellImage(cfg *store.Config) string { return cfg.App.ShellImages()[0] }

// checkImage refuses what cannot be an image name; empty passes.
func checkImage(image string) error {
	if strings.ContainsAny(image, " \t\n") {
		return fmt.Errorf("invalid image %q", image)
	}
	return nil
}

// waitRunning waits up to two minutes for the node shell pod to run.
func waitRunning(ctx context.Context, s *BrowseService, connID, name string, progress func(string)) error {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(2 * time.Minute)
	last := ""
	for time.Now().Before(deadline) {
		p, err := cl.Kube.CoreV1().Pods(nodeShellNS).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if p.Status.Phase == corev1.PodRunning {
			return nil
		}
		if p.Status.Phase == corev1.PodFailed || p.Status.Phase == corev1.PodSucceeded {
			return fmt.Errorf("the node shell pod stopped: %s", p.Status.Message)
		}
		state := string(p.Status.Phase)
		for _, c := range p.Status.ContainerStatuses {
			if w := c.State.Waiting; w != nil && w.Reason != "" {
				state = w.Reason
				if strings.Contains(w.Reason, "ErrImagePull") || w.Reason == "ImagePullBackOff" || w.Reason == "InvalidImageName" {
					return fmt.Errorf("the node shell image cannot be pulled (%s: %s); set another image in Settings", w.Reason, w.Message)
				}
			}
		}
		if state != last {
			progress("pod is " + state)
			last = state
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return errors.New("the node shell pod did not start within 2 minutes")
}
