package service

import (
	"context"
	"maps"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func res(cpu, mem string) corev1.ResourceList {
	l := corev1.ResourceList{}
	if cpu != "" {
		l[corev1.ResourceCPU] = resource.MustParse(cpu)
	}
	if mem != "" {
		l[corev1.ResourceMemory] = resource.MustParse(mem)
	}
	return l
}

func TestPodRequests(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	pods := []corev1.Pod{
		{ // app containers add up; the init container is smaller and ignored
			Spec: corev1.PodSpec{
				NodeName:       "n1",
				InitContainers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("100m", "")}}},
				Containers: []corev1.Container{
					{Resources: corev1.ResourceRequirements{Requests: res("250m", "64Mi"), Limits: res("1", "128Mi")}},
					{Resources: corev1.ResourceRequirements{Requests: res("250m", "64Mi")}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{ // a large init container sets the request; a sidecar adds to everything (pending but bound to a node)
			Spec: corev1.PodSpec{
				NodeName: "n1",
				InitContainers: []corev1.Container{
					{RestartPolicy: &always, Resources: corev1.ResourceRequirements{Requests: res("100m", "")}},
					{Resources: corev1.ResourceRequirements{Requests: res("2", "")}},
				},
				Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("500m", "")}}},
				Overhead:   res("10m", ""),
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{ // pods not scheduled yet hold nothing on any node
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("64", "1Gi"), Limits: res("64", "1Gi")}}}},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{ // finished pods hold nothing
			Spec:   corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("8", "8Gi")}}}},
			Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
		},
	}
	cpu, mem := podRequests(pods)
	// pod 1: 0.5; pod 2: max(0.5+0.1, 2+0.1) + 0.01 = 2.11
	if cpu[0] != 2.61 {
		t.Errorf("cpu requests = %v, want 2.61", cpu[0])
	}
	if cpu[1] != 1 || mem[0] != 128<<20 || mem[1] != 128<<20 {
		t.Errorf("cpu limits = %v, memory = %v", cpu[1], mem)
	}
}

func TestWorkloadStatus(t *testing.T) {
	two, zero := int32(2), int32(0)
	yes := true
	deploy := func(replicas *int32, updated, available int32, conds ...appsv1.DeploymentCondition) appsv1.Deployment {
		return appsv1.Deployment{
			Spec:   appsv1.DeploymentSpec{Replicas: replicas},
			Status: appsv1.DeploymentStatus{UpdatedReplicas: updated, AvailableReplicas: available, Conditions: conds},
		}
	}
	for _, c := range []struct {
		d    appsv1.Deployment
		want string
	}{
		{deploy(&two, 2, 2), "Ready"},
		{deploy(&two, 1, 2), "Updating"},
		{deploy(nil, 0, 0), "Updating"},
		{deploy(&zero, 0, 0), "Scaled to zero"},
		{deploy(&two, 1, 1, appsv1.DeploymentCondition{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse}), "Failed"},
	} {
		if got := deploymentStatus(c.d); got != c.want {
			t.Errorf("deployment %+v: %s, want %s", c.d.Status, got, c.want)
		}
	}
	if replicaStatus(&two, 1) != "Not ready" || replicaStatus(nil, 1) != "Ready" || replicaStatus(&zero, 0) != "Scaled to zero" {
		t.Error("replicaStatus")
	}
	job := func(suspend *bool, conds ...batchv1.JobCondition) batchv1.Job {
		return batchv1.Job{Spec: batchv1.JobSpec{Suspend: suspend}, Status: batchv1.JobStatus{Conditions: conds}}
	}
	if s := jobStatus(job(nil, batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionTrue})); s != "Succeeded" {
		t.Error("complete job:", s)
	}
	if s := jobStatus(job(nil, batchv1.JobCondition{Type: batchv1.JobFailed, Status: corev1.ConditionTrue})); s != "Failed" {
		t.Error("failed job:", s)
	}
	if s := jobStatus(job(&yes)); s != "Suspended" {
		t.Error("suspended job:", s)
	}
	if s := jobStatus(job(nil, batchv1.JobCondition{Type: batchv1.JobComplete, Status: corev1.ConditionFalse})); s != "Running" {
		t.Error("running job:", s)
	}

	ws := newWorkloadStats("Pod", "pods", map[string]int{"Running": 3, "Failed": 1})
	if ws.Total != 4 || len(ws.Statuses) != 5 || ws.Statuses[0] != (StatusCount{"Running", 3}) || ws.Statuses[3] != (StatusCount{"Failed", 1}) {
		t.Errorf("workload stats: %+v", ws)
	}
}

func TestUsesClaim(t *testing.T) {
	p := corev1.Pod{
		Name: "web-0"}
	p.Spec.Volumes = []corev1.Volume{
		{Name: "data", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-web-0"}},
		{Name: "scratch", Ephemeral: &corev1.EphemeralVolumeSource{}},
	}
	if !usesClaim(p, "data-web-0") || !usesClaim(p, "web-0-scratch") || usesClaim(p, "other") {
		t.Error("usesClaim")
	}
}

func TestCanListByRules(t *testing.T) {
	rules := []authv1.ResourceRule{
		{Verbs: []string{"get", "list"}, APIGroups: []string{""}, Resources: []string{"pods", "configmaps"}},
		{Verbs: []string{"*"}, APIGroups: []string{"apps"}, Resources: []string{"*"}},
		{Verbs: []string{"list"}, APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{"one"}},
	}
	for _, c := range []struct {
		group, resource string
		want            bool
	}{
		{"", "pods", true}, {"apps", "deployments", true}, {"", "secrets", false}, {"", "nodes", false}, {"batch", "jobs", false},
	} {
		if got := canListByRules(rules, c.group, c.resource); got != c.want {
			t.Errorf("%s/%s: %v, want %v", c.group, c.resource, got, c.want)
		}
	}
}

// Some controllers leave out the namespace of the object an event is about:
// such an object cannot be opened, a cluster-scoped one can.
func TestWarningsWithoutNamespace(t *testing.T) {
	event := func(name string, o corev1.ObjectReference) *corev1.Event {
		return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name}, Type: corev1.EventTypeWarning, InvolvedObject: o}
	}
	kc := fake.NewClientset(
		event("a", corev1.ObjectReference{APIVersion: "v1", Kind: "Endpoints", Name: "app"}),
		event("b", corev1.ObjectReference{Kind: "Node", Name: "n1"}),
		event("c", corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Namespace: "web", Name: "p"}),
		event("d", corev1.ObjectReference{APIVersion: "example.com/v1", Kind: "Gone", Name: "g"}))
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Endpoints"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Pod"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Node"), meta.RESTScopeRoot)
	ws, err := warnings(context.Background(), kc, mapper, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range ws {
		got[w.Kind] = w.Resource
	}
	if want := map[string]string{"Endpoints": "", "Node": "node", "Pod": "pod", "Gone": "gone.example.com"}; !maps.Equal(got, want) {
		t.Errorf("resources %v, want %v", got, want)
	}
}
