package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/policy"
	"github.com/fqix/theseus/internal/sanitize"
)

// ---- theseus_exec

type execInput struct {
	Connection  string   `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Pod         string   `json:"pod" jsonschema:"pod name"`
	Container   string   `json:"container,omitempty" jsonschema:"container name; default the pod's default container"`
	Namespace   string   `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Command     []string `json:"command" jsonschema:"the command and its arguments, one per item, e.g. [\"sh\", \"-c\", \"ls /data | head\"]; no shell is added"`
	DryRun      bool     `json:"dry_run,omitempty" jsonschema:"check the pod and show the command without running it"`
	TimeoutSecs int      `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) exec(ctx context.Context, _ *mcp.CallToolRequest, in execInput) (*mcp.CallToolResult, any, error) {
	if in.Pod == "" || len(in.Command) == 0 || in.Command[0] == "" {
		return fail(errors.New("pod and command are required"))
	}
	c, cancel, err := s.begin(ctx, "theseus_exec", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	pods := resolved{Namespaced: true}
	pods.GVR.Resource = "pods"
	ns := c.namespace(pods, in.Namespace, false)
	for _, r := range []string{"pods", "pods/exec"} {
		if err := c.pol.CheckWrite(c.conn, policy.Resource{Resource: r, Namespaced: true}, ns); err != nil {
			return fail(err)
		}
	}
	p, err := c.cl.Kube.CoreV1().Pods(ns).Get(c.ctx, in.Pod, metav1.GetOptions{})
	if err != nil {
		return fail(err)
	}
	container, err := execContainer(p, in.Container)
	if err != nil {
		return fail(err)
	}
	where := fmt.Sprintf("container %s of pod %s/%s", container, ns, in.Pod)
	if in.DryRun {
		line := commandLine(in.Command)
		return textFor(fmt.Sprintf("Run in %s\n%s\n(dry run, nothing was run)\n", where, line), "in "+where+": "+line)
	}
	stdout, stderr := &tailKeeper{max: sanitize.MaxResponseBytes / 2}, &tailKeeper{max: sanitize.MaxResponseBytes / 4}
	err = kstream.Exec(c.ctx, c.cl.Config, kstream.ExecOptions{Namespace: ns, Pod: in.Pod, Container: container, Command: in.Command}, nil, stdout, stderr, nil)
	out := renderExec(stdout, stderr)
	var exit *kstream.ExitError
	switch {
	case errors.As(err, &exit):
		out += fmt.Sprintf("exit code %d\n", exit.Code)
	case errors.Is(c.ctx.Err(), context.DeadlineExceeded):
		return fail(coded(CodeClusterError, "timed out; the command may still be running in "+where+". Output so far:\n"+out))
	case err != nil:
		return fail(err)
	case out == "":
		out = "(no output, exit code 0)\n"
	}
	return text(out)
}

// execContainer picks the container: the named one, the one the pod marks as
// its default, or the first.
func execContainer(p *corev1.Pod, name string) (string, error) {
	var names []string
	for _, c := range p.Spec.Containers {
		names = append(names, c.Name)
	}
	if name == "" {
		if name = p.Annotations["kubectl.kubernetes.io/default-container"]; !slices.Contains(names, name) {
			name = names[0]
		}
	}
	running := false
	for _, cs := range slices.Concat(p.Status.ContainerStatuses, p.Status.InitContainerStatuses, p.Status.EphemeralContainerStatuses) {
		if cs.Name == name {
			running = cs.State.Running != nil
			names = append(names, name)
		}
	}
	if !slices.Contains(names, name) {
		return "", fmt.Errorf("pod %s has no container %s; it has %s", p.Name, name, strings.Join(names, ", "))
	}
	if !running {
		return "", fmt.Errorf("container %s of pod %s is not running", name, p.Name)
	}
	return name, nil
}

func renderExec(stdout, stderr *tailKeeper) string {
	var b strings.Builder
	part := func(name string, k *tailKeeper) {
		data, total := k.kept()
		if total == 0 {
			return
		}
		if name != "" {
			b.WriteString(name + ":\n")
		}
		if total > len(data) {
			fmt.Fprintf(&b, "... (earlier output truncated: showing the last %d KiB of %d KiB — the result is incomplete)\n", len(data)/1024, total/1024)
		}
		b.WriteString(strings.ToValidUTF8(string(data), "\uFFFD"))
		if !strings.HasSuffix(b.String(), "\n") {
			b.WriteByte('\n')
		}
	}
	part("", stdout)
	part("stderr", stderr)
	return b.String()
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// commandLine shows a command as one would type it, so that no argument looks
// like two.
func commandLine(args []string) string {
	words := make([]string, len(args))
	for i, a := range args {
		words[i] = a
		if !plainWord.MatchString(a) {
			words[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(words, " ")
}

// ---- theseus_run

type runInput struct {
	Connection  string            `json:"connection" jsonschema:"connection name from theseus_list_connections"`
	Image       string            `json:"image" jsonschema:"container image, with a tag"`
	Name        string            `json:"name,omitempty" jsonschema:"pod name; default one made from the image"`
	Namespace   string            `json:"namespace,omitempty" jsonschema:"namespace; empty means the connection's default namespace"`
	Command     []string          `json:"command,omitempty" jsonschema:"command and arguments, one per item, in place of the image's own"`
	Env         map[string]string `json:"env,omitempty" jsonschema:"environment variables; no secrets, they are stored in the pod as they are"`
	Port        int               `json:"port,omitempty" jsonschema:"TCP port of the container; a ClusterIP Service of the pod's name is made for it"`
	DryRun      bool              `json:"dry_run,omitempty" jsonschema:"validate and show the objects without storing anything"`
	TimeoutSecs int               `json:"timeout_secs,omitempty" jsonschema:"request timeout in seconds, default 15, max 60"`
}

func (s *Server) run(ctx context.Context, _ *mcp.CallToolRequest, in runInput) (*mcp.CallToolResult, any, error) {
	manifest, err := runManifest(&in)
	if err != nil {
		return fail(err)
	}
	c, cancel, err := s.begin(ctx, "theseus_run", in.Connection, in.TimeoutSecs)
	if err != nil {
		return fail(err)
	}
	defer cancel()
	pods := resolved{Namespaced: true}
	pods.GVR.Resource = "pods"
	ns := c.namespace(pods, in.Namespace, false)
	// apply would change an object that is there
	kinds := []string{"pods"}
	if in.Port > 0 {
		kinds = append(kinds, "services")
	}
	for _, kind := range kinds {
		if err := c.pol.CheckWrite(c.conn, policy.Resource{Resource: kind, Namespaced: true}, ns); err != nil {
			return fail(err)
		}
		var err error
		if kind == "pods" {
			_, err = c.cl.Kube.CoreV1().Pods(ns).Get(c.ctx, in.Name, metav1.GetOptions{})
		} else {
			_, err = c.cl.Kube.CoreV1().Services(ns).Get(c.ctx, in.Name, metav1.GetOptions{})
		}
		if err == nil {
			return fail(fmt.Errorf("%s %s/%s already exists; give another name", kind, ns, in.Name))
		}
		if !apierrors.IsNotFound(err) {
			return fail(err)
		}
	}
	changes, err := kube.Apply(c.ctx, c.cl, manifest, ns, c.writeOptions(in.DryRun, false))
	if err != nil {
		if len(changes) > 0 && !in.DryRun {
			return fail(fmt.Errorf("%w\nthe objects before the failure were created:\n%s", err, renderChanges(changes)))
		}
		return fail(err)
	}
	if in.DryRun {
		return textFor(renderChanges(changes), runSummary(in, ns))
	}
	return text(renderChanges(changes) + fmt.Sprintf("Follow it with theseus_get, theseus_logs or theseus_diagnose; delete it with theseus_delete (pods, %s) when it is no longer needed.\n", in.Name))
}

// runSummary says all that was asked for; the rest of the pod is defaults.
func runSummary(in runInput, ns string) string {
	s := fmt.Sprintf("Pod %s in %s with image %s", in.Name, ns, in.Image)
	if len(in.Command) > 0 {
		s += " | command: " + commandLine(in.Command)
	}
	if in.Port > 0 {
		s += fmt.Sprintf(" | stays up behind a Service on port %d", in.Port)
	}
	var env []string
	for k, v := range in.Env {
		env = append(env, commandLine([]string{k + "=" + v}))
	}
	if slices.Sort(env); len(env) > 0 {
		s += " | env: " + strings.Join(env, " ")
	}
	return s
}

// runManifest checks the input, fills in the name and returns the objects to
// create: a pod, which runs once unless it serves a port, and its Service.
func runManifest(in *runInput) (string, error) {
	if in.Image == "" || strings.ContainsAny(in.Image, " \t\n") {
		return "", errors.New("image is required, e.g. docker.io/library/nginx:1.29")
	}
	if in.Port < 0 || in.Port > 65535 {
		return "", fmt.Errorf("invalid port %d", in.Port)
	}
	if in.Name == "" {
		// the same input gives the same name: a dry run shows the one the pod will get
		same := *in
		same.DryRun, same.TimeoutSecs = false, 0
		raw, err := json.Marshal(same)
		if err != nil {
			return "", err
		}
		in.Name = imageName(in.Image) + "-" + shortHash(raw)
	}
	if errs := validation.IsDNS1035Label(in.Name); len(errs) > 0 { // what a Service accepts
		return "", fmt.Errorf("invalid name %q: %s", in.Name, errs[0])
	}
	labels := map[string]string{"app.kubernetes.io/name": in.Name, "app.kubernetes.io/managed-by": "theseus"}
	pod := corev1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: in.Name, Labels: labels},
		Spec:       corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "main", Image: in.Image, Command: in.Command}}},
	}
	c := &pod.Spec.Containers[0]
	for k, v := range in.Env {
		c.Env = append(c.Env, corev1.EnvVar{Name: k, Value: v})
	}
	slices.SortFunc(c.Env, func(a, b corev1.EnvVar) int { return strings.Compare(a.Name, b.Name) })
	objs := []any{&pod}
	if in.Port > 0 {
		pod.Spec.RestartPolicy = corev1.RestartPolicyAlways
		c.Ports = []corev1.ContainerPort{{ContainerPort: int32(in.Port)}}
		objs = append(objs, &corev1.Service{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
			ObjectMeta: metav1.ObjectMeta{Name: in.Name, Labels: labels},
			Spec:       corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Port: int32(in.Port), TargetPort: intstr.FromInt32(int32(in.Port))}}},
		})
	}
	var docs []string
	for _, o := range objs {
		m, err := toYAML(o)
		if err != nil {
			return "", err
		}
		docs = append(docs, m)
	}
	return strings.Join(docs, "---\n"), nil
}

var notNameChars = regexp.MustCompile(`[^a-z0-9]+`)

// imageName is the last part of an image's name, made fit for an object name.
func imageName(image string) string {
	image, _, _ = strings.Cut(image, "@")
	base, _, _ := strings.Cut(path.Base(image), ":")
	n := strings.Trim(notNameChars.ReplaceAllString(strings.ToLower(base), "-"), "-")
	if n == "" || n[0] < 'a' {
		n = "run-" + n
	}
	return strings.Trim(n[:min(len(n), 40)], "-")
}

func shortHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:3])
}
