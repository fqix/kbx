//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/service"
	"github.com/fqix/kbx/internal/store"
)

// sshProcs counts the ssh processes this test process started.
func sshProcs() int {
	out, _ := exec.Command("pgrep", "-x", "-P", strconv.Itoa(os.Getpid()), "ssh").Output() // exits 1 when there are none
	return len(strings.Fields(string(out)))
}

// Disconnecting ends the ssh session once no connection on the host uses it.
func TestDisconnectSSH(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Dist: dist, Home: t.TempDir()})
	conns := service.NewConnectionService(core)
	var ids []string
	for _, name := range []string{"a", "b"} {
		id, err := conns.Save(service.SaveInput{Connection: model.Connection{
			Name: name, Mode: model.ModeSSHRemote, SSH: sshTarget(t),
			Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")},
		}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	before := sshProcs()
	for i, id := range ids {
		if err := b.Watch(ctx, "w"+strconv.Itoa(i), id, "pods", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := sshProcs() - before; n != 1 {
		t.Fatalf("want one shared ssh session, got %d", n)
	}
	b.Disconnect(ids[0])
	if n := sshProcs() - before; n != 1 {
		t.Fatalf("b still uses the session, got %d", n)
	}
	if _, err := b.Namespaces(ctx, ids[1]); err != nil {
		t.Fatalf("b should keep working: %v", err)
	}
	b.Disconnect(ids[1])
	if n := sshProcs() - before; n != 0 {
		t.Fatalf("the ssh session is still open (%d)", n)
	}
	if _, err := b.Namespaces(ctx, ids[0]); err != nil {
		t.Fatalf("connecting again: %v", err)
	}
}
