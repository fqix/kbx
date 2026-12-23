//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/service"
	"github.com/fqix/theseus/internal/store"
)

const transferNS = "theseus-it-transfer"

// The containers differ in their tools: BusyBox, GNU, a shell without tar, and neither.
const (
	busyboxImage    = "docker.io/library/alpine:3.21"
	gnuImage        = "docker.io/library/debian:trixie-slim"
	distrolessImage = "registry.k8s.io/pause:3.10"
)

// TestTransfers copies files and directories to and from containers over a
// direct and an ssh-tunnel connection.
func TestTransfers(t *testing.T) {
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	sink := &termSink{out: map[string]*strings.Builder{}, end: map[string]service.TermEvent{}}
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Emit: sink.emit})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "THESEUS_IT_HOST_KUBECONFIG"), []string{env(t, "THESEUS_IT_HOST_CONTEXT")}, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := conns.Save(tunnelConnection(t)); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	setupTransferNS(ctx, t)

	src := t.TempDir()
	big := make([]byte, 100_000_000)
	_, _ = rand.Read(big)
	bigFile := filepath.Join(src, "big file.bin")
	put(t, bigFile, big)
	tree := filepath.Join(src, "tree")
	long := strings.Repeat("a-long-directory-name/", 8) + strings.Repeat("f", 150)
	for name, data := range map[string]string{"a.txt": "alpha", "empty": "", "sub/中文 $x.txt": "beta", long: "long"} {
		put(t, filepath.Join(tree, filepath.FromSlash(name)), []byte(data))
	}

	n := 0
	for _, conn := range list {
		run := func(t *testing.T, container, script string) string {
			t.Helper()
			n++
			stream := fmt.Sprintf("run-%d", n)
			if err := b.StartExec(ctx, stream, service.ExecRequest{ConnID: conn.ID, Namespace: transferNS, Pod: "box", Container: container,
				Cols: 200, Rows: 30, Command: []string{"/bin/sh", "-c", script}}); err != nil {
				t.Fatal(err)
			}
			out, end := sink.waitEnd(t, stream)
			if end.Error != "" {
				t.Fatalf("%s: %s", script, end.Error)
			}
			return strings.TrimSpace(strings.ReplaceAll(out, "\r", ""))
		}
		start := func(t *testing.T, r service.TransferRequest) string {
			t.Helper()
			r.ConnID, r.Namespace, r.Pod = conn.ID, transferNS, "box"
			st, err := b.StartTransfer(ctx, r)
			if err != nil || st.ID == "" {
				t.Fatalf("start: %+v, %v", st, err)
			}
			return st.ID
		}
		for _, container := range []string{"busybox", "gnu"} {
			t.Run(conn.Name+"/"+container, func(t *testing.T) {
				home := "/tmp/" + conn.ID
				run(t, container, "mkdir -p "+home)
				if _, err := b.StartTransfer(ctx, service.TransferRequest{ConnID: conn.ID, Namespace: transferNS, Pod: "box", Container: container,
					Local: t.TempDir(), Remote: "/proc/meminfo"}); err == nil || !strings.Contains(err.Error(), "how large") {
					t.Errorf("a file under /proc: %v", err)
				}

				// a large file, paused and resumed both ways
				down := t.TempDir()
				for _, r := range []service.TransferRequest{
					{Container: container, Upload: true, Local: bigFile, Remote: home + "/"},
					{Container: container, Local: down, Remote: home + "/big file.bin"},
				} {
					id := start(t, r)
					waitTransfer(t, b, id, func(v service.TransferView) bool { return v.Bytes > 2_000_000 })
					if err := b.PauseTransfer(id); err != nil {
						t.Fatal(err)
					}
					v := waitTransfer(t, b, id, ended)
					if v.State != service.TransferPaused {
						t.Fatalf("paused too late to test resuming: %+v", v)
					}
					t.Logf("upload %v: paused at %d of %d bytes", r.Upload, v.Bytes, v.Total)
					began := time.Now()
					if err := b.ResumeTransfer(id); err != nil {
						t.Fatal(err)
					}
					if v = waitTransfer(t, b, id, ended); v.State != service.TransferDone || v.Verified != "sha256" || v.Bytes != int64(len(big)) {
						t.Fatalf("%+v", v)
					}
					t.Logf("upload %v: the rest took %s", r.Upload, time.Since(began).Round(time.Millisecond))
				}
				if got, _ := os.ReadFile(filepath.Join(down, "big file.bin")); !bytes.Equal(got, big) {
					t.Error("the large file differs")
				}

				// a directory there and back, then merged into what is there
				id := start(t, service.TransferRequest{Container: container, Upload: true, Local: tree, Remote: home})
				if v := waitTransfer(t, b, id, ended); v.State != service.TransferDone {
					t.Fatalf("%+v", v)
				}
				d, err := b.ListContainerDir(ctx, conn.ID, transferNS, "box", container, home)
				if err != nil || d.Path != home || len(d.Entries) != 2 || d.Entries[0] != (service.ContainerEntry{Name: "tree", Kind: "dir", Size: -1}) ||
					d.Entries[1] != (service.ContainerEntry{Name: "big file.bin", Kind: "file", Size: int64(len(big))}) {
					t.Errorf("listed %+v, %v", d, err)
				}
				if d, err = b.ListContainerDir(ctx, conn.ID, transferNS, "box", container, ""); err != nil || d.Path != "/" {
					t.Errorf("working directory: %+v, %v", d, err)
				}
				run(t, container, "cd "+home+"/tree && echo keep > keep && ln -s /etc/passwd link")
				id = start(t, service.TransferRequest{Container: container, Upload: true, Local: tree, Remote: home, Overwrite: true})
				if v := waitTransfer(t, b, id, ended); v.State != service.TransferDone {
					t.Fatalf("%+v", v)
				}
				id = start(t, service.TransferRequest{Container: container, Local: down, Remote: home + "/tree"})
				if v := waitTransfer(t, b, id, ended); v.State != service.TransferDone || v.Skipped != 1 {
					t.Fatalf("%+v", v)
				}
				want := readTree(t, tree)
				want["keep"] = "keep\n"
				if got := readTree(t, filepath.Join(down, "tree")); fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("got %v, want %v", got, want)
				}

				// canceled halfway: nothing is left, neither files nor processes
				run(t, container, "mkdir -p "+home+"/huge && cp '"+home+"/big file.bin' "+home+"/huge/1 && cp "+home+"/huge/1 "+home+"/huge/2")
				for _, r := range []service.TransferRequest{
					{Container: container, Upload: true, Local: bigFile, Remote: home + "/canceled"},
					{Container: container, Upload: true, Local: src, Remote: home + "/canceled"},
					{Container: container, Local: down, Remote: home + "/huge"},
					{Container: container, Local: down, Remote: home + "/huge/1"},
				} {
					id := start(t, r)
					waitTransfer(t, b, id, func(v service.TransferView) bool { return v.Bytes > 2_000_000 })
					if err := b.CancelTransfer(id); err != nil {
						t.Fatal(err)
					}
					if v := waitTransfer(t, b, id, ended); v.State != service.TransferCanceled || v.Warning != "" {
						t.Fatalf("%+v", v)
					}
				}
				check := `ls -a ` + home + ` | grep -e '^\.theseus-' -e canceled; for p in /proc/[0-9]*; do tr '\0' ' ' < $p/cmdline 2>/dev/null | grep -e '^tar ' -e '^tail ' -e '^cat'; done; true`
				left := ""
				for range 20 { // the commands end when the closed connection reaches them
					if left = run(t, container, check); left == "" {
						break
					}
					time.Sleep(500 * time.Millisecond)
				}
				if left != "" {
					t.Errorf("left in the container: %s", left)
				}
				if l, _ := filepath.Glob(filepath.Join(down, ".theseus-*")); len(l) != 0 {
					t.Errorf("left here: %v", l)
				}
				run(t, container, "rm -rf "+home)
			})
		}
	}

	var direct service.ConnectionView
	for _, c := range list {
		if c.Mode == model.ModeDirect {
			direct = c
		}
	}
	base := service.TransferRequest{ConnID: direct.ID, Namespace: transferNS, Pod: "box", Local: filepath.Join(tree, "a.txt"), Remote: "/tmp/", Upload: true}

	// a shell without tar: files work, directories do not
	r := base
	r.Container = "notar"
	st, err := b.StartTransfer(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if v := waitTransfer(t, b, st.ID, ended); v.State != service.TransferDone {
		t.Errorf("a file without tar: %+v", v)
	}
	r.Local = tree
	if _, err := b.StartTransfer(ctx, r); err == nil || !strings.Contains(err.Error(), "no tar") {
		t.Errorf("a directory without tar: %v", err)
	}

	if d, err := b.ListContainerDir(ctx, direct.ID, transferNS, "box", "notar", "/few"); err != nil || len(d.Entries) != 10 {
		t.Errorf("listed %+v, %v", d, err)
	}
	if _, err := b.ListContainerDir(ctx, direct.ID, transferNS, "box", "distroless", "/"); err == nil || !strings.Contains(err.Error(), "no shell") {
		t.Errorf("listed without a shell: %v", err)
	}

	// neither: the upload asks first, as it cannot check the target, and then fails with a reason
	r = base
	r.Container = "distroless"
	if st, err = b.StartTransfer(ctx, r); err != nil || st.Conflict != "unknown" {
		t.Errorf("distroless: %+v, %v", st, err)
	}
	r.Overwrite = true
	if st, err = b.StartTransfer(ctx, r); err != nil {
		t.Fatal(err)
	}
	if v := waitTransfer(t, b, st.ID, ended); v.State != service.TransferFailed || !strings.Contains(v.Error, "no tar") {
		t.Errorf("distroless: %+v", v)
	}

	// production refuses both ways
	prod := direct.Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ListContainerDir(ctx, direct.ID, transferNS, "box", "busybox", "/"); err == nil || !strings.Contains(err.Error(), "production") {
		t.Errorf("listed on production: %v", err)
	}
	for _, up := range []bool{true, false} {
		r := service.TransferRequest{ConnID: direct.ID, Namespace: transferNS, Pod: "box", Container: "busybox", Upload: up, Local: src, Remote: "/etc"}
		if _, err := b.StartTransfer(ctx, r); err == nil || !strings.Contains(err.Error(), "production") {
			t.Errorf("production, upload %v: %v", up, err)
		}
	}
}

func ended(v service.TransferView) bool { return v.State != service.TransferRunning }

func waitTransfer(t *testing.T, b *service.BrowseService, id string, ok func(service.TransferView) bool) service.TransferView {
	t.Helper()
	var last service.TransferView
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		for _, v := range b.Transfers() {
			if v.ID == id {
				last = v
			}
		}
		if ok(last) {
			return last
		}
		if ended(last) {
			t.Fatalf("ended early: %+v", last)
		}
	}
	t.Fatalf("timed out: %+v", last)
	return last
}

func put(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		data, err := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func setupTransferNS(ctx context.Context, t *testing.T) {
	t.Helper()
	ns := hostClient(t).CoreV1().Namespaces()
	_ = ns.Delete(ctx, transferNS, metav1.DeleteOptions{})
	for range 60 { // wait for a previous run's namespace to go
		if _, err := ns.Get(ctx, transferNS, metav1.GetOptions{}); err != nil {
			break
		}
		time.Sleep(time.Second)
	}
	if _, err := ns.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: transferNS}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ns.Delete(context.Background(), transferNS, metav1.DeleteOptions{}) })
	sleep := []string{"sleep", "3600"}
	pods := hostClient(t).CoreV1().Pods(transferNS)
	if _, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "box"},
		Spec: corev1.PodSpec{TerminationGracePeriodSeconds: new(int64(0)), Containers: []corev1.Container{
			{Name: "busybox", Image: busyboxImage, Command: sleep},
			{Name: "gnu", Image: gnuImage, Command: sleep},
			{Name: "notar", Image: busyboxImage, Env: []corev1.EnvVar{{Name: "PATH", Value: "/few"}},
				Command: []string{"/bin/sh", "-c", "/bin/mkdir /few; for a in sh cat tail head wc mv rm chmod stat sleep; do /bin/ln -s /bin/busybox /few/$a; done; exec sleep 3600"}},
			{Name: "distroless", Image: distrolessImage},
		}},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for range 180 {
		p, err := pods.Get(ctx, "box", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				return
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatal("the test pod is not ready")
}
