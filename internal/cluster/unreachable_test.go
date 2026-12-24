package cluster

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/remote"
)

func TestUnreachable(t *testing.T) {
	get := func(c *http.Client, url string) error {
		t.Helper()
		resp, err := c.Get(url)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("GET %s worked", url)
		}
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	refused := "http://" + ln.Addr().String()
	ln.Close()
	hang := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hang.Close()
	secure := httptest.NewTLSServer(http.NotFoundHandler())
	defer secure.Close()
	proxy, _ := url.Parse(refused)
	ssh := func(stderr string) error {
		return fmt.Errorf("connect: %w", &remote.SSHError{Stage: "port forwarding", Err: errors.New("exit status 255"), Stderr: stderr})
	}
	pods := schema.GroupResource{Resource: "pods"}

	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"refused":            {get(http.DefaultClient, refused), true},
		"proxy refused":      {get(&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}, "https://k8s.example"), true},
		"client timeout":     {get(&http.Client{Timeout: 20 * time.Millisecond}, hang.URL), true},
		"unknown host":       {&url.Error{Op: "Get", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host"}}}, true},
		"closed":             {&url.Error{Op: "Get", Err: io.EOF}, true},
		"closed by ssh host": {&url.Error{Op: "Get", Err: fmt.Errorf("%w (the SSH host cannot reach the cluster server: Connection refused)", io.EOF)}, true},
		"http2 lost":         {errors.New("http2: client connection lost"), true},
		"gateway":            {apierrors.NewServiceUnavailable("down"), true},
		"ssh unknown host":   {ssh("ssh: Could not resolve hostname jump: nodename nor servname provided"), true},
		"ssh timed out":      {ssh("ssh: connect to host jump port 22: Operation timed out"), true},
		"nothing":            {nil, false},
		"canceled":           {&url.Error{Op: "Get", Err: context.Canceled}, false},
		"unauthorized":       {apierrors.NewUnauthorized("expired"), false},
		"forbidden":          {apierrors.NewForbidden(pods, "", errors.New("no")), false},
		"wrong certificate":  {get(http.DefaultClient, secure.URL), false},
		"tls alert":          {&net.OpError{Op: "remote error", Err: tls.AlertError(42)}, false},
		"ssh login":          {ssh("me@jump: Permission denied (publickey,keyboard-interactive)."), false},
		"ssh stale master":   {ssh("Control socket connect(/tmp/s): Connection refused\nme@jump: Permission denied (keyboard-interactive)."), false},
		"ssh closed":         {ssh("kex_exchange_identification: Connection closed by remote host"), false},
		"connect command":    {&conncmd.Error{What: "connect command", Err: context.DeadlineExceeded}, false},
		"exec plugin":        {errors.New("getting credentials: exec: executable tsh failed with exit code 1"), false},
	} {
		if got := Unreachable(c.err); got != c.want {
			t.Errorf("%s: got %v for %v", name, got, c.err)
		}
	}
}
