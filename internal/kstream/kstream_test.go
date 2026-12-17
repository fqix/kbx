package kstream

import (
	"errors"
	"fmt"
	"testing"

	"k8s.io/apimachinery/pkg/util/httpstream"
	streamhttp "k8s.io/streaming/pkg/httpstream"
)

// TestShouldFallback: an upgrade refused by an older server falls back to
// SPDY, whichever package raised it; other errors do not.
func TestShouldFallback(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&streamhttp.UpgradeFailureError{Cause: errors.New("websocket: bad handshake (403 Forbidden)")}, true},
		{fmt.Errorf("exec: %w", &httpstream.UpgradeFailureError{Cause: errors.New("x")}), true},
		{errors.New("connection refused"), false},
		{nil, false},
	} {
		if got := shouldFallback(c.err); got != c.want {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
	}
}
