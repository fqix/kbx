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

	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

// sshProcs counts the tunnels of this test process: each ssh is watched by a shell it started.
func sshProcs() int {
	out, _ := exec.Command("pgrep", "-P", strconv.Itoa(os.Getpid()), "-f", "theseus-ssh ssh -N").Output() // exits 1 when there are none
	return len(strings.Fields(string(out)))
}

// Each connection has an ssh of its own, which ends when it is disconnected.
func TestDisconnectSSH(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir()})
	conns := service.NewConnectionService(core)
	var ids []string
	for _, name := range []string{"a", "b"} {
		in := tunnelConnection(t)
		in.Connection.Name = name
		id, err := conns.Save(in)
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
	if n := sshProcs() - before; n != 2 {
		t.Fatalf("want an ssh for each connection, got %d", n)
	}
	if err := b.Disconnect(context.Background(), ids[0]); err != nil {
		t.Fatal(err)
	}
	if n := sshProcs() - before; n != 1 {
		t.Fatalf("want only b's ssh left, got %d", n)
	}
	if _, err := b.Namespaces(ctx, ids[1]); err != nil {
		t.Fatalf("b should keep working: %v", err)
	}
	if err := b.Disconnect(context.Background(), ids[1]); err != nil {
		t.Fatal(err)
	}
	if n := sshProcs() - before; n != 0 {
		t.Fatalf("ssh is still running (%d)", n)
	}
	if _, err := b.Namespaces(ctx, ids[0]); err != nil {
		t.Fatalf("connecting again: %v", err)
	}
}
