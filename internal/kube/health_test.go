package kube

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHealth(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	meta := func(name string, age time.Duration) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: "ns", Name: name, CreationTimestamp: metav1.NewTime(now.Add(-age))}
	}
	pod := func(name string, age time.Duration, st corev1.PodStatus) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: meta(name, age), Status: st}
	}
	ready := []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	restarted := func(ago time.Duration) []corev1.ContainerStatus {
		return []corev1.ContainerStatus{{Name: "c", RestartCount: 9, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", ExitCode: 137, FinishedAt: metav1.NewTime(now.Add(-ago))}}}}
	}
	event := func(name, reason string, count int32, ago time.Duration) *corev1.Event {
		return &corev1.Event{ObjectMeta: meta(name, ago), Type: corev1.EventTypeWarning, Reason: reason, Message: "m", Count: count, LastTimestamp: metav1.NewTime(now.Add(-ago)),
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "ns", Name: "p"}}
	}
	one := int32(1)
	zero := int32(0)
	class, onUse := "local", storagev1.VolumeBindingWaitForFirstConsumer
	kc := fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "good"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}, {Type: corev1.NodeDiskPressure, Status: corev1.ConditionFalse}}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "bad"}, Spec: corev1.NodeSpec{Unschedulable: true}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, Message: "stopped posting"}, {Type: corev1.NodeDiskPressure, Status: corev1.ConditionTrue}}}},
		pod("ok", time.Hour, corev1.PodStatus{Phase: corev1.PodRunning, Conditions: ready, ContainerStatuses: restarted(48 * time.Hour)}),
		pod("done", time.Hour, corev1.PodStatus{Phase: corev1.PodSucceeded}),
		pod("starting", 10*time.Second, corev1.PodStatus{Phase: corev1.PodPending}),
		pod("crashing", 10*time.Second, corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}}),
		pod("unready", time.Hour, corev1.PodStatus{Phase: corev1.PodRunning}),
		pod("restarting", 72*time.Hour, corev1.PodStatus{Phase: corev1.PodRunning, Conditions: ready, ContainerStatuses: restarted(time.Hour)}),
		pod("unschedulable", time.Hour, corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/2 nodes"}}}),
		&appsv1.Deployment{ObjectMeta: meta("short", time.Hour), Status: appsv1.DeploymentStatus{}},
		&appsv1.Deployment{ObjectMeta: meta("off", time.Hour), Spec: appsv1.DeploymentSpec{Replicas: &zero}},
		&appsv1.StatefulSet{ObjectMeta: meta("db", time.Hour), Spec: appsv1.StatefulSetSpec{Replicas: &one}, Status: appsv1.StatefulSetStatus{ReadyReplicas: 1}},
		&appsv1.DaemonSet{ObjectMeta: meta("agent", time.Hour), Status: appsv1.DaemonSetStatus{DesiredNumberScheduled: 2, NumberReady: 1}},
		&batchv1.Job{ObjectMeta: meta("load", time.Hour), Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: "too many"}}}},
		&corev1.PersistentVolumeClaim{ObjectMeta: meta("data", time.Hour), Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}},
		&corev1.PersistentVolumeClaim{ObjectMeta: meta("unused", time.Hour), Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: &class}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: class}, VolumeBindingMode: &onUse},
		event("e1", "BackOff", 3, time.Minute), event("e2", "BackOff", 4, time.Minute), event("e3", "Failed", 1, time.Minute), event("e4", "Old", 50, 2*time.Hour),
	)
	render := func(checks []HealthCheck) string {
		var b strings.Builder
		for _, c := range checks {
			b.WriteString(c.Kind + ":")
			for _, p := range c.Problems {
				b.WriteString(" " + p.Resource + "/" + p.Name + "=" + p.Reason)
			}
			if c.Note != "" {
				b.WriteString(" (" + c.Note + ")")
			}
			b.WriteString("\n")
		}
		return b.String()
	}
	got := render(Health(context.Background(), kc, "", nil, now))
	want := `Nodes: node/bad=NotReady node/bad=DiskPressure node/bad=Cordoned
Pods: pod/crashing=CrashLoopBackOff pod/restarting=Restarting pod/unready=NotReady pod/unschedulable=Unschedulable
Deployments: deployment.apps/short=NotAvailable
StatefulSets:
DaemonSets: daemonset.apps/agent=NotReady
Jobs: job.batch/load=Failed
PersistentVolumeClaims: persistentvolumeclaim/data=Pending
Certificates:
Warning events: pod/p=BackOff pod/p=Failed
`
	if got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}

	// one namespace: no nodes; what may not be read is left out
	checks := Health(context.Background(), kc, "ns", func(_, resource string, _ bool) bool { return resource != "events" }, now)
	if checks[0].Kind != "Pods" || checks[len(checks)-1].Note == "" || len(checks[len(checks)-1].Problems) != 0 {
		t.Errorf("limited check: %s", render(checks))
	}
	if ev := Health(context.Background(), kc, "ns", nil, now); ev[len(ev)-1].Problems[0].Count != 7 {
		t.Errorf("events of the same reason are not joined: %+v", ev[len(ev)-1].Problems)
	}
}
