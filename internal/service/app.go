package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fqix/theseus/internal/kubeimport"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// AppService reads and saves Theseus's own settings.
type AppService struct {
	core *Core
}

// NewAppService creates an AppService.
func NewAppService(c *Core) *AppService { return &AppService{core: c} }

// AppSettingsView is the settings with their defaults filled in for display.
type AppSettingsView struct {
	model.AppSettings
	DefaultNodeShellImage string   `json:"default_node_shell_image"`
	ShellImages           []string `json:"shell_images"` // the node shell images in use, the default first
	DefaultRelayImage     string   `json:"default_relay_image"`
	RelayImageMirror      string   `json:"relay_image_mirror"` // a copy of the default one in another registry, without a tag
}

// Settings returns Theseus's settings.
func (s *AppService) Settings() (AppSettingsView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return AppSettingsView{}, err
	}
	return AppSettingsView{
		AppSettings: cfg.App, DefaultNodeShellImage: model.DefaultNodeShellImage, ShellImages: cfg.App.ShellImages(),
		DefaultRelayImage: s.core.relayImage(model.AppSettings{}), RelayImageMirror: model.RelayMirror,
	}, nil
}

// SaveSettings saves the settings of the General page: the node shell images,
// the kubeconfig files to sync and the image of theseus-relay ("" for the one
// that belongs to this version of Theseus).
func (s *AppService) SaveSettings(a model.AppSettings) error {
	a.NodeShellImages = cleanList(a.NodeShellImages)
	for _, img := range a.NodeShellImages {
		if err := checkImage(img); err != nil {
			return err
		}
	}
	a.NodeShellImage = "" // replaced by the list
	if slices.Equal(a.NodeShellImages, model.DefaultNodeShellImages) {
		a.NodeShellImages = nil // the built-in list, which a later version may change
	}
	a.KubeconfigSync = cleanList(a.KubeconfigSync)
	a.RelayImage = strings.TrimSpace(a.RelayImage)
	if err := checkImage(a.RelayImage); err != nil {
		return err
	}
	// only what the settings page edits: plugins and the update check are set elsewhere
	return s.core.update(func(cfg *store.Config) error {
		cfg.App.NodeShellImages, cfg.App.NodeShellImage, cfg.App.KubeconfigSync = a.NodeShellImages, a.NodeShellImage, a.KubeconfigSync
		cfg.App.RelayImage = a.RelayImage
		return nil
	})
}

// SyncResult says what a kubeconfig sync changed.
type SyncResult struct {
	Added   []string `json:"added"`
	Updated []string `json:"updated"`
	Removed []string `json:"removed"`
	Errors  []string `json:"errors"` // files that could not be read; their connections are kept
}

// EventConnections says the connection list changed outside the GUI's own calls (a kubeconfig sync).
const EventConnections = "theseus:connections"

// ConnectionsEvent is emitted with EventConnections.
type ConnectionsEvent struct{}

// syncFiles lists the kubeconfig files of the sync settings: files as given,
// folders' regular files (not hidden, not recursive).
func syncFiles(home string, paths []string) []string {
	var files []string
	for _, p := range paths {
		p = expandUserHome(home, p)
		fi, err := os.Stat(p)
		if err != nil {
			files = append(files, p) // reported when read
			continue
		}
		if !fi.IsDir() {
			files = append(files, p)
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			files = append(files, p)
			continue
		}
		for _, e := range entries {
			if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") {
				files = append(files, filepath.Join(p, e.Name()))
			}
		}
	}
	return files
}

func expandUserHome(home, p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return filepath.Clean(p)
}

// candidateHash fingerprints a context's settings and credentials.
func candidateHash(c kubeimport.Candidate) string {
	h := sha256.New()
	b, _ := json.Marshal(c.Connection)
	h.Write(b)
	h.Write([]byte{0})
	h.Write(c.Token)
	h.Write([]byte{0})
	h.Write(c.Key)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// syncSource is a context of a synced kubeconfig file.
type syncSource struct{ path, context string }

// matchSynced finds the context each synced connection (by ID) now comes from.
// Contexts of the same name in one file are numbered by position, so those are
// told apart by their server: when the file changes, a connection's production
// mark and permissions must not move to another cluster.
func matchSynced(conns []model.Connection, found map[syncSource]kubeimport.Candidate) map[string]syncSource {
	matched := map[string]syncSource{}
	claimed := map[syncSource]bool{}
	sources := slices.SortedFunc(maps.Keys(found), func(a, b syncSource) int {
		return cmp.Or(strings.Compare(a.path, b.path), strings.Compare(a.context, b.context))
	})
	sameName := map[syncSource]int{} // by path and original name
	for _, src := range sources {
		sameName[syncSource{src.path, found[src].Original}]++
	}
	match := func(ok func(c *model.Connection, src syncSource, cand kubeimport.Candidate) bool) {
		for i := range conns {
			c := &conns[i]
			if _, done := matched[c.ID]; done || c.Synced == nil {
				continue
			}
			for _, src := range sources {
				if src.path == c.Synced.Path && !claimed[src] && ok(c, src, found[src]) {
					matched[c.ID], claimed[src] = src, true
					break
				}
			}
		}
	}
	sameServer := func(c *model.Connection, cand kubeimport.Candidate) bool {
		return c.Cluster != nil && c.Cluster.Server == cand.Connection.Cluster.Server
	}
	match(func(c *model.Connection, src syncSource, cand kubeimport.Candidate) bool {
		return src.context == c.Synced.Context && sameServer(c, cand)
	})
	match(func(c *model.Connection, _ syncSource, cand kubeimport.Candidate) bool {
		return (c.Synced.Context == cand.Original || strings.HasPrefix(c.Synced.Context, cand.Original+" (")) && sameServer(c, cand)
	})
	// the server of a context whose name is unique in the file changed
	match(func(c *model.Connection, src syncSource, cand kubeimport.Candidate) bool {
		return src.context == c.Synced.Context && sameName[syncSource{src.path, cand.Original}] == 1
	})
	return matched
}

// SyncKubeconfigs makes the connections synced from the configured kubeconfig
// files match them: new contexts become connections, changed ones are updated
// (keeping the name, environment, production mark and MCP settings), and
// contexts that are gone are removed. Connections not created by a sync are
// never touched.
func (s *AppService) SyncKubeconfigs() (SyncResult, error) {
	cfg, err := s.core.load()
	if err != nil {
		return SyncResult{}, err
	}
	res := SyncResult{Added: []string{}, Updated: []string{}, Removed: []string{}, Errors: []string{}}
	found := map[syncSource]kubeimport.Candidate{}
	unreadable := map[string]bool{} // files that exist but could not be read or parsed
	for _, f := range syncFiles(s.core.opts.Home, cfg.App.KubeconfigSync) {
		cands, err := kubeimport.ParseFile(f)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", f, err))
			if _, serr := os.Stat(f); serr == nil {
				unreadable[f] = true
			}
			continue
		}
		for _, c := range cands {
			if c.Unsupported == "" {
				found[syncSource{f, c.ContextName}] = c
			}
		}
	}
	var stale []model.SecretRef
	err = s.core.update(func(cfg *store.Config) error {
		matched := matchSynced(cfg.Connections, found)
		seen := map[syncSource]bool{}
		kept := cfg.Connections[:0]
		for _, conn := range cfg.Connections {
			if conn.Synced == nil {
				kept = append(kept, conn)
				continue
			}
			src, ok := matched[conn.ID]
			cand := found[src]
			if !ok {
				if unreadable[conn.Synced.Path] {
					kept = append(kept, conn) // the file could not be read this time; keep it
					continue
				}
				stale = append(stale, secretRefs(&conn)...)
				cfg.ForgetConnection(conn.ID)
				res.Removed = append(res.Removed, conn.Name)
				continue
			}
			seen[src] = true
			conn.Synced.Context = src.context // its number may have changed
			if ns := cand.Connection.DefaultNamespace; conn.Synced.Namespace == nil || *conn.Synced.Namespace != ns {
				if conn.Synced.Namespace != nil {
					conn.DefaultNamespace = ns // changed in the file
				}
				conn.Synced.Namespace = &ns
			}
			hash := candidateHash(cand)
			if conn.Mode == model.ModeSSHKubectl && conn.Cluster == nil {
				conn.Synced.Hash = hash // uses the kubeconfig on the SSH host; a cluster here would send these credentials there
			}
			if hash != conn.Synced.Hash {
				if (len(cand.Token) > 0 || len(cand.Key) > 0) && s.core.secretsAvailable() != nil {
					return s.core.secretsAvailable()
				}
				fresh, err := cand.Save(s.core.opts.Store)
				if err != nil {
					return err
				}
				stale = append(stale, secretRefs(&conn)...)
				conn.Cluster, conn.Synced.Hash = fresh.Cluster, hash
				res.Updated = append(res.Updated, conn.Name)
			}
			kept = append(kept, conn)
		}
		cfg.Connections = kept
		for src, cand := range found {
			if seen[src] {
				continue
			}
			if (len(cand.Token) > 0 || len(cand.Key) > 0) && s.core.secretsAvailable() != nil {
				return s.core.secretsAvailable()
			}
			conn, err := cand.Save(s.core.opts.Store)
			if err != nil {
				return err
			}
			conn.Name = uniqueName(cfg, conn.Name)
			ns := cand.Connection.DefaultNamespace
			conn.Synced = &model.SyncSource{Path: src.path, Context: src.context, Hash: candidateHash(cand), Namespace: &ns}
			cfg.Connections = append(cfg.Connections, conn)
			res.Added = append(res.Added, conn.Name)
		}
		return nil
	})
	if err != nil {
		return res, err
	}
	s.core.deleteSecrets(stale)
	sort.Strings(res.Added)
	if len(res.Added)+len(res.Updated)+len(res.Removed) > 0 {
		s.core.opts.Emit(EventConnections, ConnectionsEvent{})
	}
	return res, nil
}

const syncInterval = 30 * time.Second

// RunKubeconfigSync syncs the kubeconfigs now and every 30 seconds until ctx
// ends (main runs it for the GUI).
func RunKubeconfigSync(ctx context.Context, s *AppService) {
	for {
		if cfg, err := s.core.load(); err == nil && len(cfg.App.KubeconfigSync) > 0 {
			_, _ = s.SyncKubeconfigs()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(syncInterval):
		}
	}
}
