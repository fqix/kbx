// Package plugin runs Theseus plugins: separate programs, in any language, that
// add details panels, actions and commands for the user's own resources. A
// plugin talks JSON-RPC 2.0 over its stdin and stdout, one message per line.
// It never sees credentials: it reads and writes the cluster only by asking
// Theseus, which allows the resources its manifest lists and the user approved,
// refuses writes on production connections and masks Secret values.
// See docs/plugins.md.
package plugin

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ManifestFile is the manifest's name in a plugin's folder.
const ManifestFile = "theseus-plugin.json"

// Manifest describes a plugin.
type Manifest struct {
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	Description string      `json:"description"`
	Command     []string    `json:"command"` // program and arguments; a relative program is in the plugin's folder
	Permissions Permissions `json:"permissions"`
	Contributes Contributes `json:"contributes"`
	TimeoutSecs int         `json:"timeout_secs,omitempty"` // per call; default 30, max 300
}

// Permissions are what a plugin may do through Theseus: resources as
// "group/resource" ("pods" for the core group, "*" for any).
type Permissions struct {
	Read  []string `json:"read"`
	Write []string `json:"write"`
}

// Contributes is what a plugin adds to Theseus.
type Contributes struct {
	Details  []DetailsContribution `json:"details"`
	Actions  []ActionContribution  `json:"actions"`
	Commands []CommandContribution `json:"commands"`
	Pages    []PageContribution    `json:"pages"`
}

// DetailsContribution adds a panel to the details of objects of a kind.
type DetailsContribution struct {
	Group string `json:"group"` // "" for the core group
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

// ActionContribution adds an action on objects of a kind.
type ActionContribution struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Group string `json:"group"`
	Kind  string `json:"kind"`
	Write bool   `json:"write"` // it changes the cluster: Theseus asks before running it
	// Choose says what the user chooses before the action runs, such as a version;
	// the plugin lists what there is in action.options. "" for nothing.
	Choose string `json:"choose,omitempty"`
}

// CommandContribution adds a command to the command palette.
type CommandContribution struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// PageContribution adds a page to the sidebar of the connections that have a resource.
type PageContribution struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Resource string `json:"resource"` // what the page is about, written like a permission: group/resource
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ReadManifest reads and checks a plugin folder's manifest.
func ReadManifest(dir string) (Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return Manifest{}, fmt.Errorf("read %s: %w", ManifestFile, err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", ManifestFile, err)
	}
	return m, m.validate()
}

func (m Manifest) validate() error {
	if !nameRE.MatchString(m.Name) {
		return fmt.Errorf("plugin name %q must be lowercase letters, digits and dashes", m.Name)
	}
	if len(m.Command) == 0 || m.Command[0] == "" {
		return errors.New("the manifest names no command")
	}
	if strings.Contains(m.Command[0], "..") {
		return errors.New("the command must not leave the plugin's folder")
	}
	ids := map[string]bool{}
	for _, a := range m.Contributes.Actions {
		if a.ID == "" || a.Kind == "" || ids["a:"+a.ID] {
			return fmt.Errorf("action %q needs a unique id and a kind", a.ID)
		}
		ids["a:"+a.ID] = true
		if a.Write && len(m.Permissions.Write) == 0 {
			return fmt.Errorf("action %q writes but the plugin asks for no write permission", a.ID)
		}
	}
	for _, c := range m.Contributes.Commands {
		if c.ID == "" || ids["c:"+c.ID] {
			return fmt.Errorf("command %q needs a unique id", c.ID)
		}
		ids["c:"+c.ID] = true
	}
	for _, d := range m.Contributes.Details {
		if d.Kind == "" {
			return errors.New("a details panel needs a kind")
		}
	}
	for _, p := range m.Contributes.Pages {
		if p.ID == "" || p.Title == "" || ids["p:"+p.ID] {
			return fmt.Errorf("page %q needs a unique id and a title", p.ID)
		}
		ids["p:"+p.ID] = true
		group, resource := SplitResource(p.Resource)
		if resource == "" || strings.Contains(p.Resource, "*") {
			return fmt.Errorf("page %q needs the resource it is about", p.ID)
		}
		if !m.CanRead(group, resource) {
			return fmt.Errorf("page %q is about %s but the plugin does not ask to read it", p.ID, p.Resource)
		}
	}
	return nil
}

// PermissionsHash fingerprints the permissions, so a plugin whose new version
// asks for more is approved again.
func (m Manifest) PermissionsHash() string {
	p := Permissions{Read: slices.Clone(m.Permissions.Read), Write: slices.Clone(m.Permissions.Write)}
	slices.Sort(p.Read)
	slices.Sort(p.Write)
	b, _ := json.Marshal(p)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// CanRead reports whether the plugin may read a resource of a group.
func (m Manifest) CanRead(group, resource string) bool {
	return allows(m.Permissions.Read, group, resource)
}

// SplitResource splits "group/resource"; "pods" is of the core group.
func SplitResource(s string) (group, resource string) {
	if g, r, ok := strings.Cut(s, "/"); ok {
		return g, r
	}
	return "", s
}

// allows reports whether a permission list covers a resource of a group.
func allows(list []string, group, resource string) bool {
	for _, p := range list {
		if p == "*" {
			return true
		}
		g, r := SplitResource(p)
		if (g == group || g == "*") && (r == resource || r == "*") {
			return true
		}
	}
	return false
}
