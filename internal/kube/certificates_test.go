package kube

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

func TestHealthCertificates(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := func(from, to time.Duration) []byte {
		c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(from), NotAfter: now.Add(to)}
		der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	const private = "the-private-key"
	secret := func(name string, crt []byte) runtime.Object {
		return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name}, Type: corev1.SecretTypeTLS,
			Data: map[string][]byte{corev1.TLSCertKey: crt, corev1.TLSPrivateKeyKey: []byte(private)}}
	}
	ingress := func(name, secret string) runtime.Object {
		return &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name}, Spec: networkingv1.IngressSpec{TLS: []networkingv1.IngressTLS{{SecretName: secret}, {SecretName: secret}}}}
	}
	opaque := secret("opaque", cert(-90*day, -day)).(*corev1.Secret)
	opaque.Type = corev1.SecretTypeOpaque
	kc := fake.NewClientset(
		secret("fine", cert(-day, 364*day)),
		secret("renewed", cert(-59*day, 31*day)),
		secret("soon", cert(-340*day, 25*day)),
		secret("short-lived", cert(-3*day, 4*day)), // a week long: renewed when a third is left
		secret("short-late", cert(-6*day, day)),
		secret("expired", cert(-90*day, -3*day)),
		secret("chain", append(cert(-day, 364*day), cert(-700*day, 10*day)...)),
		secret("empty", nil),
		secret("broken", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")})),
		opaque,
		ingress("shop", "expired"), ingress("a", "soon"), ingress("b", "soon"), ingress("c", "soon"), ingress("d", "soon"),
	)
	render := func(mayRead func(group, resource string, namespaced bool) bool) string {
		for _, c := range Health(context.Background(), kc, "", mayRead, now) {
			if c.Kind != HealthCertificates {
				continue
			}
			if c.Total != 9 {
				t.Errorf("%d certificates checked, want 9", c.Total)
			}
			var b strings.Builder
			for _, p := range c.Problems {
				if p.Kind != "Secret" || p.Resource != "secret" || p.Namespace != "ns" {
					t.Errorf("cannot be opened: %+v", p)
				}
				b.WriteString(p.Name + ": " + p.Reason + ": " + p.Detail + "\n")
			}
			return b.String()
		}
		return "not checked"
	}
	got := render(nil)
	broken, rest, _ := strings.Cut(got, "\n")
	if !strings.HasPrefix(broken, "broken: Unreadable: tls.crt cannot be parsed") {
		t.Errorf("a broken certificate: %s", broken)
	}
	want := `empty: Unreadable: tls.crt holds no certificate
expired: Expired: expired 3d ago (2025-12-29), used by Ingress shop
short-late: Expiring: expires in 24h (2026-01-02)
chain: Expiring: a CA certificate in its chain expires in 10d (2026-01-11)
soon: Expiring: expires in 25d (2026-01-26), used by Ingress a, b, c and 1 more
`
	if rest != want {
		t.Errorf("got\n%swant\n%s", rest, want)
	}
	if strings.Contains(got, private) {
		t.Error("the private key is in the result")
	}

	// where Ingresses may not be read, the certificates are still checked
	if got := render(func(_, resource string, _ bool) bool { return resource == "secrets" }); !strings.Contains(got, "expired: Expired") || strings.Contains(got, "Ingress") {
		t.Errorf("without Ingresses:\n%s", got)
	}
}
