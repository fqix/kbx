package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// peerUser returns the user of the program at the other end of a socket.
func peerUser(fd int) (user, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Uid), nil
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
	return waitForSocket(logFile)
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
