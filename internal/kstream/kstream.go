// Package kstream runs commands in containers and forwards connections to pod
// ports with client-go: over WebSocket where the API server supports it,
// falling back to SPDY.
package kstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/client-go/util/exec"
	streamhttp "k8s.io/streaming/pkg/httpstream"
)

// ExecOptions selects the container and the command to run, or with Attach
// the container's running process to attach to (Command is then ignored).
type ExecOptions struct {
	Namespace string   `json:"namespace"`
	Pod       string   `json:"pod"`
	Container string   `json:"container"`
	Command   []string `json:"command"`
	TTY       bool     `json:"tty"`
	Attach    bool     `json:"attach,omitempty"`
}

// Size is a terminal size in characters.
type Size struct {
	Width  uint16 `json:"width"`
	Height uint16 `json:"height"`
}

// ExitError is returned when the command ran and exited with a non-zero code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("command exited with code %d", e.Code) }

// Exec runs a command in a container (or attaches to it), wiring stdin, stdout and stderr (with a
// TTY, stderr is merged into stdout and may be nil) and resizing the terminal
// from resize until it is closed. It returns nil when the command exits with
// 0, an *ExitError for another exit code, or the error that stopped it.
func Exec(ctx context.Context, rc *rest.Config, o ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan Size) error {
	kc, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return err
	}
	req := kc.CoreV1().RESTClient().Post().Resource("pods").Namespace(o.Namespace).Name(o.Pod)
	if o.Attach {
		req = req.SubResource("attach").VersionedParams(&corev1.PodAttachOptions{
			Container: o.Container, Stdin: stdin != nil, Stdout: true, Stderr: !o.TTY, TTY: o.TTY,
		}, scheme.ParameterCodec)
	} else {
		req = req.SubResource("exec").VersionedParams(&corev1.PodExecOptions{
			Container: o.Container, Command: o.Command, Stdin: stdin != nil, Stdout: true, Stderr: !o.TTY, TTY: o.TTY,
		}, scheme.ParameterCodec)
	}
	ws, err := remotecommand.NewWebSocketExecutor(rc, "GET", req.URL().String())
	if err != nil {
		return err
	}
	sp, err := remotecommand.NewSPDYExecutor(rc, "POST", req.URL())
	if err != nil {
		return err
	}
	ex, err := remotecommand.NewFallbackExecutor(ws, sp, shouldFallback)
	if err != nil {
		return err
	}
	so := remotecommand.StreamOptions{Stdin: stdin, Stdout: stdout, Tty: o.TTY}
	if !o.TTY {
		so.Stderr = stderr
	}
	if resize != nil {
		so.TerminalSizeQueue = sizeQueue(resize)
	}
	err = ex.StreamWithContext(ctx, so)
	if ce, ok := errors.AsType[exec.CodeExitError](err); ok {
		return &ExitError{Code: ce.Code}
	}
	return err
}

type sizeQueue <-chan Size

func (q sizeQueue) Next() *remotecommand.TerminalSize {
	s, ok := <-q
	if !ok {
		return nil
	}
	return &remotecommand.TerminalSize{Width: s.Width, Height: s.Height}
}

// dialerFor tries SPDY tunneled over WebSocket first, then plain SPDY.
func dialerFor(rc *rest.Config, u *url.URL) (httpstream.Dialer, error) {
	rt, upgrader, err := spdy.RoundTripperFor(rc)
	if err != nil {
		return nil, err
	}
	sp := spdy.NewDialer(upgrader, &http.Client{Transport: rt}, "POST", u)
	ws, err := portforward.NewSPDYOverWebsocketDialer(u, rc)
	if err != nil {
		return nil, err
	}
	return portforward.NewFallbackDialer(ws, sp, shouldFallback), nil
}

// shouldFallback reports whether a WebSocket attempt failed in a way SPDY may
// not: the server refused the upgrade (servers before 1.30 for exec, 1.31 for
// port-forward) or an HTTPS proxy is in the way. client-go raises these
// errors from both k8s.io/streaming and the older apimachinery package, whose
// types differ, so both are checked.
func shouldFallback(err error) bool {
	return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err) ||
		streamhttp.IsUpgradeFailure(err) || streamhttp.IsHTTPSProxyError(err)
}
