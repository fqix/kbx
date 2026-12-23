//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const debugNS = "theseus-it-debug"

// TestDebug adds debug containers to a pod whose image has no shell, uses
// them, and checks that they end while the pod goes on.
func TestDebug(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	terms := &termSink{out: map[string]*strings.Builder{}, end: map[string]service.TermEvent{}}
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: os.Getenv("HOME"), Emit: terms.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()

	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = kc.CoreV1().Namespaces().Delete(ctx, debugNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, debugNS, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: debugNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), debugNS, metav1.DeleteOptions{}) })
	get := func(t *testing.T, pod string) *corev1.Pod {
		t.Helper()
		p, err := kc.CoreV1().Pods(debugNS).Get(ctx, pod, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	create := func(name string) {
		t.Helper()
		p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers: []corev1.Container{
				{Name: "app", Image: distrolessImage, ImagePullPolicy: corev1.PullIfNotPresent},
				{Name: "crash", Image: shellImage, ImagePullPolicy: corev1.PullNever, Command: []string{"sh", "-c", "exit 1"}},
			},
		}}
		if _, err := kc.CoreV1().Pods(debugNS).Create(ctx, p, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, name+" to run and crash", func() bool {
			st := get(t, name).Status.ContainerStatuses
			return len(st) == 2 && st[0].State.Running != nil && st[1].RestartCount > 0 && st[1].State.Running == nil
		})
	}
	ended := func(t *testing.T, pod, container string) func() bool {
		return func() bool {
			for _, st := range get(t, pod).Status.EphemeralContainerStatuses {
				if st.Name == container {
					return st.State.Terminated != nil
				}
			}
			return false
		}
	}
	create("plain")
	req := service.DebugRequest{Namespace: debugNS, Pod: "plain", Image: shellImage, Target: "app", Profile: service.DebugGeneral}

	var direct model.Connection
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			r := req
			r.ConnID = conn.ID
			debug := "debug-" + conn.ID
			if conn.Mode == model.ModeSSHKubectl {
				before := len(get(t, "plain").Spec.EphemeralContainers)
				if _, err := b.StartDebug(ctx, debug, r); err == nil || !strings.Contains(err.Error(), "read-only") {
					t.Errorf("ssh-kubectl: %v", err)
				}
				if len(get(t, "plain").Spec.EphemeralContainers) != before {
					t.Error("ssh-kubectl added a container")
				}
				return
			}
			name, err := b.StartDebug(ctx, debug, r)
			if err != nil {
				t.Fatal(err)
			}
			ctrs, err := b.Containers(ctx, conn.ID, debugNS, "plain")
			if err != nil || ctrs[len(ctrs)-1] != (service.ContainerInfo{Name: name, Debug: true}) {
				t.Errorf("containers: %+v %v", ctrs, err)
			}

			// two shells, one after the other, as Reconnect does
			for _, stream := range []string{"one-" + conn.ID, "two-" + conn.ID} {
				if err := b.StartExec(ctx, stream, service.ExecRequest{ConnID: conn.ID, Namespace: debugNS, Pod: "plain", Container: name, Cols: 120, Rows: 24}); err != nil {
					t.Fatal(err)
				}
				// computed, so that the echo of what is typed does not match
				for in, want := range map[string]string{
					"read c < /proc/1/comm; echo process-$c\r":                 "process-pause",
					"[ -e /proc/1/root/pause ] && echo sees-$((40+2))-files\r": "sees-42-files",
				} {
					if err := b.ExecInput(stream, in); err != nil {
						t.Fatal(err)
					}
					waitOutput(t, terms, stream, want)
				}
				b.StopStream(stream)
			}

			if conn.Mode == model.ModeDirect { // close the tab, or disconnect
				direct = conn.Connection
				b.StopStream(debug)
			} else if err := b.Disconnect(ctx, conn.ID); err != nil {
				t.Error(err)
			}
			waitUntil(t, "the debug container to end", ended(t, "plain", name))
			if st := get(t, "plain").Status.ContainerStatuses[0]; st.RestartCount != 0 || st.State.Running == nil {
				t.Errorf("the target was disturbed: %+v", st)
			}
		})
	}

	req.ConnID = direct.ID
	bad := req
	bad.Target = "crash"
	if _, err := b.StartDebug(ctx, "crash", bad); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("a target that crashed: %v", err)
	}
	bad.Target, bad.Image = "", "docker.io/library/no-such-image-theseus:1"
	if _, err := b.StartDebug(ctx, "image", bad); err == nil || !strings.Contains(err.Error(), "cannot be pulled") {
		t.Errorf("an image that does not exist: %v", err)
	}

	// without a target its main process is process 1, which must not hold up the pod's deletion
	alone := req
	alone.Target = ""
	if _, err := b.StartDebug(ctx, "alone", alone); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := kc.CoreV1().Pods(debugNS).Delete(ctx, "plain", metav1.DeleteOptions{GracePeriodSeconds: new(int64(30))}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the pod to be deleted", func() bool {
		_, err := kc.CoreV1().Pods(debugNS).Get(ctx, "plain", metav1.GetOptions{})
		return err != nil
	})
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("deleting the pod took %s", took)
	}

	// a namespace with a Pod Security level takes the restricted permissions only
	create("guarded")
	if _, err := kc.CoreV1().Namespaces().Patch(ctx, debugNS, types.MergePatchType, []byte(`{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"baseline"}}}`), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	guarded := req
	guarded.Pod = "guarded"
	if _, err := b.StartDebug(ctx, "general", guarded); err == nil || !strings.Contains(err.Error(), "Choose the restricted permissions") {
		t.Errorf("general permissions: %v", err)
	}
	guarded.Profile = service.DebugRestricted
	name, err := b.StartDebug(ctx, "restricted", guarded)
	if err != nil {
		t.Fatalf("restricted permissions: %v", err)
	}
	b.StopStream("restricted")
	waitUntil(t, "the restricted container to end", ended(t, "guarded", name))
}
