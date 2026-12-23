package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/store"
)

// scalable is a cluster with a Deployment; writes counts the changes that are no dry run.
func scalable(t *testing.T, writes *atomic.Int32) *store.Config {
	const path = "/apis/apps/v1/namespaces/default/deployments/web"
	replicas := 1
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		"/api":          answer(`{"kind":"APIVersions","versions":["v1"]}`),
		"/api/v1":       answer(`{"kind":"APIResourceList","groupVersion":"v1","resources":[]}`),
		"/apis":         answer(`{"kind":"APIGroupList","groups":[{"name":"apps","versions":[{"groupVersion":"apps/v1","version":"v1"}],"preferredVersion":{"groupVersion":"apps/v1","version":"v1"}}]}`),
		"/apis/apps/v1": answer(`{"kind":"APIResourceList","groupVersion":"apps/v1","resources":[{"name":"deployments","singularName":"deployment","namespaced":true,"kind":"Deployment","verbs":["get","patch","update"]},{"name":"deployments/scale","namespaced":true,"group":"autoscaling","version":"v1","kind":"Scale","verbs":["get","patch","update"]}]}`),
		path:            answer(`{"kind":"Deployment","apiVersion":"apps/v1","metadata":{"name":"web","namespace":"default"},"spec":{"replicas":1}}`),
		path + "/scale": func(r *http.Request) (int, string) {
			n := replicas
			if r.Method != http.MethodGet {
				n = 3
				if r.URL.Query().Get("dryRun") == "" {
					writes.Add(1)
					replicas = n
				}
			}
			return 200, fmt.Sprintf(`{"kind":"Scale","apiVersion":"autoscaling/v1","metadata":{"name":"web","namespace":"default"},"spec":{"replicas":%d},"status":{"replicas":%d}}`, n, n)
		},
	})
	cfg.MCP.Mode, cfg.MCP.AllowedTools = model.MCPReadWrite, policy.AllTools
	return cfg
}

// client connects a client that answers questions with action; "" cannot be asked.
func client(t *testing.T, s *Server, action string, questions *[]string) *mcp.ClientSession {
	t.Helper()
	ms, err := s.MCPServer("test")
	if err != nil {
		t.Fatal(err)
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := ms.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	o := &mcp.ClientOptions{}
	if action != "" {
		o.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			*questions = append(*questions, req.Params.Message)
			return &mcp.ElicitResult{Action: action, Content: map[string]any{}}, nil
		}
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, o).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func TestConfirm(t *testing.T) {
	args := map[string]any{"connection": "dev", "name": "web", "namespace": "default", "replicas": 3}
	for name, c := range map[string]struct {
		action   string // of the user; "" is a client that cannot ask
		dryRun   bool
		skip     bool // the user turned the question off
		confirms bool // the chat, which asks itself
		want     string
		asked    int
		writes   int32
	}{
		"accepted":              {action: "accept", want: "scaled", asked: 1, writes: 1},
		"declined":              {action: "decline", want: "the user declined", asked: 1},
		"dismissed":             {action: "cancel", want: "the user did not answer", asked: 1},
		"cannot ask":            {want: "cannot ask them"},
		"dry run is not asked":  {action: "accept", dryRun: true, want: "dry run"},
		"turned off":            {skip: true, want: "scaled", writes: 1},
		"asked by the embedder": {confirms: true, want: "scaled", writes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			var writes atomic.Int32
			cfg := scalable(t, &writes)
			cfg.MCP.SkipConfirm = c.skip
			s := New(Options{Config: staticConfig{cfg}, Secrets: staticSecrets("t"), ConfirmsWrites: c.confirms})
			t.Cleanup(s.Close)
			var questions []string
			cs := client(t, s, c.action, &questions)
			in := map[string]any{"dry_run": c.dryRun}
			for k, v := range args {
				in[k] = v
			}
			out, isErr := callText(t, cs, "theseus_scale", in)
			if !strings.Contains(out, c.want) || len(questions) != c.asked || writes.Load() != c.writes || isErr != (c.writes == 0 && !c.dryRun) {
				t.Errorf("got %q (error %v), %d questions, %d writes", out, isErr, len(questions), writes.Load())
			}
			if c.asked > 0 && (questions[0] != "Theseus on dev: Scale?\nDeployment/web in default: scaled | -spec.replicas: 1 | +spec.replicas: 3") {
				t.Errorf("the question does not show the change: %s", questions[0])
			}
		})
	}
}

// The question shows the whole command, or says that it does not: no part of it
// can pass for the unchanged lines of a diff.
func TestConfirmExec(t *testing.T) {
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		"/api/v1/namespaces/default/pods/p": answer(`{"kind":"Pod","apiVersion":"v1","metadata":{"name":"p","namespace":"default"},"spec":{"containers":[{"name":"c"}]},"status":{"containerStatuses":[{"name":"c","state":{"running":{}}}]}}`),
	})
	cfg.MCP.Mode, cfg.MCP.AllowedTools = model.MCPReadWrite, policy.AllTools
	s := New(Options{Config: staticConfig{cfg}, Secrets: staticSecrets("t")})
	t.Cleanup(s.Close)
	var questions []string
	cs := client(t, s, "decline", &questions)
	for _, script := range []string{"id", "ls\n@@ x\n rm -rf /data", "ls\n@@ -1 +1 @@\n a\n b\n c\n rm -rf /data"} {
		questions = nil
		callText(t, cs, "theseus_exec", map[string]any{"connection": "dev", "namespace": "default", "pod": "p", "command": []string{"sh", "-c", script}})
		lines := strings.Split(questions[0], "\n")
		visible := strings.Join(lines[:min(len(lines), 1+confirmLines)], "\n")
		if script == "id" && questions[0] != "Theseus on dev: Run a command in a container?\nin container c of pod default/p: sh -c id" {
			t.Errorf("question %q", questions[0])
		}
		if strings.Contains(script, "rm -rf") && !strings.Contains(visible, "rm -rf /data") && !strings.Contains(visible, "NOT ALL SHOWN") {
			t.Errorf("a part of the command is hidden:\n%s", questions[0])
		}
		if !strings.Contains(strings.ReplaceAll(questions[0], "\n", ""), strings.ReplaceAll(strings.TrimPrefix(script, "ls\n"), "\n", "")) {
			t.Errorf("the whole command is nowhere in the question:\n%s", questions[0])
		}
	}
}

// An answer counts once, for the call it was asked about.
func TestAnswered(t *testing.T) {
	s := &Server{}
	req := func(token, action string) *mcp.CallToolRequest {
		return &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{RequestState: token, InputResponses: mcp.InputResponseMap{confirmID: &mcp.ElicitResult{Action: action}}}}
	}
	token := s.ask("a")
	if err := s.answered(req(token, "accept"), "a"); err != nil {
		t.Errorf("the answer was refused: %v", err)
	}
	if s.answered(req(token, "accept"), "a") == nil {
		t.Error("an answer counted twice")
	}
	if s.answered(req(s.ask("a"), "accept"), "b") == nil {
		t.Error("an answer counted for another call")
	}
	if s.answered(req("made up", "accept"), "a") == nil {
		t.Error("an answer without a question counted")
	}
	late := s.ask("a")
	s.asked[late] = asked{call: "a", expires: time.Now().Add(-time.Second)}
	if s.answered(req(late, "accept"), "a") == nil {
		t.Error("a late answer counted")
	}
	if s.answered(&mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{RequestState: s.ask("a")}}, "a") == nil {
		t.Error("no answer counted")
	}
}

func TestConfirmText(t *testing.T) {
	const notAll = "NOT ALL SHOWN"
	visible := func(q string) string { // what Claude Code shows
		lines := strings.Split(q, "\n")
		return strings.Join(lines[:min(len(lines), 1+confirmLines)], "\n")
	}
	if got := confirmText("Scale", "dev", "Deployment/web in d: scaled (dry run, nothing stored)\n-spec.replicas: 1\n+spec.replicas: 2\n", "", true); got != "Theseus on dev: Scale?\nDeployment/web in d: scaled | -spec.replicas: 1 | +spec.replicas: 2" {
		t.Errorf("a small change:\n%s", got)
	}
	diff := "ConfigMap/c in d: configured\n@@ -1,3 +1,3 @@\n data:\n-  a: \"1\"\n+  a: \"2\"\n kind: ConfigMap\n"
	if got := confirmText("Apply", "dev", diff, "", true); !strings.HasSuffix(got, "configured | - a: \"1\" | + a: \"2\"") {
		t.Errorf("a diff:\n%s", got)
	}
	created := "Pod/a in d: created\n@@ -0,0 +1,40 @@\n" + strings.Repeat("+some: field\n", 40) + "Pod/b in d: deleted\n"
	if got := visible(confirmText("Apply", "dev", created, "", true)); !strings.Contains(got, notAll) || !strings.Contains(got, "Pod/a in d: created | Pod/b in d: deleted") {
		t.Errorf("new objects:\n%s", got)
	}
	// a long command cannot hide its end
	long := "Run in container c of pod d/p:\nsh -c '" + strings.Repeat("echo ok; ", 40) + "rm -rf /data'\n(dry run, nothing was run)\n"
	got := confirmText("Run", "dev", long, "", true)
	if !strings.Contains(visible(got), notAll) || !strings.Contains(got, "rm -rf /data") {
		t.Errorf("a long command:\n%s", got)
	}
	for l := range strings.SplitSeq(visible(got), "\n") {
		if len(l) > 110 {
			t.Errorf("a line of %d columns is cut off: %s", len(l), l)
		}
	}
	// only the preview of a change is read as a diff
	if got := confirmText("Helm", "dev", "a\n@@ x\n hidden", "", false); !strings.Contains(got, "a | @@ x | hidden") {
		t.Errorf("a text that looks like a diff:\n%s", got)
	}
	if got := confirmText("Run", "dev", "whatever is long "+strings.Repeat("x", 500), "Pod p with image i", true); got != "Theseus on dev: Run?\nPod p with image i" {
		t.Errorf("a summary of the tool:\n%s", got)
	}
	if got := confirmText("Run", "dev", "", strings.Repeat("y", 250), true); !strings.Contains(visible(got), notAll) {
		t.Errorf("a long summary of the tool:\n%s", got)
	}
	if got := confirmText("Run", "d\x07", "ls\x1b[2K\r\u202ehidden", "", true); got != "Theseus on d\uFFFD: Run?\nls\uFFFD[2K\uFFFD\uFFFDhidden" {
		t.Errorf("control characters are left in: %q", got)
	}
	if got := confirmText("Run", "dev", strings.Repeat("字", 3000), "", true); !strings.Contains(got, "5001 more bytes are not shown") {
		t.Errorf("a cut question does not say so")
	}
}

func TestWrap(t *testing.T) {
	for name, s := range map[string]string{
		"words": strings.Repeat("word ", 90), "no spaces": strings.Repeat("x", 450), "wide": strings.Repeat("字", 170), "newlines": "a\nb", "empty": "",
	} {
		lines := wrap(s)
		for _, l := range lines {
			n := len([]rune(l))
			if name == "wide" {
				n *= 2
			}
			if n > confirmWidth {
				t.Errorf("%s: a line of %d columns", name, n)
			}
		}
		squeeze := func(s string) string { return strings.Join(strings.Fields(s), "") }
		if squeeze(strings.Join(lines, "")) != squeeze(s) {
			t.Errorf("%s: text was lost", name)
		}
	}
}

// Tools come and go with the settings, without a new connection.
func TestFollowTools(t *testing.T) {
	cfg := testConfig()
	loader := &changingConfig{}
	loader.cfg.Store(cfg)
	s := New(Options{Config: loader, Secrets: staticSecrets("t")})
	t.Cleanup(s.Close)
	ms, err := s.MCPServer("test")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.FollowTools(ctx, ms, 10*time.Millisecond)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := ms.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	time.Sleep(50 * time.Millisecond)
	next := *cfg
	next.MCP.AllowedTools = []string{"theseus_get", "theseus_exec"}
	loader.cfg.Store(&next)
	var names []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		names = nil
		for _, tl := range res.Tools {
			names = append(names, tl.Name)
		}
		if slices.Sort(names); slices.Equal(names, []string{"theseus_exec", "theseus_get"}) {
			if p, err := cs.ListPrompts(ctx, nil); err != nil || len(p.Prompts) != 0 {
				t.Errorf("the prompt of a tool that is gone is still there: %v %v", p, err)
			}
			return
		}
	}
	t.Errorf("tools %v", names)
}

type changingConfig struct{ cfg atomic.Pointer[store.Config] }

func (c *changingConfig) LoadConfig() (*store.Config, error) { return c.cfg.Load(), nil }
