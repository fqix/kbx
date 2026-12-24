package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fqix/theseus/internal/kube"
)

// ProtocolVersion is the version of the plugin protocol.
const ProtocolVersion = 1

const (
	idleTimeout    = 5 * time.Minute
	defaultTimeout = 30 * time.Second
	maxTimeout     = 300 * time.Second
	stopTimeout    = 5 * time.Second
	logLines       = 200
)

// API is what Theseus offers plugins, for one connection. Resources are
// anything kube.Resolve takes; Get and List mask Secret values.
type API interface {
	Resolve(ctx context.Context, connID, resource string) (group, name string, err error)
	Get(ctx context.Context, connID, resource, namespace, name string) (map[string]any, error)
	// fields limits the objects to these dotted paths; none gives them whole
	List(ctx context.Context, connID, resource, namespace, labelSelector string, fields []string) ([]map[string]any, error)
	Patch(ctx context.Context, connID, resource, namespace, name string, patch map[string]any, fieldManager string) (kube.Change, error)
	Apply(ctx context.Context, connID, manifest, namespace, fieldManager string) ([]kube.Change, error)
	Delete(ctx context.Context, connID, resource, namespace, name, fieldManager string) (kube.Change, error)
	ReadOnly(connID string) bool // read-only connections refuse plugin writes
}

// Host keeps the installed plugins and runs them on demand.
type Host struct {
	dir      string // ~/.theseus/plugins
	api      API
	version  string
	progress func(plugin, text string)

	mu      sync.Mutex
	startMu sync.Mutex // one start at a time, so concurrent first calls share a process
	procs   map[string]*proc
	logs    map[string][]string // stderr tail per plugin
}

type proc struct {
	cmd      *exec.Cmd
	conn     *conn
	exited   chan struct{} // closed when the process has ended
	lastUsed time.Time
	// connections of the calls in progress (the plugin may read only those) and of
	// the confirmed write actions in progress (the only ones it may write to)
	calling map[string]int
	writing map[string]int
	mu      sync.Mutex
}

// NewHost creates a Host for plugins installed under dir.
func NewHost(dir string, api API, version string, progress func(plugin, text string)) *Host {
	h := &Host{dir: dir, api: api, version: version, progress: progress, procs: map[string]*proc{}, logs: map[string][]string{}}
	go h.reap()
	return h
}

// Dir is where plugins are installed.
func (h *Host) Dir() string { return h.dir }

// Installed lists the installed plugins' manifests, by name; a folder whose
// manifest cannot be read is reported with the error.
func (h *Host) Installed() (map[string]Manifest, map[string]error) {
	ms, errs := map[string]Manifest{}, map[string]error{}
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		return ms, errs
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := ReadManifest(filepath.Join(h.dir, e.Name()))
		switch {
		case err != nil:
			errs[e.Name()] = err
		case m.Name != e.Name():
			errs[e.Name()] = fmt.Errorf("the folder is %s but the manifest names %s", e.Name(), m.Name)
		default:
			ms[m.Name] = m
		}
	}
	return ms, errs
}

// Install copies a plugin folder into the plugins folder, replacing an
// installed version, and returns its manifest. A running old version stops.
func (h *Host) Install(src string) (Manifest, error) {
	m, err := ReadManifest(src)
	if err != nil {
		return Manifest{}, err
	}
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return Manifest{}, err
	}
	dst := filepath.Join(h.dir, m.Name)
	if abs, _ := filepath.Abs(src); abs == dst {
		return m, nil // already in place
	}
	tmp, err := os.MkdirTemp(h.dir, "."+m.Name+"-")
	if err != nil {
		return Manifest{}, err
	}
	if err := copyTree(src, tmp); err != nil {
		os.RemoveAll(tmp)
		return Manifest{}, fmt.Errorf("copy the plugin: %w", err)
	}
	// an open page must not start the old version again before the new one is in place
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.Stop(m.Name)
	if err := os.RemoveAll(dst); err != nil {
		os.RemoveAll(tmp)
		return Manifest{}, err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.RemoveAll(tmp)
		return Manifest{}, err
	}
	return m, nil
}

// Remove stops and deletes a plugin.
func (h *Host) Remove(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid plugin name %q", name)
	}
	h.Stop(name)
	return os.RemoveAll(filepath.Join(h.dir, name))
}

// Logs returns the last lines a plugin wrote to stderr.
func (h *Host) Logs(name string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.logs[name]...)
}

// Stop stops a plugin's process if it runs, and waits for its end: Windows does
// not delete the file of a running program.
func (h *Host) Stop(name string) {
	h.mu.Lock()
	p := h.procs[name]
	delete(h.procs, name)
	h.mu.Unlock()
	if p != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		select {
		case <-p.exited:
		case <-time.After(stopTimeout): // a process it started may keep its output open
		}
	}
}

// Close stops all plugins.
func (h *Host) Close() {
	h.mu.Lock()
	names := make([]string, 0, len(h.procs))
	for n := range h.procs {
		names = append(names, n)
	}
	h.mu.Unlock()
	for _, n := range names {
		h.Stop(n)
	}
}

// Call calls a method of a plugin for a connection (may be ""), starting it
// if needed. While the call runs the plugin may read that connection, and
// write to it too when write is set.
func (h *Host) Call(ctx context.Context, m Manifest, method string, params, out any, connID string, write bool) error {
	p, err := h.start(m)
	if err != nil {
		return err
	}
	timeout := defaultTimeout
	if m.TimeoutSecs > 0 {
		timeout = min(time.Duration(m.TimeoutSecs)*time.Second, maxTimeout)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p.mu.Lock()
	p.calling[connID]++
	if write {
		p.writing[connID]++
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.calling[connID]--
		if write {
			p.writing[connID]--
		}
		p.mu.Unlock()
	}()
	p.mu.Lock()
	p.lastUsed = time.Now()
	p.mu.Unlock()
	err = p.conn.call(ctx, method, params, out)
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("plugin %s did not answer %s within %s", m.Name, method, timeout)
	}
	return err
}

func (h *Host) start(m Manifest) (*proc, error) {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	if p := h.procs[m.Name]; p != nil {
		select {
		case <-p.conn.closed:
			delete(h.procs, m.Name) // it exited; start it again
		default:
			h.mu.Unlock()
			return p, nil
		}
	}
	h.mu.Unlock()

	dir := filepath.Join(h.dir, m.Name)
	bin := m.Command[0]
	if !filepath.IsAbs(bin) && (strings.Contains(bin, "/") || strings.Contains(bin, `\`) || fileExists(filepath.Join(dir, bin))) {
		bin = filepath.Join(dir, bin)
	}
	cmd := exec.Command(bin, m.Command[1:]...)
	cmd.Dir = dir
	cmd.Env = pluginEnv(m.Name)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start plugin %s: %w", m.Name, err)
	}
	p := &proc{cmd: cmd, exited: make(chan struct{}), lastUsed: time.Now(), calling: map[string]int{}, writing: map[string]int{}}
	p.conn = newConn(stdout, stdin, h.handler(m, p))
	go h.collectLogs(m.Name, stderr)
	go func() {
		<-p.conn.closed
		_ = cmd.Wait()
		close(p.exited)
	}()
	var init struct{}
	ctx, cancel := context.WithTimeout(context.Background(), defaultTimeout)
	defer cancel()
	if err := p.conn.call(ctx, "initialize", map[string]any{"theseus_version": h.version, "protocol": ProtocolVersion}, &init); err != nil {
		_ = cmd.Process.Kill()
		return nil, fmt.Errorf("plugin %s did not start: %w", m.Name, err)
	}
	h.mu.Lock()
	h.procs[m.Name] = p
	h.mu.Unlock()
	return p, nil
}

// pluginEnv is Theseus's environment without what points at cluster credentials.
func pluginEnv(name string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "KUBECONFIG" || strings.HasPrefix(k, "THESEUS_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "THESEUS_PLUGIN="+name)
}

func (h *Host) collectLogs(name string, r io.Reader) {
	buf := make([]byte, 4096)
	var partial string
	for {
		n, err := r.Read(buf)
		if n > 0 {
			lines := strings.Split(partial+string(buf[:n]), "\n")
			partial = lines[len(lines)-1]
			h.mu.Lock()
			l := append(h.logs[name], lines[:len(lines)-1]...)
			if len(l) > logLines {
				l = l[len(l)-logLines:]
			}
			h.logs[name] = l
			h.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// reap stops plugins idle for idleTimeout.
func (h *Host) reap() {
	for range time.Tick(time.Minute) {
		h.mu.Lock()
		var idle []string
		for n, p := range h.procs {
			p.mu.Lock()
			if allZero(p.calling) && time.Since(p.lastUsed) > idleTimeout {
				idle = append(idle, n)
			}
			p.mu.Unlock()
		}
		h.mu.Unlock()
		for _, n := range idle {
			h.Stop(n)
		}
	}
}

func allZero(m map[string]int) bool {
	for _, v := range m {
		if v != 0 {
			return false
		}
	}
	return true
}

// handler answers a plugin's calls within its approved permissions.
func (h *Host) handler(m Manifest, p *proc) Handler {
	return func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		var in struct {
			Connection    string         `json:"connection"`
			Resource      string         `json:"resource"`
			Namespace     string         `json:"namespace"`
			Name          string         `json:"name"`
			LabelSelector string         `json:"label_selector"`
			Fields        []string       `json:"fields"`
			Patch         map[string]any `json:"patch"`
			Manifest      string         `json:"manifest"`
			Text          string         `json:"text"`
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
			}
		}
		check := func(write bool) error {
			if in.Connection == "" {
				return &RPCError{Code: codeInvalidParams, Message: "connection is required"}
			}
			group, res, err := h.api.Resolve(ctx, in.Connection, in.Resource)
			if err != nil {
				return err
			}
			list, verb := m.Permissions.Read, "read"
			if write {
				list, verb = m.Permissions.Write, "write"
			}
			if !allows(list, group, res) {
				return &RPCError{Code: codeDenied, Message: fmt.Sprintf("plugin %s may not %s %s", m.Name, verb, qualified(group, res))}
			}
			if err := h.inCall(p, in.Connection); err != nil {
				return err
			}
			return h.writeAllowed(p, in.Connection, write)
		}
		fm := "theseus-plugin-" + m.Name
		switch method {
		case "kube.get":
			if err := check(false); err != nil {
				return nil, err
			}
			return h.api.Get(ctx, in.Connection, in.Resource, in.Namespace, in.Name)
		case "kube.list":
			if err := check(false); err != nil {
				return nil, err
			}
			return h.api.List(ctx, in.Connection, in.Resource, in.Namespace, in.LabelSelector, in.Fields)
		case "kube.patch":
			if err := check(true); err != nil {
				return nil, err
			}
			return h.api.Patch(ctx, in.Connection, in.Resource, in.Namespace, in.Name, in.Patch, fm)
		case "kube.delete":
			if err := check(true); err != nil {
				return nil, err
			}
			return h.api.Delete(ctx, in.Connection, in.Resource, in.Namespace, in.Name, fm)
		case "kube.apply":
			if in.Connection == "" {
				return nil, &RPCError{Code: codeInvalidParams, Message: "connection is required"}
			}
			if err := h.inCall(p, in.Connection); err != nil {
				return nil, err
			}
			if err := h.writeAllowed(p, in.Connection, true); err != nil {
				return nil, err
			}
			// every object of the manifest must be writable
			objs, err := kube.ManifestKinds(in.Manifest)
			if err != nil {
				return nil, &RPCError{Code: codeInvalidParams, Message: err.Error()}
			}
			for _, o := range objs {
				group, res, err := h.api.Resolve(ctx, in.Connection, o)
				if err != nil {
					return nil, err
				}
				if !allows(m.Permissions.Write, group, res) {
					return nil, &RPCError{Code: codeDenied, Message: fmt.Sprintf("plugin %s may not write %s", m.Name, qualified(group, res))}
				}
			}
			return h.api.Apply(ctx, in.Connection, in.Manifest, in.Namespace, fm)
		case "ui.progress":
			if h.progress != nil {
				h.progress(m.Name, in.Text)
			}
			return struct{}{}, nil
		default:
			return nil, &RPCError{Code: codeMethodNotFound, Message: "unknown method " + method}
		}
	}
}

// inCall refuses connections no call to the plugin is about right now.
func (h *Host) inCall(p *proc, connID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calling[connID] == 0 {
		return &RPCError{Code: codeDenied, Message: "a plugin may use only the connection of the call Theseus is making to it"}
	}
	return nil
}

// writeAllowed refuses writes outside a confirmed write action and on read-only connections.
func (h *Host) writeAllowed(p *proc, connID string, write bool) error {
	if !write {
		return nil
	}
	p.mu.Lock()
	running := p.writing[connID] > 0
	p.mu.Unlock()
	if !running {
		return &RPCError{Code: codeDenied, Message: "writes are allowed only while an action the user confirmed runs"}
	}
	if h.api.ReadOnly(connID) {
		return &RPCError{Code: codeDenied, Message: "the connection is read-only"}
	}
	return nil
}

func qualified(group, resource string) string {
	if group == "" {
		return resource
	}
	return group + "/" + resource
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// copyTree copies a folder's regular files and folders (not links).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, b, info.Mode().Perm())
		default:
			return nil // links and devices are left out
		}
	})
}

// Sorted returns manifest names in order.
func Sorted(ms map[string]Manifest) []string {
	names := make([]string, 0, len(ms))
	for n := range ms {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
