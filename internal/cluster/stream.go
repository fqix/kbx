package cluster

import (
	"context"
	"io"

	"github.com/fqix/theseus/internal/kstream"
)

// Exec runs a command in a container (see kstream.Exec).
func (cl *Clients) Exec(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error {
	return kstream.Exec(ctx, cl.Config, o, stdin, stdout, stderr, resize)
}

// PortForward forwards one connection to a pod port (see kstream.PortForward).
func (cl *Clients) PortForward(ctx context.Context, namespace, pod string, port int, conn io.ReadWriteCloser) error {
	return kstream.PortForward(ctx, cl.Config, namespace, pod, port, conn)
}
