package service

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// States of a LocalPort.
const (
	LocalListening = "listening"
	LocalFree      = "free"    // no program listens
	LocalUnknown   = "unknown" // it cannot be found out
)

// LocalPort says whether a program listens on a port of this computer.
type LocalPort struct {
	Port    int    `json:"port"`
	UDP     bool   `json:"udp,omitempty"`
	State   string `json:"state"`
	Process string `json:"process,omitempty"` // its name, where the system tells
}

// LocalPorts finds out for the local ports of an intercept whether programs listen on them.
func (s *DevService) LocalPorts(ctx context.Context, ports []InterceptPort) []LocalPort {
	out := make([]LocalPort, len(ports))
	var wg sync.WaitGroup
	for i, p := range ports {
		wg.Go(func() { out[i] = localPort(ctx, p.Local, p.UDP) })
	}
	wg.Wait()
	return out
}

func localPort(ctx context.Context, port int, udp bool) LocalPort {
	p := LocalPort{Port: port, UDP: udp, State: LocalFree}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if udp {
		p.State = udpState(port)
	} else if c, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort("localhost", strconv.Itoa(port))); err == nil {
		_ = c.Close()
		p.State = LocalListening
	}
	if p.State == LocalListening {
		p.Process = processOn(ctx, port, udp)
	}
	return p
}

// udpState tries to take the port: with UDP, connecting to it tells nothing.
func udpState(port int) string {
	if runtime.GOOS == "windows" {
		return LocalUnknown // which lets two programs have it, one of them for a single address
	}
	pc, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	switch {
	case err == nil:
		_ = pc.Close()
		return LocalFree
	case errors.Is(err, syscall.EADDRINUSE):
		return LocalListening
	}
	return LocalUnknown
}

// processOn returns the name of the program on a port if lsof is there and
// may tell, which it does for the user's own programs.
func processOn(ctx context.Context, port int, udp bool) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	args := []string{"-nP", "-a", "-Fc", "-iTCP:" + strconv.Itoa(port), "-sTCP:LISTEN"}
	if udp {
		args = []string{"-nP", "-a", "-Fc", "-iUDP:" + strconv.Itoa(port)}
	}
	out, _ := exec.CommandContext(ctx, "lsof", args...).Output() // which also fails when it lists something
	for l := range strings.Lines(string(out)) {
		if name, ok := strings.CutPrefix(strings.TrimSpace(l), "c"); ok {
			return name
		}
	}
	return ""
}
