package service

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestContainerTerminal(t *testing.T) {
	pod := &corev1.Pod{Spec: corev1.PodSpec{
		Containers:          []corev1.Container{{Name: "app"}, {Name: "shell", TTY: true, Stdin: true}},
		InitContainers:      []corev1.Container{{Name: "init", Stdin: true}},
		EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{Name: "debug", TTY: true, Stdin: true}}},
	}}
	for _, c := range []struct {
		name              string
		tty, stdin, found bool
	}{
		{"app", false, false, true},
		{"shell", true, true, true},
		{"init", false, true, true},
		{"debug", true, true, true},
		{"nope", false, false, false},
	} {
		tty, stdin, ok := containerTerminal(pod, c.name)
		if tty != c.tty || stdin != c.stdin || ok != c.found {
			t.Errorf("%s: tty %v stdin %v found %v", c.name, tty, stdin, ok)
		}
	}
}

// An attach asks for what the container has; a command always gets a TTY.
func TestExecOptions(t *testing.T) {
	cmd := []string{"sh"}
	if o, stdin := execOptions(ExecRequest{Pod: "p", Container: "c"}, cmd); !o.TTY || o.Attach || len(o.Command) != 1 || !stdin {
		t.Errorf("exec: %+v stdin %v", o, stdin)
	}
	if o, stdin := execOptions(ExecRequest{Pod: "p", Container: "c", Attach: true}, cmd); o.TTY || !o.Attach || o.Command != nil || stdin {
		t.Errorf("attach without a TTY or stdin: %+v stdin %v", o, stdin)
	}
	if o, stdin := execOptions(ExecRequest{Pod: "p", Container: "c", Attach: true, attachTTY: true, attachStdin: true}, cmd); !o.TTY || !stdin {
		t.Errorf("attach with both: %+v stdin %v", o, stdin)
	}
}

func TestCRLFWriter(t *testing.T) {
	var b strings.Builder
	w := crlfWriter{&b}
	for _, s := range []string{"tick 1\n", "tick 2\nti", "ck 3\n"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("write %q: %d %v", s, n, err)
		}
	}
	if b.String() != "tick 1\r\ntick 2\r\ntick 3\r\n" {
		t.Errorf("got %q", b.String())
	}
}
