//go:build !windows

package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/fqix/theseus/internal/model"
)

// fakeKubectl returns a Kubectl whose host runs script as kubectl, and a
// function that returns the arguments of the first run since it was last called.
func fakeKubectl(t *testing.T, target model.KubectlTarget, script string) (*Kubectl, func() []string) {
	t.Helper()
	l, _ := fakeSSH(t, "run")
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\0' \"$a\"; done >> '" + log + "'; printf '\\n' >> '" + log + "'\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	l.Env = append(l.Env, "PATH="+dir+":/usr/bin:/bin", "HOME=/home/me")
	return NewKubectl(l, target), func() []string {
		data, err := os.ReadFile(log)
		if err != nil {
			return nil
		}
		_ = os.Remove(log)
		first, _, _ := strings.Cut(string(data), "\n")
		return strings.Split(strings.TrimSuffix(first, "\x00"), "\x00")
	}
}

func get(t *testing.T, k *Kubectl, url string, table bool) (*http.Response, string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://kubectl"+url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if table {
		req.Header.Set("Accept", "application/json;as=Table;v=v1;g=meta.k8s.io, application/json")
	}
	resp, err := k.RoundTrip(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp, string(body), err
}

func TestKubectlRaw(t *testing.T) {
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "it's; $(touch x)", Kubeconfig: "~/my kube/config"}, `echo '{"kind":"PodList"}'`)
	resp, body, err := get(t, k, "/api/v1/pods?limit=2&labelSelector=a%3D%27b%27;`id`", false)
	if err != nil || resp.StatusCode != 200 || strings.TrimSpace(body) != `{"kind":"PodList"}` || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("%+v %q %v", resp, body, err)
	}
	want := []string{"--kubeconfig=/home/me/my kube/config", "--context=it's; $(touch x)", "get", "--raw=/api/v1/pods?limit=2&labelSelector=a%3D%27b%27;`id`"}
	if got := args(); !slices.Equal(got, want) {
		t.Errorf("kubectl got %q, want %q", got, want)
	}
}

// Nothing but kubectl get may ever run on the host.
func TestKubectlRefusesWrites(t *testing.T) {
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "c"}, "echo ran")
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead} {
		req, _ := http.NewRequest(m, "http://kubectl/api/v1/namespaces/d/pods/p", strings.NewReader("{}"))
		resp, err := k.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: %+v %v", m, resp, err)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, "http://kubectl/api/v1/namespaces/d/pods/p/exec", nil)
	req.Header.Set("Upgrade", "websocket")
	if resp, err := k.RoundTrip(req); err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("upgrade: %+v %v", resp, err)
	}
	if got := args(); got != nil {
		t.Errorf("kubectl ran: %q", got)
	}
}

func TestKubectlErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		code   int    // of a response
		msg    string // in it, or in the error
	}{
		"not found":    {`echo 'Warning: old' >&2; echo 'Error from server (NotFound): pods "x" not found' >&2; exit 1`, 404, `pods "x" not found`},
		"forbidden":    {`echo 'Error from server (Forbidden): no' >&2; exit 1`, 403, "no"},
		"unauthorized": {`echo 'error: You must be logged in to the server (Unauthorized)' >&2; exit 1`, 401, "logged in"},
		"no context":   {`echo 'error: context "c" does not exist' >&2; exit 1`, 0, `kubectl on bastion: context "c" does not exist`},
		"no kubectl":   {`exit 127`, 0, "has no kubectl"},
	} {
		k, _ := fakeKubectl(t, model.KubectlTarget{Context: "c"}, tc.script)
		for _, path := range []string{"/api/v1/namespaces/d/pods/x", "/api/v1/pods?watch=1"} {
			resp, body, err := get(t, k, path, false)
			if tc.code == 0 {
				if err == nil || !strings.Contains(err.Error(), tc.msg) {
					t.Errorf("%s %s: got %v", name, path, err)
				}
				continue
			}
			if err != nil || resp.StatusCode != tc.code || !strings.Contains(strings.ReplaceAll(body, `\"`, `"`), tc.msg) {
				t.Errorf("%s %s: %+v %q %v", name, path, resp, body, err)
			}
		}
	}
	l, _ := fakeSSH(t, "fail")
	_, _, err := get(t, NewKubectl(l, model.KubectlTarget{Context: "c"}), "/version", false)
	if se, ok := errors.AsType[*SSHError](err); !ok || !strings.Contains(se.Stderr, "Permission denied") {
		t.Errorf("want an SSHError, got %v", err)
	}
}

func TestKubectlTable(t *testing.T) {
	pods := `case "$*" in *custom-columns*) echo 'kube-sys  dns-1  u1,u2'; echo 'web  b  <none>'; exit;; esac
cat <<'E'
NAMESPACE   NAME    READY   NOMINATED NODE   RESTARTS      AGE
kube-sys    dns-1   1/1     <none>           1 (3d ago)    5d
web         a-é     0/1                      0             2h
web         b       1/1     <none>           0             3h
E`
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "c"}, pods)
	read := func(url string) metav1.Table {
		t.Helper()
		resp, body, err := get(t, k, url, true)
		var tbl metav1.Table
		if err != nil || resp.StatusCode != 200 || json.Unmarshal([]byte(body), &tbl) != nil || tbl.Kind != "Table" {
			t.Fatalf("%s: %+v %q %v", url, resp, body, err)
		}
		return tbl
	}
	tbl := read("/api/v1/pods?includeObject=Metadata&limit=2&labelSelector=app%3Dx")
	if want := []string{"--context=c", "get", "--selector=app=x", "--all-namespaces", "--", "pods.v1."}; !slices.Equal(args(), want) {
		t.Errorf("kubectl got %q, want %q", args(), want)
	}
	var cols []string
	for _, c := range tbl.ColumnDefinitions {
		cols = append(cols, c.Name)
	}
	if strings.Join(cols, "|") != "Name|Ready|Nominated Node|Restarts|Age" {
		t.Errorf("columns %q", cols)
	}
	if len(tbl.Rows) != 2 || tbl.Continue == "" || tbl.RemainingItemCount == nil || *tbl.RemainingItemCount != 1 {
		t.Fatalf("want 2 rows and 1 more: %+v", tbl)
	}
	if got := tbl.Rows[0].Cells; got[0] != "dns-1" || got[3] != "1 (3d ago)" || got[4] != "5d" {
		t.Errorf("row 0: %q", got)
	}
	if got := tbl.Rows[1].Cells; got[0] != "a-é" || got[2] != "" || got[4] != "2h" {
		t.Errorf("row 1: %q", got)
	}
	var m metav1.PartialObjectMetadata
	if err := json.Unmarshal(tbl.Rows[0].Object.Raw, &m); err != nil || m.Namespace != "kube-sys" || m.Name != "dns-1" || len(m.OwnerReferences) != 2 || m.OwnerReferences[1].UID != "u2" {
		t.Errorf("metadata %+v %v", m, err)
	}
	if rest := read("/api/v1/pods?limit=2&continue=" + tbl.Continue); len(rest.Rows) != 1 || rest.Rows[0].Cells[0] != "b" || rest.Continue != "" {
		t.Errorf("the rest: %+v", rest)
	}

	k, args = fakeKubectl(t, model.KubectlTarget{Context: "c"}, `echo 'No resources found' >&2`)
	if tbl := read("/apis/apps/v1/namespaces/web/deployments/api"); len(tbl.Rows) != 0 {
		t.Errorf("want no rows: %+v", tbl)
	}
	if want := []string{"--context=c", "get", "--namespace=web", "--", "deployments.v1.apps", "api"}; !slices.Equal(args(), want) {
		t.Errorf("kubectl got %q, want %q", args(), want)
	}

	// events do not say their names, so the caller gets the plain list
	k, _ = fakeKubectl(t, model.KubectlTarget{Context: "c"}, `case "$*" in *--raw=*) echo '{"kind":"EventList"}';; *) echo 'LAST SEEN   TYPE'; echo '5m          Normal';; esac`)
	if _, body, err := get(t, k, "/api/v1/namespaces/web/events", true); err != nil || !strings.Contains(body, "EventList") {
		t.Errorf("events: %q %v", body, err)
	}
}

func TestKubectlTableColumns(t *testing.T) {
	pods := `case "$*" in
*custom-columns*) echo 'web  a  <none>'; echo 'web  b  <none>';;
*--output=wide*--label-columns=*) cat <<'E'
NAMESPACE   NAME   STATUS    AGE   IP         NODE   APP   NAME
web         a      Running   5d    10.0.0.1   n1     x     
web         b      Pending   2h    <none>     n2           y
E
;;
*--label-columns=*) cat <<'E'
NAMESPACE   NAME   STATUS    AGE   APP   NAME
web         a      Running   5d    x     
E
;;
*) cat <<'E'
NAMESPACE   NAME   STATUS    AGE
web         a      Running   5d
E
;;
esac`
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "c"}, pods)
	labels := []string{"app", "app.kubernetes.io/name"}
	read := func(c TableColumns) (tbl metav1.Table, cols []string, meta []metav1.PartialObjectMetadata) {
		t.Helper()
		req, err := http.NewRequestWithContext(WithTableColumns(t.Context(), c), http.MethodGet, "http://kubectl/api/v1/pods?includeObject=Metadata", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "application/json;as=Table;v=v1;g=meta.k8s.io, application/json")
		resp, err := k.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&tbl); err != nil || tbl.Kind != "Table" {
			t.Fatalf("%+v %v", tbl, err)
		}
		for _, c := range tbl.ColumnDefinitions {
			name := c.Name
			if c.Priority > 0 {
				name += "+"
			}
			cols = append(cols, name)
		}
		for _, r := range tbl.Rows {
			var m metav1.PartialObjectMetadata
			if err := json.Unmarshal(r.Object.Raw, &m); err != nil {
				t.Fatal(err)
			}
			meta = append(meta, m)
		}
		return tbl, cols, meta
	}

	tbl, cols, meta := read(TableColumns{Wide: true, Labels: labels})
	if want := []string{"--context=c", "get", "--output=wide", "--label-columns=app,app.kubernetes.io/name", "--all-namespaces", "--", "pods.v1."}; !slices.Equal(args(), want) {
		t.Errorf("want kubectl to get %q", want)
	}
	if strings.Join(cols, "|") != "Name|Status|Age|Ip+|Node+" {
		t.Errorf("columns %q", cols)
	}
	if len(tbl.Rows) != 2 || len(tbl.Rows[0].Cells) != 5 || tbl.Rows[0].Cells[3] != "10.0.0.1" || tbl.Rows[1].Cells[4] != "n2" {
		t.Fatalf("rows %+v", tbl.Rows)
	}
	if meta[0].Name != "a" || len(meta[0].Labels) != 1 || meta[0].Labels["app"] != "x" || len(meta[1].Labels) != 1 || meta[1].Labels["app.kubernetes.io/name"] != "y" {
		t.Errorf("labels %v %v", meta[0].Labels, meta[1].Labels)
	}

	_, cols, meta = read(TableColumns{Labels: labels})
	if strings.Join(cols, "|") != "Name|Status|Age" || meta[0].Labels["app"] != "x" {
		t.Errorf("labels only: columns %q, labels %v", cols, meta[0].Labels)
	}
}

func TestKubectlWatch(t *testing.T) {
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "c"}, `echo '{"type":"ADDED"}'; exec sleep 60`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://kubectl/api/v1/pods?watch=true", nil)
	resp, err := k.RoundTrip(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("%+v %v", resp, err)
	}
	buf := make([]byte, 100)
	if n, err := resp.Body.Read(buf); err != nil || !strings.Contains(string(buf[:n]), "ADDED") {
		t.Fatalf("%q %v", buf, err)
	}
	if got := args(); !strings.Contains(strings.Join(got, " "), "timeoutSeconds=300") {
		t.Errorf("a watch should end by itself: %q", got)
	}
	cancel()
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("a cancelled watch should be cut off")
	}
	resp.Body.Close()
}

// The documents of all API groups come in a few sessions, and each is used once.
func TestKubectlDiscovery(t *testing.T) {
	dir := t.TempDir()
	k, _ := fakeKubectl(t, model.KubectlTarget{Context: "c"}, `case "$*" in
*--raw=/apis|*--raw=/apis\?*) echo '{"kind":"APIGroupList","groups":[{"name":"a","versions":[{"groupVersion":"a/v1"},{"groupVersion":"a/v2"}]},{"name":"down","versions":[{"groupVersion":"down/v1"}]}]}';;
*down*) echo 'Error from server (ServiceUnavailable): the server is currently unable to handle the request' >&2; exit 1;;
*) echo x >> '`+dir+`/runs'; echo "{\"doc\":\"$*\"}";; esac`)
	runs := func() int {
		data, _ := os.ReadFile(filepath.Join(dir, "runs"))
		return strings.Count(string(data), "x")
	}
	if _, _, err := get(t, k, "/apis?timeout=32s", false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1", "/apis/a/v1", "/apis/a/v2"} {
		if _, body, err := get(t, k, p+"?timeout=32s", false); err != nil || !strings.Contains(body, "--raw="+p+`"`) {
			t.Errorf("%s: %q %v", p, body, err)
		}
	}
	if runs() != 3 {
		t.Errorf("want the 3 prefetched documents used, kubectl ran %d times", runs())
	}
	if resp, _, err := get(t, k, "/apis/down/v1", false); err != nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("a group that is down: %+v %v", resp, err)
	}
	if _, _, err := get(t, k, "/apis/a/v1", false); err != nil || runs() != 4 {
		t.Errorf("a document must be fresh the next time: %v, %d runs", err, runs())
	}
}

// Theseus's own kubeconfig reaches every kubectl through standard input only.
func TestKubectlWithConfig(t *testing.T) {
	dir := t.TempDir()
	k, args := fakeKubectl(t, model.KubectlTarget{}, `cat /dev/stdin >> '`+dir+`/config'; echo >> '`+dir+`/config'
case "$*" in *--raw=*) echo '{"kind":"PodList"}';; *custom-columns*) echo 'd  p  u1';; *) echo 'NAME   READY'; echo 'p      1/1';; esac`)
	const config = "token: \"it's $(secret) %s\"\nx: 1"
	k = NewKubectlWithConfig(k.ssh, []byte(config))
	read := func() string {
		data, _ := os.ReadFile(filepath.Join(dir, "config"))
		_ = os.Remove(filepath.Join(dir, "config"))
		return string(data)
	}
	if _, body, err := get(t, k, "/api/v1/pods", false); err != nil || !strings.Contains(body, "PodList") {
		t.Fatalf("%q %v", body, err)
	}
	if want := []string{"--kubeconfig=/dev/stdin", "get", "--raw=/api/v1/pods"}; !slices.Equal(args(), want) {
		t.Errorf("want only %q", want)
	}
	if got := read(); got != config+"\n" {
		t.Errorf("kubectl read %q", got)
	}
	// both runs of a table
	if _, body, err := get(t, k, "/api/v1/namespaces/d/pods", true); err != nil || !strings.Contains(body, "u1") {
		t.Errorf("table: %q %v", body, err)
	}
	if got := read(); got != strings.Repeat(config+"\n", 2) {
		t.Errorf("the table's kubectls read %q", got)
	}
	if resp, body, err := get(t, k, "/api/v1/pods?watch=1", false); err != nil || resp.StatusCode != 200 || !strings.Contains(body, "PodList") {
		t.Errorf("watch: %q %v", body, err)
	}
	if got := read(); got != config+"\n" {
		t.Errorf("the watch read %q", got)
	}
	for _, a := range k.cmd(t.Context(), k.command("--raw=/version")).Args {
		if strings.Contains(a, "secret") {
			t.Errorf("the kubeconfig is on the command line: %q", a)
		}
	}
}

func TestKubectlConfigView(t *testing.T) {
	k, args := fakeKubectl(t, model.KubectlTarget{Context: "c", Kubeconfig: "~/a b"}, "echo 'kind: Config'")
	if out, err := k.ConfigView(t.Context()); err != nil || out != "kind: Config\n" {
		t.Errorf("%q %v", out, err)
	}
	// never --raw, which would show the credentials
	if got, want := args(), []string{"--kubeconfig=/home/me/a b", "--context=c", "config", "view", "--minify"}; !slices.Equal(got, want) {
		t.Errorf("kubectl got %q, want %q", got, want)
	}
	if _, _, err := get(t, k, "/version", false); err != nil || !slices.Contains(args(), "get") {
		t.Errorf("requests should still run kubectl get: %v", err)
	}
	k, _ = fakeKubectl(t, model.KubectlTarget{Context: "c"}, "echo 'error: cannot locate context c' >&2; exit 1")
	if _, err := k.ConfigView(t.Context()); err == nil || !strings.Contains(err.Error(), "kubectl on bastion: cannot locate context c") {
		t.Errorf("got %v", err)
	}
	if _, err := NewKubectlWithConfig(k.ssh, []byte("x")).ConfigView(t.Context()); err == nil {
		t.Error("want an error for a connection with its own kubeconfig")
	}
}
