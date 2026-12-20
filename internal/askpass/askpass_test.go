package askpass

import (
	"bytes"
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
)

func setEnv(t *testing.T, env []string) {
	t.Helper()
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		t.Setenv(k, v)
	}
}

// answering returns a Broker that answers every request with answer/ok.
func answering(answer string, ok bool, seen *Request) *Broker {
	var b *Broker
	b = NewBroker(func(id string, req Request) {
		if seen != nil {
			*seen = req
		}
		go func() { _ = b.Answer(id, answer, ok) }()
	})
	return b
}

func TestRoundTrip(t *testing.T) {
	var got Request
	s, err := NewServer("/path/to/theseus", answering("s3cret", true, &got).Handle)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	setEnv(t, s.Env())
	if !ClientMode() {
		t.Fatal("client mode should be detected from the environment")
	}
	var out, errOut bytes.Buffer
	if code := RunClient([]string{"user@host's password: "}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if out.String() != "s3cret\n" || got.Kind != KindSecret || !strings.Contains(got.Prompt, "password") {
		t.Fatalf("got answer %q for %+v", out.String(), got)
	}
	if os.Getenv("SSH_ASKPASS") != "/path/to/theseus" || os.Getenv("SSH_ASKPASS_REQUIRE") != "force" {
		t.Fatal("ssh should be told to use the given executable as askpass")
	}
}

func TestCancel(t *testing.T) {
	s, err := NewServer("theseus", answering("", false, nil).Handle)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	setEnv(t, s.Env())
	var out, errOut bytes.Buffer
	if code := RunClient([]string{"Verification code: "}, &out, &errOut); code == 0 || out.Len() != 0 {
		t.Fatalf("a cancelled request should exit non-zero with no output (exit %d, out %q)", code, out.String())
	}
	if err := NewBroker(func(string, Request) {}).Answer("ask-999", "x", true); err != ErrUnknownRequest {
		t.Fatalf("answering an unknown request: %v", err)
	}
}

func TestKindOf(t *testing.T) {
	if kindOf("Are you sure you want to continue connecting (yes/no/[fingerprint])?") != KindConfirm {
		t.Fatal("host key prompts should be confirmations")
	}
	if kindOf("Verification code: ") != KindSecret || kindOf("Enter passphrase for key '/x': ") != KindSecret {
		t.Fatal("other prompts should be secrets")
	}
}

func TestWrongTokenIsIgnored(t *testing.T) {
	called := false
	s, err := NewServer("theseus", func(context.Context, Request) (string, bool) { called = true; return "x", true })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	setEnv(t, s.Env())
	t.Setenv(envToken, "wrong")
	var out, errOut bytes.Buffer
	if code := RunClient([]string{"pw"}, &out, &errOut); code == 0 || called {
		t.Fatalf("a wrong token must not reach the handler (exit %d, called %v)", code, called)
	}
}

func TestCleanup(t *testing.T) {
	s, err := NewServer("theseus", func(context.Context, Request) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(s.dir); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Fatalf("askpass dir should exist and be private: %v %v", fi.Mode(), err)
	}
	s.Close()
	if _, err := net.Dial("unix", s.socket); err == nil {
		t.Fatal("socket should be gone after Close")
	}
	if _, err := os.Stat(s.dir); !os.IsNotExist(err) {
		t.Fatal("dir should be removed after Close")
	}
}
