// Command deployment-info is an example Theseus plugin. It shows how a plugin
// answers Theseus's calls (details.render, action.run, command.run) and calls Theseus
// back (kube.list, kube.patch, ui.progress) over JSON-RPC 2.0 on stdin and
// stdout, one message per line. Build it next to its manifest:
//
//	go build -o deployment-info .
//
// then install the folder in Theseus under Settings > Plugins.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// rpc is the plugin's side of the connection.
type rpc struct {
	mu      sync.Mutex
	out     *json.Encoder
	next    int64
	pending map[int64]chan message
}

func (r *rpc) send(m message) {
	m.JSONRPC = "2.0"
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.out.Encode(m)
}

// call calls Theseus and decodes its answer into out.
func (r *rpc) call(method string, params, out any) error {
	b, _ := json.Marshal(params)
	r.mu.Lock()
	r.next++
	id := r.next
	ch := make(chan message, 1)
	r.pending[id] = ch
	r.mu.Unlock()
	r.send(message{ID: &id, Method: method, Params: b})
	m := <-ch
	if m.Error != nil {
		return errors.New(m.Error.Message)
	}
	if out != nil {
		return json.Unmarshal(m.Result, out)
	}
	return nil
}

type object map[string]any

func (o object) m(key string) object {
	v, _ := o[key].(map[string]any)
	return v
}

func (o object) s(key string) string {
	v, _ := o[key].(string)
	return v
}

func main() {
	log.SetOutput(os.Stderr) // stdout is the protocol; logs go to stderr, which Theseus shows
	r := &rpc{out: json.NewEncoder(os.Stdout), pending: map[int64]chan message{}}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		if m.Method == "" { // an answer to one of our calls
			r.mu.Lock()
			ch := r.pending[*m.ID]
			delete(r.pending, *m.ID)
			r.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		go func() { // answer Theseus while still reading Theseus's answers to our calls
			res, err := handle(r, m.Method, m.Params)
			reply := message{ID: m.ID}
			if err != nil {
				reply.Error = &rpcError{Code: -32000, Message: err.Error()}
			} else {
				reply.Result, _ = json.Marshal(res)
			}
			r.send(reply)
		}()
	}
}

func handle(r *rpc, method string, raw json.RawMessage) (any, error) {
	var in struct {
		ID         string `json:"id"`
		Connection string `json:"connection"`
		Object     object `json:"object"`
	}
	_ = json.Unmarshal(raw, &in)
	switch method {
	case "initialize":
		log.Print("started")
		return map[string]any{}, nil
	case "details.render":
		return render(r, in.Connection, in.Object)
	case "action.run":
		if in.ID != "mark-reviewed" {
			return nil, fmt.Errorf("unknown action %s", in.ID)
		}
		md := in.Object.m("metadata")
		_ = r.call("ui.progress", map[string]any{"text": "annotating " + md.s("name")}, nil)
		now := time.Now().UTC().Format(time.RFC3339)
		patch := map[string]any{"metadata": map[string]any{"annotations": map[string]any{"example.theseus/reviewed": now}}}
		if err := r.call("kube.patch", map[string]any{
			"connection": in.Connection, "resource": "deployments.apps", "namespace": md.s("namespace"), "name": md.s("name"), "patch": patch,
		}, nil); err != nil {
			return nil, err
		}
		return map[string]any{"message": "Marked reviewed at " + now}, nil
	case "command.run":
		return map[string]any{"open_url": "https://kubernetes.io/docs/concepts/workloads/controllers/deployment/"}, nil
	}
	return nil, fmt.Errorf("unknown method %s", method)
}

// render builds the panel: a status badge, rows, the pods as a table with links, and a note.
func render(r *rpc, conn string, d object) (any, error) {
	md, spec, st := d.m("metadata"), d.m("spec"), d.m("status")
	want, _ := spec["replicas"].(float64)
	ready, _ := st["readyReplicas"].(float64)
	tone, text := "success", "all replicas ready"
	if ready < want {
		tone, text = "warning", fmt.Sprintf("%v of %v replicas ready", ready, want)
	}
	var images []string
	tmpl := spec.m("template").m("spec")
	if cs, ok := tmpl["containers"].([]any); ok {
		for _, c := range cs {
			if co, ok := c.(map[string]any); ok {
				images = append(images, object(co).s("image"))
			}
		}
	}
	sel := spec.m("selector").m("matchLabels")
	var parts []string
	for k, v := range sel {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	sort.Strings(parts)
	var pods []object
	if err := r.call("kube.list", map[string]any{
		"connection": conn, "resource": "pods", "namespace": md.s("namespace"), "label_selector": strings.Join(parts, ","),
	}, &pods); err != nil {
		return nil, err
	}
	var rows [][]string
	var links []map[string]any
	for _, p := range pods {
		pm := p.m("metadata")
		rows = append(rows, []string{pm.s("name"), p.m("status").s("phase"), p.m("spec").s("nodeName")})
		links = append(links, map[string]any{"resource": "pods", "kind": "Pod", "namespace": pm.s("namespace"), "name": pm.s("name")})
	}
	reviewed := md.m("annotations").s("example.theseus/reviewed")
	if reviewed == "" {
		reviewed = "never"
	}
	return map[string]any{"blocks": []map[string]any{
		{"type": "badge", "text": text, "tone": tone},
		{"type": "rows", "rows": [][]string{{"Images", strings.Join(images, ", ")}, {"Selector", strings.Join(parts, ",")}, {"Reviewed", reviewed}}},
		{"type": "table", "columns": []string{"Pod", "Phase", "Node"}, "rows": rows, "links": links},
		{"type": "markdown", "text": "Rendered by the **deployment-info** example plugin. Run *Mark as reviewed* from the drawer's plugin menu."},
	}}, nil
}
