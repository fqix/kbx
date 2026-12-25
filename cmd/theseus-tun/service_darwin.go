package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/fqix/theseus/internal/tunctl"
)

const (
	label   = "io.github.fqix.theseus.tun"
	logFile = "/var/log/theseus-tun.log"
)

// installed are the files of the service. Only root can change them, so that
// no other program can have itself run as root in its place.
var (
	binary = "/Library/PrivilegedHelperTools/" + label
	plist  = "/Library/LaunchDaemons/" + label + ".plist"
)

// serve answers Theseus until launchd stops the service.
func serve(uid int) error {
	cleanUp(resolverDir)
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
	var cred *unix.Xucred
	var cerr error
	if err := rc.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	}); err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	if int(cred.Uid) != uid {
		return fmt.Errorf("it is from user %d", cred.Uid)
	}
	return nil
}

func plistFor(uid int) []byte {
	var b bytes.Buffer
	esc := func(s string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
		<string>--uid</string>
		<string>%d</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, esc(label), esc(binary), uid, esc(logFile))
	return b.Bytes()
}

// install copies this program to where only root can change it and has launchd
// run it, now and after each start of the computer.
func install(uid int) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := stopService(); err != nil {
		return err
	}
	for _, f := range []struct {
		path string
		data []byte
		mode os.FileMode
	}{{binary, program, 0o755}, {plist, plistFor(uid), 0o644}} {
		if err := writeFile(f.path, f.data, f.mode); err != nil {
			return err
		}
	}
	for try := 0; ; try++ {
		err := run("/bin/launchctl", "bootstrap", "system", plist)
		if err == nil {
			break
		}
		if try == 20 { // launchd may still be busy with the one that was stopped
			return err
		}
		time.Sleep(250 * time.Millisecond)
	}
	for range 40 {
		if fi, err := os.Stat(tunctl.Socket); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("the service was installed but does not start; see %s", logFile)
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

func loaded() bool {
	return exec.Command("/bin/launchctl", "print", "system/"+label).Run() == nil
}

// stopService has launchd stop the service, which undoes its settings first.
func stopService() error {
	if !loaded() {
		return nil
	}
	if err := run("/bin/launchctl", "bootout", "system/"+label); err != nil && loaded() {
		// launchctl may fail with "operation in progress" and stop it all the same
		if !strings.Contains(err.Error(), strconv.Itoa(int(syscall.EINPROGRESS))) {
			return err
		}
	}
	for range 60 {
		if !loaded() {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("the service does not stop")
}

func uninstall() error {
	err := stopService()
	cleanUp(resolverDir) // in case it was killed
	for _, f := range []string{plist, binary, tunctl.Socket, logFile} {
		if rerr := os.Remove(f); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
	}
	return err
}
