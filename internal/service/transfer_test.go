package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// localContainer runs commands on this computer in place of a container.
type localContainer struct {
	path string // PATH of the commands; "" is the real one

	mu       sync.Mutex
	commands [][]string
	// wrap, if set, may replace the streams of the next commands; returning an error fails them
	wrap func(cmd []string, stdin io.Reader, stdout io.Writer) (io.Reader, io.Writer, error)
}

func (c *localContainer) Exec(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, _ <-chan kstream.Size) error {
	c.mu.Lock()
	c.commands = append(c.commands, o.Command)
	wrap := c.wrap
	c.mu.Unlock()
	if wrap != nil {
		var err error
		if stdin, stdout, err = wrap(o.Command, stdin, stdout); err != nil {
			return err
		}
	}
	name := o.Command[0]
	if c.path != "" {
		name = filepath.Join(c.path, name)
	}
	bin, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("OCI runtime exec failed: exec: %q: executable file not found in $PATH", o.Command[0])
	}
	// like a cluster: a closed connection ends stdin and stdout, not the command
	cmd := exec.Command(bin, o.Command[1:]...)
	if c.path != "" {
		cmd.Env = []string{"PATH=" + c.path}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = outW, stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	outW.Close()
	if stdin == nil {
		in.Close()
	} else {
		go func() { _, _ = io.Copy(in, stdin); in.Close() }()
	}
	done := make(chan error, 1)
	go func() {
		_, _ = io.Copy(stdout, outR)
		outR.Close()
		done <- cmd.Wait()
	}()
	select {
	case <-ctx.Done():
		in.Close()
		return ctx.Err()
	case err := <-done:
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			return &kstream.ExitError{Code: ee.ExitCode()}
		}
		return err
	}
}

func (c *localContainer) setWrap(f func([]string, io.Reader, io.Writer) (io.Reader, io.Writer, error)) {
	c.mu.Lock()
	c.wrap = f
	c.mu.Unlock()
}

type transferTest struct {
	*testing.T
	b      *BrowseService
	box    *localContainer
	remote string // a directory "in the container"
	local  string
}

func newTransferTest(t *testing.T) *transferTest {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh and tar")
	}
	core, _ := newCore(t, nil)
	if err := core.update(func(cfg *store.Config) error {
		dev, prod, kubectl := direct("dev", model.AuthToken), direct("prod", model.AuthToken), direct("kubectl", model.AuthToken)
		dev.ID, prod.ID, kubectl.ID = "dev", "prod", "kubectl"
		prod.Production = true
		kubectl.Mode = model.ModeSSHKubectl
		cfg.Connections = []model.Connection{dev, prod, kubectl}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tt := &transferTest{T: t, b: NewBrowseService(core), box: &localContainer{}, remote: t.TempDir(), local: t.TempDir()}
	tt.b.execerFor = func(string) (execer, error) { return tt.box, nil }
	t.Cleanup(func() { _ = tt.b.ServiceShutdown() })
	return tt
}

func (t *transferTest) write(p, data string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (t *transferTest) read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "error: " + err.Error()
	}
	return string(b)
}

func (t *transferTest) start(r TransferRequest) (TransferStart, error) {
	r.ConnID, r.Namespace, r.Pod, r.Container = "dev", "ns", "pod", "c"
	return t.b.StartTransfer(context.Background(), r)
}

func (t *transferTest) mustStart(r TransferRequest) string {
	t.Helper()
	st, err := t.start(r)
	if err != nil || st.ID == "" {
		t.Fatalf("start: %+v, %v", st, err)
	}
	return st.ID
}

func (t *transferTest) view(id string) TransferView {
	for _, v := range t.b.Transfers() {
		if v.ID == id {
			return v
		}
	}
	return TransferView{}
}

// until waits for the transfer to satisfy ok.
func (t *transferTest) until(id string, ok func(TransferView) bool) TransferView {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		v := t.view(id)
		if ok(v) {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %+v", v)
		}
	}
}

func (t *transferTest) ended(id, state string) TransferView {
	t.Helper()
	v := t.until(id, func(v TransferView) bool { return v.State != TransferRunning })
	if v.State != state {
		t.Fatalf("want %s: %+v", state, v)
	}
	return v
}

// noLeftovers checks that no partial copy is left, waiting for a cleanup in the background.
func (t *transferTest) noLeftovers() {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		a, _ := filepath.Glob(filepath.Join(t.remote, ".theseus-*"))
		b, _ := filepath.Glob(filepath.Join(t.local, ".theseus-*"))
		left := append(a, b...)
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("left behind: %v", left)
		}
	}
}

// stall lets the first n bytes of the matching command's data through, then blocks until release.
func (t *transferTest) stall(match string, n int64) (release func()) {
	blocked := make(chan struct{})
	var once sync.Once
	t.box.setWrap(func(cmd []string, in io.Reader, out io.Writer) (io.Reader, io.Writer, error) {
		if !strings.Contains(strings.Join(cmd, " "), match) {
			return in, out, nil
		}
		if strings.Contains(match, "cat >>") || strings.Contains(match, "-xmf") {
			return io.MultiReader(io.LimitReader(in, n), &blockedReader{blocked, in}), out, nil
		}
		return in, &stallingWriter{w: out, left: n, blocked: blocked}, nil
	})
	release = func() { once.Do(func() { close(blocked) }) }
	t.Cleanup(release)
	return release
}

type blockedReader struct {
	blocked <-chan struct{}
	r       io.Reader
}

func (b *blockedReader) Read(p []byte) (int, error) { <-b.blocked; return b.r.Read(p) }

type stallingWriter struct {
	w       io.Writer
	left    int64
	blocked <-chan struct{}
}

func (s *stallingWriter) Write(p []byte) (int, error) {
	head := p[:min(int64(len(p)), s.left)]
	n, err := s.w.Write(head)
	s.left -= int64(n)
	if err != nil || len(head) == len(p) {
		return n, err
	}
	<-s.blocked
	m, err := s.w.Write(p[n:])
	return n + m, err
}

func TestTransferReadOnly(t *testing.T) {
	tt := newTransferTest(t)
	f := tt.write(filepath.Join(tt.local, "f"), "x")
	for _, conn := range []string{"prod", "kubectl"} {
		for _, r := range []TransferRequest{
			{ConnID: conn, Upload: true, Local: f, Remote: tt.remote},
			{ConnID: conn, Local: tt.local, Remote: "/etc/hosts", Overwrite: true},
		} {
			if st, err := tt.b.StartTransfer(context.Background(), r); err == nil || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("%s, upload %v: %+v, %v", conn, r.Upload, st, err)
			}
		}
	}
	if len(tt.box.commands) != 0 {
		t.Errorf("commands ran: %v", tt.box.commands)
	}
}

// A connection marked production while a transfer is paused must not be written to either.
func TestTransferTurnedReadOnly(t *testing.T) {
	tt := newTransferTest(t)
	f := tt.write(filepath.Join(tt.local, "f"), strings.Repeat("x", 100_000))
	tt.stall("cat >>", 1000)
	id := tt.mustStart(TransferRequest{Upload: true, Local: f, Remote: tt.remote})
	tt.until(id, func(v TransferView) bool { return v.Bytes > 0 })
	if err := tt.b.PauseTransfer(id); err != nil {
		t.Fatal(err)
	}
	tt.ended(id, TransferPaused)
	if err := tt.b.core.update(func(cfg *store.Config) error { cfg.Connections[0].Production = true; return nil }); err != nil {
		t.Fatal(err)
	}
	ran := len(tt.box.commands)
	if err := tt.b.ResumeTransfer(id); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Errorf("resumed: %v", err)
	}
	if err := tt.b.CancelTransfer(id); err != nil {
		t.Fatal(err)
	}
	tt.until(id, func(v TransferView) bool { return strings.Contains(v.Warning, "read-only") })
	if len(tt.box.commands) != ran {
		t.Errorf("commands ran: %v", tt.box.commands[ran:])
	}
}

func TestTransferFiles(t *testing.T) {
	tt := newTransferTest(t)
	big := strings.Repeat("0123456789abcdef", 200_000) // 3.2 MB
	up := tt.write(filepath.Join(tt.local, "it's big $x.bin"), big)
	if err := os.Chmod(up, 0o755); err != nil {
		t.Fatal(err)
	}
	// into a directory, under the same name
	v := tt.ended(tt.mustStart(TransferRequest{Upload: true, Local: up, Remote: tt.remote}), TransferDone)
	there := filepath.Join(tt.remote, "it's big $x.bin")
	if tt.read(there) != big || v.Remote != there || v.Bytes != int64(len(big)) || v.Total != v.Bytes || v.Verified == "" {
		t.Errorf("upload: %+v", v)
	}
	if fi, _ := os.Stat(there); fi.Mode().Perm() != 0o755 {
		t.Errorf("mode %v", fi.Mode())
	}
	// to a new name, and an empty file
	empty := tt.write(filepath.Join(tt.local, "empty"), "")
	tt.ended(tt.mustStart(TransferRequest{Upload: true, Local: empty, Remote: tt.remote + "/renamed"}), TransferDone)
	if tt.read(tt.remote+"/renamed") != "" {
		t.Error("the empty file is missing")
	}
	down := t.TempDir()
	for name, want := range map[string]string{"it's big $x.bin": big, "renamed": ""} {
		v := tt.ended(tt.mustStart(TransferRequest{Local: down, Remote: tt.remote + "/" + name}), TransferDone)
		if tt.read(filepath.Join(down, name)) != want || v.Verified == "" {
			t.Errorf("download %s: %+v", name, v)
		}
	}
	tt.noLeftovers()
}

func TestTransferTrees(t *testing.T) {
	tt := newTransferTest(t)
	src := filepath.Join(tt.local, "app")
	tt.write(filepath.Join(src, "a"), "alpha")
	tt.write(filepath.Join(src, "sub", "b"), "beta")
	v := tt.ended(tt.mustStart(TransferRequest{Upload: true, Local: src, Remote: tt.remote}), TransferDone)
	if v.Bytes != 9 || v.Total != 9 || v.Resumable || tt.read(tt.remote+"/app/a") != "alpha" || tt.read(tt.remote+"/app/sub/b") != "beta" {
		t.Errorf("upload: %+v", v)
	}
	// again: merges, once the user agrees
	tt.write(filepath.Join(src, "a"), "alpha2")
	tt.write(filepath.Join(tt.remote, "app", "keep"), "keep")
	r := TransferRequest{Upload: true, Local: src, Remote: tt.remote}
	st, err := tt.start(r)
	if err != nil || st.Conflict != "dir" || st.ID != "" || st.Target != tt.remote+"/app" {
		t.Fatalf("want a conflict: %+v, %v", st, err)
	}
	r.Overwrite = true
	tt.ended(tt.mustStart(r), TransferDone)
	if tt.read(tt.remote+"/app/a") != "alpha2" || tt.read(tt.remote+"/app/keep") != "keep" {
		t.Error("not merged")
	}
	if list, _ := filepath.Glob(tt.remote + "/app/.theseus-*"); len(list) != 0 {
		t.Errorf("left behind: %v", list)
	}

	if err := os.Symlink("/etc/passwd", tt.remote+"/app/link"); err != nil {
		t.Fatal(err)
	}
	down := t.TempDir()
	tt.write(filepath.Join(down, "app", "a"), "mine")
	tt.write(filepath.Join(down, "app", "other"), "other")
	r = TransferRequest{Local: down, Remote: tt.remote + "/app/"}
	if st, err = tt.start(r); err != nil || st.Conflict != "dir" {
		t.Fatalf("want a conflict: %+v, %v", st, err)
	}
	r.Overwrite = true
	v = tt.ended(tt.mustStart(r), TransferDone)
	if v.Skipped != 1 || v.Total != -1 {
		t.Errorf("download: %+v", v)
	}
	if tt.read(down+"/app/a") != "alpha2" || tt.read(down+"/app/sub/b") != "beta" || tt.read(down+"/app/other") != "other" {
		t.Error("not merged")
	}
	if _, err := os.Lstat(down + "/app/link"); err == nil {
		t.Error("the link was created")
	}
	if list, _ := filepath.Glob(down + "/.theseus-*"); len(list) != 0 {
		t.Errorf("left behind: %v", list)
	}
	tt.noLeftovers()
}

func TestTransferConflicts(t *testing.T) {
	tt := newTransferTest(t)
	f := tt.write(filepath.Join(tt.local, "f"), "new")
	tt.write(tt.remote+"/f", "old")
	r := TransferRequest{Upload: true, Local: f, Remote: tt.remote + "/f"}
	if st, err := tt.start(r); err != nil || st.Conflict != "file" {
		t.Fatalf("want a conflict: %+v, %v", st, err)
	}
	if tt.read(tt.remote+"/f") != "old" || len(tt.b.Transfers()) != 0 {
		t.Fatal("a conflict started something")
	}
	r.Overwrite = true
	tt.ended(tt.mustStart(r), TransferDone)
	if tt.read(tt.remote+"/f") != "new" {
		t.Error("not replaced")
	}

	tt.write(tt.remote+"/tree/x", "x")
	tt.write(tt.local+"/tree", "a file")
	for name, r := range map[string]TransferRequest{
		"dir over file":      {Local: tt.local, Remote: tt.remote + "/tree", Overwrite: true},
		"file over dir":      {Upload: true, Local: tt.local + "/tree", Remote: tt.remote, Overwrite: true},
		"missing source":     {Local: tt.local, Remote: tt.remote + "/nope"},
		"missing local":      {Upload: true, Local: tt.local + "/nope", Remote: tt.remote},
		"missing parent":     {Upload: true, Local: f, Remote: tt.remote + "/no/such"},
		"missing directory":  {Upload: true, Local: f, Remote: tt.remote + "/nosuch/"},
		"relative in remote": {Local: tt.local, Remote: "etc/hosts"},
		"relative local":     {Upload: true, Local: "f", Remote: tt.remote},
		"device":             {Local: tt.local, Remote: "/dev/null"},
	} {
		if st, err := tt.start(r); err == nil {
			t.Errorf("%s: %+v", name, st)
		}
	}

	// something that appears at the target after the check is not replaced
	release := tt.stall("cat >>", 1)
	g := tt.write(filepath.Join(tt.local, "g"), "ggg")
	id := tt.mustStart(TransferRequest{Upload: true, Local: g, Remote: tt.remote})
	tt.write(tt.remote+"/g", "theirs")
	release()
	if v := tt.ended(id, TransferFailed); !strings.Contains(v.Error, "already exists") || tt.read(tt.remote+"/g") != "theirs" {
		t.Errorf("got %+v", v)
	}
	tt.b.ClearTransfers() // also drops the partial copy of the failed one
	tt.noLeftovers()
	if len(tt.b.Transfers()) != 0 {
		t.Error("not cleared")
	}
}

func TestTransferResume(t *testing.T) {
	tt := newTransferTest(t)
	data := strings.Repeat("0123456789", 300_000)
	up := tt.write(filepath.Join(tt.local, "up"), data)
	tt.write(filepath.Join(tt.remote, "down"), data)
	for _, c := range []struct {
		name, match string
		req         TransferRequest
		out         string
	}{
		{"upload", "cat >>", TransferRequest{Upload: true, Local: up, Remote: tt.remote}, tt.remote + "/up"},
		{"download", "tail -c", TransferRequest{Local: tt.local, Remote: tt.remote + "/down"}, tt.local + "/down"},
	} {
		t.Run(c.name, func(t *testing.T) {
			tt.stall(c.match, 1_000_000)
			id := tt.mustStart(c.req)
			tt.until(id, func(v TransferView) bool { return v.Bytes >= 900_000 })
			if err := tt.b.PauseTransfer(id); err != nil {
				t.Fatal(err)
			}
			tt.ended(id, TransferPaused)
			if _, err := os.Stat(c.out); err == nil {
				t.Fatal("the target exists before the copy is complete")
			}
			tt.box.setWrap(nil)
			before := len(tt.box.commands)
			if err := tt.b.ResumeTransfer(id); err != nil {
				t.Fatal(err)
			}
			v := tt.ended(id, TransferDone)
			if tt.read(c.out) != data || v.Bytes != int64(len(data)) {
				t.Errorf("%+v", v)
			}
			for _, cmd := range tt.box.commands[before:] {
				if strings.Contains(cmd[2], c.match) && (cmd[len(cmd)-1] == "0" || cmd[len(cmd)-1] == "1") {
					t.Errorf("started over: %v", cmd[3:])
				}
			}
			tt.noLeftovers()
		})
	}
}

// A source that changed while paused is copied from the start.
func TestTransferResumeChanged(t *testing.T) {
	tt := newTransferTest(t)
	old, changed := strings.Repeat("a", 2_000_000), strings.Repeat("b", 2_000_001)
	up := tt.write(filepath.Join(tt.local, "up"), old)
	down := tt.write(filepath.Join(tt.remote, "down"), old)
	for _, c := range []struct {
		match, src, out string
		req             TransferRequest
	}{
		{"cat >>", up, tt.remote + "/up", TransferRequest{Upload: true, Local: up, Remote: tt.remote}},
		{"tail -c", down, tt.local + "/down", TransferRequest{Local: tt.local, Remote: down}},
	} {
		tt.stall(c.match, 1_000_000)
		id := tt.mustStart(c.req)
		tt.until(id, func(v TransferView) bool { return v.Bytes >= 900_000 })
		if err := tt.b.PauseTransfer(id); err != nil {
			t.Fatal(err)
		}
		tt.ended(id, TransferPaused)
		tt.write(c.src, changed)
		tt.box.setWrap(nil)
		if err := tt.b.ResumeTransfer(id); err != nil {
			t.Fatal(err)
		}
		tt.ended(id, TransferDone)
		if tt.read(c.out) != changed {
			t.Errorf("%s: mixed content", c.out)
		}
	}
	tt.noLeftovers()
}

// Input that is cut off must not pass for a complete upload, even if the command succeeds.
func TestTransferCutOff(t *testing.T) {
	tt := newTransferTest(t)
	data := strings.Repeat("x", 100_000)
	f := tt.write(filepath.Join(tt.local, "f"), data)
	dir := filepath.Join(tt.local, "dir")
	tt.write(filepath.Join(dir, "a"), data)
	tt.write(filepath.Join(dir, "b"), data)
	tt.box.setWrap(func(cmd []string, in io.Reader, out io.Writer) (io.Reader, io.Writer, error) {
		if in != nil {
			in = io.LimitReader(in, 1024)
		}
		return in, out, nil
	})
	id := tt.mustStart(TransferRequest{Upload: true, Local: f, Remote: tt.remote})
	if v := tt.ended(id, TransferFailed); !strings.Contains(v.Error, "1024 of 100000") {
		t.Errorf("file: %+v", v)
	}
	if v := tt.ended(tt.mustStart(TransferRequest{Upload: true, Local: dir, Remote: tt.remote}), TransferFailed); v.Error == "" {
		t.Errorf("directory: %+v", v)
	}
	for _, p := range []string{"/f", "/dir"} {
		if _, err := os.Stat(tt.remote + p); err == nil {
			t.Errorf("%s exists", p)
		}
	}
	// the single file goes on from what arrived
	tt.box.setWrap(nil)
	if err := tt.b.ResumeTransfer(id); err != nil {
		t.Fatal(err)
	}
	tt.ended(id, TransferDone)
	if tt.read(tt.remote+"/f") != data {
		t.Error("wrong content")
	}
	tt.noLeftovers()
}

func TestTransferCancel(t *testing.T) {
	tt := newTransferTest(t)
	data := strings.Repeat("y", 3_000_000)
	tt.write(filepath.Join(tt.local, "f"), data)
	tt.write(filepath.Join(tt.local, "dir", "f"), data)
	tt.write(filepath.Join(tt.remote, "g"), data)
	tt.write(filepath.Join(tt.remote, "tree", "g"), data)
	tt.write(filepath.Join(tt.local, "tree", "g"), "mine")
	for _, c := range []struct {
		match string
		req   TransferRequest
		out   string
		want  string // content of out afterwards; "" is none
	}{
		{"cat >>", TransferRequest{Upload: true, Local: tt.local + "/f", Remote: tt.remote}, tt.remote + "/f", ""},
		{"-xmf", TransferRequest{Upload: true, Local: tt.local + "/dir", Remote: tt.remote}, tt.remote + "/dir/f", ""},
		{"tail -c", TransferRequest{Local: tt.local, Remote: tt.remote + "/g"}, tt.local + "/g", ""},
		{"tar cf", TransferRequest{Local: tt.local, Remote: tt.remote + "/tree", Overwrite: true}, tt.local + "/tree/g", "mine"},
	} {
		tt.stall(c.match, 1_000_000)
		id := tt.mustStart(c.req)
		tt.until(id, func(v TransferView) bool { return v.Bytes > 500_000 })
		if err := tt.b.CancelTransfer(id); err != nil {
			t.Fatal(err)
		}
		if v := tt.ended(id, TransferCanceled); v.Warning != "" || v.Error != "" {
			t.Errorf("%s: %+v", c.match, v)
		}
		if c.want == "" {
			if _, err := os.Stat(c.out); err == nil {
				t.Errorf("%s exists", c.out)
			}
		} else if tt.read(c.out) != c.want {
			t.Errorf("%s changed", c.out)
		}
		if err := tt.b.ResumeTransfer(id); err == nil {
			t.Error("a canceled transfer was resumed")
		}
		tt.noLeftovers()
	}
}

func TestTransferDisconnectAndQuit(t *testing.T) {
	tt := newTransferTest(t)
	data := strings.Repeat("z", 2_000_000)
	f := tt.write(filepath.Join(tt.local, "f"), data)
	dir := filepath.Join(tt.local, "dir")
	tt.write(filepath.Join(dir, "f"), data)
	tt.stall("", 1_000_000)
	tt.box.setWrap(func(cmd []string, in io.Reader, out io.Writer) (io.Reader, io.Writer, error) {
		if in != nil {
			in = io.MultiReader(io.LimitReader(in, 1_000_000), &blockedReader{make(chan struct{}), in})
		}
		return in, out, nil
	})
	file := tt.mustStart(TransferRequest{Upload: true, Local: f, Remote: tt.remote})
	tree := tt.mustStart(TransferRequest{Upload: true, Local: dir, Remote: tt.remote})
	for _, id := range []string{file, tree} {
		tt.until(id, func(v TransferView) bool { return v.Bytes > 900_000 })
	}
	if err := tt.b.PauseTransfer(tree); err == nil {
		t.Error("a directory was paused")
	}
	if err := tt.b.Disconnect(context.Background(), "dev"); err != nil {
		t.Fatal(err)
	}
	tt.ended(file, TransferPaused)
	if v := tt.ended(tree, TransferFailed); v.Error != "disconnected" {
		t.Errorf("%+v", v)
	}
	if err := tt.b.ResumeTransfer(file); err != nil {
		t.Fatal(err)
	}
	if RunningTransfers(tt.b) != 1 {
		t.Error("want one running")
	}
	tt.until(file, func(v TransferView) bool { return v.Bytes > 1_000_000 })
	if err := tt.b.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if list, _ := filepath.Glob(tt.remote + "/.theseus-*"); len(list) != 0 {
		t.Errorf("quitting left %v behind", list)
	}
}

func TestTransferWithoutTools(t *testing.T) {
	tt := newTransferTest(t)
	bin := func(names ...string) string {
		dir := t.TempDir()
		for _, n := range names {
			p, err := exec.LookPath(n)
			if err != nil {
				t.Skipf("%s: %v", n, err)
			}
			if err := os.Symlink(p, filepath.Join(dir, n)); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	f := tt.write(filepath.Join(tt.local, "f"), "file")
	dir := filepath.Join(tt.local, "dir")
	tt.write(filepath.Join(dir, "a"), "alpha")
	tt.write(filepath.Join(tt.remote, "tree", "b"), "beta")

	// a shell but no tar: single files work, without a checksum too; directories do not
	tt.box.path = bin("sh", "cat", "tail", "wc", "mv", "rm", "chmod")
	if v := tt.ended(tt.mustStart(TransferRequest{Upload: true, Local: f, Remote: tt.remote}), TransferDone); v.Verified != "size" || tt.read(tt.remote+"/f") != "file" {
		t.Errorf("%+v", v)
	}
	for _, r := range []TransferRequest{{Upload: true, Local: dir, Remote: tt.remote}, {Local: tt.local, Remote: tt.remote + "/tree"}} {
		if st, err := tt.start(r); !errors.Is(err, errNoTar) {
			t.Errorf("without tar: %+v, %v", st, err)
		}
	}

	// tar but no shell
	tt.box.path = bin("tar")
	r := TransferRequest{Upload: true, Local: dir, Remote: tt.remote + "/"}
	if st, err := tt.start(r); err != nil || st.Conflict != "unknown" {
		t.Fatalf("want a question: %+v, %v", st, err)
	}
	r.Overwrite = true
	if v := tt.ended(tt.mustStart(r), TransferDone); v.Resumable || tt.read(tt.remote+"/dir/a") != "alpha" {
		t.Errorf("%+v", v)
	}
	out := t.TempDir()
	for remote, file := range map[string]string{"/tree": "/tree/b", "/f": "/f"} {
		tt.ended(tt.mustStart(TransferRequest{Local: out, Remote: tt.remote + remote}), TransferDone)
		if got, want := tt.read(out+file), tt.read(tt.remote+file); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}

	// neither
	tt.box.path = t.TempDir()
	if v := tt.ended(tt.mustStart(TransferRequest{Local: t.TempDir(), Remote: "/etc/hosts"}), TransferFailed); v.Error != errNoTar.Error() {
		t.Errorf("%+v", v)
	}
	tt.noLeftovers()
}

// Files under /proc report a size of 0; they must not arrive as empty files.
func TestTransferSizeless(t *testing.T) {
	tt := newTransferTest(t)
	dir := t.TempDir()
	for _, n := range []string{"sh", "cat", "tail", "head", "wc", "mv", "rm", "chmod"} {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("%s: %v", n, err)
		}
		if err := os.Symlink(p, filepath.Join(dir, n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte("#!/bin/sh\necho 0 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	tt.box.path = dir
	tt.write(filepath.Join(tt.remote, "meminfo"), "MemTotal: 1")
	tt.write(filepath.Join(tt.remote, "empty"), "")
	if st, err := tt.start(TransferRequest{Local: tt.local, Remote: tt.remote + "/meminfo"}); err == nil || !strings.Contains(err.Error(), "/proc") {
		t.Errorf("%+v, %v", st, err)
	}
	tt.ended(tt.mustStart(TransferRequest{Local: tt.local, Remote: tt.remote + "/empty"}), TransferDone)
}

func TestLimitedBuffer(t *testing.T) {
	var l limitedBuffer
	for range 3 {
		if n, err := l.Write(bytes.Repeat([]byte("x"), 3000)); n != 3000 || err != nil {
			t.Fatal(n, err)
		}
	}
	if l.Len() != 4096 {
		t.Errorf("kept %d bytes", l.Len())
	}
}
