package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fqix/kbx/internal/kubeimport"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/store"
)

// AppService reads and saves kbx's own settings.
type AppService struct {
	core *Core
}

// NewAppService creates an AppService.
func NewAppService(c *Core) *AppService { return &AppService{core: c} }

// AppSettingsView is the settings with their defaults filled in for display.
type AppSettingsView struct {
	model.AppSettings
	DefaultNodeShellImage string `json:"default_node_shell_image"`
}

// Settings returns kbx's settings.
func (s *AppService) Settings() (AppSettingsView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return AppSettingsView{}, err
	}
	return AppSettingsView{AppSettings: cfg.App, DefaultNodeShellImage: model.DefaultNodeShellImage}, nil
}

// SaveSettings saves kbx's settings.
func (s *AppService) SaveSettings(a model.AppSettings) error {
	a.NodeShellImage = strings.TrimSpace(a.NodeShellImage)
	if strings.ContainsAny(a.NodeShellImage, " \t\n") {
		return fmt.Errorf("invalid image %q", a.NodeShellImage)
	}
	a.KubeconfigSync = cleanList(a.KubeconfigSync)
	return s.core.update(func(cfg *store.Config) error {
		cfg.App = a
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
const EventConnections = "kbx:connections"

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
	type source struct{ path, context string }
	found := map[source]kubeimport.Candidate{}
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
				found[source{f, c.ContextName}] = c
			}
		}
	}
	var stale []model.SecretRef
	err = s.core.update(func(cfg *store.Config) error {
		seen := map[source]bool{}
		kept := cfg.Connections[:0]
		for _, conn := range cfg.Connections {
			if conn.Synced == nil {
				kept = append(kept, conn)
				continue
			}
			src := source{conn.Synced.Path, conn.Synced.Context}
			cand, ok := found[src]
			if !ok {
				if unreadable[src.path] {
					kept = append(kept, conn) // the file could not be read this time; keep it
					continue
				}
				stale = append(stale, secretRefs(&conn)...)
				cfg.MCP.AllowedConnections = slices.DeleteFunc(cfg.MCP.AllowedConnections, func(x string) bool { return x == conn.ID })
				delete(cfg.MCP.Connections, conn.ID)
				res.Removed = append(res.Removed, conn.Name)
				continue
			}
			seen[src] = true
			if hash := candidateHash(cand); hash != conn.Synced.Hash {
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
			conn.Synced = &model.SyncSource{Path: src.path, Context: src.context, Hash: candidateHash(cand)}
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
