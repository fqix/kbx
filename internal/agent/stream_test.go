package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fqix/kbx/internal/kstream"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// h2Server serves mux over HTTP/2 and returns a transport that sends the
// agent's http://kbx-agent/... requests to it.
func h2Server(t *testing.T, mux http.Handler) http.RoundTripper {
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		r.URL.Scheme, r.URL.Host = "https", srv.Listener.Addr().String()
		return tr.RoundTrip(r)
	})
}

func TestExecStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ExecPath+"{id}", func(w http.ResponseWriter, r *http.Request) {
		serveExec(w, r, func(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error {
			if o.Pod == "fail" {
				return errors.New("pod is gone")
			}
			s := <-resize
			fmt.Fprintf(stdout, "%s in %s/%s %dx%d\n", o.Command[0], r.PathValue("id"), o.Pod, s.Width, s.Height)
			if _, err := io.Copy(stdout, stdin); err != nil {
				return err
			}
			stderr.Write([]byte("warning"))
			return &kstream.ExitError{Code: 3}
		})
	})
	rt := h2Server(t, mux)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resize := make(chan kstream.Size, 1)
	resize <- kstream.Size{Width: 80, Height: 24}
	var out, errOut bytes.Buffer
	err := ExecRemote(ctx, rt, "c1", kstream.ExecOptions{Pod: "web", Command: []string{"sh"}}, strings.NewReader("hello"), &out, &errOut, resize)
	var ee *kstream.ExitError
	if !errors.As(err, &ee) || ee.Code != 3 {
		t.Fatalf("exit: %v", err)
	}
	if out.String() != "sh in c1/web 80x24\nhello" || errOut.String() != "warning" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}

	err = ExecRemote(ctx, rt, "c1", kstream.ExecOptions{Pod: "fail"}, nil, &out, nil, nil)
	if err == nil || err.Error() != "pod is gone" {
		t.Errorf("failed exec: %v", err)
	}
}

func TestPortForwardStream(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PortForwardPath+"{id}", func(w http.ResponseWriter, r *http.Request) {
		servePortForward(w, r, func(ctx context.Context, ns, pod string, port int, conn io.ReadWriteCloser) error {
			if port == 81 {
				return errors.New("nothing listens on port 81")
			}
			buf := make([]byte, 4)
			if _, err := io.ReadFull(conn, buf); err != nil {
				return err
			}
			fmt.Fprintf(conn, "%s %s/%s:%d", strings.ToUpper(string(buf)), ns, pod, port)
			return conn.Close()
		})
	})
	rt := h2Server(t, mux)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	local, remote := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- PortForwardRemote(ctx, rt, "c1", "apps", "web", 80, remote) }()
	if _, err := local.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(local)
	if string(got) != "PING apps/web:80" {
		t.Errorf("forwarded: %q", got)
	}
	if err := <-done; err != nil {
		t.Errorf("forward: %v", err)
	}

	local, remote = net.Pipe()
	go func() { done <- PortForwardRemote(ctx, rt, "c1", "apps", "web", 81, remote) }()
	io.ReadAll(local)
	if err := <-done; err == nil || !strings.Contains(err.Error(), "port 81") {
		t.Errorf("failed forward: %v", err)
	}
}

func TestStreamReadOnly(t *testing.T) {
	h := NewHandler(SessionConfig{Protocol: ProtocolVersion, Contexts: []ContextConfig{
		{ID: "prod", Source: "kbx", Server: "https://127.0.0.1:1", ReadOnly: true},
	}}, log.New(io.Discard, "", 0))
	for _, path := range []string{ExecPath + "prod", PortForwardPath + "prod?namespace=a&pod=b&port=80", ExecPath + "nope"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("")))
		var st struct{ Reason string }
		json.Unmarshal(rec.Body.Bytes(), &st)
		want, reason := http.StatusForbidden, "KbxReadOnly"
		if strings.Contains(path, "nope") {
			want, reason = http.StatusNotFound, "KbxUnknownContext"
		}
		if rec.Code != want || st.Reason != reason {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	WriteFrame(&b, FrameStdin, []byte("abc"))
	WriteFrame(&b, FrameStdinEOF, nil)
	typ, p, err := ReadFrame(&b)
	if err != nil || typ != FrameStdin || string(p) != "abc" {
		t.Fatal(typ, p, err)
	}
	if typ, p, err = ReadFrame(&b); err != nil || typ != FrameStdinEOF || len(p) != 0 {
		t.Fatal(typ, p, err)
	}
	b.Write([]byte{FrameStdout, 0xff, 0, 0, 0})
	if _, _, err := ReadFrame(&b); err == nil {
		t.Error("an oversized frame was read")
	}
}
