//go:build integration

package integration

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/askpass"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/remote"
)

// TestAskpassSSH runs the real ssh with the real Theseus binary as SSH_ASKPASS:
// the unknown host key and the password must both be asked through Theseus.
func TestAskpassSSH(t *testing.T) {
	bin := env(t, "THESEUS_IT_THESEUS_BIN")
	port, _ := strconv.Atoi(env(t, "THESEUS_IT_SSH_PORT"))
	password := env(t, "THESEUS_IT_SSH_PASSWORD")

	var mu sync.Mutex
	var asked []askpass.Request
	srv, err := askpass.NewServer(bin, func(_ context.Context, req askpass.Request) (string, bool) {
		mu.Lock()
		asked = append(asked, req)
		mu.Unlock()
		if req.Kind == askpass.KindConfirm {
			return "yes", true
		}
		return password, true
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	l := &remote.SSHLauncher{
		Target: model.SSHTarget{Host: "root@127.0.0.1", Port: port, ExtraArgs: []string{
			"-F", "/dev/null",
			"-o", "UserKnownHostsFile=" + filepath.Join(t.TempDir(), "known_hosts"), // empty: the host key is unknown
			"-o", "StrictHostKeyChecking=ask",
			"-o", "PubkeyAuthentication=no",
			"-o", "PreferredAuthentications=password,keyboard-interactive",
		}},
		Interactive: true,
		Env:         srv.Env(),
	}
	tunnel, err := remote.NewTunnel(l, strings.TrimPrefix(env(t, "THESEUS_IT_SERVER_INTERNAL"), "https://"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := tunnel.Ensure(ctx); err != nil {
		t.Fatalf("ssh failed: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	var confirm, secret bool
	for _, r := range asked {
		t.Logf("asked (%s): %q", r.Kind, r.Prompt)
		confirm = confirm || r.Kind == askpass.KindConfirm
		secret = secret || (r.Kind == askpass.KindSecret && strings.Contains(strings.ToLower(r.Prompt), "password"))
	}
	if !confirm || !secret {
		t.Fatalf("want a host key confirmation and a password prompt, got %+v", asked)
	}
	t.Logf("OK: ssh asked through Theseus and logged in")
}
