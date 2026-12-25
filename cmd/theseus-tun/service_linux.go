package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"

	"github.com/fqix/theseus/internal/tunctl"
)

const unit = "theseus-tun.service"

// installed are the files of the service. Only root can change them, so that
// no other program can have itself run as root in its place.
const (
	binary   = "/usr/local/sbin/theseus-tun"
	unitFile = "/etc/systemd/system/" + unit
)

// peerUser returns the user of the program at the other end of a socket.
func peerUser(fd int) (user, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return int(cred.Uid), nil
}

// unitFor returns the service for systemd. It leaves the process only what it
// needs: the interface and its settings, and the socket for the user.
func unitFor(uid int) []byte {
	return fmt.Appendf(nil, `[Unit]
Description=Connects this computer to cluster networks for Theseus
Documentation=https://github.com/fqix/theseus
After=systemd-resolved.service

[Service]
ExecStart=%s serve --uid %d
Restart=always
RestartSec=2
CapabilityBoundingSet=CAP_NET_ADMIN CAP_CHOWN
NoNewPrivileges=yes
DevicePolicy=closed
DeviceAllow=/dev/net/tun rw
ProtectSystem=strict
ReadWritePaths=/run
ProtectHome=yes
PrivateTmp=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_NETLINK
RestrictNamespaces=yes
LockPersonality=yes

[Install]
WantedBy=multi-user.target
`, binary, uid)
}

// install copies this program to where only root can change it and has systemd
// run it, now and after each start of the computer.
func install(uid int) error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("this computer does not run systemd, which the service needs")
	}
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
	if err := errors.Join(writeFile(binary, program, 0o755), writeFile(unitFile, unitFor(uid), 0o644)); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "enable", "--now", unit); err != nil {
		return err
	}
	return waitForSocket("journalctl -u " + unit)
}

// stopService has systemd stop the service, which undoes its settings first.
func stopService() error {
	if _, err := os.Stat(unitFile); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return run("systemctl", "disable", "--now", unit)
}

func uninstall() error {
	err := stopService()
	for _, f := range []string{unitFile, binary, tunctl.Socket} {
		if rerr := os.Remove(f); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
	}
	return errors.Join(err, run("systemctl", "daemon-reload"))
}
