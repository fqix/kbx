package service

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ContainerEntry is a file or directory in a container.
type ContainerEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // dir, file, or other (devices, dangling links); links count as what they point to
	Size int64  `json:"size"` // of a file; -1 if unknown
}

// ContainerDir is the content of a directory in a container, directories first.
type ContainerDir struct {
	Path    string           `json:"path"`
	Entries []ContainerEntry `json:"entries"`
	More    bool             `json:"more"` // there are more than maxDirEntries
}

const maxDirEntries = 2000

// listScript lists a directory with nothing but the shell, as small images may
// have neither ls nor find; stat only adds the sizes. Names end with a zero
// byte, as they may contain anything else; an empty one precedes the sizes.
// $1 directory, empty for the working directory; $2 the most entries to list
const listScript = `if [ -n "$1" ]; then cd "$1" || exit 1; fi
if [ ! -r . ]; then echo "$PWD may not be read" >&2; exit 1; fi
printf '%s\0' "$PWD"
set -- "$2" * .[!.]* ..?*
max=$1; shift; n=0
for f do
  if [ -d "$f" ]; then k=d
  elif [ -f "$f" ]; then k=f
  elif [ -e "$f" ] || [ -L "$f" ]; then k=o
  else continue; fi
  n=$((n+1))
  if [ $n -gt $max ]; then k=m; f=; fi
  printf '%s%s\0' $k "$f"
  if [ $k = m ]; then break; fi
done
printf '\0'
if [ $n -le $max ]; then stat -L -c '%s %n' -- "$@" 2>/dev/null; fi
exit 0`

// ListContainerDir lists a directory in a container, so that the user can pick
// what to copy; an empty path is the container's working directory. It runs a
// command there, so read-only connections refuse it.
func (s *BrowseService) ListContainerDir(ctx context.Context, connID, namespace, pod, container, dir string) (ContainerDir, error) {
	if err := s.checkWritable(connID); err != nil {
		return ContainerDir{}, err
	}
	if dir != "" && !strings.HasPrefix(dir, "/") {
		return ContainerDir{}, errors.New("the path in the container must be absolute")
	}
	ex, err := s.transferExecer(ctx, connID)
	if err != nil {
		return ContainerDir{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	box := containerFiles{s: s, ex: ex, req: &TransferRequest{ConnID: connID, Namespace: namespace, Pod: pod, Container: container}}
	var out bytes.Buffer
	if err := box.sh(ctx, nil, &out, listScript, dir, strconv.Itoa(maxDirEntries)); err != nil {
		return ContainerDir{}, err
	}
	return parseDir(out.String())
}

func parseDir(out string) (ContainerDir, error) {
	path, rest, ok := strings.Cut(out, "\x00")
	if !ok || path == "" {
		return ContainerDir{}, errors.New("cannot read the directory listing")
	}
	d := ContainerDir{Path: path, Entries: []ContainerEntry{}}
	kinds := map[byte]string{'d': "dir", 'f': "file", 'o': "other"}
	for {
		var rec string
		if rec, rest, ok = strings.Cut(rest, "\x00"); !ok {
			return ContainerDir{}, errors.New("the directory listing ended early")
		}
		if rec == "" {
			break
		}
		if rec[0] == 'm' {
			d.More = true
			continue
		}
		d.Entries = append(d.Entries, ContainerEntry{Name: rec[1:], Kind: kinds[rec[0]], Size: -1})
	}
	sizes := map[string]int64{}
	for line := range strings.Lines(rest) {
		size, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if n, err := strconv.ParseInt(size, 10, 64); err == nil {
			sizes[name] = n
		}
	}
	for i, e := range d.Entries {
		if n, ok := sizes[e.Name]; ok && e.Kind == "file" {
			d.Entries[i].Size = n
		}
	}
	slices.SortStableFunc(d.Entries, func(a, b ContainerEntry) int {
		if (a.Kind == "dir") != (b.Kind == "dir") {
			if a.Kind == "dir" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return d, nil
}
