package tunctl

import (
	"path/filepath"

	"golang.org/x/sys/windows"
)

// Dir has everything of the service. Only administrators can change it.
var Dir = filepath.Join(programFiles(), "theseus-tun")

var (
	// SocketDir has the Socket. Who may use it is decided by the directory's
	// permissions, which files get when they are created.
	SocketDir = filepath.Join(Dir, "run")
	// Socket is where the service listens.
	Socket = filepath.Join(SocketDir, "theseus-tun.sock")
	// InstallLog says why the service could not be installed or removed.
	InstallLog = filepath.Join(Dir, "install.log")
)

func programFiles() string {
	// not from the environment, which any program can change for those it starts
	p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return `C:\Program Files`
	}
	return p
}
