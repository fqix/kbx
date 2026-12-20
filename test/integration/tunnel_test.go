//go:build integration

package integration

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kubeimport"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

// tunnelConnection reaches the cluster at its address inside the kind network,
// which only the SSH host can.
func tunnelConnection(t *testing.T) service.SaveInput {
	t.Helper()
	cands, err := kubeimport.ParseFile(env(t, "THESEUS_IT_HOST_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.ContextName == env(t, "THESEUS_IT_HOST_CONTEXT") {
			conn := c.Connection
			conn.Name, conn.Mode, conn.SSH = "tunnel", model.ModeSSHTunnel, sshTarget(t)
			conn.Cluster.Server = env(t, "THESEUS_IT_SERVER_INTERNAL")
			return service.SaveInput{Connection: conn, Token: string(c.Token), ClientKey: string(c.Key)}
		}
	}
	t.Fatal("context not found")
	return service.SaveInput{}
}

// kubectlConnection runs kubectl on the SSH host, which has a kubeconfig of its own.
func kubectlConnection(t *testing.T) model.Connection {
	t.Helper()
	return model.Connection{Name: "kubectl", Mode: model.ModeSSHKubectl, SSH: sshTarget(t), Kubectl: &model.KubectlTarget{Context: env(t, "THESEUS_IT_HOST_CONTEXT")}}
}

// socksProxy runs a SOCKS5 proxy on the SSH host (ssh -D) and returns its address.
func socksProxy(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	target := sshTarget(t)
	args := append([]string{"-N", "-D", addr, "-p", env(t, "THESEUS_IT_SSH_PORT")}, target.ExtraArgs...)
	cmd := exec.Command("ssh", append(args, target.Host)...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return addr
		}
		if time.Now().After(deadline) {
			t.Fatal("the SOCKS5 proxy did not start")
		}
	}
}

// A ProxyCommand gets ssh to a host that has no address of its own.
func TestSSHProxyCommand(t *testing.T) {
	if _, err := exec.LookPath("nc"); err != nil {
		t.Skip("needs nc")
	}
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir()})
	conns := service.NewConnectionService(core)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	in := tunnelConnection(t)
	port := env(t, "THESEUS_IT_SSH_PORT")
	in.Connection.SSH = &model.SSHTarget{Host: "root@bastion.invalid", ProxyCommand: "nc 127.0.0.1 " + port,
		ExtraArgs: append(sshTarget(t).ExtraArgs, "-o", "HostKeyAlias=[127.0.0.1]:"+port)}
	if res, err := conns.TestDraft(ctx, "op", in); err != nil || !res.OK {
		t.Fatalf("%+v, %v", res, err)
	}
}

func TestSSHTunnel(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir()})
	conns := service.NewConnectionService(core)
	in := tunnelConnection(t)
	id, err := conns.Save(in)
	if err != nil {
		t.Fatal(err)
	}
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if _, err := b.Namespaces(ctx, id); err != nil {
		t.Fatal(err)
	}
	tunnels := func() string {
		out, _ := exec.Command("pgrep", "-f", "ssh -N -T .*"+in.Connection.SSH.Host).Output()
		return strings.TrimSpace(string(out))
	}
	first := tunnels()
	if first == "" {
		t.Fatal("no ssh port forwarding is running")
	}
	// the connection comes back after ssh died
	_ = exec.Command("pkill", "-KILL", "-f", "ssh -N -T .*"+in.Connection.SSH.Host).Run()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if _, err = b.Namespaces(ctx, id); err == nil && tunnels() != first {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("after ssh died: %v", err)
		}
	}
	if err := b.Disconnect(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); tunnels() != ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("ssh is still running after disconnecting")
		}
	}

	// an address the SSH host cannot reach is named as the problem
	in.Connection.Cluster.Server = "https://127.0.0.1:1"
	res, err := conns.TestDraft(ctx, "op", in)
	if err != nil || res.OK || !strings.Contains(res.Error, "SSH host cannot reach the cluster server") {
		t.Fatalf("unreachable server: %+v, %v", res, err)
	}
}

// With a ControlMaster running, ssh hands the forwarding over to it and exits:
// no new login, and nothing may be left in the master afterwards.
func TestSSHTunnelControlMaster(t *testing.T) {
	in := tunnelConnection(t)
	dir, err := os.MkdirTemp("", "theseus-cm-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	target := in.Connection.SSH
	target.ExtraArgs = append(target.ExtraArgs, "-o", "ControlPath="+filepath.Join(dir, "m"))
	ssh := func(args ...string) *exec.Cmd {
		args = append(args, target.ExtraArgs...)
		return exec.Command("ssh", append(args, "-p", env(t, "THESEUS_IT_SSH_PORT"), target.Host)...)
	}
	if out, err := ssh("-M", "-N", "-f").CombinedOutput(); err != nil {
		t.Fatalf("start the master: %v %s", err, out)
	}
	defer func() { _ = ssh("-O", "exit").Run() }()
	// new logins fail: only the master can do it
	target.ExtraArgs = append(target.ExtraArgs, "-o", "ProxyCommand=false")

	in.Connection.ID = "cm"
	in.Connection.Cluster.Auth.KeyRef = "key"
	f := cluster.NewFactory(&store.Config{Connections: []model.Connection{in.Connection}}, cluster.Options{Secrets: memSecrets{"key": []byte(in.ClientKey)}})
	defer f.Close()
	cl, err := f.Get("cm")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "theseus-ssh-*", "s"))
	for range 2 {
		if _, err := cluster.ServerVersion(ctx, cl); err != nil {
			t.Fatal(err)
		}
	}
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "theseus-ssh-*", "s"))
	if len(after) != len(before)+1 {
		t.Fatalf("want one forwarding: %v, then %v", before, after)
	}
	f.Disconnect("cm")()
	left, _ := filepath.Glob(filepath.Join(os.TempDir(), "theseus-ssh-*", "s"))
	if len(left) != len(before) {
		t.Fatalf("the socket is left behind: %v", left)
	}
	if out, err := ssh("-O", "check").CombinedOutput(); err != nil {
		t.Fatalf("the user's master should keep running: %v %s", err, out)
	}
}
