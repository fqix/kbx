package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fqix/theseus/internal/plugin"
)

const sha = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"

// fake is Theseus with one application, or a list of them.
type fake struct {
	list    string
	gets    []string // answers to kube.get in turn; the last one stays
	patches []string
	lines   []string
	err     error // of kube.patch
}

func (f *fake) call(method string, params, out any) error {
	b, _ := json.Marshal(params)
	switch method {
	case "kube.list":
		return json.Unmarshal([]byte(f.list), out)
	case "kube.get":
		a := f.gets[0]
		if len(f.gets) > 1 {
			f.gets = f.gets[1:]
		}
		return json.Unmarshal([]byte(a), out)
	case "kube.patch":
		if f.err != nil {
			return f.err
		}
		var p struct{ Patch json.RawMessage }
		_ = json.Unmarshal(b, &p)
		f.patches = append(f.patches, string(p.Patch))
		return nil
	case "ui.progress":
		f.lines = append(f.lines, params.(map[string]any)["text"].(string))
		return nil
	}
	return errors.New("unexpected " + method)
}

func at(t *testing.T) {
	t.Helper()
	old := now
	now = func() time.Time { return time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = old })
}

func text(v any) string { b, _ := json.Marshal(v); return string(b) }

func object(t *testing.T, s string) app {
	t.Helper()
	var a app
	if err := json.Unmarshal([]byte(s), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestManifest(t *testing.T) {
	m, err := plugin.ReadManifest(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Contributes.Pages) != 1 || time.Duration(m.TimeoutSecs)*time.Second <= followFor {
		t.Errorf("a page and more time than a sync is followed for: %+v", m)
	}
}

func TestPage(t *testing.T) {
	at(t)
	f := &fake{list: `[
		{"metadata": {"name": "ok", "namespace": "argocd"}, "spec": {"project": "default", "destination": {"server": "https://kubernetes.default.svc", "namespace": "ok"}},
		 "status": {"sync": {"status": "Synced", "revision": "` + sha + `"}, "health": {"status": "Healthy"}, "operationState": {"phase": "Succeeded", "finishedAt": "2026-01-02T09:00:00Z"}}},
		{"metadata": {"name": "new", "namespace": "argocd"}, "spec": {"project": "default", "destination": {"name": "prod"}}},
		{"metadata": {"name": "drift", "namespace": "argocd"}, "spec": {"project": "a"}, "status": {"sync": {"status": "OutOfSync", "revisions": ["` + sha + `", "1.2.3"]}, "health": {"status": "Healthy"}}},
		{"metadata": {"name": "broken", "namespace": "argocd"}, "spec": {"project": "a"}, "status": {"sync": {"status": "Synced"}, "health": {"status": "Degraded"}, "operationState": {"phase": "Failed", "finishedAt": "2026-01-02T11:55:00Z"}}}]`}
	res, err := page(f, "c")
	if err != nil {
		t.Fatal(err)
	}
	bs := res.(blocks).Blocks
	if got, want := text(bs[0]["items"]), `[{"label":"Applications","tone":"","value":"4"},{"label":"Out of sync","tone":"warning","value":"1"},{"label":"Unhealthy","tone":"error","value":"1"},{"label":"Progressing","tone":"","value":"0"},{"label":"Last sync failed","tone":"error","value":"1"}]`; got != want {
		t.Errorf("stats %s", got)
	}
	var names []string
	for _, r := range bs[1]["rows"].([][]any) {
		names = append(names, r[0].(string))
	}
	if want := []string{"broken", "drift", "new", "ok"}; !slices.Equal(names, want) {
		t.Errorf("order %v, want %v", names, want)
	}
	rows := text(bs[1]["rows"])
	for _, want := range []string{`"text":"Failed 5m ago","tone":"error"`, `"a1b2c3d, 1.2.3"`, `"text":"Succeeded 3h ago"`, `"this cluster, namespace ok"`, `"prod"`} {
		if !strings.Contains(rows, want) {
			t.Errorf("no %s in %s", want, rows)
		}
	}
	if l := bs[1]["links"].([]map[string]string)[0]; l["name"] != "broken" || l["namespace"] != "argocd" {
		t.Errorf("links do not follow the rows: %v", l)
	}

	f.list = `[]`
	if res, _ = page(f, "c"); !strings.Contains(text(res), "no applications") {
		t.Errorf("without applications: %s", text(res))
	}
}

func TestDetails(t *testing.T) {
	at(t)
	const status = `"status": {"sync": {"status": "OutOfSync", "revision": "` + sha + `"}, "health": {"status": "Degraded"},
		"operationState": {"phase": "Failed", "message": "one or more objects failed to apply", "finishedAt": "2026-01-02T11:00:00Z"},
		"conditions": [{"type": "SyncError", "message": "bad"}, {"type": "OrphanedResourceWarning", "message": "old"}],
		"resources": [{"kind": "Service", "name": "web", "namespace": "shop", "status": "Synced"}, {"kind": "ConfigMap", "name": "gone", "namespace": "shop", "status": "OutOfSync", "requiresPruning": true},
			{"group": "apps", "kind": "Deployment", "name": "web", "namespace": "shop", "status": "Synced"%s}],
		"history": [{"revision": "1.0.0", "deployedAt": "2025-12-01T00:00:00Z"}, {"revision": "` + sha + `", "deployedAt": "2026-01-02T10:00:00Z", "initiatedBy": {"automated": true}}]}`
	local := `{"spec": {"project": "p", "source": {"repoURL": "https://git.example/shop", "path": "deploy"}, "destination": {"server": "https://kubernetes.default.svc", "namespace": "shop"},
		"syncPolicy": {"automated": {"prune": true, "selfHeal": true}}}, ` + strings.Replace(status, "%s", `, "health": {"status": "Degraded"}`, 1) + `}`
	bs := details(object(t, local)).(blocks).Blocks
	rows := text(bs[0]["rows"])
	for _, want := range []string{`["Sync",{"text":"OutOfSync","tone":"warning"}]`, `one or more objects failed`, `https://git.example/shop, path deploy, HEAD`, `On, with prune and self-heal`} {
		if !strings.Contains(rows, want) {
			t.Errorf("no %s in %s", want, rows)
		}
	}
	if len(bs) != 4 || !strings.Contains(text(bs[1]["rows"]), `{"text":"SyncError","tone":"error"}`) {
		t.Fatalf("blocks: %s", text(bs))
	}
	res := bs[2]
	if got := text(res["rows"].([][]any)[0]); !strings.Contains(got, "Deployment") || !strings.Contains(got, "Degraded") {
		t.Errorf("the unhealthy resource is not first: %s", got)
	}
	if got := text(res["rows"].([][]any)[1]); !strings.Contains(got, "OutOfSync, not in Git") {
		t.Errorf("what would be pruned: %s", got)
	}
	if l := res["links"].([]map[string]string); l[0]["resource"] != "deployment.apps" || l[1]["resource"] != "configmap" {
		t.Errorf("links %v", l)
	}
	if got, want := text(bs[3]["rows"]), `[["2h ago","a1b2c3d","automated"],["32d ago","1.0.0","-"]]`; got != want {
		t.Errorf("history %s", got)
	}

	// Argo CD 3 does not keep the health of each resource by default, and
	// objects of another cluster must not be looked for in this one
	remote := `{"spec": {"sources": [{"repoURL": "https://charts.example", "chart": "web", "targetRevision": "1.x"}], "destination": {"server": "https://10.0.0.1"},
		"syncPolicy": {"automated": {"enabled": false}}}, ` + strings.Replace(status, "%s", "", 1) + `}`
	bs = details(object(t, remote)).(blocks).Blocks
	if text(bs[2]["columns"]) != `["Kind","Name","Namespace","Sync"]` || bs[2]["links"] != nil || !strings.Contains(text(bs[3]), "another cluster") {
		t.Errorf("remote: %s", text(bs))
	}
	if rows := text(bs[0]["rows"]); !strings.Contains(rows, `chart web, 1.x`) || !strings.Contains(rows, `["Automatic sync","Off"]`) {
		t.Errorf("remote rows: %s", rows)
	}

	// a new application has no status yet
	if bs := details(app{}).(blocks).Blocks; len(bs) != 1 {
		t.Errorf("new application: %s", text(bs))
	}
}

func TestSync(t *testing.T) {
	oldNow, oldPause := now, pause
	t.Cleanup(func() { now, pause = oldNow, oldPause })
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	now = func() time.Time { return clock }
	pause = func() { clock = clock.Add(2 * time.Second) }
	m := meta{Name: "shop", Namespace: "argocd"}
	idle := `{"metadata": {"resourceVersion": "7"}, "spec": {"syncPolicy": {"syncOptions": ["ServerSideApply=true"], "retry": {"limit": 2}}}, "status": {"operationState": {"phase": "Failed", "message": "old"}}}`
	state := func(phase, msg string) string {
		return `{"status": {"operationState": {"phase": "` + phase + `", "message": "` + msg + `"}}}`
	}

	f := &fake{gets: []string{idle, `{}`, state("Running", "waiting for hooks"), state("Running", "waiting for hooks"), state("Succeeded", "all tasks run")}}
	res, err := syncApp(f, "c", m)
	if err != nil || !strings.Contains(text(res), "all tasks run") {
		t.Fatalf("%s %v", text(res), err)
	}
	want := `{"metadata":{"resourceVersion":"7"},"operation":{"initiatedBy":{"username":"theseus"},"retry":{"limit":2},"sync":{"syncOptions":["ServerSideApply=true"],"syncStrategy":{"hook":{}}}},"status":{"operationState":null}}`
	if len(f.patches) != 1 || f.patches[0] != want {
		t.Errorf("patch %v\nwant %s", f.patches, want)
	}
	if want := []string{"asked Argo CD for a sync of shop", "Running: waiting for hooks", "Succeeded: all tasks run"}; !slices.Equal(f.lines, want) {
		t.Errorf("progress %q", f.lines)
	}

	f = &fake{gets: []string{idle, state("Failed", "no permission")}}
	if _, err := syncApp(f, "c", m); err == nil || !strings.Contains(err.Error(), "no permission") {
		t.Errorf("a failed sync: %v", err)
	}
	f = &fake{gets: []string{idle, state("Running", "slow")}}
	if res, err := syncApp(f, "c", m); err != nil || !strings.Contains(text(res), "still runs") {
		t.Errorf("a long sync: %s %v", text(res), err)
	}
	// the controller would run it when the window opens
	f = &fake{gets: []string{idle, `{"metadata": {"resourceVersion": "9"}, "status": {"operationState": {"phase": "Running", "message": "Sync operation blocked by sync window"}}}`}}
	if _, err := syncApp(f, "c", m); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("a sync outside the window: %v", err)
	}
	if want := `{"metadata":{"resourceVersion":"9"},"status":{"operationState":{"phase":"Terminating"}}}`; len(f.patches) != 2 || f.patches[1] != want {
		t.Errorf("patches %v\nwant the last to be %s", f.patches, want)
	}
	// refused without a write
	for name, a := range map[string]string{
		"in progress": state("Running", ""), "requested": `{"operation": {"sync": {}}}`, "deleted": `{"metadata": {"deletionTimestamp": "2026-01-01T00:00:00Z"}}`,
	} {
		f = &fake{gets: []string{a}}
		if _, err := syncApp(f, "c", m); err == nil || len(f.patches) > 0 {
			t.Errorf("%s: %v, patches %v", name, err, f.patches)
		}
	}
	f = &fake{gets: []string{idle}, err: errors.New("conflict")}
	if _, err := syncApp(f, "c", m); err == nil || err.Error() != "conflict" {
		t.Errorf("an operation started meanwhile: %v", err)
	}

	f = &fake{}
	for _, kind := range []string{"normal", "hard"} {
		f = &fake{}
		if _, err := refresh(f, "c", m, kind); err != nil || f.patches[0] != `{"metadata":{"annotations":{"argocd.argoproj.io/refresh":"`+kind+`"}}}` {
			t.Errorf("%s refresh: %v %v", kind, f.patches, err)
		}
	}
}

func TestRollback(t *testing.T) {
	at(t)
	oldPause := pause
	t.Cleanup(func() { pause = oldPause })
	pause = func() {}
	m := meta{Name: "shop", Namespace: "argocd"}
	helm := `{"repoURL":"https://git.example/shop","path":"deploy","helm":{"parameters":[{"name":"replicas","value":"3"}]}}`
	with := func(policy, history string) string {
		return `{"metadata": {"resourceVersion": "7"}, "spec": {"source": {"repoURL": "https://git.example/shop", "path": "deploy"}, "syncPolicy": ` + policy + `}, "status": {"history": [` + history + `]}}`
	}
	history := `{"id": 0, "revision": "0.1.0", "deployedAt": "2025-01-01T00:00:00Z"},
		{"id": 2, "revision": "1.1.0", "deployedAt": "2026-01-01T12:00:00Z", "source": {"repoURL": "https://git.example/shop", "path": "deploy"}},
		{"id": 3, "revision": "` + sha + `", "deployedAt": "2026-01-02T10:00:00Z", "initiatedBy": {"username": "ann"}, "source": ` + helm + `},
		{"id": 4, "revisions": ["1.2.0", "` + sha + `"], "deployedAt": "2026-01-02T11:00:00Z", "initiatedBy": {"automated": true}, "source": {"repoURL": ""}, "sources": [{"repoURL": "https://charts.example", "chart": "web", "targetRevision": "1.x"}, {"repoURL": "https://git.example/values"}]},
		{"id": 5, "revision": "deployed now", "deployedAt": "2026-01-02T11:30:00Z", "source": ` + helm + `}`
	idle := with(`{"syncOptions": ["CreateNamespace=true"], "retry": {"limit": 2}}`, history)

	res, err := rollbackOptions(object(t, idle))
	want := `{"options":[{"value":"4","label":"1.2.0, a1b2c3d","detail":"deployed 1h ago automatically, from https://charts.example, chart web, 1.x https://git.example/values, HEAD"},{"value":"3","label":"a1b2c3d","detail":"deployed 2h ago by ann"},{"value":"2","label":"1.1.0","detail":"deployed 24h ago, with other source settings than now"}]}`
	if err != nil || text(res) != want {
		t.Errorf("options %s %v\nwant    %s", text(res), err, want)
	}

	// after a sync that failed, the last that succeeded is what to go back to
	broken := strings.Replace(with(`null`, `{"id": 5, "revision": "1.0.0", "deployedAt": "2026-01-02T11:30:00Z", "source": `+helm+`}`), `"status": {`, `"status": {"operationState": {"phase": "Failed"}, `, 1)
	res, err = rollbackOptions(object(t, broken))
	if want := `{"options":[{"value":"5","label":"1.0.0","detail":"deployed 30m ago, the last that succeeded"}]}`; err != nil || text(res) != want {
		t.Errorf("after a failed sync: %s %v\nwant %s", text(res), err, want)
	}

	done := `{"status": {"operationState": {"phase": "Succeeded", "message": "all tasks run"}}}`
	if _, err := rollback(&fake{gets: []string{broken, done}}, "c", m, "5"); err != nil {
		t.Errorf("back to the last that succeeded: %v", err)
	}
	for id, sync := range map[string]string{
		"3": `{"revision":"` + sha + `","source":` + helm + `,"syncOptions":["CreateNamespace=true"],"syncStrategy":{"apply":{}}}`,
		"4": `{"revisions":["1.2.0","` + sha + `"],"sources":[{"repoURL":"https://charts.example","chart":"web","targetRevision":"1.x"},{"repoURL":"https://git.example/values"}],"syncOptions":["CreateNamespace=true"],"syncStrategy":{"apply":{}}}`,
	} {
		f := &fake{gets: []string{idle, done}}
		res, err := rollback(f, "c", m, id)
		if err != nil || !strings.Contains(text(res), "Rolled back: all tasks run") {
			t.Errorf("%s: %s %v", id, text(res), err)
		}
		want := `{"metadata":{"resourceVersion":"7"},"operation":{"initiatedBy":{"username":"theseus"},"sync":` + sync + `},"status":{"operationState":null}}`
		if len(f.patches) != 1 || f.patches[0] != want {
			t.Errorf("%s: patch %v\nwant %s", id, f.patches, want)
		}
	}

	for name, tc := range map[string]struct{ app, id, want string }{
		"automatic sync":    {with(`{"automated": {}}`, history), "3", "automatic sync is on"},
		"automated but off": {with(`{"automated": {"enabled": false}}`, history), "9", "no longer keeps"},
		"what is deployed":  {idle, "5", "no longer keeps"},
		"without a source":  {idle, "0", "no longer keeps"},
		"nothing earlier":   {with(`null`, `{"id": 1, "source": `+helm+`}`), "1", "no earlier deployment"},
		"no history":        {with(`null`, ``), "1", "no earlier deployment"},
	} {
		f := &fake{gets: []string{tc.app}}
		if _, err := rollback(f, "c", m, tc.id); err == nil || !strings.Contains(err.Error(), tc.want) || len(f.patches) > 0 {
			t.Errorf("%s: %v, patches %v", name, err, f.patches)
		}
	}
}

// The plugin answers over the protocol while it waits for Theseus itself.
func TestServe(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { serve(inR, outW, handle); outW.Close() }()
	sc := bufio.NewScanner(outR)
	next := func() (m message) {
		t.Helper()
		if !sc.Scan() {
			t.Fatal("the plugin ended")
		}
		_ = json.Unmarshal(sc.Bytes(), &m)
		return m
	}
	send := func(s string) { _, _ = io.WriteString(inW, s+"\n") }
	send(`{"id": 1, "method": "page.render", "params": {"id": "applications", "connection": "c"}}`)
	call := next()
	if call.Method != "kube.list" || !strings.Contains(string(call.Params), `"connection":"c"`) {
		t.Fatalf("%+v", call)
	}
	send(`not json`)
	send(`{"id": 2, "method": "initialize"}`)
	if m := next(); *m.ID != 2 || m.Error != nil {
		t.Errorf("initialize: %+v", m)
	}
	send(`{"id": 1, "error": {"code": -32001, "message": "denied"}}`)
	if m := next(); *m.ID != 1 || m.Error == nil || m.Error.Message != "denied" {
		t.Errorf("page: %+v", m)
	}
	send(`{"id": 3, "method": "nothing"}`)
	if m := next(); m.Error == nil {
		t.Errorf("an unknown method: %+v", m)
	}
	inW.Close()
	if sc.Scan() {
		t.Errorf("after the end: %s", sc.Text())
	}
}
