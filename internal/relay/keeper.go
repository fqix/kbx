package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	checkEvery = time.Second
	retryEvery = 10 * time.Second
	// settle is how long the relay goes on after the Service was put back,
	// until every node sends new connections to the pods.
	settle = 5 * time.Second
)

// Cluster is what a relay may change in the cluster.
type Cluster interface {
	// Restore gives the Service its selector back, or returns ErrChanged.
	Restore(ctx context.Context) error
	// Repair takes the relay out of a selector that is Mixed. It reports
	// whether it had to.
	Repair(ctx context.Context) (bool, error)
	// Remove deletes everything that was created for the relay, and so ends it.
	Remove(ctx context.Context) error
}

// Keep puts the Service back once nobody has been connected for the time of
// grace, and removes the relay. When ctx ends first, as the pod is being
// deleted, it puts the Service back at once, so that no request is lost while
// another pod starts. It returns when the relay may stop.
//
// cl is nil if the relay has no permissions. It then goes on passing requests
// to the pods until somebody restores the Service.
func Keep(ctx context.Context, r *Router, cl Cluster, grace time.Duration) {
	if cl == nil {
		<-ctx.Done()
		r.Drain()
		time.Sleep(settle)
		return
	}
	wait := checkEvery
	for restored := false; ; {
		select {
		case <-ctx.Done():
			// ctx has ended, but there is time left until the pod is killed
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settle)
			defer cancel()
			if !restored {
				err := cl.Restore(sctx)
				if err == nil {
					log.Print("the relay is being stopped, the service was put back")
				}
				report("restore the service", err)
				r.Drain()
			}
			time.Sleep(settle)
			return
		case <-time.After(wait):
		}
		if !r.Close(grace) {
			// all the time, as nothing answers while the selector is like that
			if repaired, err := cl.Repair(ctx); err != nil {
				report("look after the service", err)
			} else if repaired {
				log.Print("something else brought back the service's own selector, the relay was taken out of it")
			}
			continue
		}
		if !restored {
			if err := cl.Restore(ctx); err != nil && !errors.Is(err, ErrChanged) {
				report("restore the service", err)
				wait = retryEvery
				continue
			}
			log.Print("nobody is connected, the service was put back")
			r.Drain()
			restored, wait = true, settle
			continue
		}
		report("remove the relay", cl.Remove(ctx))
		wait = retryEvery // until the pod is deleted
	}
}

func report(what string, err error) {
	if err != nil {
		log.Printf("%s: %v", what, err)
	}
}

// ServiceAccountDir is where a pod finds its credentials.
const ServiceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// API is a Cluster through the API server, as the relay's ServiceAccount.
type API struct {
	URL       string // of the API server
	Dir       string // with the token, ca.crt and namespace
	Service   string // to restore; empty if it is the relay's own
	Owner     string // the ServiceAccount that owns everything of the relay
	namespace string
	client    *http.Client
}

// NewAPI returns the API of the cluster that this pod runs in.
func NewAPI(service, owner string) (*API, error) {
	a := &API{Dir: ServiceAccountDir, Service: service, Owner: owner,
		URL: "https://" + net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))}
	return a, a.init()
}

func (a *API) init() error {
	ns, err := os.ReadFile(filepath.Join(a.Dir, "namespace"))
	if err != nil {
		return err
	}
	ca, err := os.ReadFile(filepath.Join(a.Dir, "ca.crt"))
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return errors.New("ca.crt has no certificate")
	}
	a.namespace = strings.TrimSpace(string(ns))
	a.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	return nil
}

// Repair implements Cluster.
func (a *API) Repair(ctx context.Context) (bool, error) {
	return a.restore(ctx, func(selector map[string]string) bool { return Mixed(a.Service, selector) })
}

// Restore implements Cluster.
func (a *API) Restore(ctx context.Context) error {
	_, err := a.restore(ctx, func(map[string]string) bool { return true })
	return err
}

// restore reports whether it changed the Service, which it does when the selector is wanted.
func (a *API) restore(ctx context.Context, wanted func(selector map[string]string) bool) (bool, error) {
	if a.Service == "" {
		return false, nil
	}
	path := "services/" + url.PathEscape(a.Service)
	b, err := a.do(ctx, http.MethodGet, path, nil)
	if isStatus(err, http.StatusNotFound) {
		return false, nil // it was deleted, so there is nothing to put back
	}
	if err != nil {
		return false, err
	}
	var svc struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Spec struct {
			Selector map[string]string `json:"selector"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(b, &svc); err != nil {
		return false, err
	}
	if !wanted(svc.Spec.Selector) {
		return false, nil
	}
	patch, err := RestorePatch(a.Service, svc.Spec.Selector, svc.Metadata.Annotations)
	if err != nil {
		return false, err
	}
	_, err = a.do(ctx, http.MethodPatch, path, patch)
	return err == nil, err
}

// Remove implements Cluster. Kubernetes deletes what the ServiceAccount owns.
func (a *API) Remove(ctx context.Context) error {
	_, err := a.do(ctx, http.MethodDelete, "serviceaccounts/"+url.PathEscape(a.Owner), nil)
	if isStatus(err, http.StatusNotFound) {
		return nil
	}
	return err
}

type statusError struct {
	code int
	msg  string
}

func (e *statusError) Error() string { return fmt.Sprintf("%d: %s", e.code, e.msg) }

func isStatus(err error, code int) bool {
	e, ok := errors.AsType[*statusError](err)
	return ok && e.code == code
}

func (a *API) do(ctx context.Context, method, path string, patch []byte) ([]byte, error) {
	token, err := os.ReadFile(filepath.Join(a.Dir, "token")) // each time, as it is replaced before it expires
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.URL+"/api/v1/namespaces/"+url.PathEscape(a.namespace)+"/"+path, bytes.NewReader(patch))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	if patch != nil {
		req.Header.Set("Content-Type", "application/json-patch+json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 != 2 {
		var s struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &s)
		return nil, &statusError{res.StatusCode, s.Message}
	}
	return b, nil
}
