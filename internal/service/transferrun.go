package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/podfile"
)

// The commands of a transfer. Two things shape them, both seen with containerd:
//
//   - A command that redirects its own stdout (cat > file) loses the end of its
//     input, and may still exit with 0: the stream is closed once nothing holds
//     stdout open. So a shell stays in front of it, and no upload counts as done
//     before its size, checksum or last archive entry was checked.
//   - A command that writes to a closed connection is not stopped but blocks for
//     good. So downloads keep stdin open, and end themselves when it closes.
const (
	// $1 path; the size is -1 for a file that has content but says 0, as under /proc
	statScript = `p=$1
if [ -d "$p" ]; then echo dir
elif [ -f "$p" ]; then s=$(stat -L -c '%s %Y' "$p" 2>/dev/null) || s="$(($(wc -c < "$p"))) 0"
  case $s in "0 "*) if [ "$(head -c 1 "$p" 2>/dev/null | wc -c)" -gt 0 ]; then s="-1 0"; fi;; esac; echo "file $s"
elif [ -e "$p" ] || [ -L "$p" ]; then echo other
else echo none; fi
if command -v tar >/dev/null 2>&1; then echo tar; fi
if command -v sha256sum >/dev/null 2>&1; then echo sha256sum; fi
exit 0`

	// $1 partial file, $2 its expected size; stat comes first because BusyBox's
	// wc reads the whole file, which takes seconds per gigabyte
	appendScript = `umask 077
s=0; if [ -e "$1" ]; then s=$(stat -L -c %s "$1" 2>/dev/null) || s=$(($(wc -c < "$1"))); fi
if [ "$s" != "$2" ]; then echo "the partial file $1 changed" >&2; exit 1; fi
cat >> "$1"; exit $?`

	// $1 file, $2 number of bytes
	sumScript = `head -c "$2" "$1" | sha256sum; exit $?`

	// $1 partial file, $2 target, $3 mode, $4 whether the target may be replaced
	placeScript = `if [ -d "$2" ]; then echo "$2 is a directory" >&2; exit 1; fi
if [ "$4" != true ] && [ -e "$2" ]; then echo "$2 already exists" >&2; exit 1; fi
chmod "$3" "$1" 2>/dev/null
mv -f "$1" "$2"; exit $?`

	// $1 new directory next to the target, $2 target
	unpackScript = `mkdir "$1" || exit 1
tar -xmf - -C "$1"; c=$?
if [ $c = 0 ] && [ ! -f "$1/end" ]; then echo "the data ended early" >&2; c=1; fi
if [ $c = 0 ] && [ -e "$2" ]; then echo "$2 already exists" >&2; c=1; fi
if [ $c = 0 ]; then mv "$1/data" "$2"; c=$?; fi
rm -rf "$1"; exit $c`

	// $1 existing directory, $2 name of the last entry
	mergeScript = `tar -xmf - -C "$1"; c=$?
if [ $c = 0 ] && [ ! -f "$1/$2" ]; then echo "the data ended early" >&2; c=1; fi
rm -f "$1/$2"; exit $c`

	// runs a command that writes to stdout until stdin closes
	untilClosed = `exec 3<&0
%s 3<&- & t=$!
{ cat <&3 >/dev/null && kill $t; } >/dev/null 2>&1 & w=$!
exec 3<&-
wait $t; c=$?
kill $w 2>/dev/null
exit $c`
)

var (
	readScript = fmt.Sprintf(untilClosed, `tail -c "+$2" "$1"`) // $1 file, $2 first byte, from 1
	packScript = fmt.Sprintf(untilClosed, `tar cf - -C "$1" .`) // $1 directory
)

var (
	errNoShell = errors.New("the container has no shell")
	errNoTar   = errors.New("the container has no tar, which is needed to copy this")
)

// containerFiles runs the commands of a transfer in its container.
type containerFiles struct {
	s   *BrowseService
	ex  execer
	req *TransferRequest
}

// run executes a command. Errors carry what it wrote to stderr; stdout gets
// nothing more once run has returned.
func (b containerFiles) run(ctx context.Context, stdin io.Reader, stdout io.Writer, cmd ...string) error {
	if err := b.s.checkWritable(b.req.ConnID); err != nil {
		return err
	}
	msg := &limitedBuffer{}
	// after ctx ends, client-go may still be writing when Exec returns
	out, errOut := &gate{w: stdout}, &gate{w: msg}
	err := b.ex.Exec(ctx, kstream.ExecOptions{Namespace: b.req.Namespace, Pod: b.req.Pod, Container: b.req.Container, Command: cmd}, stdin, out, errOut, nil)
	out.close()
	errOut.close()
	if err == nil || ctx.Err() != nil {
		return err
	}
	text := strings.TrimSpace(msg.String())
	ee, exited := errors.AsType[*kstream.ExitError](err)
	// some runtimes report a missing executable as an exit code
	if !exited && notFound(err.Error(), cmd[0]) || exited && ee.Code >= 126 && notFound(text, cmd[0]) {
		if cmd[0] == "sh" {
			return errNoShell
		}
		return errNoTar
	}
	if exited && text != "" {
		return &commandError{code: ee.Code, text: text}
	}
	if exited {
		return fmt.Errorf("%s: %w", cmd[0], err)
	}
	return err
}

// commandError is a command that failed and said why.
type commandError struct {
	code int
	text string
}

func (e *commandError) Error() string { return e.text }

// notFound recognizes the error of a container runtime for a missing executable.
func notFound(text, name string) bool {
	return strings.Contains(text, "executable file") && strings.Contains(text, "not found") ||
		strings.Contains(text, `exec: "`+name+`"`) || strings.Contains(text, "exec: "+name+":")
}

func (b containerFiles) sh(ctx context.Context, stdin io.Reader, stdout io.Writer, script string, args ...string) error {
	return b.run(ctx, stdin, stdout, append([]string{"sh", "-c", script, "sh"}, args...)...)
}

// remoteStat is what is at a path in the container, and which tools there are.
type remoteStat struct {
	kind   string // file, dir, other or none
	size   int64  // of a file; -1 if it does not say
	mtime  string // of a file; "0" if unknown
	tar    bool
	sha256 bool
}

func (b containerFiles) stat(ctx context.Context, p string) (remoteStat, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := b.sh(ctx, nil, &out, statScript, p); err != nil {
		return remoteStat{}, err
	}
	lines := strings.Fields(out.String())
	var st remoteStat
	if len(lines) > 0 {
		st.kind, lines = lines[0], lines[1:]
	}
	var err error
	if st.kind == "file" {
		if len(lines) < 2 {
			return remoteStat{}, fmt.Errorf("cannot read the size of %s", p)
		}
		if st.size, err = strconv.ParseInt(lines[0], 10, 64); err != nil {
			return remoteStat{}, fmt.Errorf("cannot read the size of %s", p)
		}
		st.mtime, lines = lines[1], lines[2:]
	}
	if st.kind == "" {
		return remoteStat{}, fmt.Errorf("cannot check %s in the container", p)
	}
	for _, l := range lines {
		st.tar = st.tar || l == "tar"
		st.sha256 = st.sha256 || l == "sha256sum"
	}
	return st, nil
}

// sum returns the SHA-256 of the first size bytes of a file in the container.
func (b containerFiles) sum(ctx context.Context, p string, size int64) (string, error) {
	var out bytes.Buffer
	if err := b.sh(ctx, nil, &out, sumScript, p, strconv.FormatInt(size, 10)); err != nil {
		return "", err
	}
	f := strings.Fields(out.String())
	if len(f) == 0 || len(f[0]) != 2*sha256.Size {
		return "", errors.New("cannot read the checksum of the file in the container")
	}
	return f[0], nil
}

func (t *transfer) run(ctx context.Context, box containerFiles) error {
	switch {
	case t.req.Upload && t.shell && !t.dir:
		return t.uploadFile(ctx, box)
	case t.req.Upload:
		return t.uploadTree(ctx, box)
	case t.shell && !t.dir:
		return t.downloadFile(ctx, box)
	}
	return t.downloadTree(ctx, box)
}

func partName() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return ".theseus-" + hex.EncodeToString(b)
}

// uploadFile appends the rest of the file to a partial one next to the target,
// checks it and moves it into place.
func (t *transfer) uploadFile(ctx context.Context, box containerFiles) error {
	f, err := os.Open(t.local)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	var offset int64
	mtime := fi.ModTime().String()
	if t.part != "" {
		st, err := box.settledStat(ctx, t.part)
		if err != nil {
			return err
		}
		if st.kind == "file" && st.size <= fi.Size() && fi.Size() == t.size && mtime == t.mtime {
			offset = st.size
		} else if err := t.discard(ctx, box); err != nil {
			return err
		}
	}
	if t.part == "" {
		t.part, t.size, t.mtime = path.Join(path.Dir(t.remote), partName()), fi.Size(), mtime
	}
	t.begin(offset, t.size)
	if offset < t.size || offset == 0 { // an empty file has to be created too
		rest := &progressReader{r: io.NewSectionReader(f, offset, t.size-offset), n: &t.bytes}
		if err := box.sh(ctx, rest, io.Discard, appendScript, t.part, strconv.FormatInt(offset, 10)); err != nil {
			return err
		}
	}
	t.update(func(v *TransferView) { v.Verifying = true })
	st, err := box.stat(ctx, t.part)
	if err != nil {
		return err
	}
	if st.size != t.size {
		return fmt.Errorf("%w: %d of %d bytes arrived", podfile.ErrIncomplete, st.size, t.size)
	}
	if err := t.compare(ctx, box, st.sha256, t.part, t.local); err != nil {
		return err
	}
	if now, err := os.Stat(t.local); err != nil || now.Size() != t.size || now.ModTime().String() != t.mtime {
		return t.changed(ctx, box)
	}
	mode := strconv.FormatUint(uint64(podfile.Mode(fi)), 8)
	if err := box.sh(ctx, nil, io.Discard, placeScript, t.part, t.remote, mode, strconv.FormatBool(t.req.Overwrite)); err != nil {
		return err
	}
	t.part = ""
	return nil
}

// settledStat waits until a partial file stops growing: the command of the
// attempt before may still be writing what was on its way.
func (b containerFiles) settledStat(ctx context.Context, p string) (remoteStat, error) {
	st, err := b.stat(ctx, p)
	for err == nil {
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		last := st.size
		if st, err = b.stat(ctx, p); err == nil && st.size == last {
			break
		}
	}
	return st, err
}

// downloadFile appends the rest of the file to a partial one next to the
// target, checks it and renames it. A file that grows meanwhile, like a log,
// is copied up to the size it had at the start.
func (t *transfer) downloadFile(ctx context.Context, box containerFiles) error {
	st, err := box.stat(ctx, t.remote)
	if err != nil {
		return err
	}
	if st.kind != "file" {
		return fmt.Errorf("%s is no longer a file", t.remote)
	}
	root, err := os.OpenRoot(filepath.Dir(t.local))
	if err != nil {
		return err
	}
	defer root.Close()
	var offset int64
	if t.part != "" {
		fi, err := root.Stat(t.part)
		if err == nil && fi.Size() <= st.size && st.size == t.size && st.mtime == t.mtime {
			offset = fi.Size()
		} else if err := t.discard(ctx, box); err != nil {
			return err
		}
	}
	if t.part == "" {
		t.part, t.size, t.mtime = partName(), st.size, st.mtime
	}
	t.begin(offset, t.size)
	f, err := root.OpenFile(t.part, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		return err
	}
	if offset < t.size {
		stdin, closeStdin := io.Pipe()
		err = box.sh(ctx, stdin, &progressWriter{w: f, n: &t.bytes, left: t.size - offset}, readScript, t.remote, strconv.FormatInt(offset+1, 10))
		closeStdin.Close()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := t.bytes.Load(); got != t.size {
		return fmt.Errorf("%w: %d of %d bytes arrived", podfile.ErrIncomplete, got, t.size)
	}
	t.update(func(v *TransferView) { v.Verifying = true })
	if err := t.compare(ctx, box, st.sha256, t.remote, filepath.Join(filepath.Dir(t.local), t.part)); err != nil {
		return err
	}
	if err := podfile.Place(root, t.part, filepath.Base(t.local), t.req.Overwrite); err != nil {
		return err
	}
	t.part = ""
	return nil
}

func (t *transfer) begin(offset, total int64) {
	t.bytes.Store(offset)
	t.update(func(v *TransferView) { v.Total = total })
}

// compare checks the copy of a single file, whose size is right, by checksum if
// the container can compute one.
func (t *transfer) compare(ctx context.Context, box containerFiles, sha256sum bool, remote, local string) error {
	verified := "size"
	if sha256sum {
		type result struct {
			sum string
			err error
		}
		mine := make(chan result, 1)
		go func() {
			sum, err := localSum(ctx, local, t.size)
			mine <- result{sum, err}
		}()
		theirs, err := box.sum(ctx, remote, t.size)
		m := <-mine
		if err != nil {
			return err
		}
		if m.err != nil {
			return m.err
		}
		if m.sum != theirs {
			return t.changed(ctx, box)
		}
		verified = "sha256"
	}
	t.update(func(v *TransferView) { v.Verified = verified })
	return nil
}

// changed gives up a copy that does not match its source.
func (t *transfer) changed(ctx context.Context, box containerFiles) error {
	if err := t.discard(ctx, box); err != nil {
		return err
	}
	t.update(func(v *TransferView) { v.Verified = "" })
	return errors.New("the copy does not match: the file changed while it was being copied; try again")
}

func localSum(ctx context.Context, p string, size int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 1<<20)
	for r := io.LimitReader(f, size); ; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := r.Read(buf)
		h.Write(buf[:n])
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// discard deletes the partial copy.
func (t *transfer) discard(ctx context.Context, box containerFiles) error {
	if t.part == "" {
		return nil
	}
	if t.req.Upload {
		if err := box.sh(ctx, nil, io.Discard, `rm -f "$1"; exit $?`, t.part); err != nil {
			return fmt.Errorf("delete the partial file %s: %w", t.part, err)
		}
	} else if err := os.Remove(filepath.Join(filepath.Dir(t.local), t.part)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	t.part = ""
	return nil
}

// dropPart deletes the partial copy of a transfer that ended, and returns a
// warning if that fails. It works after the transfer's own context ended.
func (t *transfer) dropPart(box containerFiles) (warning string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := t.discard(ctx, box); err != nil {
		return err.Error()
	}
	return ""
}

// uploadTree sends a directory as a tar stream. With a shell it is unpacked
// next to the target and renamed, or merged into an existing directory.
// Without one, tar writes files and directories straight to the target.
func (t *transfer) uploadTree(ctx context.Context, box containerFiles) error {
	total, err := podfile.Size(t.local)
	if err != nil {
		return err
	}
	t.begin(0, total)
	parent := path.Dir(t.remote)
	name, end := path.Base(t.remote), ""
	cmd := []string{"tar", "-xmf", "-", "-C", parent}
	switch {
	case t.shell && t.merge:
		name, end = "", partName()
		cmd = []string{"sh", "-c", mergeScript, "sh", t.remote, end}
	case t.shell:
		name, end = "data", "end"
		cmd = []string{"sh", "-c", unpackScript, "sh", path.Join(parent, partName()), t.remote}
	}
	pr, pw := io.Pipe()
	type result struct {
		skipped int
		err     error
	}
	packed := make(chan result, 1)
	go func() {
		skipped, err := podfile.Pack(pw, t.local, name, end, func(n int) { t.bytes.Add(int64(n)) })
		pw.CloseWithError(err)
		packed <- result{skipped, err}
	}()
	err = box.run(ctx, pr, io.Discard, cmd...)
	pr.Close()
	p := <-packed
	// a local file that cannot be read cuts the stream, so it comes before what tar says about that
	if p.err != nil && !errors.Is(p.err, io.ErrClosedPipe) {
		return p.err
	}
	// tar may stop reading before the padding at the end; with a shell, the last entry was seen to arrive
	if err == nil && !t.shell {
		err = p.err
	}
	t.update(func(v *TransferView) { v.Skipped = p.skipped })
	return err
}

// downloadTree unpacks a directory (or, without a shell, whatever is there)
// next to the target, then moves it into place, so that a failed or canceled
// download changes nothing.
func (t *transfer) downloadTree(ctx context.Context, box containerFiles) error {
	root, err := os.OpenRoot(filepath.Dir(t.local))
	if err != nil {
		return err
	}
	defer root.Close()
	stage := partName()
	if err := root.Mkdir(stage, 0o755); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	dir, err := root.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer dir.Close()

	t.begin(0, -1)
	src := stage
	cmd := []string{"sh", "-c", packScript, "sh", t.remote}
	if !t.shell {
		base := path.Base(t.remote)
		if base == "/" {
			base = "."
		}
		src = filepath.Join(stage, filepath.FromSlash(base))
		cmd = []string{"tar", "cf", "-", "-C", path.Dir(t.remote), "--", base}
	}
	rctx, stop := context.WithCancel(ctx)
	defer stop()
	pr, pw := io.Pipe()
	type result struct {
		skipped int
		err     error
	}
	extracted := make(chan result, 1)
	go func() {
		skipped, err := podfile.Extract(pr, dir, func(n int) { t.bytes.Add(int64(n)) })
		pr.CloseWithError(err)
		if err != nil {
			stop() // or the container would send the rest for nothing
		}
		extracted <- result{skipped, err}
	}()
	stdin, closeStdin := io.Pipe()
	err = box.run(rctx, stdin, pw, cmd...)
	closeStdin.Close()
	pw.Close()
	x := <-extracted
	if ctx.Err() != nil {
		return ctx.Err()
	}
	warning := ""
	if ce, ok := errors.AsType[*commandError](err); ok && x.err == nil && onlyChanged(ce) {
		warning, err = ce.text, nil
	}
	if err != nil && !errors.Is(err, context.Canceled) { // stopped above, for what is wrong with the data
		return err
	}
	if x.err != nil {
		return x.err
	}
	t.update(func(v *TransferView) { v.Skipped, v.Warning = x.skipped, warning })
	dir.Close() // Windows does not move a directory that is open
	return podfile.Place(root, src, filepath.Base(t.local), t.req.Overwrite)
}

// onlyChanged reports whether GNU tar failed only because files it read were
// being written to, as logs are: its exit code is 1 then, and the archive is whole.
func onlyChanged(e *commandError) bool {
	if e.code != 1 {
		return false
	}
	for line := range strings.Lines(e.text) {
		if !strings.Contains(line, "file changed as we read it") {
			return false
		}
	}
	return true
}

// progressReader counts what is read for an upload.
type progressReader struct {
	r io.Reader
	n interface{ Add(int64) int64 }
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n.Add(int64(n))
	return n, err
}

// progressWriter writes and counts up to left bytes, and drops the rest.
type progressWriter struct {
	w    io.Writer
	n    interface{ Add(int64) int64 }
	left int64
}

func (p *progressWriter) Write(b []byte) (int, error) {
	use := b[:min(int64(len(b)), p.left)]
	n, err := p.w.Write(use)
	p.left -= int64(n)
	p.n.Add(int64(n))
	if err != nil {
		return n, err
	}
	return len(b), nil
}

// gate is a writer that can be closed against late writes.
type gate struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (g *gate) Write(b []byte) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return 0, io.ErrClosedPipe
	}
	return g.w.Write(b)
}

func (g *gate) close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}

// limitedBuffer keeps the first 4 KiB written to it.
type limitedBuffer struct{ bytes.Buffer }

func (l *limitedBuffer) Write(b []byte) (int, error) {
	l.Buffer.Write(b[:min(len(b), max(0, 4096-l.Len()))])
	return len(b), nil
}
