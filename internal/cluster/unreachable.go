package cluster

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	utilnet "k8s.io/apimachinery/pkg/util/net"

	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/remote"
)

// Unreachable reports whether err means that the cluster could not be reached,
// so that trying again later may work. A failed login never counts: repeated
// ones can lock an account, and ssh would ask the user each time.
func Unreachable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if _, ok := errors.AsType[*conncmd.Error](err); ok {
		return false
	}
	if e, ok := errors.AsType[*remote.SSHError](err); ok {
		return e.Unreachable()
	}
	var st apierrors.APIStatus
	if errors.As(err, &st) {
		switch st.Status().Code {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	// by the kind of the operation, as error numbers differ on Windows; the others
	// are TLS alerts
	if e, ok := errors.AsType[*net.OpError](err); ok && slices.Contains([]string{"dial", "read", "write", "proxyconnect"}, e.Op) {
		return true
	}
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return true
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || utilnet.IsProbableEOF(err) || utilnet.IsHTTP2ConnectionLost(err)
}
