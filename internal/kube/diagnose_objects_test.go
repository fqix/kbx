package kube

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

type diagCase struct {
	name     string
	kind     string // of the object named "x"
	objs     []runtime.Object
	want     []string // codes of the object's findings
	evidence string   // in the first finding
	total    int
	pods     int // diagnosed
	healthy  bool
}

func runDiagCases(t *testing.T, cases []diagCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := Diagnose(context.Background(), fake.NewClientset(append(c.objs, readyNode.DeepCopy())...), c.kind, "app", "x", DiagnoseOptions{Now: diagNow})
			if err != nil {
				t.Fatal(err)
			}
			if got := codes(d.Findings); !slices.Equal(got, c.want) {
				t.Fatalf("findings %v, want %v: %+v", got, c.want, d.Findings)
			}
			if c.evidence != "" && !strings.Contains(strings.Join(d.Findings[0].Evidence, "\n"), c.evidence) {
				t.Errorf("evidence %q missing: %q", c.evidence, d.Findings[0].Evidence)
			}
			if d.Total != c.total || len(d.Pods) != c.pods || d.Healthy != c.healthy {
				t.Errorf("total %d, diagnosed %d, healthy %v; want %d, %d, %v", d.Total, len(d.Pods), d.Healthy, c.total, c.pods, c.healthy)
			}
		})
	}
}

func objMeta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: "app", Name: name, UID: types.UID("uid-" + name), CreationTimestamp: metav1.NewTime(diagNow.Add(-time.Hour))}
}

func diagObjEvent(uid, typ, reason, msg string) *corev1.Event {
	return &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: "app", Name: uid + "." + reason}, InvolvedObject: corev1.ObjectReference{UID: types.UID(uid)},
		Type: typ, Reason: reason, Message: msg, LastTimestamp: metav1.NewTime(diagNow.Add(-time.Minute))}
}

// webPod is a pod labelled app=web with a port http 8080.
func webPod(name string, ready bool) *corev1.Pod {
	return diagPod(name, func(p *corev1.Pod) {
		p.Labels = map[string]string{"app": "web"}
		p.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: "http", ContainerPort: 8080, Protocol: corev1.ProtocolTCP}}
		if ready {
			p.Status.Conditions[0].Status = corev1.ConditionTrue
		}
	})
}

func diagService(name string, mod func(s *corev1.Service)) *corev1.Service {
	s := &corev1.Service{ObjectMeta: objMeta(name), Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.1", Selector: map[string]string{"app": "web"},
		Ports: []corev1.ServicePort{{Name: "web", Port: 80, TargetPort: intstr.FromInt32(8080), Protocol: corev1.ProtocolTCP}}}}
	if mod != nil {
		mod(s)
	}
	return s
}

func endpointSlice(svc string, ready ...bool) *discoveryv1.EndpointSlice {
	s := &discoveryv1.EndpointSlice{ObjectMeta: objMeta(svc + "-s")}
	s.Labels = map[string]string{discoveryv1.LabelServiceName: svc}
	for _, r := range ready {
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{"10.1.0.1"}, Conditions: discoveryv1.EndpointConditions{Ready: &r}})
	}
	return s
}

func TestDiagnoseService(t *testing.T) {
	target := func(p intstr.IntOrString) *corev1.Service {
		return diagService("x", func(s *corev1.Service) { s.Spec.Ports[0].TargetPort = p })
	}
	dep := func(replicas int32) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: objMeta("web"), Spec: appsv1.DeploymentSpec{Replicas: &replicas,
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "web", "v": "1"}}}}}
	}
	always := corev1.ContainerRestartPolicyAlways
	runDiagCases(t, []diagCase{
		{name: "healthy", kind: "Service", objs: []runtime.Object{diagService("x", nil), endpointSlice("x", true), webPod("a", true)}, want: []string{}, total: 1, healthy: true},
		{name: "a typo in the selector", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) { s.Spec.Selector["app"] = "wbe" }), endpointSlice("x"), webPod("a", true)},
			want: []string{"service-no-pods"}, evidence: "pods have app: web"},
		{name: "a label no pod has", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) { s.Spec.Selector = map[string]string{"tier": "web"} }), webPod("a", true)},
			want: []string{"service-no-pods"}, evidence: "no pod has the label tier"},
		{name: "scaled to zero", kind: "Service", objs: []runtime.Object{diagService("x", nil), dep(0)}, want: []string{"service-scaled-to-zero"}},
		{name: "a workload without its pods", kind: "Service", objs: []runtime.Object{diagService("x", nil), dep(1)}, want: []string{"service-no-pods"}, evidence: "Deployment web makes pods with these labels"},
		{name: "not ready", kind: "Service", objs: []runtime.Object{diagService("x", nil), endpointSlice("x", false), webPod("a", false)}, want: []string{"service-not-ready"}, total: 1, pods: 1},
		{name: "some ready", kind: "Service", objs: []runtime.Object{diagService("x", nil), endpointSlice("x", false, true), webPod("a", false), webPod("b", true)}, want: []string{}, total: 2, pods: 1},
		{name: "a port name no container has", kind: "Service", objs: []runtime.Object{target(intstr.FromString("web")), endpointSlice("x", true), webPod("a", true)},
			want: []string{"service-port-name"}, evidence: "http 8080/TCP", total: 1},
		{name: "a port name of a sidecar", kind: "Service", objs: []runtime.Object{target(intstr.FromString("proxy")), endpointSlice("x", true), func() *corev1.Pod {
			p := webPod("a", true)
			p.Spec.InitContainers = []corev1.Container{{Name: "proxy", RestartPolicy: &always, Ports: []corev1.ContainerPort{{Name: "proxy", ContainerPort: 9000}}}}
			return p
		}()}, want: []string{}, total: 1, healthy: true},
		{name: "a port no container declares", kind: "Service", objs: []runtime.Object{target(intstr.FromInt32(9999)), endpointSlice("x", true), webPod("a", true)},
			want: []string{"service-port-undeclared"}, evidence: "http 8080/TCP", total: 1, healthy: true},
		{name: "no load balancer", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) { s.Spec.Type = corev1.ServiceTypeLoadBalancer }), endpointSlice("x", true), webPod("a", true),
			diagObjEvent("uid-x", "Warning", "SyncLoadBalancerFailed", "quota of load balancers exceeded")}, want: []string{"service-lb-pending"}, evidence: "quota of load balancers", total: 1},
		{name: "no selector, no endpoints", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) { s.Spec.Selector = nil })}, want: []string{"service-no-selector"}},
		{name: "no selector, own endpoints", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) { s.Spec.Selector = nil }), endpointSlice("x", true)}, want: []string{}, healthy: true},
		{name: "external name", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) {
			s.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeExternalName, ExternalName: "db.example.com"}
		})}, want: []string{"service-external-name"}, healthy: true},
		{name: "headless", kind: "Service", objs: []runtime.Object{diagService("x", func(s *corev1.Service) {
			s.Spec.ClusterIP, s.Spec.Ports[0].TargetPort = corev1.ClusterIPNone, intstr.FromInt32(9999)
		}), endpointSlice("x", true), webPod("a", true)}, want: []string{}, total: 1, healthy: true},
	})
}

func TestDiagnoseIngress(t *testing.T) {
	class := &networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "nginx"}}
	ing := func(mod func(i *networkingv1.Ingress)) *networkingv1.Ingress {
		backend := func(svc string, port networkingv1.ServiceBackendPort) networkingv1.HTTPIngressPath {
			return networkingv1.HTTPIngressPath{Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: svc, Port: port}}}
		}
		i := &networkingv1.Ingress{ObjectMeta: objMeta("x"), Spec: networkingv1.IngressSpec{IngressClassName: new("nginx"),
			Rules: []networkingv1.IngressRule{{IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{
				backend("web", networkingv1.ServiceBackendPort{Number: 80}), backend("web", networkingv1.ServiceBackendPort{Name: "web"})}}}}}},
			Status: networkingv1.IngressStatus{LoadBalancer: networkingv1.IngressLoadBalancerStatus{Ingress: []networkingv1.IngressLoadBalancerIngress{{IP: "1.2.3.4"}}}}}
		if mod != nil {
			mod(i)
		}
		return i
	}
	noAddress := func(i *networkingv1.Ingress) { i.Status = networkingv1.IngressStatus{} }
	up := []runtime.Object{class, diagService("web", nil), endpointSlice("web", true), webPod("a", true)}
	with := func(i *networkingv1.Ingress, objs ...runtime.Object) []runtime.Object {
		return append([]runtime.Object{i}, objs...)
	}
	runDiagCases(t, []diagCase{
		{name: "healthy", kind: "Ingress", objs: with(ing(nil), up...), want: []string{}, total: 1, healthy: true},
		{name: "no address", kind: "Ingress", objs: with(ing(noAddress), up...), want: []string{"ingress-no-address"}, total: 1},
		{name: "class missing", kind: "Ingress", objs: with(ing(func(i *networkingv1.Ingress) { noAddress(i); i.Spec.IngressClassName = new("ngnix") }), up...),
			want: []string{"ingress-class-missing"}, evidence: "ingress classes: nginx", total: 1},
		{name: "no class", kind: "Ingress", objs: with(ing(func(i *networkingv1.Ingress) { noAddress(i); i.Spec.IngressClassName = nil }), up[1:]...),
			want: []string{"ingress-no-class"}, evidence: "no IngressClass", total: 1},
		{name: "old class annotation", kind: "Ingress", objs: with(ing(func(i *networkingv1.Ingress) {
			noAddress(i)
			i.Spec.IngressClassName, i.Annotations = nil, map[string]string{"kubernetes.io/ingress.class": "nginx"}
		}), up[1:]...), want: []string{"ingress-no-address"}, total: 1},
		{name: "service missing, once", kind: "Ingress", objs: with(ing(nil), class), want: []string{"ingress-service-missing"}},
		{name: "port and secret missing", kind: "Ingress", objs: with(ing(func(i *networkingv1.Ingress) {
			i.Spec.Rules[0].HTTP.Paths[0].Backend.Service.Port.Number = 8080
			i.Spec.TLS = []networkingv1.IngressTLS{{SecretName: "cert"}, {SecretName: "cert"}, {}}
		}), up...), want: []string{"ingress-tls-missing", "ingress-port-missing"}, total: 1},
		{name: "being deleted", kind: "Ingress", objs: with(ing(func(i *networkingv1.Ingress) {
			ts := metav1.NewTime(diagNow.Add(-time.Hour))
			i.DeletionTimestamp, i.Finalizers = &ts, []string{"example.com/lb"}
		}), up...), want: []string{"object-terminating"}, evidence: "example.com/lb", total: 1},
		{name: "down to the pods", kind: "Ingress", objs: with(ing(nil), class, diagService("web", nil), endpointSlice("web", false), webPod("a", false)),
			want: []string{"service-not-ready"}, total: 1, pods: 1},
	})
}

func TestDiagnoseClaim(t *testing.T) {
	claim := func(class *string, mod func(c *corev1.PersistentVolumeClaim)) *corev1.PersistentVolumeClaim {
		c := &corev1.PersistentVolumeClaim{ObjectMeta: objMeta("x"), Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: class, AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}}},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending}}
		if mod != nil {
			mod(c)
		}
		return c
	}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "pv-a"}, Spec: corev1.PersistentVolumeSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
		Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}, Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeAvailable}}
	sc := func(mode storagev1.VolumeBindingMode, provisioner string) *storagev1.StorageClass {
		return &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: provisioner, VolumeBindingMode: &mode}
	}
	user := diagPod("train", func(p *corev1.Pod) {
		p.Spec.NodeName, p.Status.Phase = "", corev1.PodPending
		p.Spec.Volumes = []corev1.Volume{{Name: "d", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "x"}}}}
	})
	wait, now := storagev1.VolumeBindingWaitForFirstConsumer, storagev1.VolumeBindingImmediate
	runDiagCases(t, []diagCase{
		{name: "bound", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), func(c *corev1.PersistentVolumeClaim) { c.Status.Phase = corev1.ClaimBound })}, want: []string{}, healthy: true},
		{name: "being deleted while a pod uses it", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), func(c *corev1.PersistentVolumeClaim) {
			ts := metav1.NewTime(diagNow.Add(-time.Hour))
			c.Status.Phase, c.DeletionTimestamp, c.Finalizers = corev1.ClaimBound, &ts, []string{"kubernetes.io/pvc-protection"}
		}), user}, want: []string{"object-terminating"}, evidence: "pod train uses it"},
		{name: "class in the old annotation", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(nil, func(c *corev1.PersistentVolumeClaim) {
			c.Annotations = map[string]string{corev1.BetaStorageClassAnnotation: "fast"}
		}), sc(now, "csi.example.com"), diagObjEvent("uid-x", "Warning", "ProvisioningFailed", "quota exceeded")}, want: []string{"pvc-provision-failed"}, evidence: "quota exceeded"},
		{name: "lost", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), func(c *corev1.PersistentVolumeClaim) { c.Status.Phase = corev1.ClaimLost })}, want: []string{"pvc-lost"}},
		{name: "no class, no volume that fits", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new(""), nil), pv},
			want: []string{"pvc-no-volume"}, evidence: "volume pv-a: only 1Gi of 10Gi, no ReadWriteMany"},
		{name: "class missing", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fsat"), nil), sc(now, "csi.example.com")}, want: []string{"pvc-class-missing"}, evidence: "storage classes: fast"},
		{name: "provisioning fails", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), nil), sc(now, "csi.example.com"),
			diagObjEvent("uid-x", "Warning", "ProvisioningFailed", "only supports ReadWriteOnce")}, want: []string{"pvc-provision-failed"}, evidence: "only supports ReadWriteOnce"},
		{name: "waits for the provisioner", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), nil), sc(now, "csi.example.com")}, want: []string{"pvc-provisioning"}},
		{name: "static class", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), nil), sc(wait, "kubernetes.io/no-provisioner")}, want: []string{"pvc-no-volume"}, evidence: "no free PersistentVolume"},
		{name: "waits for a pod", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), nil), sc(wait, "csi.example.com")}, want: []string{"pvc-waiting"}, healthy: true},
		{name: "waits for a pod that is stuck", kind: "PersistentVolumeClaim", objs: []runtime.Object{claim(new("fast"), nil), sc(wait, "csi.example.com"), user}, want: []string{"pvc-waiting-pod"}},
	})
}

func TestDiagnoseCronJob(t *testing.T) {
	cron := func(mod func(c *batchv1.CronJob)) *batchv1.CronJob {
		last := metav1.NewTime(diagNow.Add(-10 * time.Minute))
		c := &batchv1.CronJob{ObjectMeta: objMeta("x"), Spec: batchv1.CronJobSpec{Schedule: "*/5 * * * *", ConcurrencyPolicy: batchv1.ForbidConcurrent}, Status: batchv1.CronJobStatus{LastScheduleTime: &last}}
		if mod != nil {
			mod(c)
		}
		return c
	}
	job := func(name string, ago time.Duration, cond batchv1.JobConditionType) *batchv1.Job {
		j := &batchv1.Job{ObjectMeta: objMeta(name), Spec: batchv1.JobSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"job": name}}}}
		j.CreationTimestamp, j.OwnerReferences = metav1.NewTime(diagNow.Add(-ago)), []metav1.OwnerReference{{UID: "uid-x"}}
		if cond != "" {
			j.Status.Conditions = []batchv1.JobCondition{{Type: cond, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}
		}
		return j
	}
	pod := func(name, job string) *corev1.Pod {
		return diagPod(name, func(p *corev1.Pod) {
			p.Labels, p.OwnerReferences = map[string]string{"job": job}, []metav1.OwnerReference{{UID: types.UID("uid-" + job)}}
			p.Status.ContainerStatuses[0].State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}
			p.Status.Phase = corev1.PodFailed
		})
	}
	old := diagObjEvent("uid-x", "Warning", "MissSchedule", "Missed scheduled time")
	old.LastTimestamp = metav1.NewTime(diagNow.Add(-time.Hour))
	runDiagCases(t, []diagCase{
		{name: "healthy", kind: "CronJob", objs: []runtime.Object{cron(nil), job("b", time.Minute, batchv1.JobComplete), job("a", time.Hour, batchv1.JobFailed), old}, want: []string{}, healthy: true},
		{name: "suspended", kind: "CronJob", objs: []runtime.Object{cron(func(c *batchv1.CronJob) { c.Spec.Suspend, c.Status.LastScheduleTime = new(true), nil })}, want: []string{"cronjob-suspended"}, healthy: true},
		{name: "not run yet", kind: "CronJob", objs: []runtime.Object{cron(func(c *batchv1.CronJob) { c.Status.LastScheduleTime = nil })}, want: []string{"cronjob-not-run"}, healthy: true},
		{name: "bad time zone", kind: "CronJob", objs: []runtime.Object{cron(nil), diagObjEvent("uid-x", "Warning", "UnknownTimeZone", `invalid timeZone: "Mars"`)}, want: []string{"cronjob-schedule"}, evidence: "Mars"},
		{name: "missed", kind: "CronJob", objs: []runtime.Object{cron(nil), diagObjEvent("uid-x", "Warning", "MissSchedule", "Missed scheduled time")}, want: []string{"cronjob-missed"}},
		{name: "jobs refused", kind: "CronJob", objs: []runtime.Object{cron(nil), diagObjEvent("uid-x", "Warning", "FailedCreate", "Error creating job: exceeded quota")}, want: []string{"cronjob-create-failed"}, evidence: "exceeded quota"},
		{name: "blocked by the last one", kind: "CronJob", objs: []runtime.Object{cron(nil), job("a", 10*time.Minute, ""), diagObjEvent("uid-x", "Normal", "JobAlreadyActive", "Not starting job")}, want: []string{"cronjob-blocked"}},
		{name: "running", kind: "CronJob", objs: []runtime.Object{cron(nil), job("a", time.Minute, "")}, want: []string{"cronjob-running"}, healthy: true},
		{name: "last job failed", kind: "CronJob", objs: []runtime.Object{cron(nil), job("b", time.Minute, batchv1.JobFailed), job("a", time.Hour, batchv1.JobFailed), pod("b-1", "b"), pod("a-1", "a")},
			want: []string{"cronjob-job-failed"}, evidence: "BackoffLimitExceeded", total: 1, pods: 1},
	})
}

// Large objects are read in part, with few requests.
func TestDiagnoseLimits(t *testing.T) {
	last := metav1.NewTime(diagNow.Add(-time.Minute))
	objs := []runtime.Object{readyNode.DeepCopy(), &batchv1.CronJob{ObjectMeta: objMeta("jobs"), Spec: batchv1.CronJobSpec{Schedule: "* * * * *"}, Status: batchv1.CronJobStatus{LastScheduleTime: &last}}}
	ing := &networkingv1.Ingress{ObjectMeta: objMeta("site")}
	for i := range 40 {
		n := strconv.Itoa(i)
		j := &batchv1.Job{ObjectMeta: objMeta("j" + n), Spec: batchv1.JobSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"job": n}}}}
		j.OwnerReferences = []metav1.OwnerReference{{UID: "uid-jobs"}}
		objs = append(objs, j, diagService("s"+n, nil))
		ing.Spec.Rules = append(ing.Spec.Rules, networkingv1.IngressRule{IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{Paths: []networkingv1.HTTPIngressPath{
			{Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "s" + n, Port: networkingv1.ServiceBackendPort{Number: 80}}}}}}}})
	}
	for kind, name := range map[string]string{"CronJob": "jobs", "Ingress": "site"} {
		kc := fake.NewClientset(append(objs, ing)...)
		d, err := Diagnose(context.Background(), kc, kind, "app", name, DiagnoseOptions{Now: diagNow})
		if n := len(kc.Actions()); err != nil || n > 80 {
			t.Errorf("%s: %d requests, %v", kind, n, err)
		}
		if kind == "Ingress" && !slices.Contains(d.Notes, "30 more Services were not diagnosed") {
			t.Errorf("notes %q", d.Notes)
		}
	}
}

// Services that cannot be read do not hide what else is wrong with an Ingress.
func TestDiagnoseIngressWithoutServices(t *testing.T) {
	ing := &networkingv1.Ingress{ObjectMeta: objMeta("x"), Spec: networkingv1.IngressSpec{IngressClassName: new("none"),
		DefaultBackend: &networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "web", Port: networkingv1.ServiceBackendPort{Number: 80}}}}}
	kc := fake.NewClientset(ing)
	kc.PrependReactor("*", "services", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "services"}, "", nil)
	})
	d, err := Diagnose(context.Background(), kc, "Ingress", "app", "x", DiagnoseOptions{Now: diagNow})
	if err != nil || !slices.Equal(codes(d.Findings), []string{"ingress-class-missing"}) || len(d.Notes) != 1 || !strings.HasPrefix(d.Notes[0], "services: not allowed") {
		t.Errorf("%+v %v", d, err)
	}
}

// What the caller may not read is left out and noted.
func TestDiagnoseMayRead(t *testing.T) {
	kc := fake.NewClientset(diagService("x", nil), endpointSlice("x", false), webPod("a", true), readyNode.DeepCopy())
	d, err := Diagnose(context.Background(), kc, "Service", "app", "x", DiagnoseOptions{Now: diagNow, MayRead: func(_, resource string, _ bool) bool { return resource != "endpointslices" }})
	if err != nil || !d.Healthy || !slices.ContainsFunc(d.Notes, func(n string) bool { return strings.HasPrefix(n, "endpointslices: not allowed") }) {
		t.Errorf("%+v %v", d, err)
	}
}

func TestCanDiagnose(t *testing.T) {
	for _, k := range DiagnoseKinds {
		groups := 0
		for _, g := range []string{"", "apps", "batch", "networking.k8s.io", "serving.knative.dev", "batch.volcano.sh"} {
			if CanDiagnose(schema.GroupKind{Group: g, Kind: k}) {
				groups++
			}
		}
		if groups != 1 || CanDiagnose(schema.GroupKind{Group: "batch.volcano.sh", Kind: k}) || CanDiagnose(schema.GroupKind{Group: "serving.knative.dev", Kind: k}) {
			t.Errorf("%s: taken in %d groups", k, groups)
		}
	}
}
