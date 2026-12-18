package main

import (
	"os"
	"path/filepath"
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
