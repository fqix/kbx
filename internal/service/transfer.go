package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// EventTransfers says that the list of file transfers, or one's progress, changed.
const EventTransfers = "theseus:transfers"

// TransfersEvent is emitted with EventTransfers.
type TransfersEvent struct{}

// States of a file transfer.
const (
	TransferRunning  = "running"
	TransferPaused   = "paused" // by the user, or because the connection was closed
	TransferDone     = "done"
	TransferFailed   = "failed"
	TransferCanceled = "canceled"
)

// TransferRequest copies a file or directory between this computer and a container.
type TransferRequest struct {
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Upload    bool   `json:"upload"`
	Local     string `json:"local"`     // what to upload, or the directory to download into
	Remote    string `json:"remote"`    // an absolute path: what to download, or where to upload to
	Overwrite bool   `json:"overwrite"` // the user agreed to the conflict StartTransfer reported
}

// TransferStart is a started transfer, or what stands in its way: with a
// Conflict nothing was started, and the user has to agree first (Overwrite).
type TransferStart struct {
	ID       string `json:"id"`
	Conflict string `json:"conflict"` // file: replaced; dir: merged into; unknown: the container has no shell to check with
	Target   string `json:"target"`   // the full path of the copy
}

// TransferView is a file transfer.
type TransferView struct {
	ID        string `json:"id"`
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Upload    bool   `json:"upload"`
	Local     string `json:"local"`
	Remote    string `json:"remote"`
	State     string `json:"state"`
	Verifying bool   `json:"verifying"` // all data is there and is being compared
	Bytes     int64  `json:"bytes"`
	Total     int64  `json:"total"` // -1 if unknown
	Rate      int64  `json:"rate"`  // bytes per second
	Resumable bool   `json:"resumable"`
	Skipped   int    `json:"skipped"`  // links and special files left out
	Verified  string `json:"verified"` // sha256 or size, for single files
	Warning   string `json:"warning,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Why a running transfer was stopped; anything else that ends its context is a
// closed connection.
var (
	errTransferPaused   = errors.New("paused")
	errTransferCanceled = errors.New("canceled")
)

// transfer is a file transfer and what is needed to run it again.
type transfer struct {
	req    TransferRequest
	local  string // full path of the local file or directory
	remote string // full path of the one in the container
	shell  bool   // the container has a shell
	dir    bool   // a directory; not known for a download without a shell
	merge  bool   // into an existing directory

	// the partial copy of a single file, kept to resume; used by run, which
	// runs once at a time, and by whoever ends a transfer that does not run
	part  string // "" is none; a path in the container, or a name next to local
	size  int64  // of the source, when the partial copy was started
	mtime string

	bytes atomic.Int64

	mu     sync.Mutex // guards the fields below
	view   TransferView
	cancel context.CancelCauseFunc // set while it runs
}

var transferSeq atomic.Int64

func (t *transfer) snapshot() TransferView {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.view
	v.Bytes = t.bytes.Load()
	return v
}

func (t *transfer) update(f func(v *TransferView)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	f(&t.view)
}

func (s *BrowseService) transfersChanged() {
	s.core.opts.Emit(EventTransfers, TransfersEvent{})
}

// StartTransfer checks both ends of a copy and starts it in the background,
// unless something is in the way (TransferStart.Conflict). EventTransfers
// follows its progress.
func (s *BrowseService) StartTransfer(ctx context.Context, r TransferRequest) (TransferStart, error) {
	if err := s.checkWritable(r.ConnID); err != nil {
		return TransferStart{}, err
	}
	if !filepath.IsAbs(r.Local) {
		return TransferStart{}, errors.New("the local path must be absolute")
	}
	if !strings.HasPrefix(r.Remote, "/") {
		return TransferStart{}, errors.New("the path in the container must be absolute")
	}
	lc := s.live(r.ConnID)
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	defer context.AfterFunc(lc.ctx, cancel)()
	ex, err := s.transferExecer(ctx, r.ConnID)
	if err != nil {
		return TransferStart{}, err
	}
	t := &transfer{req: r}
	box := containerFiles{s: s, ex: ex, req: &t.req}
	plan := planDownload
	if r.Upload {
		plan = planUpload
	}
	conflict, err := plan(ctx, box, t)
	if err != nil {
		return TransferStart{}, err
	}
	out := TransferStart{Conflict: conflict, Target: t.local}
	if r.Upload {
		out.Target = t.remote
	}
	if conflict != "" && !r.Overwrite {
		return out, nil
	}
	out.Conflict = ""
	out.ID = fmt.Sprintf("tr-%d", transferSeq.Add(1))
	t.view = TransferView{ID: out.ID, ConnID: r.ConnID, Namespace: r.Namespace, Pod: r.Pod, Container: r.Container, Upload: r.Upload,
		Local: t.local, Remote: t.remote, Total: -1, Resumable: t.shell && !t.dir}
	s.mu.Lock()
	if s.transfers == nil {
		s.transfers = map[string]*transfer{}
	}
	s.transfers[out.ID] = t
	err = s.launchLocked(t, lc)
	if err != nil {
		delete(s.transfers, out.ID)
	}
	s.mu.Unlock()
	if err != nil {
		return TransferStart{}, err
	}
	s.transfersChanged()
	return out, nil
}

// planUpload resolves where an upload goes: like cp, into remote if that is a
// directory, else to remote itself.
func planUpload(ctx context.Context, box containerFiles, t *transfer) (conflict string, err error) {
	fi, err := os.Stat(t.req.Local)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file or directory", t.req.Local)
	}
	name := filepath.Base(filepath.Clean(t.req.Local))
	if name == string(filepath.Separator) || name == "." || filepath.VolumeName(t.req.Local) == filepath.Clean(t.req.Local) {
		return "", errors.New("choose a file or directory, not a whole disk")
	}
	if t.local, err = filepath.EvalSymlinks(t.req.Local); err != nil {
		return "", err
	}
	t.dir = fi.IsDir()
	t.remote = path.Clean(t.req.Remote)
	into := strings.HasSuffix(t.req.Remote, "/")
	st, err := box.stat(ctx, t.remote)
	if errors.Is(err, errNoShell) {
		if into {
			t.remote = path.Join(t.remote, name)
		}
		return "unknown", nil
	}
	if err != nil {
		return "", err
	}
	t.shell = true
	if t.dir && !st.tar {
		return "", errNoTar
	}
	if st.kind == "dir" {
		t.remote = path.Join(t.remote, name)
		if st, err = box.stat(ctx, t.remote); err != nil {
			return "", err
		}
	} else {
		parent := t.remote
		if !into {
			parent = path.Dir(t.remote)
		}
		p, err := box.stat(ctx, parent)
		if err != nil {
			return "", err
		}
		if p.kind != "dir" {
			return "", fmt.Errorf("directory %s does not exist in the container", parent)
		}
	}
	t.merge = st.kind == "dir"
	return conflictWith(t.remote, st.kind, t.dir)
}

// planDownload resolves what a download is and its place in the local directory.
func planDownload(ctx context.Context, box containerFiles, t *transfer) (conflict string, err error) {
	fi, err := os.Stat(t.req.Local)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", t.req.Local)
	}
	t.remote = path.Clean(t.req.Remote)
	name := path.Base(t.remote)
	if name == "/" {
		name = t.req.Pod
	}
	if !filepath.IsLocal(name) || strings.ContainsRune(name, filepath.Separator) {
		return "", fmt.Errorf("%q cannot be a file name on this computer", name)
	}
	t.local = filepath.Join(t.req.Local, name)
	st, err := box.stat(ctx, t.remote)
	switch {
	case errors.Is(err, errNoShell):
	case err != nil:
		return "", err
	case st.kind == "none":
		return "", fmt.Errorf("%s does not exist in the container, or may not be read", t.remote)
	case st.kind == "other":
		return "", fmt.Errorf("%s is not a file or directory", t.remote)
	case st.kind == "file" && st.size < 0:
		return "", fmt.Errorf("%s does not say how large it is, like the files under /proc, so it cannot be copied", t.remote)
	case st.kind == "dir" && !st.tar:
		return "", errNoTar
	default:
		t.shell, t.dir = true, st.kind == "dir"
	}
	have := "none"
	if fi, err := os.Lstat(t.local); err == nil {
		switch {
		case fi.IsDir():
			have = "dir"
		case fi.Mode().IsRegular():
			have = "file"
		default:
			have = "other"
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !t.shell && have != "other" {
		if have == "none" {
			have = ""
		}
		return have, nil // whether the types match shows when the data arrives
	}
	return conflictWith(t.local, have, t.dir)
}

// conflictWith says what a copy would do to what is at its target already.
func conflictWith(target, kind string, dir bool) (conflict string, err error) {
	switch {
	case kind == "none":
		return "", nil
	case kind == "other":
		return "", fmt.Errorf("%s exists and is not a file or directory", target)
	case dir && kind == "file":
		return "", fmt.Errorf("%s is a file, so a directory cannot be copied there", target)
	case !dir && kind == "dir":
		return "", fmt.Errorf("%s is a directory, so a file cannot be copied there", target)
	}
	return kind, nil
}

// launchLocked runs t in the background until it ends or is stopped. s.mu is held.
func (s *BrowseService) launchLocked(t *transfer, lc *liveConn) error {
	if lc.ctx.Err() != nil {
		return errDisconnected
	}
	ctx, cancel := context.WithCancelCause(lc.ctx)
	t.update(func(v *TransferView) {
		v.State, v.Error, v.Warning, v.Verified, v.Skipped = TransferRunning, "", "", "", 0
		t.cancel = cancel
	})
	lc.cleanups.Add(1) // Disconnect and quitting wait until it has tidied up
	go func() {
		defer lc.cleanups.Done()
		defer cancel(nil)
		stop := s.followTransfer(t)
		var ex execer
		err := s.checkWritable(t.req.ConnID)
		if err == nil {
			ex, err = s.transferExecer(ctx, t.req.ConnID)
		}
		if err == nil {
			err = t.run(ctx, containerFiles{s: s, ex: ex, req: &t.req})
		}
		stop()
		cause := context.Cause(ctx)
		state, msg, warning := TransferDone, "", ""
		switch {
		case err == nil:
		case errors.Is(cause, errTransferCanceled):
			state = TransferCanceled
			if ex != nil {
				warning = t.dropPart(containerFiles{s: s, ex: ex, req: &t.req})
			}
			if !t.shell {
				warning = "the container has no shell, so tar may keep running or leave a partial file there"
			}
		case cause != nil && t.shell && !t.dir:
			state = TransferPaused
		case cause != nil:
			state, msg = TransferFailed, errDisconnected.Error()
		default:
			state, msg = TransferFailed, err.Error()
		}
		t.update(func(v *TransferView) {
			v.State, v.Error, v.Verifying, v.Rate = state, msg, false, 0
			if warning != "" {
				v.Warning = warning
			}
			t.cancel = nil
		})
		s.transfersChanged()
	}()
	return nil
}

const transferTick = 500 * time.Millisecond

// followTransfer reports the progress and speed of t until the returned stop.
func (s *BrowseService) followTransfer(t *transfer) (stop func()) {
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(transferTick)
		defer tick.Stop()
		last, at := t.bytes.Load(), time.Now()
		for {
			select {
			case <-quit:
				return
			case now := <-tick.C:
				n := t.bytes.Load()
				rate := int64(float64(max(n-last, 0)) / now.Sub(at).Seconds())
				last, at = n, now
				t.update(func(v *TransferView) {
					if v.Rate > 0 { // smoothed, as data arrives in bursts
						rate = (v.Rate*2 + rate) / 3
					}
					v.Rate = rate
				})
				s.transfersChanged()
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

func (s *BrowseService) transfer(id string) (*transfer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.transfers[id]
	if !ok {
		return nil, errors.New("the transfer is no longer in the list")
	}
	return t, nil
}

// Transfers lists the file transfers of this session, newest first.
func (s *BrowseService) Transfers() []TransferView {
	s.mu.Lock()
	out := make([]TransferView, 0, len(s.transfers))
	for _, t := range s.transfers {
		out = append(out, t.snapshot())
	}
	s.mu.Unlock()
	slices.SortFunc(out, func(a, b TransferView) int {
		if len(a.ID) != len(b.ID) { // tr-10 is newer than tr-9
			return len(b.ID) - len(a.ID)
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out
}

// PauseTransfer stops a running transfer of a single file, keeping what was copied.
func (s *BrowseService) PauseTransfer(id string) error {
	t, err := s.transfer(id)
	if err != nil {
		return err
	}
	if !t.snapshot().Resumable {
		return errors.New("this transfer cannot be paused, only canceled")
	}
	t.stop(errTransferPaused)
	return nil
}

func (t *transfer) stop(cause error) (running bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel == nil {
		return false
	}
	t.cancel(cause)
	return true
}

// ResumeTransfer goes on with a paused or failed transfer: where it stopped if
// it is a single file that did not change, else from the start.
func (s *BrowseService) ResumeTransfer(id string) error {
	t, err := s.transfer(id)
	if err != nil {
		return err
	}
	if err := s.checkWritable(t.req.ConnID); err != nil {
		return err
	}
	s.mu.Lock()
	if st := t.snapshot().State; st != TransferPaused && st != TransferFailed {
		s.mu.Unlock()
		return fmt.Errorf("the transfer is %s", st)
	}
	err = s.launchLocked(t, s.liveLocked(t.req.ConnID))
	s.mu.Unlock()
	if err == nil {
		s.transfersChanged()
	}
	return err
}

// CancelTransfer ends a transfer and deletes its partial copy.
func (s *BrowseService) CancelTransfer(id string) error {
	t, err := s.transfer(id)
	if err != nil {
		return err
	}
	if t.stop(errTransferCanceled) {
		return nil
	}
	if s.endStopped(t) {
		go s.dropStopped(t)
	}
	s.transfersChanged()
	return nil
}

// endStopped marks a paused or failed transfer canceled, so that it cannot be
// resumed; it reports whether t was one.
func (s *BrowseService) endStopped(t *transfer) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := t.snapshot().State; st != TransferPaused && st != TransferFailed {
		return false
	}
	t.update(func(v *TransferView) { v.State, v.Error = TransferCanceled, "" })
	return true
}

// dropStopped deletes the partial copy of a transfer that does not run,
// connecting to its cluster if need be.
func (s *BrowseService) dropStopped(t *transfer) {
	if t.part == "" {
		return
	}
	box := containerFiles{s: s, req: &t.req}
	warning := ""
	if t.req.Upload {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		ex, err := s.transferExecer(ctx, t.req.ConnID)
		if err != nil {
			warning = fmt.Sprintf("the partial file %s is still in the container: %v", t.part, err)
		}
		box.ex = ex
	}
	if warning == "" {
		warning = t.dropPart(box)
	}
	t.update(func(v *TransferView) { v.Warning = warning })
	s.transfersChanged()
}

// ClearTransfers forgets the transfers that ended, with the partial copies of failed ones.
func (s *BrowseService) ClearTransfers() {
	s.mu.Lock()
	var failed []*transfer
	for id, t := range s.transfers {
		switch t.snapshot().State {
		case TransferFailed:
			failed = append(failed, t)
		case TransferDone, TransferCanceled:
		default:
			continue
		}
		delete(s.transfers, id)
	}
	s.mu.Unlock()
	for _, t := range failed {
		if s.endStopped(t) {
			go s.dropStopped(t)
		}
	}
	s.transfersChanged()
}

// RevealTransfer shows a downloaded file in the system's file manager.
func (s *BrowseService) RevealTransfer(id string) error {
	t, err := s.transfer(id)
	if err != nil {
		return err
	}
	if s.core.opts.Reveal == nil {
		return errors.New("opening the file manager is not available")
	}
	return s.core.opts.Reveal(t.local)
}

// PickTransferPath asks for a local file, or with folder a directory. It
// returns "" when the user cancelled.
func (s *BrowseService) PickTransferPath(folder bool) (string, error) {
	if folder {
		if s.core.opts.PickFolder == nil {
			return "", errors.New("choosing a folder is not available")
		}
		return s.core.opts.PickFolder("Choose a folder")
	}
	if s.core.opts.PickFile == nil {
		return "", errors.New("choosing a file is not available")
	}
	return s.core.opts.PickFile("Choose a file", s.core.opts.Home)
}

// RunningTransfers counts the transfers that quitting would stop.
func RunningTransfers(s *BrowseService) int {
	n := 0
	for _, v := range s.Transfers() {
		if v.State == TransferRunning {
			n++
		}
	}
	return n
}

// stopTransfersLocked cancels all transfers when Theseus quits, as they cannot be
// resumed later. Partial copies in containers are deleted only over connections
// still in use: quitting must not connect again. s.mu is held.
func (s *BrowseService) stopTransfersLocked() {
	for _, t := range s.transfers {
		if t.stop(errTransferCanceled) || t.part == "" {
			continue
		}
		if st := t.snapshot().State; st != TransferPaused && st != TransferFailed {
			continue
		}
		lc, used := s.conns[t.req.ConnID]
		if t.req.Upload && !used {
			continue
		}
		if used {
			lc.cleanups.Add(1)
			go func() {
				defer lc.cleanups.Done()
				s.dropStopped(t)
			}()
			continue
		}
		t.dropPart(containerFiles{})
	}
	s.transfers = nil
}

// transferExecer returns what runs the commands of a transfer.
func (s *BrowseService) transferExecer(ctx context.Context, connID string) (execer, error) {
	if s.execerFor != nil {
		return s.execerFor(connID)
	}
	return s.clients(ctx, connID)
}
