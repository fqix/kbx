//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/service"
	"github.com/fqix/kbx/internal/store"
)

const chatNS = "kbx-it-chat"

// scriptedModel is a model service that calls the tool a message spells out as
// "call <tool> <JSON arguments>", then answers.
func scriptedModel(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // the context window
			return
		}
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		delta := `{"content":"ok"}`
		if last := req.Messages[len(req.Messages)-1]; last.Role == "user" {
			_, call, _ := strings.Cut(last.Content, "\ncall ")
			tool, args, _ := strings.Cut(call, " ")
			a, _ := json.Marshal(args)
			delta = fmt.Sprintf(`{"tool_calls":[{"index":0,"id":"c","function":{"name":%q,"arguments":%s}}]}`, tool, a)
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s,\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", delta)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestChat runs the AI chat's tools against the kind cluster: reading, what @
// offers, and changes in plan and execute mode, over a direct and an
// ssh-remote connection.
func TestChat(t *testing.T) {
	dist, err := remote.LoadDist("it", "", env(t, "KBX_IT_AGENT_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := secret.NewCipher(bytes.Repeat([]byte{9}, secret.KeySize))
	var svc *service.ChatService
	var mu sync.Mutex
	approve := true
	preview, result := "", ""
	ends := make(chan service.ChatEvent, 1)
	core := service.NewCore(service.Options{Store: store.New(t.TempDir(), c), Home: t.TempDir(), Dist: dist, Emit: func(_ string, data any) {
		e, ok := data.(service.ChatEvent)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch e.Type {
		case service.ChatConfirm:
			preview = e.Text
			go func(ok bool) {
				if err := svc.Confirm(e.Chat, e.Call, ok); err != nil {
					t.Error(err)
				}
			}(approve)
		case service.ChatToolResult:
			result = e.Text
		case service.ChatEnd, service.ChatStopped:
			ends <- e
		}
	}})
	conns := service.NewConnectionService(core)
	if _, err := conns.Import(env(t, "KBX_IT_HOST_KUBECONFIG"), []string{env(t, "KBX_IT_HOST_CONTEXT")}, nil); err != nil {
		t.Fatal(err)
	}
	list, _ := conns.List()
	direct := list[0]
	ssh := model.Connection{Name: "over-ssh", Mode: model.ModeSSHRemote, SSH: sshTarget(t), Remote: &model.RemoteKube{CredSource: model.CredRemoteKubeconfig, Context: env(t, "KBX_IT_REMOTE_CONTEXT")}}
	sshID, err := conns.Save(service.SaveInput{Connection: ssh})
	if err != nil {
		t.Fatal(err)
	}
	b := service.NewBrowseService(core)
	defer b.ServiceShutdown()
	svc = service.NewChatService(core, b)
	defer svc.ServiceShutdown()
	if _, err := svc.SaveConfig(service.ChatConfigInput{Config: model.ChatConfig{Name: "scripted", Kind: model.ChatOpenAI, BaseURL: scriptedModel(t), Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	settings := model.ChatSettings{AllowedConnections: []string{direct.ID, sshID}}
	save := func(writable ...string) {
		t.Helper()
		settings.WritableConnections = writable
		if err := svc.SaveSettings(settings); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	kc := hostClient(t)
	t.Cleanup(func() { _ = kc.CoreV1().Namespaces().Delete(context.Background(), chatNS, metav1.DeleteOptions{}) })
	if _, err := b.Apply(ctx, direct.ID, "apiVersion: v1\nkind: Namespace\nmetadata: {name: "+chatNS+"}\n", "", false); err != nil {
		t.Fatal(err)
	}

	chats := 0
	// ask has the model call a tool in a new chat and returns the preview the
	// user was shown, if any, and the result
	ask := func(execute, ok bool, tool string, args map[string]any) (string, string) {
		t.Helper()
		mu.Lock()
		approve, preview, result = ok, "", ""
		mu.Unlock()
		chats++
		raw, _ := json.Marshal(args)
		if err := svc.Send(service.ChatMessage{Chat: fmt.Sprintf("c-%d", chats), Execute: execute, Text: "call " + tool + " " + string(raw)}); err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-ends:
			if e.Type != service.ChatEnd || e.Text != "" {
				t.Fatalf("answer ended with %+v", e)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		mu.Lock()
		defer mu.Unlock()
		return preview, result
	}
	exists := func(name string) bool {
		t.Helper()
		_, err := kc.CoreV1().ConfigMaps(chatNS).Get(ctx, name, metav1.GetOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			t.Fatal(err)
		}
		return err == nil
	}

	save(direct.ID, sshID)
	for _, conn := range []string{direct.Name, "over-ssh"} {
		t.Run(conn, func(t *testing.T) {
			name := "from-" + strings.ToLower(strings.ReplaceAll(conn, "_", "-"))
			apply := map[string]any{"connection": conn, "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: " + name + ", namespace: " + chatNS + "}\ndata: {k: v1}\n"}
			if _, got := ask(false, true, "kbx_get", map[string]any{"connection": conn, "resource": "namespaces"}); !strings.Contains(got, chatNS) {
				t.Fatalf("read: %s", got)
			}
			if p, got := ask(false, true, "kbx_apply", apply); p != "" || !strings.Contains(got, "plan mode") || exists(name) {
				t.Fatalf("plan mode must refuse: preview %q, result %q", p, got)
			}
			if p, got := ask(true, false, "kbx_apply", apply); !strings.Contains(p, name) || !strings.Contains(p, "dry run") || !strings.Contains(got, "declined") || exists(name) {
				t.Fatalf("declined: preview %q, result %q", p, got)
			}
			if p, got := ask(true, true, "kbx_apply", apply); !strings.Contains(p, "k: v1") || !strings.Contains(got, "created") || !exists(name) {
				t.Fatalf("confirmed: preview %q, result %q", p, got)
			}
			if p, got := ask(true, true, "kbx_delete", map[string]any{"connection": conn, "resource": "configmaps", "namespace": chatNS, "name": name}); p == "" || exists(name) {
				t.Fatalf("delete: preview %q, result %q", p, got)
			}
			// what cannot work is not put to the user
			if p, got := ask(true, true, "kbx_apply", map[string]any{"connection": conn, "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: x, namespace: no-such-namespace}\n"}); p != "" || !strings.Contains(got, "not found") {
				t.Fatalf("failing dry run: preview %q, result %q", p, got)
			}
		})
	}

	cm := map[string]any{"connection": direct.Name, "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: never, namespace: " + chatNS + "}\n"}
	save(sshID)
	if p, got := ask(true, true, "kbx_apply", cm); p != "" || !strings.Contains(got, "KBX_READ_ONLY") || exists("never") {
		t.Errorf("a connection that is not writable: preview %q, result %q", p, got)
	}
	save(direct.ID)
	prod := direct.Connection
	prod.Production = true
	if _, err := conns.Save(service.SaveInput{Connection: prod}); err != nil {
		t.Fatal(err)
	}
	if p, got := ask(true, true, "kbx_apply", cm); p != "" || !strings.Contains(got, "KBX_READ_ONLY") || exists("never") {
		t.Errorf("production: preview %q, result %q", p, got)
	}

	// @ offers only what the chat may read
	has := func(objs []service.ChatObject, resource, ns string) bool {
		for _, o := range objs {
			if o.Resource == resource && o.Namespace == ns {
				return true
			}
		}
		return false
	}
	objs, err := svc.Objects(ctx, direct.ID)
	if err != nil || !has(objs, "pods", "kube-system") || !has(objs, "nodes", "") {
		t.Fatalf("objects: %d, %v", len(objs), err)
	}
	settings.Connections = map[string]model.ConnPolicy{direct.ID: {Namespaces: []string{chatNS}, DeniedResources: []string{"nodes"}}}
	save()
	if objs, err = svc.Objects(ctx, direct.ID); has(objs, "pods", "kube-system") || has(objs, "nodes", "") {
		t.Errorf("limits are ignored: %v, %v", objs, err)
	}
	settings.AllowedConnections, settings.Connections = nil, nil
	save()
	if _, err := svc.Objects(ctx, direct.ID); err == nil || !strings.Contains(err.Error(), "not exposed to the AI chat") {
		t.Errorf("want a refusal, got %v", err)
	}
}
