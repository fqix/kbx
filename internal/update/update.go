// Package update holds what Theseus adds to Wails' in-app updater: the update
// manifest each release publishes, its ed25519 signatures, and the files that
// ship next to the executable on Linux and Windows (theseus-mcp, theseus-tun),
// which the updater itself does not replace.
//
// The manifest is the Wails update manifest (schema 1) as read by
// github.com/wailsapp/wails/v3/pkg/updater/providers/endpoint, with the extra
// files under metadata.files and metadata.moreFiles. Every artifact and file carries the SHA-256 of
// its bytes and an ed25519 signature of that digest; Theseus only installs what
// verifies against the public key compiled into it.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// ManifestName is the release asset that describes an update.
const ManifestName = "theseus-update.json"

// DefaultURL is where Theseus looks for updates: the manifest of the latest
// published (non-draft, non-prerelease) GitHub release.
const DefaultURL = "https://github.com/fqix/theseus/releases/latest/download/" + ManifestName

// ReleaseURL is where the manifest of one release is, whether or not it is the
// latest.
func ReleaseURL(version string) string {
	return "https://github.com/fqix/theseus/releases/download/v" + version + "/" + ManifestName
}

// versionRE matches the versions releases are tagged with.
var versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`)

// IsRelease reports whether a version is that of a release, not of a development build.
func IsRelease(version string) bool { return versionRE.MatchString(version) }

// SignatureAlgo and DigestAlgo name the algorithms in the manifest, as the
// Wails updater expects them: an ed25519 signature over the SHA-256 digest.
const (
	SignatureAlgo = "ed25519"
	DigestAlgo    = "sha256"
)

//go:embed update_key.pub
var publicKeyFile string

// PublicKey returns the key releases are signed with, or nil when this build
// has none (updates are then turned off).
func PublicKey() []byte {
	k, err := ParsePublicKey(publicKeyFile)
	if err != nil {
		return nil
	}
	return k
}

// ParsePublicKey decodes a public key file: the base64 of the raw 32-byte key
// on one line. Blank lines and lines starting with # are ignored.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	var b64 string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		b64 = line
		break
	}
	if b64 == "" {
		return nil, errors.New("no public key")
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("public key is not the base64 of a 32-byte ed25519 key")
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePrivateKey decodes a private key: the base64 of the 32-byte seed.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.SeedSize {
		return nil, errors.New("private key is not the base64 of a 32-byte ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}

// Sign hashes r and signs the digest. It returns both, base64-encoded, as
// they go into the manifest, and the number of bytes read.
func Sign(key ed25519.PrivateKey, r io.Reader) (digest, signature string, size int64, err error) {
	h := sha256.New()
	size, err = io.Copy(h, r)
	if err != nil {
		return "", "", 0, err
	}
	d := h.Sum(nil)
	return base64.StdEncoding.EncodeToString(d), base64.StdEncoding.EncodeToString(ed25519.Sign(key, d)), size, nil
}

// Manifest is the update manifest a release publishes.
type Manifest struct {
	SchemaVersion int        `json:"schemaVersion"`
	Version       string     `json:"version"`
	Name          string     `json:"name,omitempty"`
	Notes         string     `json:"notes,omitempty"`
	PublishedAt   string     `json:"publishedAt,omitempty"`
	Artifacts     []Artifact `json:"artifacts"`
	Metadata      Metadata   `json:"metadata"`
}

// Artifact is what the Wails updater downloads and swaps in: a zipped .app
// on macOS, an archive holding just the executable elsewhere. An empty Arch
// matches every architecture.
type Artifact struct {
	URL           string `json:"url"`
	Filename      string `json:"filename"`
	Size          int64  `json:"size"`
	Platform      string `json:"platform"`
	Arch          string `json:"arch,omitempty"`
	DigestAlgo    string `json:"digestAlgo"`
	Digest        string `json:"digest"`
	SignatureAlgo string `json:"signatureAlgo"`
	Signature     string `json:"signature"`
}

// Metadata is the manifest's metadata object.
type Metadata struct {
	Files []File `json:"files,omitempty"`
	// MoreFiles are those that came after theseus-mcp. Up to v0.11.0, Theseus
	// refuses an update with others in Files, and ignores this field.
	MoreFiles []File `json:"moreFiles,omitempty"`
}

// File is a file Theseus installs next to its executable before restarting into
// the new version (Linux and Windows only; the macOS app carries them inside
// the bundle). Empty Platform or Arch match every platform or architecture.
type File struct {
	Path      string `json:"path"` // relative to the executable's directory, with forward slashes
	URL       string `json:"url"`
	Size      int64  `json:"size"`
	Platform  string `json:"platform,omitempty"`
	Arch      string `json:"arch,omitempty"`
	Digest    string `json:"digest"`    // base64 SHA-256
	Signature string `json:"signature"` // base64 ed25519 signature of the digest
}

// filePathRE lists what a manifest may place next to the executable; anything
// else is refused, so a manifest cannot write elsewhere.
var filePathRE = regexp.MustCompile(`^(theseus-(mcp|tun)(\.exe)?|wintun\.dll)$`)

// FilesFrom reads the files of a release from the metadata the Wails updater
// hands back (the manifest's metadata object) and keeps those for the given
// platform and architecture.
func FilesFrom(metadata map[string]any, platform, arch string) ([]File, error) {
	b, err := json.Marshal(metadata)
	if err != nil {
		return nil, err
	}
	var m Metadata
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("update manifest: files: %w", err)
	}
	return m.files(platform, arch)
}

// Files returns the files of a manifest for the given platform and architecture.
func (m *Manifest) Files(platform, arch string) ([]File, error) {
	return m.Metadata.files(platform, arch)
}

func (m Metadata) files(platform, arch string) ([]File, error) {
	var out []File
	for _, f := range slices.Concat(m.Files, m.MoreFiles) {
		if f.Platform != "" && f.Platform != platform || f.Arch != "" && f.Arch != arch {
			continue
		}
		if !filePathRE.MatchString(f.Path) || path.Clean(f.Path) != f.Path {
			return nil, fmt.Errorf("update manifest: file %q is not one Theseus installs", f.Path)
		}
		out = append(out, f)
	}
	return out, nil
}

// Programs lists the files a release keeps next to the executable on a
// platform: none on macOS, where they are inside the app.
func Programs(platform string) []string {
	var out []string
	for _, a := range releaseAssets("") {
		if !a.artifact && a.platform == platform && !slices.Contains(out, a.path) {
			out = append(out, a.path)
		}
	}
	return out
}

// asset is a release file the manifest covers.
type asset struct {
	name     string // file name in the release
	artifact bool   // swapped in by the Wails updater; otherwise installed next to the executable
	path     string // for files: where it goes, relative to the executable's directory
	more     bool   // whether it is one of Metadata.MoreFiles
	platform string
	arch     string
}

// releaseAssets lists every file of a release that goes into the manifest.
func releaseAssets(v string) []asset {
	return []asset{
		{name: "theseus-" + v + "-macos-amd64.app.zip", artifact: true, platform: "darwin", arch: "amd64"},
		{name: "theseus-" + v + "-macos-arm64.app.zip", artifact: true, platform: "darwin", arch: "arm64"},
		{name: "theseus-" + v + "-linux-amd64-update.tar.gz", artifact: true, platform: "linux", arch: "amd64"},
		{name: "theseus-" + v + "-linux-arm64-update.tar.gz", artifact: true, platform: "linux", arch: "arm64"},
		{name: "theseus-" + v + "-windows-amd64-update.zip", artifact: true, platform: "windows", arch: "amd64"},
		{name: "theseus-" + v + "-windows-arm64-update.zip", artifact: true, platform: "windows", arch: "arm64"},
		{name: "theseus-mcp-" + v + "-linux-amd64", path: "theseus-mcp", platform: "linux", arch: "amd64"},
		{name: "theseus-mcp-" + v + "-linux-arm64", path: "theseus-mcp", platform: "linux", arch: "arm64"},
		{name: "theseus-mcp-" + v + "-windows-amd64.exe", path: "theseus-mcp.exe", platform: "windows", arch: "amd64"},
		{name: "theseus-mcp-" + v + "-windows-arm64.exe", path: "theseus-mcp.exe", platform: "windows", arch: "arm64"},
		{name: "theseus-tun-" + v + "-linux-amd64", path: "theseus-tun", more: true, platform: "linux", arch: "amd64"},
		{name: "theseus-tun-" + v + "-linux-arm64", path: "theseus-tun", more: true, platform: "linux", arch: "arm64"},
		{name: "theseus-tun-" + v + "-windows-amd64.exe", path: "theseus-tun.exe", more: true, platform: "windows", arch: "amd64"},
		{name: "theseus-tun-" + v + "-windows-arm64.exe", path: "theseus-tun.exe", more: true, platform: "windows", arch: "arm64"},
		{name: "wintun-" + v + "-windows-amd64.dll", path: "wintun.dll", more: true, platform: "windows", arch: "amd64"},
		{name: "wintun-" + v + "-windows-arm64.dll", path: "wintun.dll", more: true, platform: "windows", arch: "arm64"},
	}
}

// BuildManifest signs the release assets in dir and returns the manifest;
// baseURL is where they are downloaded from. Every expected asset must exist.
func BuildManifest(key ed25519.PrivateKey, version, dir, baseURL, notes string, now time.Time) (*Manifest, error) {
	m := &Manifest{
		SchemaVersion: 1,
		Version:       version,
		Name:          "Theseus " + version,
		Notes:         notes,
		PublishedAt:   now.UTC().Format(time.RFC3339),
	}
	for _, a := range releaseAssets(version) {
		f, err := os.Open(filepath.Join(dir, a.name))
		if err != nil {
			return nil, err
		}
		digest, sig, size, err := Sign(key, f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.name, err)
		}
		url := strings.TrimRight(baseURL, "/") + "/" + a.name
		if a.artifact {
			m.Artifacts = append(m.Artifacts, Artifact{
				URL: url, Filename: a.name, Size: size, Platform: a.platform, Arch: a.arch,
				DigestAlgo: DigestAlgo, Digest: digest, SignatureAlgo: SignatureAlgo, Signature: sig,
			})
			continue
		}
		files := &m.Metadata.Files
		if a.more {
			files = &m.Metadata.MoreFiles
		}
		*files = append(*files, File{
			Path: a.path, URL: url, Size: size, Platform: a.platform, Arch: a.arch, Digest: digest, Signature: sig,
		})
	}
	return m, nil
}
