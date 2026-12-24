package service

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/plugin"
	"github.com/fqix/theseus/internal/sanitize"
	"github.com/fqix/theseus/internal/store"
	"github.com/fqix/theseus/internal/update"
)

// EventPluginProgress carries a plugin's progress line: PluginProgressEvent.
const EventPluginProgress = "theseus:plugin-progress"

// PluginProgressEvent is a line a plugin reports while it works.
type PluginProgressEvent struct {
	Plugin string `json:"plugin"`
	Text   string `json:"text"`
}

// PluginService installs plugins and runs what they contribute.
type PluginService struct {
	core   *Core
	browse *BrowseService
	host   *plugin.Host

	mu      sync.Mutex
	changes map[string][]Change // writes of the running write action, by plugin; one at a time per plugin
	index   *plugin.Index       // the plugins released with this version, once read

	client   *http.Client
	indexURL string
	pub      ed25519.PublicKey
}

// NewPluginService creates a PluginService for plugins under ~/.theseus/plugins.
func NewPluginService(c *Core, b *BrowseService) *PluginService {
	s := &PluginService{
		core: c, browse: b, changes: map[string][]Change{},
		client: &http.Client{Timeout: 10 * time.Minute}, indexURL: plugin.IndexURL(c.opts.Version), pub: update.PublicKey(),
	}
	s.host = plugin.NewHost(filepath.Join(c.opts.Home, ".theseus", "plugins"), &pluginAPI{s: s}, c.opts.Version, func(p, text string) {
		c.opts.Emit(EventPluginProgress, PluginProgressEvent{Plugin: p, Text: text})
	})
	return s
}

// ServiceShutdown stops the plugins. Wails calls it when the app quits.
func (s *PluginService) ServiceShutdown() error {
	s.host.Close()
	return nil
}

// PluginView is an installed plugin.
type PluginView struct {
	Name          string             `json:"name"`
	Version       string             `json:"version"`
	Description   string             `json:"description"`
	Permissions   plugin.Permissions `json:"permissions"`
	Contributes   plugin.Contributes `json:"contributes"`
	Enabled       bool               `json:"enabled"`
	NeedsApproval bool               `json:"needs_approval"` // new, or asking for other permissions than approved
	Error         string             `json:"error,omitempty"`
	Dir           string             `json:"dir"`
}

// List returns the installed plugins.
func (s *PluginService) List() ([]PluginView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	ms, errs := s.host.Installed()
	out := []PluginView{}
	for _, n := range plugin.Sorted(ms) {
		m := ms[n]
		st := cfg.App.Plugins[n]
		approved := st.Approved == m.PermissionsHash()
		out = append(out, PluginView{
			Name: m.Name, Version: m.Version, Description: m.Description, Permissions: m.Permissions, Contributes: m.Contributes,
			Enabled: st.Enabled && approved, NeedsApproval: !approved, Dir: filepath.Join(s.host.Dir(), n),
		})
	}
	broken := make([]string, 0, len(errs))
	for n := range errs {
		broken = append(broken, n)
	}
	sort.Strings(broken)
	for _, n := range broken {
		out = append(out, PluginView{Name: n, Error: errs[n].Error(), Dir: filepath.Join(s.host.Dir(), n)})
	}
	return out, nil
}

// active returns the manifests of the enabled, approved plugins.
func (s *PluginService) active() ([]plugin.Manifest, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	ms, _ := s.host.Installed()
	var out []plugin.Manifest
	for _, n := range plugin.Sorted(ms) {
		st := cfg.App.Plugins[n]
		if st.Enabled && st.Approved == ms[n].PermissionsHash() {
			out = append(out, ms[n])
		}
	}
	return out, nil
}

func (s *PluginService) manifest(name string) (plugin.Manifest, error) {
	ms, _ := s.host.Installed()
	m, ok := ms[name]
	if !ok {
		return plugin.Manifest{}, fmt.Errorf("plugin %s is not installed", name)
	}
	return m, nil
}

// Install asks for a plugin folder and installs it, disabled until its
// permissions are approved. It returns "" when the user cancelled.
func (s *PluginService) Install() (string, error) {
	if s.core.opts.PickFolder == nil {
		return "", errors.New("folder dialogs are not available")
	}
	dir, err := s.core.opts.PickFolder("Choose a plugin folder (with " + plugin.ManifestFile + ")")
	if err != nil || dir == "" {
		return "", err
	}
	return s.InstallFolder(dir)
}

// InstallFolder installs the plugin in a folder, disabled until approved, and returns its name.
func (s *PluginService) InstallFolder(dir string) (string, error) {
	m, err := s.host.Install(dir)
	if err != nil {
		return "", err
	}
	return m.Name, nil
}

// OfficialPlugin is a plugin released together with Theseus.
type OfficialPlugin struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description"`
	Installed   string `json:"installed"` // the installed version, "" if it is not
}

// Official lists the plugins released with this version of Theseus for this
// platform. Development builds have none.
func (s *PluginService) Official(ctx context.Context) ([]OfficialPlugin, error) {
	idx, err := s.officialIndex(ctx)
	if err != nil {
		return nil, err
	}
	ms, _ := s.host.Installed()
	out := []OfficialPlugin{}
	for _, e := range idx.Plugins {
		if _, ok := e.For(runtime.GOOS, runtime.GOARCH); ok {
			out = append(out, OfficialPlugin{Name: e.Name, Version: e.Version, Description: e.Description, Installed: ms[e.Name].Version})
		}
	}
	return out, nil
}

// InstallOfficial downloads a plugin released with this version of Theseus and
// installs it, replacing an installed version. Like any other it is off until
// its permissions are approved; a new version that asks for the same stays on.
func (s *PluginService) InstallOfficial(ctx context.Context, name string) error {
	idx, err := s.officialIndex(ctx)
	if err != nil {
		return err
	}
	for _, e := range idx.Plugins {
		if e.Name == name {
			_, err := s.host.InstallFromIndex(ctx, s.client, e, runtime.GOOS, runtime.GOARCH)
			return err
		}
	}
	return fmt.Errorf("there is no plugin %s for this version of Theseus", name)
}

func (s *PluginService) officialIndex(ctx context.Context) (*plugin.Index, error) {
	s.mu.Lock()
	idx := s.index
	s.mu.Unlock()
	if idx != nil {
		return idx, nil // a release does not change
	}
	if !update.IsRelease(s.core.opts.Version) {
		return &plugin.Index{}, nil
	}
	idx, err := plugin.FetchIndex(ctx, s.client, s.indexURL, s.core.opts.Version, s.pub)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.index = idx
	s.mu.Unlock()
	return idx, nil
}

// Approve approves a plugin's current permissions and enables it.
func (s *PluginService) Approve(name string) error {
	m, err := s.manifest(name)
	if err != nil {
		return err
	}
	return s.core.update(func(cfg *store.Config) error {
		if cfg.App.Plugins == nil {
			cfg.App.Plugins = map[string]model.PluginState{}
		}
		cfg.App.Plugins[name] = model.PluginState{Enabled: true, Approved: m.PermissionsHash()}
		return nil
	})
}

// SetEnabled turns an approved plugin on or off.
func (s *PluginService) SetEnabled(name string, on bool) error {
	m, err := s.manifest(name)
	if err != nil {
		return err
	}
	if !on {
		s.host.Stop(name)
	}
	return s.core.update(func(cfg *store.Config) error {
		st := cfg.App.Plugins[name]
		if on && st.Approved != m.PermissionsHash() {
			return fmt.Errorf("approve the permissions of %s first", name)
		}
		st.Enabled = on
		if cfg.App.Plugins == nil {
			cfg.App.Plugins = map[string]model.PluginState{}
		}
		cfg.App.Plugins[name] = st
		return nil
	})
}

// Remove uninstalls a plugin.
func (s *PluginService) Remove(name string) error {
	if err := s.host.Remove(name); err != nil {
		return err
	}
	return s.core.update(func(cfg *store.Config) error {
		delete(cfg.App.Plugins, name)
		return nil
	})
}

// Logs returns the last lines a plugin wrote to stderr.
func (s *PluginService) Logs(name string) []string { return s.host.Logs(name) }

// PluginPanel is a details panel a plugin rendered, as blocks (see docs/plugins.md).
type PluginPanel struct {
	Plugin string           `json:"plugin"`
	Title  string           `json:"title"`
	Blocks []map[string]any `json:"blocks"`
	Error  string           `json:"error,omitempty"`
}

// objectFor reads an object for a plugin, Secret values masked, with its
// group, kind and resource name.
func (s *PluginService) objectFor(ctx context.Context, ref ObjectRef) (obj map[string]any, group, kind, resource string, err error) {
	obj, err = s.browse.Object(ctx, ref)
	if err != nil {
		return nil, "", "", "", err
	}
	_, resource, err = (&pluginAPI{s: s}).Resolve(ctx, ref.ConnID, ref.Resource)
	if err != nil {
		return nil, "", "", "", err
	}
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ = obj["kind"].(string)
	if i := strings.Index(apiVersion, "/"); i > 0 {
		group = apiVersion[:i]
	}
	return obj, group, kind, resource, nil
}

// cannotRead says why a plugin may not see an object of a resource, or "".
func cannotRead(m plugin.Manifest, group, resource string) string {
	if m.CanRead(group, resource) {
		return ""
	}
	if group != "" {
		resource = group + "/" + resource
	}
	return fmt.Sprintf("plugin %s may not read %s; its approved permissions do not include it", m.Name, resource)
}

// Panels renders the plugin panels for an object.
func (s *PluginService) Panels(ctx context.Context, ref ObjectRef) ([]PluginPanel, error) {
	ms, err := s.active()
	if err != nil || len(ms) == 0 {
		return []PluginPanel{}, err
	}
	obj, group, kind, resource, err := s.objectFor(ctx, ref)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []PluginPanel{}
	for _, m := range ms {
		for _, d := range m.Contributes.Details {
			if d.Group != group || d.Kind != kind {
				continue
			}
			wg.Go(func() {
				var res struct {
					Blocks []map[string]any `json:"blocks"`
				}
				p := PluginPanel{Plugin: m.Name, Title: d.Title, Blocks: []map[string]any{}}
				if why := cannotRead(m, group, resource); why != "" {
					p.Error = why
				} else if err := s.host.Call(ctx, m, "details.render", map[string]any{"connection": ref.ConnID, "object": obj}, &res, ref.ConnID, false); err != nil {
					p.Error = err.Error()
				} else if res.Blocks != nil {
					p.Blocks = res.Blocks
				}
				mu.Lock()
				out = append(out, p)
				mu.Unlock()
			})
		}
	}
	wg.Wait()
	return out, nil
}

// PluginPage is a page a plugin adds to the sidebar of the connections that
// have the resource it is about.
type PluginPage struct {
	Plugin   string `json:"plugin"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Group    string `json:"group"`
	Resource string `json:"resource"` // plural name
}

// Pages lists the plugins' pages.
func (s *PluginService) Pages() ([]PluginPage, error) {
	ms, err := s.active()
	if err != nil {
		return nil, err
	}
	out := []PluginPage{}
	for _, m := range ms {
		for _, p := range m.Contributes.Pages {
			group, resource := plugin.SplitResource(p.Resource)
			out = append(out, PluginPage{Plugin: m.Name, ID: p.ID, Title: p.Title, Group: group, Resource: resource})
		}
	}
	return out, nil
}

// RenderPage renders a plugin's page for a connection, as blocks.
func (s *PluginService) RenderPage(ctx context.Context, name, id, connID string) ([]map[string]any, error) {
	ms, err := s.active()
	if err != nil {
		return nil, err
	}
	for _, m := range ms {
		if m.Name != name {
			continue
		}
		if !slices.ContainsFunc(m.Contributes.Pages, func(p plugin.PageContribution) bool { return p.ID == id }) {
			return nil, fmt.Errorf("plugin %s has no page %s", name, id)
		}
		var res struct {
			Blocks []map[string]any `json:"blocks"`
		}
		if err := s.host.Call(ctx, m, "page.render", map[string]any{"id": id, "connection": connID}, &res, connID, false); err != nil {
			return nil, err
		}
		if res.Blocks == nil {
			res.Blocks = []map[string]any{}
		}
		return res.Blocks, nil
	}
	return nil, fmt.Errorf("plugin %s is not enabled", name)
}

// PluginAction is an action a plugin offers on objects of a kind.
type PluginAction struct {
	Plugin string `json:"plugin"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	Write  bool   `json:"write"`
	Choose string `json:"choose"` // what to choose from ActionOptions before it runs; "" for nothing
}

// Actions lists the plugin actions for objects of a group and kind.
func (s *PluginService) Actions(group, kind string) ([]PluginAction, error) {
	ms, err := s.active()
	if err != nil {
		return nil, err
	}
	out := []PluginAction{}
	for _, m := range ms {
		for _, a := range m.Contributes.Actions {
			if a.Group == group && a.Kind == kind {
				out = append(out, PluginAction{Plugin: m.Name, ID: a.ID, Title: a.Title, Write: a.Write, Choose: a.Choose})
			}
		}
	}
	return out, nil
}

// ActionResult is what an action did.
type ActionResult struct {
	Message string   `json:"message"`
	Changes []Change `json:"changes"` // the writes Theseus made for the plugin
}

// actionOn finds an enabled plugin's action and reads the object it is for.
func (s *PluginService) actionOn(ctx context.Context, name, id string, ref ObjectRef) (m plugin.Manifest, action plugin.ActionContribution, obj map[string]any, err error) {
	m, err = s.manifest(name)
	if err != nil {
		return m, action, nil, err
	}
	ms, err := s.active()
	if err != nil {
		return m, action, nil, err
	}
	if !containsPlugin(ms, name) {
		return m, action, nil, fmt.Errorf("plugin %s is not enabled", name)
	}
	i := slices.IndexFunc(m.Contributes.Actions, func(a plugin.ActionContribution) bool { return a.ID == id })
	if i < 0 {
		return m, action, nil, fmt.Errorf("plugin %s has no action %s", name, id)
	}
	action = m.Contributes.Actions[i]
	if action.Write {
		if err := s.browse.checkWritable(ref.ConnID); err != nil {
			return m, action, nil, err
		}
	}
	obj, group, _, resource, err := s.objectFor(ctx, ref)
	if err != nil {
		return m, action, nil, err
	}
	if why := cannotRead(m, group, resource); why != "" {
		return m, action, nil, errors.New(why)
	}
	return m, action, obj, nil
}

// ActionOption is something to choose before an action runs.
type ActionOption struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

// ActionOptions lists what the user can choose for an action on an object. The
// plugin may not write meanwhile, as nothing is confirmed yet.
func (s *PluginService) ActionOptions(ctx context.Context, name, id string, ref ObjectRef) ([]ActionOption, error) {
	m, action, obj, err := s.actionOn(ctx, name, id, ref)
	if err != nil {
		return nil, err
	}
	var res struct {
		Options []ActionOption `json:"options"`
	}
	if err := s.host.Call(ctx, m, "action.options", map[string]any{"id": action.ID, "connection": ref.ConnID, "object": obj}, &res, ref.ConnID, false); err != nil {
		return nil, err
	}
	if len(res.Options) == 0 {
		return nil, fmt.Errorf("plugin %s offers nothing to choose for %s", name, action.Title)
	}
	return res.Options, nil
}

// RunAction runs a plugin action on an object, with the option the user chose
// if it has any. Write actions are confirmed by the user in the GUI first;
// during them the plugin may write to this connection within its permissions,
// never on read-only connections.
func (s *PluginService) RunAction(ctx context.Context, name, id, option string, ref ObjectRef) (ActionResult, error) {
	m, action, obj, err := s.actionOn(ctx, name, id, ref)
	if err != nil {
		return ActionResult{}, err
	}
	if (action.Choose != "") != (option != "") {
		return ActionResult{}, fmt.Errorf("action %s of plugin %s runs with an option only if it asks for one", id, name)
	}
	s.mu.Lock()
	if _, running := s.changes[name]; running {
		s.mu.Unlock()
		return ActionResult{}, fmt.Errorf("an action of plugin %s is already running; wait for it to finish", name)
	}
	s.changes[name] = []Change{}
	s.mu.Unlock()
	var res struct {
		Message string `json:"message"`
	}
	err = s.host.Call(ctx, m, "action.run", map[string]any{"id": id, "connection": ref.ConnID, "object": obj, "option": option}, &res, ref.ConnID, action.Write)
	s.mu.Lock()
	changes := s.changes[name]
	delete(s.changes, name)
	s.mu.Unlock()
	if changes == nil {
		changes = []Change{}
	}
	if err != nil {
		return ActionResult{Changes: changes}, err
	}
	return ActionResult{Message: res.Message, Changes: changes}, nil
}

func containsPlugin(ms []plugin.Manifest, name string) bool {
	for _, m := range ms {
		if m.Name == name {
			return true
		}
	}
	return false
}

// PluginCommand is a command a plugin adds to the command palette.
type PluginCommand struct {
	Plugin string `json:"plugin"`
	ID     string `json:"id"`
	Title  string `json:"title"`
}

// Commands lists the plugins' commands.
func (s *PluginService) Commands() ([]PluginCommand, error) {
	ms, err := s.active()
	if err != nil {
		return nil, err
	}
	out := []PluginCommand{}
	for _, m := range ms {
		for _, c := range m.Contributes.Commands {
			out = append(out, PluginCommand{Plugin: m.Name, ID: c.ID, Title: c.Title})
		}
	}
	return out, nil
}

// CommandResult is what a command did: a message, or a web page to open.
type CommandResult struct {
	Message string `json:"message"`
	OpenURL string `json:"open_url"` // http or https only
}

// RunCommand runs a plugin command, for the connection in view if any.
func (s *PluginService) RunCommand(ctx context.Context, name, id, connID string) (CommandResult, error) {
	ms, err := s.active()
	if err != nil {
		return CommandResult{}, err
	}
	for _, m := range ms {
		if m.Name != name {
			continue
		}
		var res CommandResult
		if err := s.host.Call(ctx, m, "command.run", map[string]any{"id": id, "connection": connID}, &res, connID, false); err != nil {
			return CommandResult{}, err
		}
		if res.OpenURL != "" {
			u, err := url.Parse(res.OpenURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return CommandResult{}, fmt.Errorf("plugin %s asked to open %q, which is not a web address", name, res.OpenURL)
			}
		}
		return res, nil
	}
	return CommandResult{}, fmt.Errorf("plugin %s is not enabled", name)
}

// pluginAPI is what plugins reach the cluster through (see plugin.API).
type pluginAPI struct{ s *PluginService }

func (a *pluginAPI) record(fieldManager string, ch ...Change) {
	name := strings.TrimPrefix(fieldManager, "theseus-plugin-")
	a.s.mu.Lock()
	if list, running := a.s.changes[name]; running {
		a.s.changes[name] = append(list, ch...)
	}
	a.s.mu.Unlock()
}

func (a *pluginAPI) Resolve(ctx context.Context, connID, resource string) (string, string, error) {
	cl, err := a.s.browse.clients(ctx, connID)
	if err != nil {
		return "", "", err
	}
	r, err := kube.Resolve(cl, resource)
	if err != nil {
		return "", "", err
	}
	return r.GVR.Group, r.GVR.Resource, nil
}

func (a *pluginAPI) Get(ctx context.Context, connID, resource, namespace, name string) (map[string]any, error) {
	return a.s.browse.Object(ctx, ObjectRef{ConnID: connID, Resource: resource, Namespace: namespace, Name: name})
}

func (a *pluginAPI) List(ctx context.Context, connID, resource, namespace, labelSelector string, fields []string) ([]map[string]any, error) {
	_, _, ri, err := a.s.browse.object(ctx, ObjectRef{ConnID: connID, Resource: resource, Namespace: namespace}) // "" is all namespaces
	if err != nil {
		return nil, err
	}
	list, err := ri.List(ctx, metav1.ListOptions{LabelSelector: labelSelector, Limit: maxRows})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list.Items))
	for i := range list.Items {
		sanitize.Object(&list.Items[i], false)
		out = append(out, onlyFields(list.Items[i].Object, fields))
	}
	return out, nil
}

// onlyFields returns the parts of an object at dotted paths, such as
// status.sync.status, or all of it without any. A list of large objects would
// not fit in a message to the plugin.
func onlyFields(obj map[string]any, fields []string) map[string]any {
	if len(fields) == 0 {
		return obj
	}
	out := map[string]any{}
	for _, f := range fields {
		path := strings.Split(f, ".")
		if v, ok, _ := unstructured.NestedFieldNoCopy(obj, path...); ok {
			_ = unstructured.SetNestedField(out, k8sruntime.DeepCopyJSONValue(v), path...) // fails only below a field that is there whole already
		}
	}
	return out
}

func (a *pluginAPI) Patch(ctx context.Context, connID, resource, namespace, name string, patch map[string]any, fieldManager string) (Change, error) {
	if _, err := a.s.browse.writeOptions(connID, false, false); err != nil {
		return Change{}, err
	}
	_, r, ri, err := a.s.browse.object(ctx, ObjectRef{ConnID: connID, Resource: resource, Namespace: namespace, Name: name})
	if err != nil {
		return Change{}, err
	}
	b, err := json.Marshal(patch)
	if err != nil {
		return Change{}, err
	}
	if _, err := ri.Patch(ctx, name, types.MergePatchType, b, metav1.PatchOptions{FieldManager: fieldManager}); err != nil {
		return Change{}, err
	}
	ch := Change{Kind: r.GVK.Kind, Namespace: namespace, Name: name, Action: "patched", Diff: "+" + string(b) + "\n"}
	a.record(fieldManager, ch)
	return ch, nil
}

func (a *pluginAPI) Apply(ctx context.Context, connID, manifest, namespace, fieldManager string) ([]Change, error) {
	o, err := a.s.browse.writeOptions(connID, false, false)
	if err != nil {
		return nil, err
	}
	o.FieldManager = fieldManager
	cl, err := a.s.browse.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	chs, err := kube.Apply(ctx, cl, manifest, namespace, o)
	a.record(fieldManager, chs...)
	return chs, err
}

func (a *pluginAPI) Delete(ctx context.Context, connID, resource, namespace, name, fieldManager string) (Change, error) {
	ch, err := a.s.browse.Delete(ctx, ObjectRef{ConnID: connID, Resource: resource, Namespace: namespace, Name: name})
	if err == nil {
		a.record(fieldManager, ch)
	}
	return ch, err
}

func (a *pluginAPI) ReadOnly(connID string) bool {
	return a.s.browse.checkWritable(connID) != nil
}
