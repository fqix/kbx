package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func (t *transferTest) list(conn, dir string) (ContainerDir, error) {
	return t.b.ListContainerDir(context.Background(), conn, "ns", "pod", "c", dir)
}

func TestListContainerDir(t *testing.T) {
	tt := newTransferTest(t)
	for name, data := range map[string]string{"b file": "12345", "-dash": "1", ".hidden": "", "..odd": "", "new\nline": "1", "$x 中文": "123", "zdir/inner": ""} {
		tt.write(filepath.Join(tt.remote, name), data)
	}
	for name, target := range map[string]string{"link-dir": "zdir", "link-file": "b file", "link-broken": "nope"} {
		if err := os.Symlink(target, filepath.Join(tt.remote, name)); err != nil {
			t.Fatal(err)
		}
	}
	d, err := tt.list("dev", tt.remote)
	if err != nil || d.Path != tt.remote || d.More {
		t.Fatalf("%+v, %v", d, err)
	}
	var got []string
	for _, e := range d.Entries {
		got = append(got, e.Kind+" "+e.Name)
		if e.Name == "b file" && e.Size != 5 && e.Size != -1 { // not every stat knows -c
			t.Errorf("size of %q: %d", e.Name, e.Size)
		}
	}
	want := []string{"dir link-dir", "dir zdir", "file $x 中文", "file -dash", "file ..odd", "file .hidden", "file b file", "other link-broken", "file link-file", "file new\nline"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q\nwant %q", got, want)
	}

	if d, err := tt.list("dev", tt.remote+"/zdir/"); err != nil || len(d.Entries) != 1 {
		t.Errorf("%+v, %v", d, err)
	}
	if d, err := tt.list("dev", ""); err != nil || !strings.HasPrefix(d.Path, "/") {
		t.Errorf("working directory: %+v, %v", d, err)
	}
	if d, err := tt.list("dev", "/"); err != nil || d.Path != "/" {
		t.Errorf("root: %+v, %v", d, err)
	}
	empty := t.TempDir()
	if d, err := tt.list("dev", empty); err != nil || len(d.Entries) != 0 {
		t.Errorf("empty: %+v, %v", d, err)
	}
	for name, dir := range map[string]string{"missing": tt.remote + "/nope", "a file": tt.remote + "/b file", "relative": "etc"} {
		if d, err := tt.list("dev", dir); err == nil {
			t.Errorf("%s: %+v", name, d)
		}
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(empty, 0o300); err != nil {
			t.Fatal(err)
		}
		if d, err := tt.list("dev", empty); err == nil || !strings.Contains(err.Error(), "may not be read") {
			t.Errorf("unreadable: %+v, %v", d, err)
		}
		_ = os.Chmod(empty, 0o700)
	}
}

func TestListContainerDirLimits(t *testing.T) {
	tt := newTransferTest(t)
	for i := range maxDirEntries + 1 {
		tt.write(filepath.Join(tt.remote, fmt.Sprintf("f%05d", i)), "")
	}
	if d, err := tt.list("dev", tt.remote); err != nil || !d.More || len(d.Entries) != maxDirEntries {
		t.Errorf("%d entries, more %v, %v", len(d.Entries), d.More, err)
	}

	ran := len(tt.box.commands)
	for _, conn := range []string{"prod", "kubectl"} {
		if _, err := tt.list(conn, "/"); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%s: %v", conn, err)
		}
	}
	if len(tt.box.commands) != ran {
		t.Error("a read-only connection ran a command")
	}

	// a shell and nothing else is enough, only without sizes
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	tt.box.path = t.TempDir()
	if _, err := tt.list("dev", "/"); !errors.Is(err, errNoShell) {
		t.Errorf("without a shell: %v", err)
	}
	if err := os.Symlink(sh, filepath.Join(tt.box.path, "sh")); err != nil {
		t.Fatal(err)
	}
	tt.write(filepath.Join(tt.local, "f"), "x")
	if d, err := tt.list("dev", tt.local); err != nil || len(d.Entries) != 1 || d.Entries[0].Size != -1 {
		t.Errorf("only a shell: %+v, %v", d, err)
	}
}

func TestParseDirCutOff(t *testing.T) {
	full := "/d\x00da\x00fb\x00\x003 b\n"
	if d, err := parseDir(full); err != nil || len(d.Entries) != 2 || d.Entries[1].Size != 3 {
		t.Fatalf("%+v, %v", d, err)
	}
	for _, out := range []string{"", "/d", "/d\x00da\x00f"} {
		if d, err := parseDir(out); err == nil {
			t.Errorf("%q: %+v", out, d)
		}
	}
}
