package kube

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/kubernetes"
)

// certExpiresSoon is how long before its end a certificate is worth a look. One
// that lives shorter is only when a third of its life is left: it is meant to
// be renewed often, and cert-manager does so then.
const certExpiresSoon = 30 * 24 * time.Hour

// tlsSecret is what the check keeps of a TLS Secret: never its key.
type tlsSecret struct {
	namespace, name string
	cert            *x509.Certificate // the one of the chain that ends first
	inChain         bool              // it is not the Secret's own certificate
	err             error
}

// certificates checks when the certificates in TLS Secrets end, the most
// urgent first, and with ingresses says which Ingresses use them.
func certificates(ctx context.Context, kc kubernetes.Interface, ns string, ingresses bool, now time.Time) (int, []HealthProblem, bool, error) {
	items, more, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]tlsSecret, string, error) {
		o.FieldSelector = "type=" + string(corev1.SecretTypeTLS)
		l, err := kc.CoreV1().Secrets(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		out := make([]tlsSecret, 0, len(l.Items))
		for _, s := range l.Items {
			if s.Type == corev1.SecretTypeTLS {
				t := tlsSecret{namespace: s.Namespace, name: s.Name}
				t.cert, t.inChain, t.err = firstToExpire(s.Data[corev1.TLSCertKey])
				out = append(out, t)
			}
		}
		return out, l.Continue, nil
	})
	bad := slices.DeleteFunc(slices.Clone(items), func(t tlsSecret) bool { return t.err == nil && !expiresSoon(t.cert, now) })
	if len(bad) == 0 {
		return len(items), nil, more, err
	}
	var users map[[2]string][]string
	if ingresses {
		users = certificateUsers(ctx, kc, ns)
	}
	slices.SortStableFunc(bad, func(a, b tlsSecret) int { return certEnd(a).Compare(certEnd(b)) })
	ps := make([]HealthProblem, 0, len(bad))
	for _, t := range bad {
		p := HealthProblem{Namespace: t.namespace, Name: t.name}
		if t.err != nil {
			p.Reason, p.Detail = "Unreadable", t.err.Error()
		} else {
			end := t.cert.NotAfter
			if end.After(now) {
				p.Reason, p.Detail = "Expiring", "expires in "+duration.HumanDuration(end.Sub(now))
			} else {
				p.Reason, p.Detail = "Expired", "expired "+duration.HumanDuration(now.Sub(end))+" ago"
			}
			p.Detail += " (" + end.UTC().Format(time.DateOnly) + ")"
			if t.inChain {
				p.Detail = "a CA certificate in its chain " + p.Detail
			}
		}
		if u := users[[2]string{t.namespace, t.name}]; len(u) > 0 {
			p.Detail += ", used by Ingress " + strings.Join(u[:min(len(u), 3)], ", ")
			if n := len(u) - 3; n > 0 {
				p.Detail += fmt.Sprintf(" and %d more", n)
			}
		}
		ps = append(ps, p)
	}
	return len(items), ps, more, err
}

// certEnd orders Secrets by when they stop working; those that hold no
// certificate already do not.
func certEnd(t tlsSecret) time.Time {
	if t.err != nil {
		return time.Time{}
	}
	return t.cert.NotAfter
}

func expiresSoon(c *x509.Certificate, now time.Time) bool {
	return c.NotAfter.Sub(now) < min(certExpiresSoon, c.NotAfter.Sub(c.NotBefore)/3)
}

// firstToExpire returns the certificate of a PEM chain that ends first, and
// whether it is another than the chain's first, which is the server's own.
func firstToExpire(chain []byte) (first *x509.Certificate, inChain bool, err error) {
	n := 0
	for block, rest := pem.Decode(chain); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, false, fmt.Errorf("tls.crt cannot be parsed: %w", err)
		}
		if first == nil || c.NotAfter.Before(first.NotAfter) {
			first, inChain = c, n > 0
		}
		n++
	}
	if first == nil {
		return nil, false, errors.New("tls.crt holds no certificate")
	}
	return first, inChain, nil
}

// certificateUsers returns the names of the Ingresses that use each Secret;
// nothing where they cannot be listed, as the expiry matters without them.
func certificateUsers(ctx context.Context, kc kubernetes.Interface, ns string) map[[2]string][]string {
	items, _, err := ListAll(ctx, healthMaxItems, func(o metav1.ListOptions) ([]networkingv1.Ingress, string, error) {
		l, err := kc.NetworkingV1().Ingresses(ns).List(ctx, o)
		if err != nil {
			return nil, "", err
		}
		return l.Items, l.Continue, nil
	})
	if err != nil {
		return nil
	}
	users := map[[2]string][]string{}
	for _, i := range items {
		for _, tls := range i.Spec.TLS {
			k := [2]string{i.Namespace, tls.SecretName}
			if !slices.Contains(users[k], i.Name) {
				users[k] = append(users[k], i.Name)
			}
		}
	}
	return users
}
