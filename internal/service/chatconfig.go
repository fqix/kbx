package service

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fqix/kbx/internal/chat"
	"github.com/fqix/kbx/internal/kube"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/policy"
	"github.com/fqix/kbx/internal/store"
)

// The settings of the AI chat: model services, permissions, rules.

const defaultChatRetries = 2

// ChatSettingsView is the AI chat settings page's data.
type ChatSettingsView struct {
	Settings             model.ChatSettings `json:"settings"` // Configs is empty: see the next field
	Configs              []ChatConfigView   `json:"configs"`
	Active               string             `json:"active"` // ID of the config that answers; "" when there is none
	Connections          []ConnRef          `json:"connections"`
	DefaultClusterScoped []string           `json:"default_cluster_scoped"`
	DefaultModel         string             `json:"default_model"`    // of the Anthropic API
	DefaultBaseURL       string             `json:"default_base_url"` // of the OpenAI-compatible API
	DefaultPrompt        string             `json:"default_prompt"`   // the built-in system prompt
	DefaultSteps         int                `json:"default_steps"`
	DefaultRetries       int                `json:"default_retries"`
}

// ChatConfigView is a model service without its secrets.
type ChatConfigView struct {
	model.ChatConfig
	Agent   bool     `json:"agent"`             // an agent CLI
	Found   string   `json:"found,omitempty"`   // where the agent CLI is; empty when it was not found
	Ready   bool     `json:"ready"`             // it can be used
	HasKey  bool     `json:"has_key"`           // a key is stored
	Headers []string `json:"headers,omitempty"` // names of the stored headers
	Env     []string `json:"env,omitempty"`     // names of the stored variables
	Image   bool     `json:"image"`             // images can be attached
}

// chatConfigs lists the configs, with the agent CLIs that are on this computer
// or that the user has set up first.
func (s *ChatService) chatConfigs(c *model.ChatSettings) []model.ChatConfig {
	var out []model.ChatConfig
	for _, a := range chat.Agents {
		conf := model.ChatConfig{ID: a.ID, Kind: a.ID}
		if i := slices.IndexFunc(c.Configs, func(x model.ChatConfig) bool { return x.ID == a.ID }); i >= 0 {
			conf = c.Configs[i]
		}
		conf.Name = a.Name
		out = append(out, conf)
	}
	for _, conf := range c.Configs {
		if !isAgent(conf.Kind) {
			out = append(out, conf)
		}
	}
	return out
}

// activeConfig returns the config that answers: the one the user picked, else
// the first that can be used.
func (s *ChatService) activeConfig(c *model.ChatSettings) (model.ChatConfig, bool) {
	var first *model.ChatConfig
	for _, conf := range s.chatConfigs(c) {
		if conf.ID == c.Active {
			return conf, true
		}
		if first == nil && (agentPath(s.core.opts.Home, conf) != "" || !isAgent(conf.Kind)) {
			first = &conf
		}
	}
	if first == nil {
		return model.ChatConfig{}, false
	}
	return *first, true
}

func isAgent(kind string) bool {
	return slices.ContainsFunc(chat.Agents, func(a chat.Agent) bool { return a.ID == kind })
}

// agentPath returns the executable of an agent CLI, or "".
func agentPath(home string, conf model.ChatConfig) string {
	if !isAgent(conf.Kind) {
		return ""
	}
	if conf.Path != "" {
		p := expandUserHome(home, conf.Path)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			return ""
		}
		return p
	}
	return chat.FindAgent(home, conf.Kind)
}

// Settings returns the AI chat settings.
func (s *ChatService) Settings() (ChatSettingsView, error) {
	cfg, err := s.core.load()
	if err != nil {
		return ChatSettingsView{}, err
	}
	out := ChatSettingsView{
		Settings:             cfg.Chat,
		Connections:          connRefs(cfg),
		DefaultClusterScoped: policy.DefaultClusterScoped,
		DefaultModel:         chat.DefaultAnthropicModel,
		DefaultBaseURL:       chat.DefaultOpenAIBaseURL,
		DefaultPrompt:        defaultChatPrompt,
		DefaultSteps:         chat.DefaultSteps,
		DefaultRetries:       defaultChatRetries,
	}
	out.Settings.Configs = nil
	for _, conf := range s.chatConfigs(&cfg.Chat) {
		v := ChatConfigView{ChatConfig: conf, Agent: isAgent(conf.Kind), HasKey: conf.KeyRef != "", Image: conf.Kind != "agy"}
		v.Found = agentPath(s.core.opts.Home, conf)
		switch {
		case v.Agent:
			v.Ready = v.Found != ""
		case conf.Kind == model.ChatAnthropic:
			v.Ready = v.HasKey
		default:
			v.Ready = conf.Model != ""
		}
		v.Headers, v.Env = s.secretNames(conf.HeadersRef), s.secretNames(conf.EnvRef)
		out.Configs = append(out.Configs, v)
	}
	if conf, ok := s.activeConfig(&cfg.Chat); ok {
		out.Active = conf.ID
	}
	return out, nil
}

// SaveSettings stores the chat's settings other than its configs.
func (s *ChatService) SaveSettings(in model.ChatSettings) error {
	if in.SystemPrompt = strings.TrimSpace(in.SystemPrompt); in.SystemPrompt == defaultChatPrompt {
		in.SystemPrompt = "" // follow later versions of the built-in one
	}
	if in.MaxSteps != 0 && (in.MaxSteps < 5 || in.MaxSteps > 500) {
		return errors.New("the number of steps must be between 5 and 500")
	}
	if in.MaxRetries != nil && (*in.MaxRetries < 0 || *in.MaxRetries > 10) {
		return errors.New("the number of retries must be between 0 and 10")
	}
	for i := range in.Templates {
		t := &in.Templates[i]
		if t.Name, t.Content = strings.TrimSpace(t.Name), strings.TrimSpace(t.Content); t.Name == "" || t.Content == "" {
			return errors.New("a template needs a name and text")
		}
		if t.ID == "" {
			t.ID = string(store.NewSecretRef())
		}
	}
	in.SkillsDir = strings.TrimSpace(in.SkillsDir)
	cleanConnPolicies(in.Connections)
	return s.core.update(func(cfg *store.Config) error {
		for _, id := range slices.Concat(in.AllowedConnections, in.WritableConnections) {
			if findIndex(cfg, id) < 0 {
				return fmt.Errorf("unknown connection %q", id)
			}
		}
		for id := range in.Connections {
			if findIndex(cfg, id) < 0 {
				delete(in.Connections, id)
			}
		}
		in.Configs, in.Active = cfg.Chat.Configs, cfg.Chat.Active
		cfg.Chat = in
		return nil
	})
}

// ChatKey is a change to a stored API key.
type ChatKey struct {
	Value  string `json:"value,omitempty"`  // a new key; empty keeps the stored one
	Remove bool   `json:"remove,omitempty"` // delete the stored one
}

// ChatPair is a header or an environment variable.
type ChatPair struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
	Keep  bool   `json:"keep,omitempty"` // keep the stored value
}

// ChatConfigInput is a config as edited by the user. Its refs are ignored: the
// secrets come in the other fields.
type ChatConfigInput struct {
	Config  model.ChatConfig `json:"config"`
	Key     ChatKey          `json:"key"`
	Headers []ChatPair       `json:"headers,omitempty"`
	Env     []ChatPair       `json:"env,omitempty"`
}

// chatSecrets are the secret parts of a config.
type chatSecrets struct {
	key          string
	headers, env map[string]string
}

func (s *ChatService) secrets(c model.ChatConfig) (chatSecrets, error) {
	var out chatSecrets
	read := func(ref model.SecretRef) ([]byte, error) {
		if ref == "" {
			return nil, nil
		}
		if err := s.core.secretsAvailable(); err != nil {
			return nil, err
		}
		b, err := s.core.opts.Store.GetSecret(ref)
		if err != nil {
			return nil, fmt.Errorf("read the credentials of %s: %w", c.Name, err)
		}
		return b, nil
	}
	b, err := read(c.KeyRef)
	if err != nil {
		return out, err
	}
	out.key = string(b)
	for _, m := range []struct {
		ref model.SecretRef
		to  *map[string]string
	}{{c.HeadersRef, &out.headers}, {c.EnvRef, &out.env}} {
		if b, err = read(m.ref); err != nil {
			return out, err
		}
		if b != nil {
			if err := json.Unmarshal(b, m.to); err != nil {
				return out, fmt.Errorf("read the credentials of %s: %w", c.Name, err)
			}
		}
	}
	return out, nil
}

func (s *ChatService) secretNames(ref model.SecretRef) []string {
	sec, err := s.secrets(model.ChatConfig{HeadersRef: ref})
	if err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(sec.headers))
}

// apply returns the secrets after the user's edits.
func (in *ChatConfigInput) apply(old chatSecrets) (chatSecrets, error) {
	out := chatSecrets{key: old.key}
	if v := strings.TrimSpace(in.Key.Value); v != "" {
		out.key = v
	} else if in.Key.Remove {
		out.key = ""
	}
	pairs := func(list []ChatPair, old map[string]string, check func(string) error) (map[string]string, error) {
		m := map[string]string{}
		for _, p := range list {
			name := strings.TrimSpace(p.Name)
			if err := check(name); err != nil {
				return nil, err
			}
			if _, dup := m[name]; dup {
				return nil, fmt.Errorf("%s is there twice", name)
			}
			if m[name] = p.Value; p.Keep {
				m[name] = old[name]
			}
			if strings.ContainsAny(m[name], "\r\n\x00") {
				return nil, fmt.Errorf("the value of %s must be one line", name)
			}
		}
		return m, nil
	}
	var err error
	if out.headers, err = pairs(in.Headers, old.headers, checkHeaderName); err != nil {
		return out, err
	}
	out.env, err = pairs(in.Env, old.env, checkEnvName)
	return out, err
}

var (
	headerNameRE = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	envNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// headers kbx sets itself
	reservedHeaders = []string{"authorization", "content-type", "content-length", "host", "connection", "transfer-encoding"}
)

func checkHeaderName(name string) error {
	if !headerNameRE.MatchString(name) {
		return fmt.Errorf("invalid header name %q", name)
	}
	if slices.Contains(reservedHeaders, strings.ToLower(name)) {
		return fmt.Errorf("the header %s is set by kbx", name)
	}
	return nil
}

// checkEnvName also refuses the variables that hold an agent's limits.
func checkEnvName(name string) error {
	if !envNameRE.MatchString(name) {
		return fmt.Errorf("invalid variable name %q", name)
	}
	upper := strings.ToUpper(name)
	if upper == "PATH" || upper == "PWD" || strings.HasPrefix(upper, "KBX_") || strings.HasPrefix(upper, "OPENCODE_") || upper == "MCP_TOOL_TIMEOUT" {
		return fmt.Errorf("the variable %s is set by kbx", name)
	}
	return nil
}

func (s *ChatService) checkConfig(c *model.ChatConfig) error {
	for _, f := range []*string{&c.Name, &c.Model, &c.Effort, &c.BaseURL, &c.ProxyURL, &c.Path} {
		*f = strings.TrimSpace(*f)
	}
	switch {
	case isAgent(c.Kind):
		if c.Path != "" && agentPath(s.core.opts.Home, *c) == "" {
			return fmt.Errorf("there is no file %s", c.Path)
		}
	case c.Kind != model.ChatAnthropic && c.Kind != model.ChatOpenAI:
		return fmt.Errorf("unknown model service %q", c.Kind)
	case c.Name == "":
		return errors.New("a name is required")
	}
	if c.BaseURL != "" && !isURL(c.BaseURL, "http", "https") {
		return fmt.Errorf("invalid base URL %q: it must start with http:// or https://", c.BaseURL)
	}
	if c.ProxyURL != "" && !isURL(c.ProxyURL, "http", "https", "socks5") {
		return fmt.Errorf("invalid proxy %q: it must start with http://, https:// or socks5://", c.ProxyURL)
	}
	if c.Window < 0 || c.Window > 0 && c.Window < 8000 {
		return errors.New("the context window must be at least 8000 tokens")
	}
	if c.MaxOutput < 0 || c.MaxOutput > 1_000_000 {
		return errors.New("the output limit is out of range")
	}
	return nil
}

func isURL(raw string, schemes ...string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host != "" && slices.Contains(schemes, u.Scheme)
}

// storedConfig returns the stored state of a config, or a new one.
func storedConfig(c *model.ChatSettings, id string) (int, model.ChatConfig) {
	i := slices.IndexFunc(c.Configs, func(x model.ChatConfig) bool { return x.ID == id })
	if id == "" || i < 0 {
		return -1, model.ChatConfig{}
	}
	return i, c.Configs[i]
}

// SaveConfig adds (empty ID) or changes a config and returns its ID.
func (s *ChatService) SaveConfig(in ChatConfigInput) (string, error) {
	c := in.Config
	if err := s.checkConfig(&c); err != nil {
		return "", err
	}
	if isAgent(c.Kind) {
		c.ID = c.Kind
	}
	var obsolete []model.SecretRef
	err := s.core.update(func(cfg *store.Config) error {
		i, old := storedConfig(&cfg.Chat, c.ID)
		if i < 0 && c.ID != "" && !isAgent(c.ID) {
			return errors.New("this model service does not exist any more")
		}
		for _, o := range s.chatConfigs(&cfg.Chat) {
			if o.ID != c.ID && o.Name == c.Name {
				return fmt.Errorf("there is already a model service named %q", c.Name)
			}
		}
		before, err := s.secrets(old)
		if err != nil && (old.KeyRef != "" || old.HeadersRef != "" || old.EnvRef != "") {
			return err
		}
		after, err := in.apply(before)
		if err != nil {
			return err
		}
		put := func(old model.SecretRef, was, now string) (model.SecretRef, error) {
			if was == now {
				return old, nil
			}
			obsolete = append(obsolete, old)
			if now == "" {
				return "", nil
			}
			if err := s.core.secretsAvailable(); err != nil {
				return "", err
			}
			ref := store.NewSecretRef()
			return ref, s.core.opts.Store.PutSecret(ref, []byte(now))
		}
		if c.KeyRef, err = put(old.KeyRef, before.key, after.key); err != nil {
			return err
		}
		if c.HeadersRef, err = put(old.HeadersRef, pairsJSON(before.headers), pairsJSON(after.headers)); err != nil {
			return err
		}
		if c.EnvRef, err = put(old.EnvRef, pairsJSON(before.env), pairsJSON(after.env)); err != nil {
			return err
		}
		if i >= 0 {
			cfg.Chat.Configs[i] = c
			return nil
		}
		if c.ID == "" {
			c.ID = string(store.NewSecretRef())
		}
		cfg.Chat.Configs = append(cfg.Chat.Configs, c)
		if cfg.Chat.Active == "" && !isAgent(c.Kind) {
			cfg.Chat.Active = c.ID // what the user has just set up is what they want to use
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	s.core.deleteSecrets(obsolete) // only once the config no longer refers to them
	return c.ID, nil
}

func pairsJSON(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	b, _ := json.Marshal(m)
	return string(b)
}

// DeleteConfig deletes a config; that of an agent CLI goes back to the defaults.
func (s *ChatService) DeleteConfig(id string) error {
	var old model.ChatConfig
	err := s.core.update(func(cfg *store.Config) error {
		var i int
		if i, old = storedConfig(&cfg.Chat, id); i >= 0 {
			cfg.Chat.Configs = slices.Delete(cfg.Chat.Configs, i, i+1)
		}
		if cfg.Chat.Active == id && !isAgent(id) {
			cfg.Chat.Active = ""
		}
		return nil
	})
	if err == nil {
		s.core.deleteSecrets([]model.SecretRef{old.KeyRef, old.HeadersRef, old.EnvRef})
	}
	return err
}

// SetActive picks the config that answers, its model and reasoning effort;
// empty ones mean the default.
func (s *ChatService) SetActive(id, modelName, effort string) error {
	return s.core.update(func(cfg *store.Config) error {
		i, _ := storedConfig(&cfg.Chat, id)
		if i < 0 {
			if !isAgent(id) {
				return errors.New("this model service does not exist any more")
			}
			cfg.Chat.Configs = append(cfg.Chat.Configs, model.ChatConfig{ID: id, Kind: id})
			i = len(cfg.Chat.Configs) - 1
		}
		cfg.Chat.Configs[i].Model, cfg.Chat.Configs[i].Effort = strings.TrimSpace(modelName), effort
		cfg.Chat.Active = id
		return nil
	})
}

// endpoint is how to reach a config's model. edits are the user's unsaved
// changes of it, or nil.
func (s *ChatService) endpoint(settings *model.ChatSettings, c model.ChatConfig, edits *ChatConfigInput) (chat.Endpoint, error) {
	ep := chat.Endpoint{BaseURL: c.BaseURL, Model: c.Model, Effort: c.Effort, MaxOutput: c.MaxOutput, Window: c.Window, Retries: defaultChatRetries}
	if settings.MaxRetries != nil {
		ep.Retries = *settings.MaxRetries
	}
	sec, err := s.secrets(c)
	if err != nil {
		return ep, err
	}
	if edits != nil {
		if sec, err = edits.apply(sec); err != nil {
			return ep, err
		}
	}
	ep.Key, ep.Headers = sec.key, sec.headers
	for _, k := range slices.Sorted(maps.Keys(sec.env)) {
		ep.Env = append(ep.Env, k+"="+sec.env[k])
	}
	if c.ProxyURL != "" || c.SkipTLSVerify {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.IdleConnTimeout = 30 * time.Second // the transport is dropped after the answer
		if c.ProxyURL != "" {
			u, err := url.Parse(c.ProxyURL)
			if err != nil {
				return ep, fmt.Errorf("invalid proxy: %w", err)
			}
			tr.Proxy = http.ProxyURL(u)
		}
		if c.SkipTLSVerify {
			tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // the user's choice, for a service with a private certificate
		}
		ep.HTTP = &http.Client{Transport: tr}
	}
	return ep, nil
}

// draft resolves a config as edited by the user, which may not be saved yet.
func (s *ChatService) draft(in ChatConfigInput) (model.ChatConfig, chat.Endpoint, *store.Config, error) {
	c := in.Config
	cfg, err := s.core.load()
	if err != nil {
		return c, chat.Endpoint{}, nil, err
	}
	if c.Name == "" {
		c.Name = "the model service"
	}
	if err := s.checkConfig(&c); err != nil {
		return c, chat.Endpoint{}, nil, err
	}
	_, old := storedConfig(&cfg.Chat, c.ID)
	c.KeyRef, c.HeadersRef, c.EnvRef = old.KeyRef, old.HeadersRef, old.EnvRef
	ep, err := s.endpoint(&cfg.Chat, c, &in)
	return c, ep, cfg, err
}

// Models lists the models of a config as edited by the user.
func (s *ChatService) Models(ctx context.Context, in ChatConfigInput) ([]chat.Model, error) {
	c, ep, _, err := s.draft(in)
	if err != nil {
		return nil, err
	}
	if !isAgent(c.Kind) {
		return chat.Models(ctx, c.Kind, ep)
	}
	bin := agentPath(s.core.opts.Home, c)
	if bin == "" {
		return nil, fmt.Errorf("%s was not found on this computer", c.Kind)
	}
	return chat.AgentModels(ctx, s.core.opts.Home, c.Kind, bin, ep.Env)
}

// ChatTest is the result of trying a config.
type ChatTest struct {
	OK    bool   `json:"ok"`
	Text  string `json:"text"` // what the model said, or the error
	Ms    int64  `json:"ms"`
	Model string `json:"model,omitempty"`
}

const chatTestTimeout = 90 * time.Second

// TestConfig has the model of a config, as edited by the user, say something.
func (s *ChatService) TestConfig(ctx context.Context, in ChatConfigInput) (ChatTest, error) {
	c, ep, cfg, err := s.draft(in)
	if err != nil {
		return ChatTest{Text: err.Error()}, nil
	}
	if len(in.Config.Model) == 0 && c.Kind == model.ChatAnthropic {
		ep.Model = chat.DefaultAnthropicModel
	}
	cfg.Chat.Configs = nil
	plan, err := s.plan.MCPServer(s.core.opts.Version)
	if err != nil {
		return ChatTest{}, err
	}
	tools, err := newChatTools(plan, s.core.opts.Version, func(ChatEvent) {})
	if err != nil {
		return ChatTest{}, err
	}
	probe := &chatSession{tools: tools}
	defer probe.close()
	settings := model.ChatSettings{SystemPrompt: "This is a connection test. Answer with one word and use no tools."}
	if err := s.openConv(probe, &settings, c); err != nil {
		return ChatTest{Text: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, chatTestTimeout)
	defer cancel()
	start := time.Now()
	var said strings.Builder
	err = probe.conv.Send(ctx, ep, chat.Message{Text: "Say ok."}, chat.Handler{
		OnText:   func(t string) { said.WriteString(t) },
		CallTool: tools.call,
	})
	res := ChatTest{OK: err == nil, Text: strings.TrimSpace(said.String()), Ms: time.Since(start).Milliseconds(), Model: ep.Model}
	if err != nil {
		res.Text = err.Error()
	}
	return res, nil
}

// ChatObject is an object a message can refer to as @resource/namespace/name.
type ChatObject struct {
	Resource  string `json:"resource"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// chatObjectTypes are the resource types offered after @.
var chatObjectTypes = []string{
	"pods", "deployments", "statefulsets", "daemonsets", "jobs", "cronjobs",
	"services", "ingresses", "configmaps", "persistentvolumeclaims", "nodes",
}

// Objects lists the objects of a connection that a message can refer to: only
// what the chat may read. Types that cannot be listed are left out.
func (s *ChatService) Objects(ctx context.Context, connID string) ([]ChatObject, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	conn, ok := cfg.Connection(connID)
	if !ok {
		return nil, errNotFound
	}
	pol := policy.NewFor(cfg.Chat.Policy(false), chatClient)
	if err := pol.CheckConnection(conn); err != nil {
		return nil, err
	}
	cl, err := s.browse.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	found := make([][]ChatObject, len(chatObjectTypes))
	errs := make([]error, len(chatObjectTypes))
	done := make(chan struct{})
	for i, name := range chatObjectTypes {
		go func() {
			defer func() { done <- struct{}{} }()
			r, err := kube.Resolve(cl, name)
			if err != nil {
				errs[i] = err
				return
			}
			namespaces := []string{""}
			if limited := cfg.Chat.Connections[connID].Namespaces; r.Namespaced && len(limited) > 0 {
				namespaces = limited
			}
			for _, ns := range namespaces {
				if pol.CheckResource(conn, policy.Resource{Resource: r.GVR.Resource, Group: r.GVR.Group, Namespaced: r.Namespaced}, ns) != nil {
					continue
				}
				tbl, err := kube.FetchTable(ctx, cl, r, ns, "", kube.ListOptions{Limit: maxRows})
				if err != nil {
					errs[i] = err
					continue
				}
				for _, row := range tbl.Rows {
					namespace, obj := kube.RowMeta(row)
					found[i] = append(found[i], ChatObject{Resource: name, Namespace: namespace, Name: obj})
				}
			}
		}()
	}
	for range chatObjectTypes {
		<-done
	}
	out := slices.Concat(found...)
	if len(out) == 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}
