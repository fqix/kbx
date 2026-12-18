// Package podfile turns local files into tar streams for a container and tar
// streams from a container into local files. A container is not trusted: what
// it sends is written only below the directory given, through os.Root.
package podfile

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Size adds up the regular files of a file or directory tree, which is what
// Pack reports as copied. Links below src are not followed.
func Size(src string) (int64, error) {
	var total int64
	err := filepath.WalkDir(src, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		fi, err := d.Info()
		if err == nil {
			total += fi.Size()
		}
		return err
	})
	return total, err
}

// Pack writes the file or directory tree src as a tar stream whose entries are
// named name, or lie below it; with an empty name the entries of a directory
// are at the top. Symbolic links are sent as links; sockets, devices and pipes
// are skipped and counted. A non-empty end adds a last, empty file of that
// name, by which the receiver knows that nothing was cut off. copied is called
// with the number of bytes read from files.
func Pack(w io.Writer, src, name, end string, copied func(int)) (skipped int, err error) {
	tw := tar.NewWriter(w)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		entry := path.Join(name, filepath.ToSlash(rel))
		fi, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			// other directories are created with their files, which leaves the modes of existing ones alone
			if rel != "." {
				if list, err := os.ReadDir(p); err != nil || len(list) > 0 {
					return err
				}
			} else if name == "" {
				return nil
			}
			return tw.WriteHeader(header(entry+"/", tar.TypeDir, fi))
		case fi.Mode()&fs.ModeSymlink != 0:
			h := header(entry, tar.TypeSymlink, fi)
			if h.Linkname, err = os.Readlink(p); err != nil {
				return err
			}
			h.Linkname = filepath.ToSlash(h.Linkname)
			return tw.WriteHeader(h)
		case !fi.Mode().IsRegular():
			skipped++
			return nil
		}
		return packFile(tw, p, entry, copied)
	})
	if err == nil && end != "" {
		err = tw.WriteHeader(&tar.Header{Name: end, Typeflag: tar.TypeReg, Mode: 0o600, ModTime: time.Unix(0, 0), Format: tar.FormatGNU})
	}
	if err == nil {
		err = tw.Close()
	}
	return skipped, err
}

func packFile(tw *tar.Writer, p, entry string, copied func(int)) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	h := header(entry, tar.TypeReg, fi)
	h.Size = fi.Size()
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	// a file that grows meanwhile is cut at the size in its header
	if _, err := io.CopyN(tw, &countingReader{f, copied}, h.Size); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s became shorter while it was being read", p)
		}
		return err
	}
	return nil
}

// header has no owner, so that files belong to the user who unpacks them. The
// GNU format is the one whose long names BusyBox reads too.
func header(name string, typ byte, fi fs.FileInfo) *tar.Header {
	return &tar.Header{Name: name, Typeflag: typ, Mode: int64(Mode(fi)), ModTime: fi.ModTime().Truncate(time.Second), Format: tar.FormatGNU}
}

// Mode returns the permissions a local file gets in a container. Windows has
// none to copy.
func Mode(fi fs.FileInfo) fs.FileMode {
	if runtime.GOOS == "windows" {
		if fi.IsDir() {
			return 0o755
		}
		return 0o644
	}
	return fi.Mode().Perm()
}

// ErrIncomplete means that a tar stream ended before its end marker.
var ErrIncomplete = errors.New("the data ended early")

// Extract unpacks a tar stream into root, which should be a new directory.
// Entries that point outside of it fail the extraction. Links and special
// files are skipped and counted; a hard link becomes a copy of its file.
// copied is called with the number of bytes written to files.
func Extract(r io.Reader, root *os.Root, copied func(int)) (skipped int, err error) {
	end := &zeroTail{r: r}
	tr := tar.NewReader(end)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return skipped, ErrIncomplete
		}
		if err != nil {
			return skipped, fmt.Errorf("read the archive: %w", err)
		}
		name, ok, err := entryName(h.Name)
		if err != nil {
			return skipped, err
		}
		if !ok {
			skipped++
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeReg:
			err = writeFile(root, name, &countingReader{tr, copied})
		case tar.TypeLink:
			err = copyLinked(root, name, h.Linkname, copied)
			if errors.Is(err, errSkip) {
				skipped++
				err = nil
			}
		case tar.TypeXGlobalHeader:
		default:
			skipped++
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return skipped, ErrIncomplete
		}
		if err != nil {
			return skipped, err
		}
	}
	// archive/tar takes a stream cut between two entries for a complete one
	if _, err := io.Copy(io.Discard, end); err != nil {
		return skipped, err
	}
	if end.zeros < 1024 {
		return skipped, ErrIncomplete
	}
	return skipped, nil
}

// entryName returns the local path of an archive entry; ok is false for names
// this system cannot store.
func entryName(name string) (local string, ok bool, err error) {
	if path.IsAbs(name) {
		return "", false, fmt.Errorf("unsafe path in the archive: %q", name)
	}
	for seg := range strings.SplitSeq(name, "/") {
		if seg == ".." {
			return "", false, fmt.Errorf("unsafe path in the archive: %q", name)
		}
	}
	local = filepath.FromSlash(path.Clean(name))
	if runtime.GOOS == "windows" && strings.ContainsAny(name, `\:`) {
		return "", false, nil
	}
	return local, filepath.IsLocal(local), nil
}

func writeFile(root *os.Root, name string, r io.Reader) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := root.Create(name)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

var errSkip = errors.New("skip")

// copyLinked stores a hard link as a copy of the file it names, which comes
// earlier in the archive unless it was skipped.
func copyLinked(root *os.Root, name, target string, copied func(int)) error {
	src, ok, err := entryName(target)
	if err != nil {
		return err
	}
	if !ok {
		return errSkip
	}
	fi, err := root.Lstat(src)
	if err != nil || !fi.Mode().IsRegular() || src == name {
		return errSkip
	}
	f, err := root.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return writeFile(root, name, &countingReader{f, copied})
}

// Place moves the file or directory src to dst, both below root. Without
// overwrite it fails if dst exists. With it, a file is replaced, and a
// directory is merged into an existing one file by file.
func Place(root *os.Root, src, dst string, overwrite bool) error {
	from, err := root.Lstat(src)
	if err != nil {
		return err
	}
	to, err := root.Lstat(dst)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return root.Rename(src, dst)
	case err != nil:
		return err
	case !overwrite:
		return fmt.Errorf("%s already exists", dst)
	case from.IsDir() != to.IsDir() || !to.IsDir() && !to.Mode().IsRegular():
		return fmt.Errorf("%s already exists and is of another type", dst)
	case !from.IsDir():
		return root.Rename(src, dst)
	}
	return fs.WalkDir(root.FS(), filepath.ToSlash(src), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		p = filepath.FromSlash(p)
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return root.MkdirAll(target, 0o755)
		}
		return root.Rename(p, target)
	})
}

type countingReader struct {
	r      io.Reader
	copied func(int)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.copied(n)
	return n, err
}

// zeroTail counts the zero bytes at the end of what was read: a complete tar
// stream ends with at least two blocks of them.
type zeroTail struct {
	r     io.Reader
	zeros int64
}

func (z *zeroTail) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	i := n - 1
	for i >= 0 && p[i] == 0 {
		i--
	}
	if i >= 0 {
		z.zeros = 0
	}
	z.zeros += int64(n - 1 - i)
	return n, err
}
