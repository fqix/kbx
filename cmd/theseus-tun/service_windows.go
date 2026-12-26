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
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/fqix/theseus/internal/tunctl"
)

const (
	serviceName = "theseus-tun"
	// library is the driver of the interface, from https://www.wintun.net. It
	// is loaded from the directory of this program.
	library = "wintun.dll"
)

// installed are the files of the service. Only administrators can change them,
// so that no other program can have itself run as the system in its place.
var (
	binary  = filepath.Join(tunctl.Dir, "theseus-tun.exe")
	logFile = filepath.Join(tunctl.Dir, "theseus-tun.log")
)

// serve answers Theseus until Windows stops the service.
func serve(sid user) error {
	isService, err := svc.IsWindowsService()
	if err != nil {
		return err
	}
	if !isService {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		return listen(sid, stop, func() {})
	}
	if f, err := os.Create(logFile); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	h := &handler{sid: sid}
	if err := svc.Run(serviceName, h); err != nil {
		return err
	}
	return h.err
}

// handler answers Windows's service manager.
type handler struct {
	sid user
	err error
}

// Execute implements svc.Handler.
func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	stop, ready, done := make(chan os.Signal, 1), make(chan struct{}), make(chan error, 1)
	go func() { done <- listen(h.sid, stop, func() { close(ready) }) }()
	for {
		select {
		case <-ready:
			ready = nil
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20_000}
				select {
				case stop <- os.Interrupt:
				default: // asked twice
				}
			}
		case h.err = <-done:
			if h.err != nil {
				log.Print(h.err)
				return true, 1 // and Windows starts it again
			}
			return false, 0
		}
	}
}

// listen answers Theseus until stop. It calls ready once it can be reached.
func listen(sid user, stop <-chan os.Signal, ready func()) error {
	cleanUp(registry.LOCAL_MACHINE, rulesKey)
	reloadDNS()
	if err := makeSocketDir(tunctl.SocketDir, sid); err != nil {
		return err
	}
	l, err := net.Listen("unix", tunctl.Socket)
	if err != nil {
		return err
	}
	s := &server{setUp: setUp, check: func(c net.Conn) error { return checkUser(c, sid) }}
	failed := make(chan error, 1)
	go func() { failed <- s.serve(l) }()
	log.Printf("version %d started for user %s", tunctl.Version, sid)
	ready()
	select {
	case <-stop:
		err = nil
	case err = <-failed:
	}
	s.close()
	l.Close()
	return err
}

// makeSocketDir makes the directory for the socket anew. The user may use the
// files that are created in it, but not create any.
func makeSocketDir(dir string, sid user) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf(
		"D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;;FRFX;;;%[1]s)(A;OIIO;FRFW;;;%[1]s)", sid))
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	return nil
}

// ioctlPeerPID is SIO_AF_UNIX_GETPEERPID.
const ioctlPeerPID = 0x58000100

// checkUser refuses connections from other users, whatever the permissions of
// the socket.
func checkUser(c net.Conn, sid user) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("not a local connection")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return err
	}
	var pid, size uint32
	var perr error
	if err := rc.Control(func(fd uintptr) {
		perr = windows.WSAIoctl(windows.Handle(fd), ioctlPeerPID, nil, 0, (*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &size, nil, 0)
	}); err != nil {
		return err
	}
	if perr != nil {
		return fmt.Errorf("find the program that connects: %w", perr)
	}
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("find the user of process %d: %w", pid, err)
	}
	defer windows.CloseHandle(p)
	var token windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("find the user of process %d: %w", pid, err)
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("find the user of process %d: %w", pid, err)
	}
	if !u.User.Sid.Equals(sid) {
		return fmt.Errorf("it is from user %s", u.User.Sid)
	}
	return nil
}

// install copies this program to where only administrators can change it and
// has Windows run it, now and after each start of the computer.
func install(sid user) (err error) {
	if err := os.MkdirAll(tunctl.Dir, 0o755); err != nil {
		return err
	}
	defer func() { logInstall(err) }()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	driver, err := os.ReadFile(filepath.Join(filepath.Dir(self), library))
	if err != nil {
		return fmt.Errorf("the driver of the network interface is missing: %w", err)
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if err := stopService(m); err != nil {
		return err
	}
	if err := errors.Join(writeFile(binary, program), writeFile(filepath.Join(tunctl.Dir, library), driver)); err != nil {
		return err
	}
	args := []string{"serve", "--sid", sid.String()}
	cfg := mgr.Config{StartType: mgr.StartAutomatic, ErrorControl: mgr.ErrorNormal, DisplayName: "Theseus cluster network",
		Description: "Connects this computer to cluster networks for Theseus. It has no access to the clusters themselves."}
	s, err := m.OpenService(serviceName)
	if err == nil {
		cfg.ServiceType = windows.SERVICE_WIN32_OWN_PROCESS
		cfg.BinaryPathName = windows.ComposeCommandLine(append([]string{binary}, args...))
		err = s.UpdateConfig(cfg)
	} else {
		s, err = m.CreateService(serviceName, binary, cfg, args...)
	}
	if err != nil {
		return fmt.Errorf("register the service: %w", err)
	}
	defer s.Close()
	restart := mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: 2 * time.Second}
	if err := errors.Join(s.SetRecoveryActions([]mgr.RecoveryAction{restart, restart, restart}, 60), s.SetRecoveryActionsOnNonCrashFailures(true)); err != nil {
		return fmt.Errorf("register the service: %w", err)
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("start the service: %w", err)
	}
	return waitForState(s, svc.Running)
}

// logInstall keeps the reason of a failure for Theseus, which cannot read what
// a program that runs as an administrator prints.
func logInstall(err error) {
	if err != nil {
		_ = os.WriteFile(tunctl.InstallLog, []byte(err.Error()), 0o644)
		return
	}
	_ = os.Remove(tunctl.InstallLog)
}

// writeFile replaces a file in one step. It gets the permissions of its directory.
func writeFile(path string, data []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return retry(func() error { return os.Rename(tmp, path) })
}

// retry calls f until it succeeds: the files of a service that has stopped
// are still in use for a moment.
func retry(f func() error) error {
	var err error
	for range 40 {
		if err = f(); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

func waitForState(s *mgr.Service, want svc.State) error {
	var st svc.Status
	for range 120 {
		var err error
		if st, err = s.Query(); err != nil {
			return err
		}
		if st.State == want {
			return nil
		}
		if want == svc.Running && st.State == svc.Stopped {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if want == svc.Running {
		return fmt.Errorf("the service was installed but does not start; see %s", logFile)
	}
	return errors.New("the service does not stop")
}

// stopService has Windows stop the service, which undoes its settings first.
func stopService(m *mgr.Mgr) error {
	s, err := m.OpenService(serviceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	if _, err := s.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
		return fmt.Errorf("stop the service: %w", err)
	}
	return waitForState(s, svc.Stopped)
}

// moveAway takes this program out of the installed files when it runs from
// there, as it does for whoever has removed Theseus first: Windows does not
// delete a program that runs, but it moves one, and deletes it at the next
// start. Until then it lies next to the folder: on the same volume, and where
// only administrators can write as well.
func moveAway() {
	self, err := os.Executable()
	if err != nil {
		return
	}
	running, err1 := os.Stat(self)
	installed, err2 := os.Stat(binary)
	if err1 != nil || err2 != nil || !os.SameFile(running, installed) {
		return
	}
	away := fmt.Sprintf("%s-%d.old", tunctl.Dir, os.Getpid())
	if err := os.Rename(self, away); err != nil {
		return // removing the files says what is left
	}
	if p, err := windows.UTF16PtrFromString(away); err == nil {
		_ = windows.MoveFileEx(p, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT)
	}
}

func uninstall() (err error) {
	defer func() {
		if err != nil {
			logInstall(err)
		}
	}()
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	err = stopService(m)
	if s, oerr := m.OpenService(serviceName); oerr == nil {
		err = errors.Join(err, s.Delete())
		s.Close()
	}
	cleanUp(registry.LOCAL_MACHINE, rulesKey) // in case it was killed
	reloadDNS()
	if err == nil { // or this program is still needed to try again
		moveAway()
	}
	return errors.Join(err, retry(func() error {
		if rerr := os.RemoveAll(tunctl.Dir); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			return rerr
		}
		return nil
	}))
}
