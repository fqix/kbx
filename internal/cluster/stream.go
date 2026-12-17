package cluster

import (
	"context"
	"io"

	"github.com/fqix/kbx/internal/agent"
	"github.com/fqix/kbx/internal/kstream"
)

// Exec runs a command in a container (see kstream.Exec): from here in direct
// mode, by the agent in remote modes.
func (cl *Clients) Exec(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error {
	if cl.remote != nil {
		return agent.ExecRemote(ctx, cl.remote, cl.connID, o, stdin, stdout, stderr, resize)
	}
	return kstream.Exec(ctx, cl.Config, o, stdin, stdout, stderr, resize)
}

// PortForward forwards one connection to a pod port (see kstream.PortForward):
// from here in direct mode, by the agent in remote modes.
func (cl *Clients) PortForward(ctx context.Context, namespace, pod string, port int, conn io.ReadWriteCloser) error {
	if cl.remote != nil {
		return agent.PortForwardRemote(ctx, cl.remote, cl.connID, namespace, pod, port, conn)
	}
	return kstream.PortForward(ctx, cl.Config, namespace, pod, port, conn)
}
