package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// maxFileSize bounds one downloaded file; agent packages and kbx-mcp are tens
// of megabytes.
const maxFileSize = 512 << 20

// InstallFiles downloads files into dir (the executable's directory), checks
// each against its digest and signature, and only then moves it into place,
// so a failed or forged download never replaces a working file. Files that
// are already present with the right content are skipped.
func InstallFiles(ctx context.Context, client *http.Client, files []File, dir string, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("no update signing key")
	}
	for _, f := range files {
		if err := installFile(ctx, client, f, dir, pub); err != nil {
			return fmt.Errorf("install %s: %w", f.Path, err)
		}
	}
	return nil
}

func installFile(ctx context.Context, client *http.Client, f File, dir string, pub ed25519.PublicKey) error {
	want, err := base64.StdEncoding.DecodeString(f.Digest)
	if err != nil || len(want) != sha256.Size {
		return errors.New("bad digest in the update manifest")
	}
	sig, err := base64.StdEncoding.DecodeString(f.Signature)
	if err != nil {
		return errors.New("bad signature in the update manifest")
	}
	// The signature is checked before downloading: a manifest whose files are
	// not signed by our key is not worth fetching.
	if !ed25519.Verify(pub, want, sig) {
		return errors.New("signature does not verify")
	}
	dst := filepath.Join(dir, filepath.FromSlash(f.Path))
	if sum, err := fileSHA256(dst); err == nil && subtle.ConstantTimeCompare(sum, want) == 1 {
		return nil
	}
	if !strings.HasPrefix(f.URL, "https://") && !strings.HasPrefix(f.URL, "http://") {
		return fmt.Errorf("unsupported URL %q", f.URL)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone after a successful rename
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(resp.Body, maxFileSize+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if n > maxFileSize {
		return errors.New("download is larger than expected")
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), want) != 1 {
		return errors.New("downloaded file does not match the signed digest")
	}
	mode := os.FileMode(0o644)
	if !strings.HasSuffix(f.Path, ".gz") {
		mode = 0o755
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

func fileSHA256(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}
