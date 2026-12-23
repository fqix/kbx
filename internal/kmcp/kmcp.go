// Package kmcp offers tools of kubernetes-mcp-server
// (github.com/containers/kubernetes-mcp-server) as Theseus tools: those for
// platforms on top of Kubernetes, which Theseus has no tools of its own for.
//
// Only the tools themselves are used, not that project's server, kubeconfig or
// login. They get a client whose every request passes through guard, which
// applies the policy of the connection, and which reaches the cluster through
// Theseus's local proxy, so they never see real credentials.
package kmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/output"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/kiali"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/kubevirt"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/logs"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/tekton"
	"github.com/containers/kubernetes-mcp-server/pkg/toolsets/traces"
	"github.com/go-logr/logr"
	"github.com/google/jsonschema-go/jsonschema"
	"k8s.io/client-go/rest"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// Tool is one tool of kubernetes-mcp-server under its Theseus name.
type Tool struct {
	Name        string // theseus_ and the original name
	Platform    string // of package policy
	Title       string
	Description string
	Write       bool
	Destructive bool
	Idempotent  bool
	Schema      *jsonschema.Schema // of the arguments, without the connection

	original string
	handler  api.ToolHandlerFunc
}

const prefix = "theseus_"

// Arguments that name a Loki or Tempo instance.
var instanceArgs = map[string][2]string{"loki": {"lokiNamespace", "lokiName"}, "tempo": {"tempoNamespace", "tempoName"}}

// Tools returns the tools of all platforms.
var Tools = sync.OnceValue(func() []Tool {
	ctx := quiet(context.Background())
	tc := api.ToolsetContext{Config: config.New()}
	sets := []struct {
		platform string
		set      api.Toolset
	}{{"tekton", &tekton.Toolset{}}, {"kubevirt", &kubevirt.Toolset{}}, {"kiali", &kiali.Toolset{}}, {"loki", &logs.Toolset{}}, {"tempo", &traces.Toolset{}}}
	var tools []Tool
	for _, s := range sets {
		for _, t := range s.set.GetTools(ctx, tc) {
			is := func(b *bool) bool { return b != nil && *b }
			a := t.Tool.Annotations
			tools = append(tools, Tool{
				Name: prefix + t.Tool.Name, Platform: s.platform, Title: a.Title, Description: t.Tool.Description,
				Write: !is(a.ReadOnlyHint), Destructive: is(a.DestructiveHint), Idempotent: is(a.IdempotentHint),
				Schema: t.Tool.InputSchema, original: t.Tool.Name, handler: t.Handler,
			})
		}
	}
	adapt(tools)
	for i := range tools {
		if tools[i].original == "kiali_manage_istio_config" {
			tools[i].Title = "Change Istio config" // the original is longer than what a question shows
		}
	}
	return tools
})

// adapt makes descriptions and schemas fit: the tools mention each other and
// some of kubernetes-mcp-server's other tools by their original names.
func adapt(tools []Tool) {
	names := []string{"kubernetes-mcp-server pods_log", "theseus_logs", "pods_log", "theseus_logs", "resources_create_or_update", "theseus_apply", "manage_istio_config_read", "theseus_kiali_manage_istio_config_read"}
	for _, t := range tools {
		names = append(names, t.original, t.Name)
	}
	pairs := make([][2]string, 0, len(names)/2)
	for i := 0; i < len(names); i += 2 {
		pairs = append(pairs, [2]string{names[i], names[i+1]})
	}
	// at the same place the replacer takes the first that matches: the longest
	slices.SortStableFunc(pairs, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	names = names[:0]
	for _, p := range pairs {
		names = append(names, p[0], p[1])
	}
	rename := strings.NewReplacer(names...)
	for i := range tools {
		t := &tools[i]
		t.Description = rename.Replace(t.Description)
		if strings.HasSuffix(t.original, "_list_instances") {
			t.Description = fmt.Sprintf("List the %s instances of the cluster: those of the operator, and services found by their labels. "+
				"The other %s tools need the namespace and name of one only when there are several.", t.Platform, t.Platform)
		}
		t.Schema = clone(t.Schema)
		for _, p := range t.Schema.Properties {
			p.Description = rename.Replace(p.Description)
		}
		if t.Platform == "kiali" {
			t.Schema.Properties[kialiNamespace] = &jsonschema.Schema{Type: "string", Description: "Namespace that Kiali runs in; needed only when the cluster has several."}
		}
		if args, ok := instanceArgs[t.Platform]; ok {
			t.Schema.Required = slices.DeleteFunc(t.Schema.Required, func(s string) bool { return s == args[0] || s == args[1] })
			for j, what := range []string{"namespace", "name"} {
				if p := t.Schema.Properties[args[j]]; p != nil {
					p.Description = fmt.Sprintf("The %s of the instance, from theseus_%s_list_instances; needed only when the cluster has several.", what, t.Platform)
				}
			}
		}
	}
}

func clone(s *jsonschema.Schema) *jsonschema.Schema {
	out := &jsonschema.Schema{}
	if s != nil {
		b, err := json.Marshal(s)
		if err == nil {
			err = json.Unmarshal(b, out)
		}
		if err != nil {
			panic("kmcp: schema of a built-in tool: " + err.Error())
		}
	}
	if out.Properties == nil {
		out.Properties = map[string]*jsonschema.Schema{}
	}
	return out
}

// Cluster is the connection a tool works on.
type Cluster struct {
	Connection *model.Connection
	Policy     *policy.Policy
	Clients    *cluster.Clients
	Kubeconfig string // of the connection's local proxy

	// the local proxy's token for services: Loki, Tempo and Kiali are reached
	// with it, so that no answer of theirs can lead a tool past guard
	ServiceToken string
}

// Result is what a tool returned.
type Result struct {
	Text   string
	Images []Image

	// Of a preview: what the call would do. Its last step can be one that has no
	// dry run; the tool was stopped there, and what it does afterwards is unknown.
	Changes []kube.Change
	Blind   string
	Body    string         // of the request that was not sent
	Args    map[string]any // the arguments that Blind does not tell
}

// Image is a picture a tool returned.
type Image struct {
	Data []byte
	MIME string
}

// Run calls the tool. preview has the API server only validate its changes.
func (t *Tool) Run(ctx context.Context, c Cluster, args map[string]any, preview bool) (*Result, error) {
	ctx = api.WithResultBudget(quiet(ctx), sanitize.MaxResponseBytes)
	var kialiService service
	if t.Platform == "kiali" {
		var err error
		if kialiService, err = findKiali(ctx, c.Clients.Kube, args); err != nil {
			return nil, err
		}
		if t.Write && preview {
			// Kiali makes the change itself, and has no dry run
			return kialiChange(kialiService, args), nil
		}
		if t.Write {
			args["confirmed"] = true // the user has; else Kiali may only answer that it is ready to do it
		}
	}
	g := &guard{c: c, mode: reading}
	if t.Write {
		g.mode = writing
		if preview {
			g.mode = previewing
		}
	}
	cl, err := newClient(c, g)
	if err != nil {
		return nil, err
	}
	if t.Platform == "loki" || t.Platform == "tempo" || t.Platform == "kiali" {
		// the clients above keep the other token
		cl.rc = rest.CopyConfig(cl.rc)
		cl.rc.BearerToken = c.ServiceToken
	}
	var services []service
	cfg := config.New()
	switch t.Platform {
	case "loki", "tempo":
		if services, err = findServices(ctx, c.Clients.Kube, t.Platform); err != nil {
			return nil, err
		}
		if strings.HasSuffix(t.original, "_list_instances") && !cl.serves(operated[t.Platform]) {
			return &Result{Text: listServices(t.Platform, services)}, nil
		}
		if ctx, err = t.withBackend(ctx, cl, args, services); err != nil {
			return nil, err
		}
	case "kiali":
		if cfg, err = kialiConfig(ctx, c, cl.rc, kialiService); err != nil {
			return nil, err
		}
	}
	res, err := t.handler(api.ToolHandlerParams{
		Context: ctx, Config: cfg, KubernetesClient: cl, Request: arguments(args),
		ListOutput: output.Yaml, Elicitor: noQuestions{},
	})
	if err == nil && res != nil {
		err = res.Error
	}
	out := &Result{Changes: g.changes, Blind: g.blind, Body: g.body, Args: args}
	if g.blind != "" {
		return out, nil // the error is the guard's
	}
	if err != nil {
		if pe, ok := errors.AsType[*policy.Error](err); ok {
			return nil, pe
		}
		if len(g.changes) > 0 && !preview {
			return nil, fmt.Errorf("%w\nthe change is only partly done: %s", err, done(g.changes))
		}
		return nil, err
	}
	if res == nil {
		return out, nil
	}
	out.Text = res.Content
	for _, b := range res.ContentBlocks {
		if b.IsText() {
			out.Text += b.Text() + "\n"
		} else {
			out.Images = append(out.Images, Image{Data: b.Data, MIME: b.MIMEType})
		}
	}
	if strings.HasSuffix(t.original, "_list_instances") {
		out.Text = "Run by the operator:\n" + out.Text + "\n" + listServices(t.Platform, services)
	}
	return out, nil
}

func done(changes []kube.Change) string {
	var parts []string
	for _, c := range changes {
		parts = append(parts, c.Kind+"/"+c.Name+" "+c.Action)
	}
	return strings.Join(parts, ", ")
}

type arguments map[string]any

func (a arguments) GetArguments() map[string]any { return a }

// noQuestions is for tools that want to ask the user something themselves.
type noQuestions struct{}

func (noQuestions) Elicit(context.Context, *api.ElicitParams) (*api.ElicitResult, error) {
	return nil, api.ErrElicitationNotSupported
}

// quiet keeps the tools from logging: they write queries and addresses to standard error.
func quiet(ctx context.Context) context.Context { return logr.NewContext(ctx, logr.Discard()) }
