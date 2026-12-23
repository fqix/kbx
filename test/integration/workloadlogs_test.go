//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const logsNS = "theseus-it-logs"

// TestWorkloadLogs follows the logs of Deployments over each kind of
// connection: pods added by scaling up, a container that restarts, and more
// pods than an ssh-kubectl connection follows at once.
func TestWorkloadLogs(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	sink := &eventSink{}
	saveDir := t.TempDir()
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: sink.emit,
		SaveFile: func(_, name string) (string, error) { return filepath.Join(saveDir, name), nil }})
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
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	_ = kc.CoreV1().Namespaces().Delete(ctx, logsNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, logsNS, metav1.GetOptions{})
		return err != nil
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: logsNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), logsNS, metav1.DeleteOptions{}) })

	deploy := func(t *testing.T, name, script string, replicas int32) service.WorkloadLogOptions {
		t.Helper()
		l := map[string]string{"app": name}
		d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: appsv1.DeploymentSpec{
			Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: l},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: l}, Spec: corev1.PodSpec{
				TerminationGracePeriodSeconds: new(int64(0)),
				Containers: []corev1.Container{{Name: "main", Image: shellImage, ImagePullPolicy: corev1.PullNever, Stdin: true,
					Command: []string{"sh", "-c", script}}}, // read -t on the open stdin is its sleep: the image has none
			}},
		}}
		if _, err := kc.AppsV1().Deployments(logsNS).Create(ctx, d, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		return service.WorkloadLogOptions{Resource: "deployments.v1.apps", Namespace: logsNS, Name: name, Container: "main"}
	}
	scale := func(t *testing.T, name string, n int) {
		t.Helper()
		sc, err := kc.AppsV1().Deployments(logsNS).GetScale(ctx, name, metav1.GetOptions{})
		if err == nil {
			sc.Spec.Replicas = int32(n)
			_, err = kc.AppsV1().Deployments(logsNS).UpdateScale(ctx, name, sc, metav1.UpdateOptions{})
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	for i, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			talk := deploy(t, fmt.Sprintf("talk-%d", i), "i=0; while :; do echo line-$i; i=$((i+1)); read -t 1 x; done", 2)
			talk.ConnID = conn.ID
			stream := "talk-" + conn.ID
			// read returns the text so far, the pods in it, and the last status
			read := func(stream string) (text string, pods map[string]bool, st service.WorkloadLogStatus) {
				sink.mu.Lock()
				defer sink.mu.Unlock()
				pods = map[string]bool{}
				for _, ev := range sink.events {
					if e, ok := ev.(service.LogEvent); ok && e.Stream == stream {
						text += e.Text
						if e.Workload != nil {
							st = *e.Workload
						}
					}
				}
				for line := range strings.Lines(text) {
					if p, _, ok := strings.Cut(line, "] "); ok {
						pods[strings.TrimPrefix(p, "[")] = true
					}
				}
				return text, pods, st
			}
			if err := b.FollowWorkloadLogs(ctx, stream, talk); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, "two pods", func() bool { _, pods, _ := read(stream); return len(pods) == 2 })
			scale(t, talk.Name, 4)
			want := service.WorkloadLogStatus{Following: 4}
			if conn.Mode == model.ModeSSHKubectl {
				want = service.WorkloadLogStatus{Following: 3, Waiting: 1}
			}
			waitUntil(t, fmt.Sprintf("the new pods: %+v", want), func() bool {
				_, pods, st := read(stream)
				return st == want && len(pods) == want.Following
			})
			b.StopStream(stream)
			text, _, _ := read(stream)
			seen := map[string]bool{}
			for line := range strings.Lines(text) {
				if seen[line] {
					t.Errorf("line came twice: %s", line)
				}
				seen[line] = true
			}

			path, err := b.SaveWorkloadLogs(ctx, talk)
			if err != nil {
				t.Fatal(err)
			}
			if data, _ := os.ReadFile(path); strings.Count(string(data), "] line-0\n") != 4 {
				t.Errorf("the saved log should have the start of 4 pods:\n%.2000s", data)
			}
			scale(t, talk.Name, 0)

			flaky := deploy(t, fmt.Sprintf("flaky-%d", i), "read id < /proc/sys/kernel/random/uuid; echo begin-$id; read -t 2 x; exit 1", 1)
			flaky.ConnID, flaky.AllContainers, flaky.Container = conn.ID, true, ""
			stream = "flaky-" + conn.ID
			if err := b.FollowWorkloadLogs(ctx, stream, flaky); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, "the restarted container", func() bool { text, _, _ := read(stream); return strings.Count(text, "/main] begin-") >= 2 })
			b.StopStream(stream)
			text, _, _ = read(stream)
			seen = map[string]bool{}
			for line := range strings.Lines(text) {
				if seen[line] {
					t.Errorf("a run was read twice:\n%s", text)
				}
				seen[line] = true
			}
			scale(t, flaky.Name, 0)
		})
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !ok(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
