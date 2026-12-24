//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const (
	healthNS = "theseus-it-health"

	healthObjects = `
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: no-class}, spec: {storageClassName: theseus-it-none, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Mi}}}}
---
{apiVersion: v1, kind: PersistentVolumeClaim, metadata: {name: unused}, spec: {storageClassName: standard, accessModes: [ReadWriteOnce], resources: {requests: {storage: 1Mi}}}}
---
{apiVersion: networking.k8s.io/v1, kind: Ingress, metadata: {name: shop}, spec: {tls: [{secretName: old-tls}], defaultBackend: {service: {name: none, port: {number: 80}}}}}
`
)

// tlsSecretData is a self-signed certificate that ends at end, and its key.
func tlsSecretData(t *testing.T, end time.Time) map[string][]byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: end.Add(-90 * 24 * time.Hour), NotAfter: end}
	crt, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		corev1.TLSCertKey:       pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: crt}),
		corev1.TLSPrivateKeyKey: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
	}
}

// The health check finds the same on every kind of connection, and in MCP.
func TestHealth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	kc := hostClient(t)
	_ = kc.CoreV1().Namespaces().Delete(ctx, healthNS, metav1.DeleteOptions{})
	waitUntil(t, "the old namespace to go", func() bool {
		_, err := kc.CoreV1().Namespaces().Get(ctx, healthNS, metav1.GetOptions{})
		return err != nil
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = kc.CoreV1().Namespaces().Delete(ctx, healthNS, metav1.DeleteOptions{})
	})
	if _, err := kc.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: healthNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	for name, end := range map[string]time.Duration{"old-tls": -2 * day, "soon-tls": 5*day + time.Hour, "good-tls": 80 * day} {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, Type: corev1.SecretTypeTLS, Data: tlsSecretData(t, time.Now().Add(end))}
		if _, err := kc.CoreV1().Secrets(healthNS).Create(ctx, s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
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
	if _, err := b.Apply(ctx, list[0].ID, healthObjects, healthNS, false); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(service.SaveInput{Connection: kubectlConnection(t)}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the claim without a class to fail", func() bool {
		evs, err := kc.CoreV1().Events(healthNS).List(ctx, metav1.ListOptions{})
		return err == nil && slices.ContainsFunc(evs.Items, func(e corev1.Event) bool {
			return e.InvolvedObject.Name == "no-class" && e.Type == corev1.EventTypeWarning
		})
	})

	want := []string{"PersistentVolumeClaims persistentvolumeclaim/no-class Pending", "Certificates secret/old-tls Expired", "Certificates secret/soon-tls Expiring"}
	list, _ = conns.List()
	for _, conn := range list {
		t.Run(conn.Mode, func(t *testing.T) {
			h, err := b.Health(ctx, conn.ID, healthNS)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range h.Checks {
				if c.Note != "" {
					t.Errorf("%s: %s", c.Kind, c.Note)
				}
				for _, p := range c.Problems {
					if c.Kind != "Warning events" {
						got = append(got, c.Kind+" "+p.Resource+"/"+p.Name+" "+p.Reason)
					}
					if p.Name == "old-tls" && !strings.Contains(p.Detail, "used by Ingress shop") {
						t.Errorf("old-tls: %s", p.Detail)
					}
					// what the page opens
					if _, err := b.Object(ctx, service.ObjectRef{ConnID: conn.ID, Resource: p.Resource, Namespace: p.Namespace, Name: p.Name}); err != nil {
						t.Errorf("open %s %s: %v", p.Resource, p.Name, err)
					}
				}
			}
			if !slices.Equal(got, want) || h.Problems != len(want) || h.Alerts != nil {
				t.Errorf("%d problems %q, want %q", h.Problems, got, want)
			}
			// the whole cluster, with nodes and what its Prometheus says of alerts
			h, err = b.Health(ctx, conn.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if h.Checks[0].Kind != "Nodes" || h.Checks[0].Total == 0 || h.Alerts == nil || h.Alerts.Error != "" || h.Problems < len(want) {
				t.Errorf("the whole cluster: %s", show(h))
			}
		})
	}

	cs := mcpSession(t)
	mustOK(t, cs, "theseus_health", map[string]any{"connection": "kind-direct", "namespace": healthNS}, "Certificates", healthNS+"/old-tls", "expired 2d ago", "used by Ingress shop", healthNS+"/persistentvolumeclaim/no-class")
}
