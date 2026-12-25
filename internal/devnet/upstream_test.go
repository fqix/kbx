//go:build !windows

package devnet

import (
	"slices"
	"testing"
)

func TestNameServers(t *testing.T) {
	got := nameServers("# nameserver 9.9.9.9\nnameserver 10.0.0.1\nsearch corp.test\nnameserver fe80::1%eth0\n")
	if !slices.Equal(got, []string{"10.0.0.1", "fe80::1%eth0"}) {
		t.Errorf("got %q", got)
	}
}
