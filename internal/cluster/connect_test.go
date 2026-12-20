//go:build !windows

package cluster

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/store"
)

// An ssh-kubectl connection whose ssh only works after the connect command logged in.
func TestSSHKubectl(t *testing.T) {
	dir := t.TempDir()
	login := filepath.Join(dir, "login")
	write := func(name, script string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("ssh", "[ -e '"+login+"' ] || { echo 'Permission denied' >&2; exit 255; }\nfor c; do :; done\nexec /bin/sh -c \"$c\"\n")
	write("kubectl", `case "$*" in "--context=dev get --raw=/version") echo '{"gitVersion":"v1.30.11"}';; *) exit 1;; esac`)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	conn := model.Connection{ID: "c1", Name: "x", Mode: model.ModeSSHKubectl, SSH: &model.SSHTarget{Host: "jump"}, Kubectl: &model.KubectlTarget{Context: "dev"}}
	version := func(c model.Connection) (string, error) {
		f := NewFactory(&store.Config{Connections: []model.Connection{c}}, Options{LockDir: t.TempDir(), Secrets: memSecrets{"t": []byte("tok-1")}})
		defer f.Close()
		cl, err := f.Get("c1")
		if err != nil {
			return "", err
		}
		if err := cl.Warm(t.Context()); err != nil {
			return "", err
		}
		info, err := ServerVersion(t.Context(), cl)
		if err != nil {
			return "", err
		}
		f.Disconnect("c1")()
		return info.GitVersion, nil
	}
	if _, err := version(conn); err == nil {
		t.Error("want ssh to fail without a login")
	} else if _, ok := errors.AsType[*remote.SSHError](err); !ok {
		t.Errorf("want an SSHError, got %v", err)
	}
	conn.ConnectCommand = "touch '" + login + "'"
	if v, err := version(conn); err != nil || v != "v1.30.11" {
		t.Errorf("after the connect command: %q %v", v, err)
	}
	// with the connection's own cluster and credentials
	write("kubectl", `c=$(cat /dev/stdin); case "$c" in *https://in.example:6443*tok-1*) echo '{"gitVersion":"v1.30.12"}';; *) echo "error: got $c" >&2; exit 1;; esac`)
	own := conn
	own.Kubectl, own.Cluster = nil, &model.ClusterAccess{Server: "https://in.example:6443", Auth: model.AuthConfig{Type: model.AuthToken, TokenRef: "t"}}
	if v, err := version(own); err != nil || v != "v1.30.12" {
		t.Errorf("own kubeconfig: %q %v", v, err)
	}
	own.Cluster = &model.ClusterAccess{Server: "https://in.example:6443", Auth: model.AuthConfig{Type: model.AuthExec, Exec: &model.ExecConfig{Command: "tsh"}}}
	if _, err := version(own); !errors.Is(err, ErrRemoteExec) {
		t.Errorf("exec plugin: %v", err)
	}
	conn.ConnectCommand = "exit 4"
	if _, err := version(conn); err == nil || !strings.Contains(err.Error(), "connect command") {
		t.Errorf("a failed connect command: %v", err)
	}
	conn.Kubectl = nil
	if _, err := version(conn); err == nil {
		t.Error("want an error without a context")
	}
}

// When a login expires, the connect command runs again and the read is repeated, once.
func TestLoginExpires(t *testing.T) {
	file := filepath.Join(t.TempDir(), "runs")
	runs := func() int {
		data, _ := os.ReadFile(file)
		return strings.Count(string(data), "x")
	}
	var expired atomic.Bool
	var requests atomic.Int32
	accept := 2 // how many runs of the command it takes to be let in again
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		if expired.Load() && runs() < accept {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	connect := conncmd.New("echo x >> '"+file+"'", t.TempDir(), nil)
	connect.Interval = 0
	hc := &http.Client{Transport: &loginTransport{rt: http.DefaultTransport, connect: connect}}
	do := func(method string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(context.Background(), method, srv.URL, nil)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := do("GET"); code != 200 || runs() != 1 {
		t.Fatalf("first request: %d after %d runs", code, runs())
	}
	expired.Store(true)
	if code := do("DELETE"); code != 401 || runs() != 1 {
		t.Errorf("a write must not be repeated: %d after %d runs", code, runs())
	}
	if code := do("GET"); code != 200 || runs() != 2 {
		t.Errorf("after the login expired: %d after %d runs", code, runs())
	}
	accept = 100
	requests.Store(0)
	if code := do("GET"); code != 401 || runs() != 3 || requests.Load() != 2 {
		t.Errorf("a login that does not help: %d after %d runs and %d requests", code, runs(), requests.Load())
	}
}
