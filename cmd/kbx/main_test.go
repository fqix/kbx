package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageManager(t *testing.T) {
	dir := t.TempDir()
	if got := packageManager(dir); got != "" {
		t.Fatalf("no marker: got %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, packagedByFile), []byte("deb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := packageManager(dir); got != "deb" {
		t.Fatalf("marker: got %q, want deb", got)
	}
}

func TestConfirmQuit(t *testing.T) {
	running, asked := 0, []string{}
	answer := false
	should := confirmQuit(func() int { return running }, func(message string, quit func()) {
		asked = append(asked, message)
		if answer {
			quit()
		}
	})
	if !should() || len(asked) != 0 {
		t.Fatal("nothing runs: want to quit without a question")
	}
	running = 1
	if should() || should() || len(asked) != 2 {
		t.Fatalf("want a question each time, and to keep running: %v", asked)
	}
	running, answer = 2, true
	if should() || !strings.Contains(asked[2], "2 file transfers are") {
		t.Fatalf("want a question: %v", asked)
	}
	if !should() || len(asked) != 3 {
		t.Fatal("agreed: want to quit without another question")
	}
}
