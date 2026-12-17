package service

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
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
				InitContainers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("100m", "")}}},
				Containers: []corev1.Container{
					{Resources: corev1.ResourceRequirements{Requests: res("250m", "64Mi"), Limits: res("1", "128Mi")}},
					{Resources: corev1.ResourceRequirements{Requests: res("250m", "64Mi")}},
				},
			},
			Status: corev1.PodStatus{Phase: corev1.PodRunning},
		},
		{ // a large init container sets the request; a sidecar adds to everything
			Spec: corev1.PodSpec{
				InitContainers: []corev1.Container{
					{RestartPolicy: &always, Resources: corev1.ResourceRequirements{Requests: res("100m", "")}},
					{Resources: corev1.ResourceRequirements{Requests: res("2", "")}},
				},
				Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("500m", "")}}},
				Overhead:   res("10m", ""),
			},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		},
		{ // finished pods hold nothing
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Resources: corev1.ResourceRequirements{Requests: res("8", "8Gi")}}}},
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

func TestKindResource(t *testing.T) {
	for _, c := range [][3]string{
		{"v1", "Pod", "pod"},
		{"apps/v1", "ReplicaSet", "replicaset.apps"},
		{"example.com/v1alpha1", "Widget", "widget.example.com"},
		{"", "", ""},
	} {
		if got := kindResource(c[0], c[1]); got != c[2] {
			t.Errorf("kindResource(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestUsesClaim(t *testing.T) {
	p := corev1.Pod{}
	p.Name = "web-0"
	p.Spec.Volumes = []corev1.Volume{
		{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data-web-0"}}},
		{Name: "scratch", VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{}}},
	}
	if !usesClaim(p, "data-web-0") || !usesClaim(p, "web-0-scratch") || usesClaim(p, "other") {
		t.Error("usesClaim")
	}
}

func TestHelmRecord(t *testing.T) {
	rel := `{"name":"web","namespace":"apps","version":3,"info":{"status":"deployed","notes":"hi","last_deployed":"2026-12-01T10:00:00Z"},
"chart":{"metadata":{"name":"nginx","version":"1.2.3","appVersion":"1.27"},"values":{"replicas":1}},
"config":{"replicas":2},
"manifest":"---\n# Source: nginx/templates/secret.yaml\napiVersion: v1\nkind: Secret\nmetadata:\n  name: web-auth\ndata:\n  password: c2VjcmV0\n---\n# Source: nginx/templates/deploy.yaml\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n"}`
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte(rel))
	zw.Close()
	r, err := decodeHelmRelease([]byte(base64.StdEncoding.EncodeToString(gz.Bytes())))
	if err != nil {
		t.Fatal(err)
	}
	s := r.summary()
	if s.Name != "web" || s.Revision != 3 || s.Chart != "nginx" || s.AppVersion != "1.27" || s.Updated != "2026-12-01T10:00:00Z" {
		t.Errorf("summary: %+v", s)
	}
	m := maskManifest(r.Manifest, false)
	if strings.Contains(m, "c2VjcmV0") || !strings.Contains(m, "# Source: nginx/templates/secret.yaml") || !strings.Contains(m, "kind: Deployment") {
		t.Errorf("masked manifest:\n%s", m)
	}
	if maskManifest(r.Manifest, true) != r.Manifest {
		t.Error("showSecrets changed the manifest")
	}
	res := manifestResources(r.Manifest, "apps")
	if len(res) != 2 || res[0].Resource != "secret" || res[1].Resource != "deployment.apps" || res[1].Namespace != "apps" {
		t.Errorf("resources: %+v", res)
	}
	if yamlOf(r.Config) != "replicas: 2\n" {
		t.Errorf("values: %q", yamlOf(r.Config))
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
