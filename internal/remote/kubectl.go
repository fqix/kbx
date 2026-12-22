package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/fqix/theseus/internal/model"
)

const (
	kubectlSessions  = 6               // at once, below sshd's default MaxSessions of 10; streams are not counted
	streamStart      = 3 * time.Second // how long a watch or a followed log may take to fail at the start
	watchSeconds     = 300             // a watch is quiet until something changes, so kubectl would not notice for long that ssh is gone
	kubectlWaitDelay = 2 * time.Second // for the output pipes to close after ssh was killed
	continuePrefix   = "theseus-from-" // continue tokens of tables, see table
	discoveryTimeout = 30 * time.Second
	stderrTail       = 4096
)

// Kubectl is an http.RoundTripper that answers requests to the API server with
// kubectl get on an SSH host: the host needs no more than kubectl, and nothing
// is forwarded. The kubeconfig is the host's, whose credentials stay there, or
// one of Theseus, which kubectl reads from its standard input: it is neither in a
// file nor on a command line there.
//
// It only reads. Nothing but kubectl get is ever run for a request, so other
// methods and protocol upgrades (exec, port-forward) are refused here.
type Kubectl struct {
	ssh    *SSHLauncher
	base   []string // the kubectl command and its global flags, quoted for the host's shell
	config []byte   // Theseus's kubeconfig; nil uses the host's
	sem    chan struct{}

	mu        sync.Mutex
	discovery map[string]*discoveryBatch // by path, see prefetch
}

// NewKubectl creates a Kubectl that uses the host's kubeconfig; nothing is started yet.
func NewKubectl(l *SSHLauncher, t model.KubectlTarget) *Kubectl {
	base := []string{"kubectl"}
	if t.Kubeconfig != "" {
		path := "--kubeconfig=" + quote(t.Kubeconfig)
		if rest, ok := strings.CutPrefix(t.Kubeconfig, "~/"); ok {
			path = `--kubeconfig="$HOME"/` + quote(rest) // the shell does not expand a quoted ~
		}
		base = append(base, path)
	}
	return &Kubectl{ssh: l, base: append(base, quote("--context="+t.Context), "get"), sem: make(chan struct{}, kubectlSessions)}
}

// NewKubectlWithConfig creates a Kubectl that uses the current context of config.
func NewKubectlWithConfig(l *SSHLauncher, config []byte) *Kubectl {
	return &Kubectl{ssh: l, base: []string{`printf %s "$config" | kubectl`, "--kubeconfig=/dev/stdin", "get"}, config: config, sem: make(chan struct{}, kubectlSessions)}
}

// ConfigView returns the part of the host's kubeconfig that is used, with the
// credentials hidden by kubectl, so they do not leave the host.
func (k *Kubectl) ConfigView(ctx context.Context) (string, error) {
	if k.config != nil {
		return "", errors.New("this connection has a kubeconfig of its own")
	}
	cmd := strings.Join(append(k.base[:len(k.base)-1:len(k.base)-1], "config", "view", "--minify"), " ") // base ends with get
	out, stderr, err := k.session(ctx, cmd)
	if err == nil {
		return string(out), nil
	}
	if stderr == nil { // it never started
		return "", err
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, "http://kubectl", nil)
	if rerr != nil {
		return "", rerr
	}
	resp, ferr := k.failure(req, err, stderr.String())
	if resp != nil { // it does not ask the API server
		return "", fmt.Errorf("kubectl on %s: %s", k.ssh.Target.Host, stderr.String())
	}
	return "", ferr
}

// quote makes s one word of a POSIX shell command line.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }

func (k *Kubectl) command(args ...string) string {
	words := append([]string{}, k.base...)
	for _, a := range args {
		words = append(words, quote(a))
	}
	return strings.Join(words, " ")
}

// RoundTrip implements http.RoundTripper.
func (k *Kubectl) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	if req.Method != http.MethodGet || req.Header.Get("Upgrade") != "" {
		return statusResponse(req, http.StatusMethodNotAllowed, metav1.StatusReasonMethodNotAllowed,
			"this connection runs kubectl get on an SSH host and can only read"), nil
	}
	q := req.URL.Query()
	if isTrue(q.Get("watch")) {
		if q.Get("timeoutSeconds") == "" {
			q.Set("timeoutSeconds", strconv.Itoa(watchSeconds))
		}
		return k.stream(req, &url.URL{Path: req.URL.Path, RawPath: req.URL.RawPath, RawQuery: q.Encode()})
	}
	if isTrue(q.Get("follow")) && strings.HasSuffix(req.URL.Path, "/log") {
		return k.stream(req, req.URL)
	}
	if strings.Contains(req.Header.Get("Accept"), "as=Table") {
		if args, from, limit, ok := tableArgs(req.URL.Path, q); ok {
			resp, err := k.table(req, args, from, limit, tableColumnsOf(req.Context()))
			if resp != nil || err != nil {
				return resp, err
			}
		}
	}
	doc, err := k.prefetched(req)
	if err != nil {
		return nil, err
	}
	if doc == nil {
		outs, failed, err := k.run(req, []string{"--raw=" + req.URL.RequestURI()})
		if failed != nil || err != nil {
			return failed, err
		}
		doc = outs[0]
	}
	if req.URL.Path == "/apis" {
		k.prefetch(req.Context(), doc)
	}
	return response(req, http.StatusOK, contentType(req.URL.Path), io.NopCloser(bytes.NewReader(doc))), nil
}

func isTrue(s string) bool { b, _ := strconv.ParseBool(s); return b }

func contentType(path string) string {
	if strings.HasSuffix(path, "/log") {
		return "text/plain"
	}
	return "application/json"
}

// separator goes between the outputs of kubectl runs in one ssh session, which
// takes several times as long to open as a run. JSON and tables have no NUL.
const separator = "\x00"

// run runs kubectl get, once for each list of arguments, until one fails. It
// returns the outputs, the API server's refusal as a response, or the error that
// kept kubectl from asking it.
func (k *Kubectl) run(req *http.Request, runs ...[]string) ([][]byte, *http.Response, error) {
	out, stderr, err := k.session(req.Context(), k.script(" && ", runs))
	if err != nil {
		if stderr == nil { // it never started
			return nil, nil, err
		}
		resp, err := k.failure(req, err, stderr.String())
		return nil, resp, err
	}
	outs := bytes.SplitN(out, []byte(separator), len(runs))
	if len(outs) != len(runs) {
		return nil, nil, fmt.Errorf("kubectl on %s: unexpected output", k.ssh.Target.Host)
	}
	return outs, nil, nil
}

func (k *Kubectl) script(op string, runs [][]string) string {
	var cmds []string
	for _, args := range runs {
		cmds = append(cmds, k.command(args...))
	}
	return strings.Join(cmds, op+`printf '\0'`+op)
}

// session runs a command line on the host. stderr is nil if it did not get to that.
func (k *Kubectl) session(ctx context.Context, script string) (stdout []byte, stderr *tailBuffer, err error) {
	select {
	case k.sem <- struct{}{}:
		defer func() { <-k.sem }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	var out bytes.Buffer
	stderr = newTailBuffer(stderrTail)
	cmd := k.cmd(ctx, script)
	cmd.Stdout, cmd.Stderr = &out, stderr
	err = cmd.Run()
	return out.Bytes(), stderr, err
}

// ---- API discovery

// discoveryBatch is some of the documents that list the types of an API group,
// fetched in one session.
type discoveryBatch struct {
	done   chan struct{}
	docs   map[string][]byte // set before done is closed; without those that failed
	expiry time.Time
}

// prefetch gets the documents a client asks for right after /apis, one by one:
// there are dozens, and a session for each takes many seconds. A document is
// used once, so that looking again finds new types.
func (k *Kubectl) prefetch(ctx context.Context, apis []byte) {
	var groups metav1.APIGroupList
	if json.Unmarshal(apis, &groups) != nil {
		return
	}
	paths := []string{"/api/v1"}
	for _, g := range groups.Groups {
		for _, v := range g.Versions {
			paths = append(paths, "/apis/"+v.GroupVersion)
		}
	}
	batches := make([][]string, min(kubectlSessions, len(paths)))
	for i, p := range paths {
		batches[i%len(batches)] = append(batches[i%len(batches)], p)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.discovery = map[string]*discoveryBatch{}
	for _, paths := range batches {
		b := &discoveryBatch{done: make(chan struct{}), docs: map[string][]byte{}, expiry: time.Now().Add(discoveryTimeout)}
		var runs [][]string
		for _, p := range paths {
			k.discovery[p] = b
			runs = append(runs, []string{"--raw=" + p})
		}
		go func() {
			defer close(b.done)
			// the request for /apis is over before this is
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discoveryTimeout)
			defer cancel()
			// one that fails, e.g. of an aggregated API that is down, is asked for again on its own
			out, _, _ := k.session(ctx, k.script("; ", runs))
			if outs := bytes.Split(out, []byte(separator)); len(outs) == len(paths) {
				for i, p := range paths {
					if json.Valid(outs[i]) {
						b.docs[p] = outs[i]
					}
				}
			}
		}()
	}
}

// prefetched returns the discovery document a request asks for, or nil.
func (k *Kubectl) prefetched(req *http.Request) ([]byte, error) {
	if q := req.URL.Query(); len(q) > 1 || (len(q) == 1 && !q.Has("timeout")) {
		return nil, nil
	}
	k.mu.Lock()
	b := k.discovery[req.URL.Path]
	delete(k.discovery, req.URL.Path)
	k.mu.Unlock()
	if b == nil || time.Now().After(b.expiry) {
		return nil, nil
	}
	select {
	case <-b.done:
		return b.docs[req.URL.Path], nil
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}

func (k *Kubectl) cmd(ctx context.Context, script string) *exec.Cmd {
	if k.config != nil { // printf is built into sh, so no process has the kubeconfig as an argument
		script = "sh -c " + quote("config=$(cat); "+script)
	}
	c := newCmd(k.ssh.binary(), k.ssh.commandArgs(script), k.ssh.Env)
	cmd := exec.CommandContext(ctx, c.Path, c.Args[1:]...)
	cmd.Env, cmd.SysProcAttr, cmd.WaitDelay = c.Env, c.SysProcAttr, kubectlWaitDelay
	if k.config != nil {
		cmd.Stdin = bytes.NewReader(k.config)
	}
	return cmd
}

// serverError is how kubectl prints an error of the API server.
var serverError = regexp.MustCompile(`^Error from server(?: \((\w+)\))?: (.*)$`)

// failure tells what a failed run means.
func (k *Kubectl) failure(req *http.Request, err error, stderr string) (*http.Response, error) {
	if ctx := req.Context(); ctx.Err() != nil {
		return nil, ctx.Err()
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exit.ExitCode() == 255 || exit.ExitCode() < 0 { // 255 is ssh's own
		return nil, &SSHError{Stage: "connecting", Err: err, Stderr: stderr}
	}
	last := ""
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if m := serverError.FindStringSubmatch(line); m != nil {
			reason := metav1.StatusReason(m[1])
			return statusResponse(req, statusCode(reason), reason, m[2]), nil
		}
		if strings.HasPrefix(line, "error: ") && strings.Contains(line, "(Unauthorized)") {
			return statusResponse(req, http.StatusUnauthorized, metav1.StatusReasonUnauthorized, strings.TrimPrefix(line, "error: ")), nil
		}
		if line != "" && !strings.HasPrefix(line, "Warning: ") {
			last = line
		}
	}
	if exit.ExitCode() == 127 {
		return nil, fmt.Errorf("%s has no kubectl on the PATH of ssh commands: %s", k.ssh.Target.Host, last)
	}
	if last == "" {
		last = err.Error()
	}
	return nil, fmt.Errorf("kubectl on %s: %s", k.ssh.Target.Host, strings.TrimPrefix(last, "error: "))
}

func statusCode(r metav1.StatusReason) int {
	switch r {
	case metav1.StatusReasonUnauthorized:
		return http.StatusUnauthorized
	case metav1.StatusReasonForbidden:
		return http.StatusForbidden
	case metav1.StatusReasonNotFound:
		return http.StatusNotFound
	case metav1.StatusReasonMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case metav1.StatusReasonNotAcceptable:
		return http.StatusNotAcceptable
	case metav1.StatusReasonConflict:
		return http.StatusConflict
	case metav1.StatusReasonGone, metav1.StatusReasonExpired:
		return http.StatusGone
	case metav1.StatusReasonInvalid:
		return http.StatusUnprocessableEntity
	case metav1.StatusReasonBadRequest:
		return http.StatusBadRequest
	case metav1.StatusReasonTooManyRequests:
		return http.StatusTooManyRequests
	case metav1.StatusReasonServiceUnavailable:
		return http.StatusServiceUnavailable
	case metav1.StatusReasonTimeout, metav1.StatusReasonServerTimeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusInternalServerError
}

func statusResponse(req *http.Request, code int, reason metav1.StatusReason, msg string) *http.Response {
	body, _ := json.Marshal(metav1.Status{
		Kind: "Status", APIVersion: "v1",
		Status: metav1.StatusFailure, Reason: reason, Message: msg, Code: int32(code),
	})
	return response(req, code, "application/json", io.NopCloser(bytes.NewReader(body)))
}

func response(req *http.Request, code int, contentType string, body io.ReadCloser) *http.Response {
	return &http.Response{
		Status: fmt.Sprintf("%d %s", code, http.StatusText(code)), StatusCode: code,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {contentType}}, Body: body, ContentLength: -1, Request: req,
	}
}

// ---- watches and followed logs

// stream answers with kubectl's output as it comes. The API server sends the
// headers of a watch at once, but kubectl shows nothing until there is data, so
// after a moment without an error the request counts as accepted.
func (k *Kubectl) stream(req *http.Request, u *url.URL) (*http.Response, error) {
	ctx, cancel := context.WithCancel(req.Context())
	stderr := newTailBuffer(stderrTail)
	cmd := k.cmd(ctx, k.command("--raw="+u.RequestURI()))
	pr, pw := io.Pipe()
	first := make(chan struct{}, 1)
	cmd.Stdout, cmd.Stderr = &signalWriter{w: pw, first: first}, stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, &SSHError{Stage: "start", Err: err}
	}
	exit := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		exit <- err
		if err != nil && ctx.Err() == nil {
			if resp, ferr := k.failure(req, err, stderr.String()); ferr != nil {
				err = ferr
			} else {
				var st metav1.Status
				_ = json.NewDecoder(resp.Body).Decode(&st)
				err = errors.New(st.Message)
			}
		}
		pw.CloseWithError(err) // nil reads as EOF
	}()
	timer := time.NewTimer(streamStart)
	defer timer.Stop()
	select {
	case err := <-exit:
		if err != nil {
			cancel()
			pr.Close()
			return k.failure(req, err, stderr.String())
		}
	case <-first:
	case <-timer.C:
	case <-ctx.Done():
		cancel()
		pr.Close()
		return nil, req.Context().Err()
	}
	return response(req, http.StatusOK, contentType(u.Path), &streamBody{PipeReader: pr, cancel: cancel}), nil
}

// signalWriter tells when the first data arrives.
type signalWriter struct {
	w     io.Writer
	first chan struct{}
}

func (s *signalWriter) Write(p []byte) (int, error) {
	select {
	case s.first <- struct{}{}:
	default:
	}
	return s.w.Write(p)
}

// streamBody ends ssh when it is closed.
type streamBody struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (b *streamBody) Close() error {
	b.cancel()
	return b.PipeReader.Close()
}

// ---- tables

// tableArgs turns a request for a server-side table into kubectl get
// arguments: --raw cannot ask for one, but kubectl prints it. ok is false for
// anything but a list or a single object.
func tableArgs(path string, q url.Values) (args []string, from, limit int, ok bool) {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	var group, version string
	switch {
	case len(segs) >= 3 && segs[0] == "api":
		version, segs = segs[1], segs[2:]
	case len(segs) >= 4 && segs[0] == "apis":
		group, version, segs = segs[1], segs[2], segs[3:]
	default:
		return nil, 0, 0, false
	}
	ns := ""
	if segs[0] == "namespaces" && len(segs) >= 3 {
		ns, segs = segs[1], segs[2:]
	}
	if len(segs) > 2 { // a subresource
		return nil, 0, 0, false
	}
	for key := range q {
		switch key {
		case "limit":
			limit, _ = strconv.Atoi(q.Get(key))
		case "continue":
			n, err := strconv.Atoi(strings.TrimPrefix(q.Get(key), continuePrefix))
			if err != nil || n < 0 {
				return nil, 0, 0, false
			}
			from = n
		case "labelSelector":
			args = append(args, "--selector="+q.Get(key))
		case "fieldSelector":
			args = append(args, "--field-selector="+q.Get(key))
		case "includeObject", "timeout", "timeoutSeconds":
		default:
			return nil, 0, 0, false
		}
	}
	switch {
	case ns != "":
		args = append(args, "--namespace="+ns)
	case len(segs) == 1:
		args = append(args, "--all-namespaces")
	}
	args = append(args, "--", segs[0]+"."+version+"."+group)
	return append(args, segs[1:]...), from, limit, true
}

// TableColumns asks for more than the table kubectl prints by default. The API
// server always sends the wide columns and, with the metadata, the labels; only
// kubectl has to be told.
type TableColumns struct {
	Wide   bool     // the columns of -o wide, with a priority above 0
	Labels []string // the labels to have in the rows' metadata
}

type tableColumnsKey struct{}

// WithTableColumns returns a context whose table requests get these columns.
func WithTableColumns(ctx context.Context, c TableColumns) context.Context {
	return context.WithValue(ctx, tableColumnsKey{}, c)
}

func tableColumnsOf(ctx context.Context) TableColumns {
	c, _ := ctx.Value(tableColumnsKey{}).(TableColumns)
	return c
}

// table runs kubectl get and turns what it prints back into a Table. kubectl
// has no limit, so the rows are cut here, with continue tokens of our own.
// A second run gets the owners of the objects, which Theseus finds related ones by.
// For the wide columns there is a third: only a comparison with the default
// output tells which ones they are.
// It returns nil, nil when the output does not name the objects (events).
func (k *Kubectl) table(req *http.Request, args []string, from, limit int, extra TableColumns) (*http.Response, error) {
	var more []string
	if extra.Wide {
		more = append(more, "--output=wide")
	}
	if len(extra.Labels) > 0 {
		more = append(more, "--label-columns="+strings.Join(extra.Labels, ","))
	}
	runs := [][]string{append(more, args...), append([]string{ownerColumns, "--no-headers"}, args...)}
	if extra.Wide {
		runs = append(runs, args)
	}
	outs, failed, err := k.run(req, runs...)
	if failed != nil || err != nil {
		return failed, err
	}
	ns, all := "", false
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--namespace="); ok {
			ns = v
		}
		all = all || a == "--all-namespaces"
	}
	tbl, ok := parseTable(string(outs[0]), ns, all, parseOwners(string(outs[1])), extra.Labels)
	if !ok {
		return nil, nil
	}
	if extra.Wide {
		if def, ok := parseTable(string(outs[2]), ns, all, nil, nil); ok {
			markWide(tbl.ColumnDefinitions, def.ColumnDefinitions)
		}
	}
	tbl.Rows = tbl.Rows[min(from, len(tbl.Rows)):]
	if limit > 0 && len(tbl.Rows) > limit {
		left := int64(len(tbl.Rows) - limit)
		tbl.Rows, tbl.RemainingItemCount = tbl.Rows[:limit], &left
		tbl.Continue = continuePrefix + strconv.Itoa(from+limit)
	}
	body, err := json.Marshal(tbl)
	if err != nil {
		return nil, err
	}
	return response(req, http.StatusOK, "application/json", io.NopCloser(bytes.NewReader(body))), nil
}

const ownerColumns = "--output=custom-columns=N:.metadata.namespace,O:.metadata.name,U:.metadata.ownerReferences[*].uid"

// parseOwners reads the output of ownerColumns: the UIDs of the owners by namespace/name.
func parseOwners(out string) map[string][]metav1.OwnerReference {
	owners := map[string][]metav1.OwnerReference{}
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) != 3 || f[2] == "<none>" {
			continue
		}
		if f[0] == "<none>" { // cluster-scoped
			f[0] = ""
		}
		for uid := range strings.SplitSeq(f[2], ",") {
			owners[f[0]+"/"+f[1]] = append(owners[f[0]+"/"+f[1]], metav1.OwnerReference{UID: types.UID(uid)})
		}
	}
	return owners
}

// columnGap separates the headers of kubectl's columns; a header itself has
// at most single spaces.
var columnGap = regexp.MustCompile(` {2,}`)

// markWide gives the columns that are not in the default output the priority
// the API server has for them.
func markWide(cols, defaults []metav1.TableColumnDefinition) {
	if len(defaults) == 0 { // no objects at that moment, so no header either
		return
	}
	for i := range cols {
		if len(defaults) > 0 && cols[i].Name == defaults[0].Name {
			defaults = defaults[1:]
		} else {
			cols[i].Priority = 1
		}
	}
}

// parseTable reads the aligned columns kubectl prints, by the position of their
// headers: cells may be empty or contain spaces. The last columns are those of
// labels, which go to the metadata. ok is false without a NAME column.
func parseTable(out, ns string, allNamespaces bool, owners map[string][]metav1.OwnerReference, labels []string) (tbl *metav1.Table, ok bool) {
	tbl = &metav1.Table{Kind: "Table", APIVersion: "meta.k8s.io/v1",
		ColumnDefinitions: []metav1.TableColumnDefinition{}, Rows: []metav1.TableRow{}}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if strings.TrimSpace(lines[0]) == "" { // no objects: kubectl says so on stderr
		return tbl, true
	}
	var starts []int
	var names []string
	pos := 0
	for _, h := range columnGap.Split(strings.TrimRight(lines[0], " "), -1) {
		pos += strings.Index(lines[0][pos:], h)
		starts, names = append(starts, pos), append(names, h)
		pos += len(h)
	}
	first := 0
	if allNamespaces && names[0] == "NAMESPACE" {
		first = 1 // in the metadata, as the API server has it
	}
	last := len(names) - len(labels)
	if last <= first || names[first] != "NAME" {
		return nil, false
	}
	for _, n := range names[first:last] {
		tbl.ColumnDefinitions = append(tbl.ColumnDefinitions, metav1.TableColumnDefinition{Name: title(n), Type: "string"})
	}
	for _, line := range lines[1:] {
		r := []rune(line)
		cells := make([]string, len(starts))
		for i, start := range starts {
			end := len(r)
			if i+1 < len(starts) {
				end = min(end, starts[i+1])
			}
			if start < end {
				cells[i] = strings.TrimSpace(string(r[start:end]))
			}
		}
		meta := metav1.ObjectMeta{Namespace: ns, Name: cells[first]}
		if first == 1 {
			meta.Namespace = cells[0]
		}
		meta.OwnerReferences = owners[meta.Namespace+"/"+meta.Name]
		for i, l := range labels {
			if v := cells[last+i]; v != "" {
				if meta.Labels == nil {
					meta.Labels = map[string]string{}
				}
				meta.Labels[l] = v
			}
		}
		obj, err := json.Marshal(metav1.PartialObjectMetadata{Kind: "PartialObjectMetadata", APIVersion: "meta.k8s.io/v1", ObjectMeta: meta})
		if err != nil {
			return nil, false
		}
		row := metav1.TableRow{Object: runtime.RawExtension{Raw: obj}}
		for _, c := range cells[first:last] {
			row.Cells = append(row.Cells, c)
		}
		tbl.Rows = append(tbl.Rows, row)
	}
	return tbl, true
}

// title undoes kubectl's upper case: the API server says "Ready" and "Last Seen".
func title(s string) string {
	prev := ' '
	return strings.Map(func(r rune) rune {
		p := prev
		prev = r
		if p == ' ' {
			return r
		}
		return unicode.ToLower(r)
	}, s)
}
