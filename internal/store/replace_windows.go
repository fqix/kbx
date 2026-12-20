//go:build windows

package store

import (
	"os"
	"time"
)

// replaceFile replaces a file on Windows. os.Rename overwrites the target with MoveFileEx,
// but fails briefly while theseus-mcp is reading it, so retry a few times.
func replaceFile(src, dst string) error {
	var err error
	for i := 0; i < 10; i++ {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err
}
