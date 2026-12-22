package kube

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
)

var diagNow = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func diagPod(name string, mod func(p *corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(diagNow.Add(-time.Hour))},
		Spec:       corev1.PodSpec{NodeName: "n1", Containers: []corev1.Container{{Name: "main", Image: "example.com/app:1"}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: "main", Image: "example.com/app:1"}}},
	}
	mod(p)
	return p
}

func diagEvent(p *corev1.Pod, typ, reason, msg string) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Namespace: p.Namespace, Name: p.Name + "." + reason},
		InvolvedObject: corev1.ObjectReference{UID: p.UID, Name: p.Name, Namespace: p.Namespace},
		Type:           typ, Reason: reason, Message: msg, LastTimestamp: metav1.NewTime(diagNow.Add(-time.Minute)),
	}
}

var readyNode = &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}

func codes(fs []Finding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Code)
	}
	return out
}

func TestDiagnosePod(t *testing.T) {
	waiting := func(reason, msg string) func(p *corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: msg}}
		}
	}
	crashed := func(code int32, reason string) func(p *corev1.Pod) {
		return func(p *corev1.Pod) {
			cs := &p.Status.ContainerStatuses[0]
			cs.RestartCount = 4
			cs.State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}
			cs.LastTerminationState = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code, Reason: reason}}
			p.Spec.Containers[0].Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")}
		}
	}
	pending := func(msg string) func(p *corev1.Pod) {
		return func(p *corev1.Pod) {
			p.Spec.NodeName = ""
			p.Status = corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: msg}}}
			p.Spec.Containers[0].Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("64")}
		}
	}
	cases := []struct {
		name     string
		pod      *corev1.Pod
		events   [][3]string // type, reason, message
		extra    []runtime.Object
		want     []string
		evidence string // in the first finding
		healthy  bool
	}{
		{name: "image not found", pod: diagPod("p", waiting("ImagePullBackOff", "Back-off pulling image")),
			events: [][3]string{{"Warning", "Failed", `Failed to pull image "example.com/app:1": rpc error: manifest unknown`}},
			want:   []string{"image-not-found"}, evidence: "manifest unknown"},
		{name: "docker hub: missing or private", pod: diagPod("p", waiting("ErrImagePull", "")),
			events: [][3]string{{"Warning", "Failed", `failed to resolve reference "docker.io/library/nope:1": pull access denied, repository does not exist or may require authorization: server message: insufficient_scope`}},
			want:   []string{"image-not-found"}},
		{name: "unknown registry host", pod: diagPod("p", waiting("ErrImagePull", "")),
			events: [][3]string{{"Warning", "Failed", `failed to do request: Head "https://theseus-it.invalid/v2/app/manifests/1": dial tcp: lookup theseus-it.invalid: no such host`}},
			want:   []string{"image-registry-network"}},
		{name: "a proxy cuts the connection", pod: diagPod("p", waiting("ErrImagePull", "")),
			events: [][3]string{{"Warning", "Failed", `failed to do request: Head "https://theseus-it.invalid/v2/app/manifests/1": EOF`}},
			want:   []string{"image-registry-network"}},
		{name: "a damaged layer is not a network problem", pod: diagPod("p", waiting("ErrImagePull", "")),
			events: [][3]string{{"Warning", "Failed", `failed to extract layer sha256:9c40314291a7: unexpected EOF`}},
			want:   []string{"image-pull"}},
		{name: "digits of a digest are not status codes", pod: diagPod("p", waiting("ErrImagePull", "")),
			events: [][3]string{{"Warning", "Failed", `Failed to pull image "example.com/app@sha256:9c40314291a7": dial tcp 10.0.0.9:443: i/o timeout`}},
			want:   []string{"image-registry-network"}},
		{name: "registry auth, secret missing", pod: diagPod("p", func(p *corev1.Pod) {
			waiting("ErrImagePull", "")(p)
			p.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "regcred"}}
		}),
			events: [][3]string{{"Warning", "Failed", `failed to pull: 401 Unauthorized`}},
			want:   []string{"image-registry-auth"}, evidence: "imagePullSecret regcred does not exist"},
		{name: "crash loop", pod: diagPod("p", crashed(1, "Error")), want: []string{"app-exited"}, evidence: "log: fake logs"},
		{name: "oom", pod: diagPod("p", crashed(137, "OOMKilled")), want: []string{"oom-killed"}, evidence: "highest memory use in Prometheus: 63Mi"},
		{name: "liveness", pod: diagPod("p", crashed(137, "Error")),
			events: [][3]string{{"Warning", "Unhealthy", "Liveness probe failed: Get \"http://10.0.0.5:8080/healthz\": connection refused"}, {"Normal", "Killing", "Container main failed liveness probe, will be restarted"}},
			want:   []string{"liveness-failing"}, evidence: "Liveness probe failed"},
		{name: "command not found", pod: diagPod("p", crashed(127, "Error")), want: []string{"command-not-found"}},
		{name: "config missing", pod: diagPod("p", waiting("CreateContainerConfigError", `configmap "app-env" not found`)), want: []string{"config-missing"}},
		{name: "config key missing", pod: diagPod("p", waiting("CreateContainerConfigError", `couldn't find key PASSWORD in Secret app/db`)), want: []string{"config-key-missing"}},
		{name: "unschedulable", pod: diagPod("p", pending("0/3 nodes are available: 1 Insufficient cpu, 2 node(s) had untolerated taint {gpu: true}. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.")),
			want: []string{"insufficient-resources", "untolerated-taint"}, evidence: "requests cpu: 64"},
		{name: "cordoned node", pod: diagPod("p", pending("0/2 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 1 node(s) were unschedulable. preemption: 0/2 nodes are available: 2 Preemption is not helpful for scheduling.")),
			extra: []runtime.Object{&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gpu-1"}, Spec: corev1.NodeSpec{Unschedulable: true}}},
			want:  []string{"node-cordoned", "untolerated-taint"}, evidence: "cordoned: gpu-1"},
		{name: "affinity", pod: diagPod("p", func(p *corev1.Pod) {
			pending("0/2 nodes are available: 2 node(s) didn't match Pod's node affinity/selector.")(p)
			p.Spec.NodeSelector = map[string]string{"disk": "ssd"}
		}), want: []string{"node-affinity"}, evidence: "nodeSelector disk=ssd"},
		{name: "pvc pending", pod: diagPod("p", func(p *corev1.Pod) {
			pending("0/1 nodes are available: 1 pod has unbound immediate PersistentVolumeClaims.")(p)
			p.Spec.Volumes = []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}
		}), extra: []runtime.Object{&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "data"}, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}},
			want: []string{"pvc-no-volume"}, evidence: "no free PersistentVolume"},
		{name: "readiness", pod: diagPod("p", func(p *corev1.Pod) {
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(diagNow.Add(-time.Hour))}}
		}), events: [][3]string{{"Warning", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 404"}}, want: []string{"readiness-failing"}},
		{name: "node not ready", pod: diagPod("p", func(p *corev1.Pod) {}), extra: []runtime.Object{&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "n1"},
			Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, Message: "Kubelet stopped posting node status."}}}}},
			want: []string{"node-not-ready"}},
		{name: "stuck terminating", pod: diagPod("p", func(p *corev1.Pod) {
			ts := metav1.NewTime(diagNow.Add(-10 * time.Minute))
			p.DeletionTimestamp, p.Finalizers = &ts, []string{"example.com/cleanup"}
		}), want: []string{"stuck-terminating"}, evidence: "finalizers: example.com/cleanup"},
		{name: "healthy", pod: diagPod("p", func(p *corev1.Pod) { p.Status.Conditions[0].Status = corev1.ConditionTrue }), want: []string{"healthy"}, healthy: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			objs := append([]runtime.Object{c.pod}, c.extra...)
			if !slices.ContainsFunc(c.extra, func(o runtime.Object) bool { _, ok := o.(*corev1.Node); return ok }) {
				objs = append(objs, readyNode.DeepCopy())
			}
			for _, e := range c.events {
				objs = append(objs, diagEvent(c.pod, e[0], e[1], e[2]))
			}
			kc := fake.NewClientset(objs...)
			d, err := Diagnose(context.Background(), kc, "Pod", "app", "p", DiagnoseOptions{Now: diagNow,
				MemoryPeak: func(context.Context, string, string, string) (float64, bool) { return 63 << 20, true }})
			if err != nil {
				t.Fatal(err)
			}
			got := codes(d.Pods[0].Findings)
			if !slices.Equal(got, c.want) {
				t.Fatalf("findings %v, want %v: %+v", got, c.want, d.Pods[0].Findings)
			}
			if c.evidence != "" && !strings.Contains(strings.Join(d.Pods[0].Findings[0].Evidence, "\n"), c.evidence) {
				t.Errorf("evidence %q missing: %q", c.evidence, d.Pods[0].Findings[0].Evidence)
			}
			if d.Healthy != c.healthy {
				t.Errorf("healthy %v", d.Healthy)
			}
		})
	}
}

func TestDiagnoseWorkloads(t *testing.T) {
	labels := map[string]string{"app": "web"}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web", UID: "d1"},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}},
		Status: appsv1.DeploymentStatus{Conditions: []appsv1.DeploymentCondition{
			{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded", Message: `ReplicaSet "web-1" has timed out progressing.`}}}}
	rs := &appsv1.ReplicaSet{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web-1", UID: "r1", Labels: labels,
		OwnerReferences: []metav1.OwnerReference{{UID: "d1"}}}, Spec: appsv1.ReplicaSetSpec{Replicas: new(int32(2))}}
	quota := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "web-1.quota"}, InvolvedObject: corev1.ObjectReference{UID: "r1"},
		Type: "Warning", Reason: "FailedCreate", Message: `pods "web-1-x" is forbidden: exceeded quota: q, requested: cpu=2, used: cpu=8, limited: cpu=8`}
	bad := diagPod("web-1-a", func(p *corev1.Pod) {
		p.Labels = labels
		p.Status.ContainerStatuses[0].State = corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}
	})
	good := diagPod("web-1-b", func(p *corev1.Pod) { p.Labels = labels; p.Status.Conditions[0].Status = corev1.ConditionTrue })
	kc := fake.NewClientset(dep, rs, quota, bad, good, readyNode.DeepCopy())
	d, err := Diagnose(context.Background(), kc, "Deployment", "app", "web", DiagnoseOptions{Now: diagNow})
	if err != nil {
		t.Fatal(err)
	}
	if got := codes(d.Findings); !slices.Equal(got, []string{"rollout-stuck", "quota-exceeded"}) {
		t.Errorf("workload findings %v", got)
	}
	if d.Total != 2 || d.Unhealthy != 1 || len(d.Pods) != 1 || d.Pods[0].Name != "web-1-a" || d.Pods[0].Findings[0].Code != "image-pull" || d.Healthy {
		t.Errorf("pods: %+v", d)
	}

	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: "train", UID: "j1"},
		Spec:   batchv1.JobSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"job": "train"}}},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded", Message: "Job has reached the specified backoff limit"}}}}
	kc = fake.NewClientset(job)
	d, err = Diagnose(context.Background(), kc, "Job", "app", "train", DiagnoseOptions{Now: diagNow})
	if err != nil || len(d.Findings) != 1 || d.Findings[0].Code != "job-failed" || d.Findings[0].Params["reason"] != "BackoffLimitExceeded" {
		t.Errorf("job: %+v %v", d, err)
	}

	if _, err := Diagnose(context.Background(), kc, "ConfigMap", "app", "x", DiagnoseOptions{}); err == nil {
		t.Error("a ConfigMap was diagnosed")
	}
}

// vLLM, like other Python programs, ends with a long traceback of a second
// exception that only points at the first one, the cause.
func TestPickLogLines(t *testing.T) {
	cause := "ValueError: VLLM_PORT 'tcp://10.96.245.243:80' appears to be a URI."
	log := []string{"INFO starting", "Traceback (most recent call last):", cause}
	for range 60 {
		log = append(log, `  File "/usr/lib/python3/vllm/engine/utils.py", line 1494, in wait_for_engine_startup`, "    ^^^^^^^")
	}
	log = append(log, "RuntimeError: Engine core initialization failed. See root cause above.")
	pick := func(log []string) []string {
		log = log[max(0, len(log)-logTail):] // as the API server cuts it
		return pickLogLines(strings.NewReader(strings.Join(log, "\n")))
	}
	got := pick(log)
	if !slices.Contains(got, "log: "+cause) || got[len(got)-1] != "log: "+log[len(log)-1] {
		t.Errorf("the cause or the end is missing: %q", got)
	}
	// an old error does not hide how the log ends
	if got := pick([]string{"connect failed, retrying", "connected", "missing setting DB_URL"}); !slices.Equal(got, []string{"log: connect failed, retrying", "log: missing setting DB_URL"}) {
		t.Errorf("%q", got)
	}
	if got := pick([]string{"one", "two"}); !slices.Equal(got, []string{"log: one", "log: two"}) {
		t.Errorf("no errors: %q", got)
	}
	if got := pick(nil); len(got) != 0 {
		t.Errorf("empty log: %q", got)
	}
}
