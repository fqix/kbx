package plugin

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fqix/theseus/internal/update"
)

// A release publishes the plugins in plugins/ as archives, and an index of
// them next to its signature. Theseus offers those of its own version, so what
// it offers always works with it.

const (
	// IndexName is the release asset that lists the plugins; its signature is
	// the asset of this name with IndexSignatureSuffix.
	IndexName            = "theseus-plugins.json"
	IndexSignatureSuffix = ".sig"

	indexSchema     = 1
	maxIndexSize    = 1 << 20
	maxUnpackedSize = 256 << 20
)

// IndexURL is where the index of a version of Theseus is.
func IndexURL(version string) string {
	return "https://github.com/fqix/theseus/releases/download/v" + version + "/" + IndexName
}

// Index lists the plugins of a release. It is signed as a whole: a signature of
// each archive alone would not keep an old one from being offered as the new.
type Index struct {
	SchemaVersion int          `json:"schemaVersion"`
	Version       string       `json:"version"` // of Theseus
	Plugins       []IndexEntry `json:"plugins"`
}

// IndexEntry is a plugin in the index.
type IndexEntry struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	Archives    []Archive `json:"archives"`
}

// Archive is a zip with the plugin's folder, for a platform.
type Archive struct {
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	URL      string `json:"url"`
	Digest   string `json:"digest"` // base64 SHA-256
}

// For returns the plugin's archive for a platform.
func (e IndexEntry) For(platform, arch string) (Archive, bool) {
	i := slices.IndexFunc(e.Archives, func(a Archive) bool { return a.Platform == platform && a.Arch == arch })
	if i < 0 {
		return Archive{}, false
	}
	return e.Archives[i], true
}

var archiveRE = regexp.MustCompile(`^theseus-plugin-(.+)_([^_]+)_(darwin|linux|windows)_(amd64|arm64)\.zip$`)

// archivesPerPlugin is how many platforms a release builds a plugin for.
const archivesPerPlugin = 6

// BuildIndex lists the plugin archives of a release in dir, and signs the
// list; baseURL is where they are downloaded from.
func BuildIndex(key ed25519.PrivateKey, version, dir, baseURL string) (index, signature []byte, err error) {
	entries, err := os.ReadDir(dir) // sorted, so a plugin's archives are together
	if err != nil {
		return nil, nil, err
	}
	idx := Index{SchemaVersion: indexSchema, Version: version}
	for _, e := range entries {
		m := archiveRE.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		if m[2] != version {
			return nil, nil, fmt.Errorf("%s is not of version %s", e.Name(), version)
		}
		manifest, digest, err := inspect(filepath.Join(dir, e.Name()), m[1])
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if n := len(idx.Plugins); n == 0 || idx.Plugins[n-1].Name != manifest.Name {
			idx.Plugins = append(idx.Plugins, IndexEntry{Name: manifest.Name, Version: manifest.Version, Description: manifest.Description})
		}
		p := &idx.Plugins[len(idx.Plugins)-1]
		p.Archives = append(p.Archives, Archive{Platform: m[3], Arch: m[4], URL: strings.TrimRight(baseURL, "/") + "/" + e.Name(), Digest: digest})
	}
	if len(idx.Plugins) == 0 {
		return nil, nil, fmt.Errorf("no plugin archives in %s", dir)
	}
	for _, p := range idx.Plugins {
		if len(p.Archives) != archivesPerPlugin {
			return nil, nil, fmt.Errorf("plugin %s has %d archives, not %d", p.Name, len(p.Archives), archivesPerPlugin)
		}
	}
	index, err = json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	index = append(index, '\n')
	_, sig, _, err := update.Sign(key, bytes.NewReader(index))
	return index, []byte(sig + "\n"), err
}

// inspect unpacks an archive the way an installation does, and returns its
// manifest and digest.
func inspect(file, name string) (Manifest, string, error) {
	tmp, err := os.MkdirTemp("", "theseus-plugin-")
	if err != nil {
		return Manifest{}, "", err
	}
	defer os.RemoveAll(tmp)
	m, err := unpack(file, tmp, name)
	if err != nil {
		return Manifest{}, "", err
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return Manifest{}, "", err
	}
	sum := sha256.Sum256(b)
	return m, base64.StdEncoding.EncodeToString(sum[:]), nil
}

// FetchIndex downloads the index at a URL and checks that it is signed by the
// release key and made for this version of Theseus.
func FetchIndex(ctx context.Context, client *http.Client, url, version string, pub ed25519.PublicKey) (*Index, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("this build has no key to check plugins with")
	}
	b, err := fetch(ctx, client, url)
	if err != nil {
		return nil, err
	}
	s, err := fetch(ctx, client, url+IndexSignatureSuffix)
	if err != nil {
		return nil, err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(s)))
	sum := sha256.Sum256(b)
	if err != nil || !ed25519.Verify(pub, sum[:], sig) {
		return nil, errors.New("the signature of the plugin list does not verify")
	}
	var idx Index
	if err := json.Unmarshal(b, &idx); err != nil {
		return nil, fmt.Errorf("plugin list: %w", err)
	}
	if idx.SchemaVersion != indexSchema || idx.Version != version {
		return nil, fmt.Errorf("the plugin list is for Theseus %s (schema %d), not %s", idx.Version, idx.SchemaVersion, version)
	}
	return &idx, nil
}

func fetch(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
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
		return nil, fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxIndexSize+1))
	if err == nil && len(b) > maxIndexSize {
		err = fmt.Errorf("%s is larger than expected", url)
	}
	return b, err
}

// InstallFromIndex downloads a plugin of the index for a platform, checks it
// against its digest, and installs it like Install.
func (h *Host) InstallFromIndex(ctx context.Context, client *http.Client, e IndexEntry, platform, arch string) (Manifest, error) {
	a, ok := e.For(platform, arch)
	if !ok {
		return Manifest{}, fmt.Errorf("plugin %s is not available for %s/%s", e.Name, platform, arch)
	}
	digest, err := base64.StdEncoding.DecodeString(a.Digest)
	if err != nil {
		return Manifest{}, errors.New("bad digest in the plugin list")
	}
	tmp, err := os.MkdirTemp("", "theseus-plugin-")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "plugin.zip")
	f, err := os.Create(file)
	if err != nil {
		return Manifest{}, err
	}
	err = update.Download(ctx, client, a.URL, digest, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Manifest{}, err
	}
	dir := filepath.Join(tmp, "unpacked")
	m, err := unpack(file, dir, e.Name)
	if err != nil {
		return Manifest{}, err
	}
	if m.Version != e.Version {
		return Manifest{}, fmt.Errorf("the archive holds version %s, not %s", m.Version, e.Version)
	}
	return h.Install(filepath.Join(dir, e.Name))
}

// unpack extracts a zip that holds just a plugin's folder into dir, and
// returns the plugin's manifest.
func unpack(file, dir, name string) (Manifest, error) {
	if !nameRE.MatchString(name) {
		return Manifest{}, fmt.Errorf("invalid plugin name %q", name)
	}
	r, err := zip.OpenReader(file)
	if err != nil {
		return Manifest{}, err
	}
	defer r.Close()
	left := int64(maxUnpackedSize)
	for _, f := range r.File {
		p := path.Clean(f.Name)
		if !filepath.IsLocal(filepath.FromSlash(p)) || p != name && !strings.HasPrefix(p, name+"/") {
			return Manifest{}, fmt.Errorf("the archive has %q, outside the plugin's folder", f.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(p))
		if f.Mode().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return Manifest{}, err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return Manifest{}, fmt.Errorf("the archive has %q, which is not a regular file", f.Name)
		}
		n, err := extract(f, target, left)
		if err != nil {
			return Manifest{}, err
		}
		left -= n
	}
	m, err := ReadManifest(filepath.Join(dir, name))
	if err == nil && m.Name != name {
		err = fmt.Errorf("the archive holds plugin %s, not %s", m.Name, name)
	}
	return m, err
}

func extract(f *zip.File, target string, limit int64) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	in, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, f.Mode().Perm()|fs.FileMode(0o600))
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = errors.New("the archive is larger than expected")
	}
	return n, err
}
