package podfile

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func none(int) {}

func openRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func write(t *testing.T, p, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree lists what is below dir: files with their content, directories with a slash, links with their target.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			out[rel+"/"] = ""
		case d.Type()&fs.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			out[rel] = "-> " + l
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func archive(t *testing.T, hs ...*tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range hs {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body = "data of " + h.Name
			h.Size = int64(len(body))
		}
		h.Mode = 0o644
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		io.WriteString(tw, body)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func reg(name string) *tar.Header { return &tar.Header{Name: name, Typeflag: tar.TypeReg} }

func TestRoundTrip(t *testing.T) {
	src := filepath.Join(t.TempDir(), "app")
	long := strings.Repeat("long-name-", 14) + "/" + strings.Repeat("x", 180) + ".txt"
	write(t, filepath.Join(src, "a.txt"), "alpha")
	write(t, filepath.Join(src, "sub", "中文 name.txt"), "beta")
	write(t, filepath.Join(src, "empty.txt"), "")
	write(t, filepath.Join(src, filepath.FromSlash(long)), "long")
	if err := os.Mkdir(filepath.Join(src, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	size, err := Size(src)
	if err != nil || size != int64(len("alphabetalong")) {
		t.Fatalf("size %d, %v", size, err)
	}
	var buf bytes.Buffer
	packed, got := 0, 0
	if _, err := Pack(&buf, src, "copy", "end", func(n int) { packed += n }); err != nil {
		t.Fatal(err)
	}
	root, dir := openRoot(t)
	skipped, err := Extract(&buf, root, func(n int) { got += n })
	if err != nil || skipped != 0 {
		t.Fatalf("skipped %d, %v", skipped, err)
	}
	if int64(packed) != size || int64(got) != size {
		t.Errorf("counted %d packed and %d extracted of %d", packed, got, size)
	}
	files := tree(t, dir)
	for name, want := range map[string]string{"copy/a.txt": "alpha", "copy/sub/中文 name.txt": "beta", "copy/empty.txt": "", "copy/" + long: "long", "copy/empty/": "", "end": ""} {
		if v, ok := files[name]; !ok || v != want {
			t.Errorf("%s = %q, %v", name, v, ok)
		}
	}
}

func TestPackSingleFileAndLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "secret"), "outside")
	write(t, filepath.Join(dir, "app", "f"), "x")
	if err := os.Symlink("../secret", filepath.Join(dir, "app", "link")); err != nil {
		t.Fatal(err)
	}
	names := func(src, name string) (out []string) {
		var buf bytes.Buffer
		if _, err := Pack(&buf, src, name, "", none); err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(&buf)
		for {
			h, err := tr.Next()
			if err != nil {
				return out
			}
			if h.Uid != 0 || h.Uname != "" {
				t.Errorf("%s has an owner: %d %q", h.Name, h.Uid, h.Uname)
			}
			out = append(out, h.Name+h.Linkname)
		}
	}
	// the link is sent as a link, not as the file it points to
	if got := strings.Join(names(filepath.Join(dir, "app"), ""), " "); got != "f link../secret" {
		t.Errorf("directory without a name: %s", got)
	}
	if got := strings.Join(names(filepath.Join(dir, "app", "f"), "g"), " "); got != "g" {
		t.Errorf("single file: %s", got)
	}
}

func TestExtractRefusesEscapes(t *testing.T) {
	for _, name := range []string{"../evil", "a/../../evil", "/evil", "a/.."} {
		root, dir := openRoot(t)
		_, err := Extract(bytes.NewReader(archive(t, reg("ok"), reg(name))), root, none)
		if err == nil {
			t.Errorf("%s was accepted", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "evil")); err == nil {
			t.Fatalf("%s was written outside", name)
		}
	}
}

// A link followed by a file "below" it is the usual way out of a directory.
func TestExtractLinks(t *testing.T) {
	outside := t.TempDir()
	root, dir := openRoot(t)
	skipped, err := Extract(bytes.NewReader(archive(t,
		&tar.Header{Name: "out", Typeflag: tar.TypeSymlink, Linkname: outside},
		reg("out/file"),
		reg("real"),
		&tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "./real"},
		&tar.Header{Name: "dangling", Typeflag: tar.TypeLink, Linkname: "missing"},
		&tar.Header{Name: "dev", Typeflag: tar.TypeChar},
	)), root, none)
	if err != nil || skipped != 3 {
		t.Fatalf("skipped %d, %v", skipped, err)
	}
	if got := tree(t, outside); len(got) != 0 {
		t.Fatalf("written outside: %v", got)
	}
	got := tree(t, dir)
	if len(got) != 4 || got["out/file"] != "data of out/file" || got["hard"] != "data of real" {
		t.Errorf("got %v", got)
	}
	root2, _ := openRoot(t)
	if _, err := Extract(bytes.NewReader(archive(t, &tar.Header{Name: "h", Typeflag: tar.TypeLink, Linkname: "../../etc/passwd"})), root2, none); err == nil {
		t.Error("a hard link to a file outside was accepted")
	}
}

// Even if a link got into the directory, os.Root keeps writes inside.
func TestExtractThroughExistingLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links")
	}
	outside := t.TempDir()
	root, dir := openRoot(t)
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(bytes.NewReader(archive(t, reg("out/file"))), root, none); err == nil {
		t.Error("wrote through a link")
	}
	if got := tree(t, outside); len(got) != 0 {
		t.Fatalf("written outside: %v", got)
	}
}

func TestExtractIncomplete(t *testing.T) {
	full := archive(t, reg("a"), reg("b"))
	// within a file, between two entries, before the end marker, and nothing at all
	for _, n := range []int{520, 1024, 2048, 0} {
		root, _ := openRoot(t)
		if _, err := Extract(bytes.NewReader(full[:n]), root, none); !errors.Is(err, ErrIncomplete) {
			t.Errorf("%d of %d bytes: %v", n, len(full), err)
		}
	}
}

func TestPlace(t *testing.T) {
	root, dir := openRoot(t)
	p := func(s string) string { return filepath.Join(dir, filepath.FromSlash(s)) }
	write(t, p("new/a"), "new a")
	write(t, p("new/sub/b"), "new b")
	write(t, p("old/a"), "old a")
	write(t, p("old/keep"), "keep")
	write(t, p("file"), "file")

	if err := Place(root, "new", "old", false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("replaced without overwrite: %v", err)
	}
	if err := Place(root, "new", "file", true); err == nil {
		t.Fatal("a directory replaced a file")
	}
	if err := Place(root, "file", "old", true); err == nil {
		t.Fatal("a file replaced a directory")
	}
	if err := Place(root, "new", "old", true); err != nil {
		t.Fatal(err)
	}
	got := tree(t, p("old"))
	if got["a"] != "new a" || got["sub/b"] != "new b" || got["keep"] != "keep" {
		t.Errorf("merged: %v", got)
	}
	if err := Place(root, "file", "moved", false); err != nil {
		t.Fatal(err)
	}
	if got := tree(t, dir); got["moved"] != "file" {
		t.Errorf("moved: %v", got)
	}
}
