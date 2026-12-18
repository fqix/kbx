package remote

import (
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed bootstrap.sh
var bootstrapSource string

// bootstrapScript is the bootstrap script with comment lines removed.
var bootstrapScript = stripComments(bootstrapSource)

func stripComments(src string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(src, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// Arches are the remote architectures the agent supports.
var Arches = []string{"amd64", "arm64"}

var versionRE = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Dist describes the kbx-agent to deploy to remote hosts.
type Dist struct {
	Version string
	URLBase string            // download URL prefix for remote hosts; empty means always upload
	Dir     string            // local directory of agent packages named FileName(arch)
	sha     map[string]string // arch -> sha256 of the uncompressed binary
}

// FileName returns the agent package file name for an architecture.
func (d *Dist) FileName(arch string) string {
	return fmt.Sprintf("kbx-agent-%s-linux-%s.gz", d.Version, arch)
}

// LoadDist reads the agent packages in dir and computes their checksums; at least one architecture is required.
func LoadDist(version, urlBase, dir string) (*Dist, error) {
	if !versionRE.MatchString(version) {
		return nil, fmt.Errorf("agent version %q contains invalid characters", version)
	}
	d := &Dist{Version: version, URLBase: strings.TrimRight(urlBase, "/"), Dir: dir, sha: map[string]string{}}
	for _, arch := range Arches {
		sum, err := gzSHA256(filepath.Join(dir, d.FileName(arch)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		d.sha[arch] = sum
	}
	if len(d.sha) == 0 {
		return nil, fmt.Errorf("no agent packages for version %[2]s in %[1]s", dir, version)
	}
	return d, nil
}

func gzSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, zr); err != nil {
		return "", fmt.Errorf("decompress %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// openPackage opens the agent package for an architecture and returns it with its size.
func (d *Dist) openPackage(arch string) (io.ReadCloser, int64, error) {
	if _, ok := d.sha[arch]; !ok {
		return nil, 0, fmt.Errorf("no local agent package for linux/%s", arch)
	}
	f, err := os.Open(filepath.Join(d.Dir, d.FileName(arch)))
	if err != nil {
		return nil, 0, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, fi.Size(), nil
}

// remoteCommand builds the command line run by the remote login shell.
func remoteCommand(d *Dist, agentArgs ...string) string {
	parts := []string{
		"sh", "-c", shellQuote(bootstrapScript), "kbx-bootstrap",
		shellQuote(d.Version), shellQuote(d.sha["amd64"]), shellQuote(d.sha["arm64"]), shellQuote(d.URLBase),
	}
	for _, a := range agentArgs {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// shellQuote single-quotes s for POSIX sh, bash, zsh and fish.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var releaseVersionRE = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)

// ReleaseURLBase returns where the remote host downloads the agent packages of
// a released version (GitHub release assets), or "" for development builds,
// which always upload the agent.
func ReleaseURLBase(version string) string {
	if !releaseVersionRE.MatchString(version) {
		return ""
	}
	return "https://github.com/fqix/kbx/releases/download/v" + version
}
