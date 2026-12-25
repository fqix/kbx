//go:build darwin || linux

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/fqix/theseus/internal/tunctl"
)

// serve answers Theseus until the system stops the service.
func serve(uid int) error {
	cleanUpAll()
	if err := os.Remove(tunctl.Socket); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	old := syscall.Umask(0o177) // nobody else gets in before the mode is set
	l, err := net.Listen("unix", tunctl.Socket)
	syscall.Umask(old)
	if err != nil {
		return err
	}
	if err := os.Chown(tunctl.Socket, uid, -1); err != nil {
		return err
	}
	s := &server{setUp: setUp, check: func(c net.Conn) error { return checkUser(c, uid) }}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, os.Interrupt)
	failed := make(chan error, 1)
	go func() { failed <- s.serve(l) }()
	log.Printf("version %d started for user %d", tunctl.Version, uid)
	select {
	case <-stop:
		err = nil
	case err = <-failed:
	}
	s.close()
	l.Close()
	return err
}

// checkUser refuses connections from other users, whatever the socket's mode.
func checkUser(c net.Conn, uid int) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("not a local connection")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var peer user
	var perr error
	if err := rc.Control(func(fd uintptr) { peer, perr = peerUser(int(fd)) }); err != nil {
		return err
	}
	if perr != nil {
		return perr
	}
	if peer != uid {
		return fmt.Errorf("it is from user %d", peer)
	}
	return nil
}

// writeFile replaces a file in one step. It gets a new inode: macOS remembers
// the signature of a program by it.
func writeFile(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Chmod(mode), tmp.Chown(0, 0), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// waitForSocket waits until the service that was just installed listens. logs
// is where it says why it does not.
func waitForSocket(logs string) error {
	for range 40 {
		if fi, err := os.Stat(tunctl.Socket); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("the service was installed but does not start; see %s", logs)
}
