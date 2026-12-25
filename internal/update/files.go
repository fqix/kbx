package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// maxFileSize bounds one downloaded file; theseus-mcp is tens of megabytes.
const maxFileSize = 512 << 20

// maxManifestSize bounds a manifest, which is a few kilobytes.
const maxManifestSize = 1 << 20

// FetchManifest reads the manifest at a URL. Nothing vouches for the manifest
// itself: what it lists is only installed after its signature has been checked.
func FetchManifest(ctx context.Context, client *http.Client, url string) (*Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update manifest: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestSize+1))
	if err != nil {
		return nil, fmt.Errorf("update manifest: %w", err)
	}
	if len(b) > maxManifestSize {
		return nil, errors.New("update manifest is larger than expected")
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("update manifest: %w", err)
	}
	return &m, nil
}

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
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".update-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone after a successful rename
	err = Download(ctx, client, f.URL, want, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dst)
}

// Download writes the file at a URL to w and checks it against the SHA-256 it
// must have. What was written is only good when it returns no error.
func Download(ctx context.Context, client *http.Client, url string, digest []byte, w io.Writer) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return fmt.Errorf("unsupported URL %q", url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(resp.Body, maxFileSize+1))
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	if n > maxFileSize {
		return errors.New("download is larger than expected")
	}
	if subtle.ConstantTimeCompare(h.Sum(nil), digest) != 1 {
		return errors.New("downloaded file does not match the signed digest")
	}
	return nil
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
