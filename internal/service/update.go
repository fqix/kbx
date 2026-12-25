package service

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"

	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/update"
)

// EventUpdate carries UpdateStatus whenever it changes (a check finished, a
// download progressed).
const EventUpdate = "theseus:update"

// UpdateEvent is emitted with EventUpdate.
type UpdateEvent struct {
	Status UpdateStatus `json:"status"`
}

// Updater is the part of Wails' updater Theseus drives; tests replace it.
type Updater interface {
	Check(ctx context.Context) (*updater.Release, error)
	DownloadAndInstall(ctx context.Context) error
	Restart(ctx context.Context) error
}

// UpdateStatus is what the GUI shows about updates.
type UpdateStatus struct {
	Enabled     bool         `json:"enabled"`
	Disabled    string       `json:"disabled,omitempty"` // why updates are off in this build
	Current     string       `json:"current"`
	AutoCheck   bool         `json:"auto_check"`
	Checking    bool         `json:"checking"`
	LastChecked string       `json:"last_checked,omitempty"` // RFC 3339
	Available   *UpdateInfo  `json:"available,omitempty"`
	Installing  bool         `json:"installing"`
	Stage       string       `json:"stage,omitempty"` // download, files, restart
	Progress    *UpdateBytes `json:"progress,omitempty"`
	Error       string       `json:"error,omitempty"`
	// Failed says the last update did not install (the old version was
	// started again); unlike Error a later check does not clear it.
	Failed string `json:"failed,omitempty"`
}

// UpdateInfo describes a newer release.
type UpdateInfo struct {
	Version     string `json:"version"`
	Name        string `json:"name,omitempty"`
	Notes       string `json:"notes,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
}

// UpdateBytes is how much of the update has been downloaded.
type UpdateBytes struct {
	Written int64 `json:"written"`
	Total   int64 `json:"total"`
}

// UpdateService checks for new versions of Theseus and installs them in place:
// the Wails updater swaps the app (or executable) and restarts it; on Linux
// and Windows Theseus first installs the programs that sit next to the
// executable, theseus-mcp and theseus-tun.
type UpdateService struct {
	core  *Core
	every time.Duration // time between automatic checks

	mu       sync.Mutex
	upd      Updater
	pub      ed25519.PublicKey
	disabled string
	release  *updater.Release
	status   UpdateStatus
	client   *http.Client
	platform string
	arch     string
	pending  string                      // file recording an update in progress across the restart; "" when unknown
	manifest func(version string) string // where the manifest of a release is
	files    sync.Mutex                  // held while CompleteFiles runs
	auto     bool                        // check automatically (cached: progress events read the status often)

	transfers func() int // file transfers that restarting would cancel; nil: none
}

// NewUpdateService creates an UpdateService; AttachUpdater turns it on.
func NewUpdateService(c *Core) *UpdateService {
	cfg, err := c.load()
	return &UpdateService{
		auto:     err == nil && !cfg.App.UpdateCheckOff,
		core:     c,
		every:    24 * time.Hour,
		disabled: "the updater is not set up",
		client:   &http.Client{Timeout: 30 * time.Minute}, // per file; the update itself gets as long (cmd/theseus)
		platform: runtime.GOOS,
		arch:     runtime.GOARCH,
		manifest: update.ReleaseURL,
	}
}

// AttachUpdater gives s the configured updater and the release signing key,
// or the reason updates are off (upd nil). A function, not a method, so it is
// not bound to the frontend.
func AttachUpdater(s *UpdateService, upd Updater, pub ed25519.PublicKey, disabled string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upd, s.pub, s.disabled = upd, pub, disabled
	if upd != nil {
		s.disabled = ""
	}
}

// HoldUpdates makes s refuse to install an update while running reports file
// transfers: Theseus asks before it quits then, and the updater's helper does not
// wait long for the answer. A function, like AttachUpdater.
func HoldUpdates(s *UpdateService, running func() int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transfers = running
}

func (s *UpdateService) checkTransfers() error {
	s.mu.Lock()
	running := s.transfers
	s.mu.Unlock()
	if running != nil && running() > 0 {
		return errors.New("files are still being transferred: wait for them or cancel them, then update")
	}
	return nil
}

// Status returns the update state.
func (s *UpdateService) Status() UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *UpdateService) statusLocked() UpdateStatus {
	st := s.status
	st.Enabled = s.upd != nil
	st.Disabled = s.disabled
	st.Current = s.core.opts.Version
	st.AutoCheck = s.auto
	return st
}

// SetAutoCheck turns the daily check on or off.
func (s *UpdateService) SetAutoCheck(on bool) error {
	err := s.core.update(func(cfg *store.Config) error {
		cfg.App.UpdateCheckOff = !on
		return nil
	})
	if err == nil {
		s.mu.Lock()
		s.auto = on
		s.mu.Unlock()
	}
	s.emit()
	return err
}

func (s *UpdateService) emit() {
	s.core.opts.Emit(EventUpdate, UpdateEvent{Status: s.Status()})
}

// Check asks the release feed whether a newer Theseus exists.
func (s *UpdateService) Check() (UpdateStatus, error) {
	s.mu.Lock()
	upd := s.upd
	if upd == nil {
		st := s.statusLocked()
		s.mu.Unlock()
		return st, errors.New("updates are off: " + s.disabled)
	}
	if s.status.Checking || s.status.Installing {
		st := s.statusLocked()
		s.mu.Unlock()
		return st, nil
	}
	s.status.Checking = true
	s.status.Error = ""
	s.mu.Unlock()
	s.emit()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rel, err := upd.Check(ctx)
	if err != nil && strings.Contains(err.Error(), "has no artifact for") {
		// releases ship no update for this platform (e.g. a self-built
		// arm64 Linux Theseus): nothing to install, not an error to show daily
		rel, err = nil, nil
	}

	s.mu.Lock()
	s.status.Checking = false
	s.status.LastChecked = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		s.status.Error = "check for updates: " + err.Error()
	} else {
		s.release = rel
		s.status.Available = nil
		if rel != nil {
			s.status.Available = &UpdateInfo{Version: rel.Version, Name: rel.Name, Notes: rel.Notes}
			if !rel.PublishedAt.IsZero() {
				s.status.Available.PublishedAt = rel.PublishedAt.UTC().Format(time.RFC3339)
			}
		}
	}
	st := s.statusLocked()
	s.mu.Unlock()
	s.emit()
	if err != nil {
		return st, errors.New(st.Error)
	}
	return st, nil
}

// Install downloads the update found by Check, verifies it, installs the
// files Theseus keeps next to its executable (Linux, Windows) and restarts into
// the new version. Theseus quits on success.
func (s *UpdateService) Install() error {
	s.mu.Lock()
	upd, rel, pub := s.upd, s.release, s.pub
	switch {
	case upd == nil:
		s.mu.Unlock()
		return errors.New("updates are off: " + s.disabled)
	case rel == nil:
		s.mu.Unlock()
		return errors.New("no update to install; check for updates first")
	case s.status.Installing:
		s.mu.Unlock()
		return errors.New("an update is already being installed")
	}
	s.status.Installing = true
	s.status.Error = ""
	s.status.Progress = nil
	s.status.Stage = "download"
	s.mu.Unlock()
	s.emit()

	err := s.install(upd, rel, pub)

	s.mu.Lock()
	if err != nil {
		s.status.Installing = false
		s.status.Stage = ""
		s.status.Error = err.Error()
	}
	s.mu.Unlock()
	s.emit()
	return err
}

func (s *UpdateService) install(upd Updater, rel *updater.Release, pub ed25519.PublicKey) error {
	if err := s.checkTransfers(); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	// The swap renames the app over itself: find out now, while Theseus is still
	// running, whether that can work here (not on a read-only disk image).
	if err := checkWritable(filepath.Dir(installTarget(exe))); err != nil {
		return fmt.Errorf("Theseus cannot update itself where it is (%w); move it to a folder you can write to, such as Applications, or download the new version", err)
	}
	files, err := update.FilesFrom(rel.Metadata, s.platform, s.arch)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err := upd.DownloadAndInstall(ctx); err != nil {
		return fmt.Errorf("download update: %w", err)
	}
	// If a later step fails, the staged update stays in the updater's
	// staging folder until the next DownloadAndInstall replaces it; the
	// updater offers no way to drop it earlier.
	if s.platform != "darwin" && len(files) > 0 {
		s.setStage("files")
		// not while CompleteFiles puts this version's files there, which would
		// then replace the new ones; held until Theseus quits
		s.files.Lock()
		defer s.files.Unlock()
		if err := update.InstallFiles(ctx, s.client, files, s.core.opts.BundleDir, pub); err != nil {
			return fmt.Errorf("update the programs next to Theseus: %w", err)
		}
	}
	if err := s.checkTransfers(); err != nil { // one may have started during the download
		return err
	}
	s.setStage("restart")
	s.writePending(rel.Version)
	if err := upd.Restart(ctx); err != nil {
		s.clearPending()
		return fmt.Errorf("restart into the new version: %w", err)
	}
	return nil
}

// CompleteFiles downloads the programs of this version that belong next to
// Theseus and are not there, and checks them as it does those of an update.
// Theseus up to v0.11.0 only brings theseus-mcp along when it updates itself,
// so the copy it leaves has no theseus-tun.
func (s *UpdateService) CompleteFiles() error {
	s.files.Lock()
	defer s.files.Unlock()
	dir, version := s.core.opts.BundleDir, s.core.opts.Version
	var missing []string
	for _, name := range update.Programs(s.platform) {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, name)
		}
	}
	if dir == "" || len(missing) == 0 {
		return nil
	}
	s.mu.Lock()
	on, pub, disabled := s.upd != nil, s.pub, s.disabled
	s.mu.Unlock()
	if !on {
		return fmt.Errorf("Theseus cannot download %s here (%s); download and install Theseus again", strings.Join(missing, " and "), disabled)
	}
	ctx := context.Background() // the client bounds each download
	m, err := update.FetchManifest(ctx, s.client, s.manifest(version))
	if err != nil {
		return fmt.Errorf("download %s: %w", strings.Join(missing, " and "), err)
	}
	if m.Version != version {
		return fmt.Errorf("download %s: the manifest of Theseus %s is that of %s", strings.Join(missing, " and "), version, m.Version)
	}
	files, err := m.Files(s.platform, s.arch)
	if err != nil {
		return err
	}
	files = slices.DeleteFunc(files, func(f update.File) bool { return !slices.Contains(missing, f.Path) })
	if len(files) != len(missing) {
		return fmt.Errorf("Theseus %s has no %s for this computer; download and install Theseus again", version, strings.Join(missing, " and "))
	}
	// theseus-tun last: the panel offers the download for as long as it is
	// missing, so what it needs (wintun.dll) has to be there before it
	last := func(f update.File) int {
		if strings.HasPrefix(f.Path, "theseus-tun") {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(files, func(a, b update.File) int { return cmp.Compare(last(a), last(b)) })
	if err := update.InstallFiles(ctx, s.client, files, dir, pub); err != nil {
		return fmt.Errorf("download %s: %w", strings.Join(missing, " and "), err)
	}
	s.core.opts.Emit(EventDevNetwork, DevNetworkEvent{}) // theseus-tun is there now
	return nil
}

// pendingUpdate is written before Theseus restarts into an update. The updater
// swaps the app after Theseus has quit and, if the new version fails its checks,
// puts the old one back and starts it: the next start reads this to tell the
// user the update did not happen.
type pendingUpdate struct {
	To  string `json:"to"`
	Log string `json:"log"` // the updater's log of the swap
}

func (s *UpdateService) writePending(version string) {
	if s.pending == "" {
		return
	}
	// the updater names its log after the process it replaces
	b, _ := json.Marshal(pendingUpdate{To: version, Log: filepath.Join(os.TempDir(), fmt.Sprintf("wails-update-%d.log", os.Getpid()))})
	_ = os.WriteFile(s.pending, b, 0o600) // without it only the notice after a failed swap is lost
}

func (s *UpdateService) clearPending() {
	if s.pending != "" {
		_ = os.Remove(s.pending)
	}
}

// CheckPendingUpdate records where the pending-update note lives (in Theseus's
// data directory) and, if the last update did not install, says so in the
// status. A function, not a method, so it is not bound to the frontend.
func CheckPendingUpdate(s *UpdateService, dataDir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pending = filepath.Join(dataDir, "update-pending.json")
	b, err := os.ReadFile(s.pending)
	if err != nil {
		return
	}
	_ = os.Remove(s.pending)
	var p pendingUpdate
	if json.Unmarshal(b, &p) != nil || p.To == "" || p.To == s.core.opts.Version {
		return
	}
	s.status.Failed = fmt.Sprintf("The update to Theseus %s was not installed and Theseus %s was started again. The updater's log is %s.", p.To, s.core.opts.Version, p.Log)
}

// RemoveReplaced deletes what earlier updates left next to the executable. On
// Windows the updater cannot delete the executable that is still running: it
// renames it to theseus.exe.old.<time> and only sweeps those up at the next
// update. A download that Theseus did not live to finish stays as
// .<name>.update-<random> (update.InstallFiles).
func RemoveReplaced(exe string) {
	entries, err := os.ReadDir(filepath.Dir(exe))
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.Type().IsRegular() && (strings.HasPrefix(name, filepath.Base(exe)+".old.") || strings.HasPrefix(name, ".") && strings.Contains(name, ".update-")) {
			_ = os.Remove(filepath.Join(filepath.Dir(exe), name)) // an executable is still mapped right after the update: gone at the next start
		}
	}
}

func (s *UpdateService) setStage(stage string) {
	s.mu.Lock()
	s.status.Stage = stage
	s.mu.Unlock()
	s.emit()
}

// UpdateProgress records download progress the updater reports (a function,
// not a method, so it is not bound to the frontend).
func UpdateProgress(s *UpdateService, p updater.Progress) {
	s.mu.Lock()
	if !s.status.Installing {
		s.mu.Unlock()
		return
	}
	s.status.Progress = &UpdateBytes{Written: p.Written, Total: p.Total}
	s.mu.Unlock()
	s.emit()
}

// installTarget is what the updater replaces: the .app bundle on macOS, the
// executable elsewhere.
func installTarget(exe string) string {
	dir := filepath.Dir(exe)
	if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" && strings.HasSuffix(filepath.Dir(filepath.Dir(dir)), ".app") {
		return filepath.Dir(filepath.Dir(dir))
	}
	return exe
}

func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".theseus-update-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

// RunUpdateChecks checks for updates shortly after start and then once per
// interval while automatic checks are on. It returns when ctx ends.
func RunUpdateChecks(ctx context.Context, s *UpdateService) {
	delay := 15 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = s.every
		if st := s.Status(); st.Enabled && st.AutoCheck {
			_, _ = s.Check() // the error is in the status the GUI shows
		}
	}
}

// RefreshInstalledMCP brings ~/.theseus/bin/theseus-mcp up to this version after an
// update, if theseus-mcp was installed and differs. A failure
// (theseus-mcp running on Windows) is left for the About page to show.
func RefreshInstalledMCP(m *MCPService) error {
	m.install.Lock()
	defer m.install.Unlock()
	st := m.statusLocked()
	if !st.Installed || st.VersionMatches || !st.CanInstall {
		return nil
	}
	_, err := m.installLocked()
	return err
}
