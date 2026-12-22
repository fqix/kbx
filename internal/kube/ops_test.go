package kube

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A pod that needs several flags names all of them at once, so a drain is
// not refused again for the next one.
func TestDrainSkip(t *testing.T) {
	ctrl := func(kind string) []metav1.OwnerReference {
		yes := true
		return []metav1.OwnerReference{{Kind: kind, Name: "x", Controller: &yes}}
	}
	emptyDir := []corev1.Volume{{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}}}
	bare := corev1.Pod{}
	scratch := corev1.Pod{Spec: corev1.PodSpec{Volumes: emptyDir}}
	managedScratch := corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: ctrl("ReplicaSet")}, Spec: corev1.PodSpec{Volumes: emptyDir}}
	daemon := corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: ctrl("DaemonSet")}, Spec: corev1.PodSpec{Volumes: emptyDir}}
	mirror := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{mirrorAnnotation: "x"}}}
	done := corev1.Pod{Spec: corev1.PodSpec{Volumes: emptyDir}, Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}

	const force, empty = "not managed by a controller: use force", "has emptyDir data: allow deleting it"
	for _, c := range []struct {
		name string
		pod  corev1.Pod
		o    DrainOptions
		want string
	}{
		{"bare", bare, DrainOptions{}, force},
		{"bare, forced", bare, DrainOptions{Force: true}, ""},
		{"bare with emptyDir", scratch, DrainOptions{}, force + "; " + empty},
		{"bare with emptyDir, forced", scratch, DrainOptions{Force: true}, empty},
		{"bare with emptyDir, emptyDir allowed", scratch, DrainOptions{DeleteEmptyDir: true}, force},
		{"bare with emptyDir, both", scratch, DrainOptions{Force: true, DeleteEmptyDir: true}, ""},
		{"managed with emptyDir", managedScratch, DrainOptions{}, empty},
		{"DaemonSet", daemon, DrainOptions{}, "skip"},
		{"mirror", mirror, DrainOptions{}, "skip"},
		{"finished", done, DrainOptions{}, ""},
	} {
		if got := drainSkip(c.pod, c.o); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
