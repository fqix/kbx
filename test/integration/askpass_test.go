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

	"github.com/fqix/kbx/internal/askpass"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
)

// TestAskpassSSH runs the real ssh with the real kbx binary as SSH_ASKPASS:
// the unknown host key and the password must both be asked through kbx.
func TestAskpassSSH(t *testing.T) {
	bin := env(t, "KBX_IT_KBX_BIN")
	port, _ := strconv.Atoi(env(t, "KBX_IT_SSH_PORT"))
	password := env(t, "KBX_IT_SSH_PASSWORD")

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
	cmd := l.Command("echo kbx-askpass-ok")
	done := make(chan struct{})
	var out []byte
	go func() { out, err = cmd.CombinedOutput(); close(done) }()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("ssh did not finish")
	}
	if err != nil || !strings.Contains(string(out), "kbx-askpass-ok") {
		t.Fatalf("ssh failed: %v\n%s", err, out)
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
	t.Logf("OK: ssh asked through kbx and logged in")
}
