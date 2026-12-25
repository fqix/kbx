//go:build !windows

package tunctl

// Socket is where the service listens. Only root can create files there.
const Socket = "/var/run/theseus-tun.sock"

func busy(error) bool { return false }
