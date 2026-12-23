//go:build integration

package integration

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	diagObjNS = "theseus-it-diagnose-objects"

	diagObjects = `
apiVersion: v1
kind: Pod
metadata: {name: web, labels: {app: web}}
spec: {terminationGracePeriodSeconds: 0, containers: [{name: c, image: %[1]s, command: [sleep, "3600"], ports: [{name: http, containerPort: 8080}]}]}
---
apiVersion: v1
kind: Pod
metadata: {name: bad, labels: {app: bad}}
spec: {terminationGracePeriodSeconds: 0, containers: [{name: c, image: %[1]s, command: [sleep, "3600"], readinessProbe: {tcpSocket: {port: 9}, periodSeconds: 2}}]}
---
{apiVersion: v1, kind: Service, metadata: {name: good}, spec: {selector: {app: web}, ports: [{port: 80, targetPort: http}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: typo}, spec: {selector: {app: wbe}, ports: [{port: 80}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: not-ready}, spec: {selector: {app: bad}, ports: [{port: 80, targetPort: 8080}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: port-name}, spec: {selector: {app: web}, ports: [{port: 80, targetPort: web}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: port-number}, spec: {selector: {app: web}, ports: [{port: 80, targetPort: 9999}]}}
---
{apiVersion: v1, kind: Service, metadata: {name: lb}, spec: {type: LoadBalancer, selector: {app: web}, ports: [{port: 80, targetPort: http}]}}
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: site}
spec:
  ingressClassName: theseus-it-none
  tls: [{secretName: site-tls}]
  defaultBackend: {service: {name: typo, port: {number: 80}}}
  rules:
  - http:
      paths:
      - {path: /gone, pathType: Prefix, backend: {service: {name: gone, port: {number: 80}}}}
      - {path: /port, pathType: Prefix, backend: {service: {name: good, port: {number: 8080}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: no-class}, spec: {storageClassName: theseus-it-none, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Mi}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: unused}, spec: {accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Mi}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: static}, spec: {storageClassName: "", accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Mi}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: shared}, spec: {accessModes: [ReadWriteMany], resources: {requests: {storage: 1Mi}}}}
---
apiVersion: v1
kind: Pod
metadata: {name: uses-shared}
spec: {terminationGracePeriodSeconds: 0, volumes: [{name: v, persistentVolumeClaim: {claimName: shared}}], containers: [{name: c, image: %[1]s, command: [sleep, "3600"], volumeMounts: [{name: v, mountPath: /v}]}]}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: slow}
spec: {schedule: "* * * * *", concurrencyPolicy: Forbid, jobTemplate: {spec: {template: {spec: {restartPolicy: Never, terminationGracePeriodSeconds: 0, containers: [{name: c, image: %[1]s, command: [sleep, "3600"]}]}}}}}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: fails}
spec: {schedule: "* * * * *", jobTemplate: {spec: {backoffLimit: 0, template: {spec: {restartPolicy: Never, containers: [{name: c, image: %[1]s, command: [sh, -c, "echo 'error: no backup target'; exit 4"]}]}}}}}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: paused}
spec: {schedule: "* * * * *", suspend: true, jobTemplate: {spec: {template: {spec: {restartPolicy: Never, containers: [{name: c, image: %[1]s}]}}}}}
`
)

// TestDiagnoseObjects breaks Services, an Ingress, claims and CronJobs and
// checks the diagnosis against what a real cluster shows of them, over every
// kind of connection and theseus-mcp.
func TestDiagnoseObjects(t *testing.T) {
	kc := hostClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	_ = kc.CoreV1().Namespaces().Delete(ctx, diagObjNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, diagObjNS, metav1.GetOptions{})
		return err != nil
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, diagObjNS, metav1.DeleteOptions{})
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: diagObjNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: func(string, any) {}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	if _, err := b.Apply(ctx, list[0].ID, fmt.Sprintf(diagObjects, busyboxImage), diagObjNS, false); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	list, _ = conns.List()

	waitLong(t, ctx, "the objects to fail in their ways", func() bool {
		pods, err1 := kc.CoreV1().Pods(diagObjNS).List(ctx, metav1.ListOptions{})
		jobs, err2 := kc.BatchV1().Jobs(diagObjNS).List(ctx, metav1.ListOptions{})
		evs, err3 := kc.CoreV1().Events(diagObjNS).List(ctx, metav1.ListOptions{})
		if err1 != nil || err2 != nil || err3 != nil {
			return false
		}
		running, failed := map[string]bool{}, false
		slow := false
		for _, p := range pods.Items {
			running[p.Name] = p.Status.Phase == corev1.PodRunning
			slow = slow || strings.HasPrefix(p.Name, "slow-") && podReady(p)
		}
		for _, j := range jobs.Items {
			failed = failed || slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
				return c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue
			})
		}
		event := func(name, reason string) bool {
			return slices.ContainsFunc(evs.Items, func(e corev1.Event) bool { return e.InvolvedObject.Name == name && e.Reason == reason })
		}
		return running["web"] && running["bad"] && failed && slow && event("shared", "ProvisioningFailed") && event("bad", "Unhealthy")
	})

	cases := []struct {
		resource, name string
		codes          []string // of the object's findings
		evidence       string   // in one of them
		pod            string   // the code of the first pod's finding
		healthy        bool
	}{
		{"services", "good", nil, "", "", true},
		{"services", "typo", []string{"service-no-pods"}, "pods have app: bad, web", "", false},
		{"services", "not-ready", []string{"service-not-ready"}, "", "readiness-failing", false},
		{"services", "port-name", []string{"service-port-name"}, "http 8080/TCP", "", false},
		{"services", "port-number", []string{"service-port-undeclared"}, "http 8080/TCP", "", true},
		{"services", "lb", []string{"service-lb-pending"}, "", "", false},
		{"ingresses.networking.k8s.io", "site", []string{"ingress-class-missing", "ingress-tls-missing", "service-no-pods", "ingress-service-missing", "ingress-port-missing"}, "ports of the Service: 80", "", false},
		{"persistentvolumeclaims", "no-class", []string{"pvc-class-missing"}, "storage classes: standard", "", false},
		{"persistentvolumeclaims", "unused", []string{"pvc-waiting"}, "", "", true},
		{"persistentvolumeclaims", "static", []string{"pvc-no-volume"}, "PersistentVolume", "", false},
		{"persistentvolumeclaims", "shared", []string{"pvc-provision-failed"}, "ReadWriteOnce", "", false},
		{"cronjobs.batch", "fails", []string{"cronjob-job-failed"}, "BackoffLimitExceeded", "app-exited", false},
		{"cronjobs.batch", "paused", []string{"cronjob-suspended"}, "", "", true},
	}
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			for _, tc := range cases {
				d, err := b.Diagnose(ctx, service.ObjectRef{ConnID: conn.ID, Resource: tc.resource, Namespace: diagObjNS, Name: tc.name})
				if err != nil {
					t.Errorf("%s: %v", tc.name, err)
					continue
				}
				var codes, ev []string
				for _, f := range d.Findings {
					codes, ev = append(codes, f.Code), append(ev, f.Evidence...)
				}
				if !slices.Equal(codes, tc.codes) || d.Healthy != tc.healthy || len(d.Notes) > 0 {
					t.Errorf("%s: codes %v healthy %v, want %v %v: %s", tc.name, codes, d.Healthy, tc.codes, tc.healthy, show(d))
				}
				if !strings.Contains(strings.Join(ev, "\n"), tc.evidence) {
					t.Errorf("%s: evidence %q missing in %q", tc.name, tc.evidence, ev)
				}
				if tc.pod != "" && (len(d.Pods) == 0 || d.Pods[0].Findings[0].Code != tc.pod) {
					t.Errorf("%s: pods %s, want %s", tc.name, show(d.Pods), tc.pod)
				}
			}
			// a second tick may already have been refused
			d, err := b.Diagnose(ctx, service.ObjectRef{ConnID: conn.ID, Resource: "cronjobs.batch", Namespace: diagObjNS, Name: "slow"})
			if err != nil || len(d.Findings) != 1 || (d.Findings[0].Code != "cronjob-running" && d.Findings[0].Code != "cronjob-blocked") || d.Total != 1 {
				t.Errorf("slow: %s %v", show(d), err)
			}
		})
	}

	cs := mcpSession(t)
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-kubectl", "resource": "svc", "namespace": diagObjNS, "name": "typo"}, "Service typo selects no pods", "pods have app: bad, web")
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-direct", "resource": "ingress", "namespace": diagObjNS, "name": "site"}, "IngressClass theseus-it-none does not exist", "Service gone does not exist")
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-direct", "resource": "pvc", "namespace": diagObjNS, "name": "shared"}, "No volume can be made", "ReadWriteOnce")
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-direct", "resource": "cronjob", "namespace": diagObjNS, "name": "fails"}, "failed", "error: no backup target")
	mustErr(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-limited", "resource": "svc", "namespace": diagObjNS, "name": "typo"}, "THESEUS_POLICY_DENIED")
	mustOK(t, cs, "theseus_diagnose", map[string]any{"connection": "kind-limited", "resource": "svc", "namespace": "kube-system", "name": "kube-dns"}, "Nothing wrong was found")
}

func podReady(p corev1.Pod) bool {
	return slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
}
