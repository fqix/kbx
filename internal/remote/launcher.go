// Package remote is the local side of the remote modes: it starts kbx-agent over ssh / tsh
// and runs HTTP/2 over the session's stdin/stdout.
package remote

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/fqix/kbx/internal/model"
)

// Launcher runs a command remotely; the stdin/stdout of the returned local process are connected to it.
type Launcher interface {
	Command(remoteCmd string) *exec.Cmd
	// Key identifies the session: connections with the same Key share one session and agent.
	Key() string
	// Kind is "ssh" or "tsh", for error messages.
	Kind() string
}

// NewLauncher creates the Launcher for the connection mode. With interactive=false all prompts are disabled (kbx-mcp).
// env is added to the environment of ssh / tsh, e.g. the GUI's askpass settings.
func NewLauncher(c *model.Connection, interactive bool, env []string) (Launcher, error) {
	switch c.Mode {
	case model.ModeSSHRemote:
		if c.SSH == nil || c.SSH.Host == "" {
			return nil, errors.New("ssh-remote connection has no host")
		}
		return &SSHLauncher{Target: *c.SSH, Interactive: interactive, Env: env}, nil
	case model.ModeTshRemote:
		if c.Tsh == nil || c.Tsh.Node == "" {
			return nil, errors.New("tsh-remote connection has no node")
		}
		return &TshLauncher{Target: *c.Tsh, Interactive: interactive, Env: env}, nil
	default:
		return nil, fmt.Errorf("connection mode %q is not a remote mode", c.Mode)
	}
}

// SSHLauncher runs the system ssh, reusing ProxyJump, ProxyCommand, ControlMaster and the rest of ~/.ssh/config.
type SSHLauncher struct {
	Target      model.SSHTarget
	Interactive bool
	Binary      string   // default "ssh"
	Env         []string // extra environment, e.g. SSH_ASKPASS from the GUI
}

// Args returns the ssh arguments (without the program name).
func (l *SSHLauncher) Args(remoteCmd string) []string {
	args := []string{
		"-T",
		"-o", "RequestTTY=no",
		"-o", "RemoteCommand=none",
		"-o", "ServerAliveInterval=15",
		"-o", "ServerAliveCountMax=3",
		"-o", "ConnectTimeout=15",
	}
	if !l.Interactive {
		args = append(args, "-o", "BatchMode=yes")
	}
	if l.Target.Port > 0 {
		args = append(args, "-p", strconv.Itoa(l.Target.Port))
	}
	args = append(args, l.Target.ExtraArgs...)
	return append(args, "--", l.Target.Host, remoteCmd)
}

func (l *SSHLauncher) Command(remoteCmd string) *exec.Cmd {
	bin := l.Binary
	if bin == "" {
		bin = "ssh"
	}
	return newCmd(bin, l.Args(remoteCmd), l.Env)
}

func (l *SSHLauncher) Key() string {
	return fmt.Sprintf("ssh:%s:%d:%s", l.Target.Host, l.Target.Port, strings.Join(l.Target.ExtraArgs, " "))
}

func (l *SSHLauncher) Kind() string { return "ssh" }

// TshLauncher runs Teleport's tsh ssh with the current tsh login.
type TshLauncher struct {
	Target      model.TshTarget
	Interactive bool
	Binary      string // default "tsh"
	Env         []string
}

// Args returns the tsh arguments (without the program name).
func (l *TshLauncher) Args(remoteCmd string) []string {
	args := []string{"ssh", "--no-tty"}
	if !l.Interactive {
		args = append(args, "--no-relogin")
	}
	if l.Target.Proxy != "" {
		args = append(args, "--proxy", l.Target.Proxy)
	}
	if l.Target.Cluster != "" {
		args = append(args, "--cluster", l.Target.Cluster)
	}
	if l.Target.Login != "" {
		args = append(args, "--login", l.Target.Login)
	}
	return append(args, l.Target.Node, remoteCmd)
}

func (l *TshLauncher) Command(remoteCmd string) *exec.Cmd {
	bin := l.Binary
	if bin == "" {
		bin = "tsh"
	}
	return newCmd(bin, l.Args(remoteCmd), l.Env)
}

func (l *TshLauncher) Key() string {
	return fmt.Sprintf("tsh:%s/%s/%s@%s", l.Target.Proxy, l.Target.Cluster, l.Target.Login, l.Target.Node)
}

func (l *TshLauncher) Kind() string { return "tsh" }

func newCmd(bin string, args, env []string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	HideWindow(cmd)
	return cmd
}
