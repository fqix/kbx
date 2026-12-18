package agent

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"

	"github.com/fqix/kbx/internal/kstream"
)

// Streaming endpoints; full paths are <path><connection ID>. The agent runs
// exec and port-forward itself (it holds the credentials) and carries only
// the data over the HTTP/2 stream, so no protocol upgrade crosses the session.
const (
	ExecPath        = "/kbx/v1/exec/"
	PortForwardPath = "/kbx/v1/portforward/"
)

// Frames on an exec stream: a type byte, a 4-byte big-endian length, the payload.
const (
	FrameOptions  byte = 1 // client -> agent, first: JSON kstream.ExecOptions
	FrameStdin    byte = 2 // client -> agent
	FrameStdinEOF byte = 3 // client -> agent: stdin is closed
	FrameResize   byte = 4 // client -> agent: JSON kstream.Size
	FrameStdout   byte = 5 // agent -> client
	FrameStderr   byte = 6 // agent -> client
	FrameExit     byte = 7 // agent -> client, last: JSON ExecResult
)

// ErrorTrailer carries the error that ended a port-forward stream.
const ErrorTrailer = "Kbx-Error"

const maxFrame = 1 << 20

// ExecResult ends an exec stream: the exit code, or the error that stopped the command.
type ExecResult struct {
	Code  int    `json:"code"`
	Error string `json:"error,omitempty"`
}

// WriteFrame writes one frame.
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	var h [5]byte
	h[0] = typ
	binary.BigEndian.PutUint32(h[1:], uint32(len(payload)))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads one frame.
func ReadFrame(r io.Reader) (typ byte, payload []byte, err error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("frame of %d bytes is too large", n)
	}
	payload = make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return h[0], payload, nil
}

// frameWriter writes each Write as one frame of a type and flushes it; writers
// of different types may share a lock so frames do not interleave.
type frameWriter struct {
	mu    *sync.Mutex
	w     io.Writer
	flush func()
	typ   byte
}

func (f frameWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for off := 0; off < len(p); off += maxFrame {
		end := min(off+maxFrame, len(p))
		if err := WriteFrame(f.w, f.typ, p[off:end]); err != nil {
			return off, err
		}
	}
	if f.flush != nil {
		f.flush()
	}
	return len(p), nil
}

// ---- agent side

// serveExec runs a command for a client: it reads the options, stdin and
// resizes from the request body and streams output and the result back.
func serveExec(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error) {
	typ, payload, err := ReadFrame(r.Body)
	if err != nil || typ != FrameOptions {
		writeStatus(w, http.StatusBadRequest, "KbxBadRequest", "exec stream must start with the options")
		return
	}
	var o kstream.ExecOptions
	if err := json.Unmarshal(payload, &o); err != nil {
		writeStatus(w, http.StatusBadRequest, "KbxBadRequest", "invalid exec options: "+err.Error())
		return
	}
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}
	w.WriteHeader(http.StatusOK)
	flush()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stdinR, stdinW := io.Pipe()
	resize := make(chan kstream.Size, 4)
	// stdin is written by its own goroutine, so a command that has not read
	// its input yet does not hold up the resizes behind it
	stdin := make(chan []byte, 64)
	go func() {
		for b := range stdin {
			if _, err := stdinW.Write(b); err != nil {
				for range stdin { // drain; the command stopped reading
				}
				return
			}
		}
		stdinW.Close()
	}()
	go func() { // request body: stdin and resizes, until the client is done
		defer close(resize)
		stdinOpen := true
		closeStdin := func() {
			if stdinOpen {
				close(stdin)
				stdinOpen = false
			}
		}
		defer closeStdin()
		for {
			typ, payload, err := ReadFrame(r.Body)
			if err != nil {
				if !errors.Is(err, io.EOF) {
					cancel() // the client went away
				}
				return
			}
			switch typ {
			case FrameStdin:
				if stdinOpen {
					select {
					case stdin <- payload:
					case <-ctx.Done():
						return
					}
				}
			case FrameStdinEOF:
				closeStdin()
			case FrameResize:
				var s kstream.Size
				if json.Unmarshal(payload, &s) == nil {
					select {
					case resize <- s:
					default: // the command is not reading resizes; drop it
					}
				}
			}
		}
	}()
	var mu sync.Mutex
	stdout := frameWriter{mu: &mu, w: w, flush: flush, typ: FrameStdout}
	stderr := frameWriter{mu: &mu, w: w, flush: flush, typ: FrameStderr}
	res := ExecResult{}
	if err := run(ctx, o, stdinR, stdout, stderr, resize); err != nil {
		if ee, ok := errors.AsType[*kstream.ExitError](err); ok {
			res.Code = ee.Code
		} else {
			res.Code, res.Error = -1, err.Error()
		}
	}
	stdinR.Close()
	b, _ := json.Marshal(res)
	mu.Lock()
	_ = WriteFrame(w, FrameExit, b)
	mu.Unlock()
	flush()
}

// servePortForward forwards the request body to a pod port and the port's
// output to the response body; an error that ends it goes in ErrorTrailer.
func servePortForward(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, namespace, pod string, port int, conn io.ReadWriteCloser) error) {
	q := r.URL.Query()
	port, err := strconv.Atoi(q.Get("port"))
	if err != nil || port <= 0 || port > 65535 || q.Get("namespace") == "" || q.Get("pod") == "" {
		writeStatus(w, http.StatusBadRequest, "KbxBadRequest", "port forward needs namespace, pod and port")
		return
	}
	w.Header().Set("Trailer", ErrorTrailer)
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	conn := &streamRW{r: r.Body, w: w, flusher: flusher}
	if err := run(r.Context(), q.Get("namespace"), q.Get("pod"), port, conn); err != nil {
		w.Header().Set(ErrorTrailer, err.Error())
	}
}

// streamRW is an HTTP/2 request body and response writer as one connection.
type streamRW struct {
	r       io.ReadCloser
	w       io.Writer
	flusher http.Flusher
	mu      sync.Mutex
	closed  bool
}

func (s *streamRW) Read(p []byte) (int, error) { return s.r.Read(p) }

func (s *streamRW) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, io.ErrClosedPipe
	}
	n, err := s.w.Write(p)
	if s.flusher != nil {
		s.flusher.Flush()
	}
	return n, err
}

func (s *streamRW) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return s.r.Close()
}

// ---- client side

// ExecRemote runs a command through the agent reached by rt, like kstream.Exec.
func ExecRemote(ctx context.Context, rt http.RoundTripper, id string, o kstream.ExecOptions, stdin io.Reader, stdout, stderr io.Writer, resize <-chan kstream.Size) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bodyR, bodyW := io.Pipe()
	defer bodyW.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://kbx-agent"+ExecPath+url.PathEscape(id), bodyR)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	send := func(typ byte, payload []byte) error {
		mu.Lock()
		defer mu.Unlock()
		return WriteFrame(bodyW, typ, payload)
	}
	opts, _ := json.Marshal(o)
	go func() {
		if send(FrameOptions, opts) != nil {
			return
		}
		if stdin != nil {
			go func() {
				buf := make([]byte, 32<<10)
				for {
					n, err := stdin.Read(buf)
					if n > 0 && send(FrameStdin, buf[:n]) != nil {
						return
					}
					if err != nil {
						_ = send(FrameStdinEOF, nil)
						return
					}
				}
			}()
		}
		for {
			select {
			case s, ok := <-resize:
				if !ok {
					resize = nil
					continue
				}
				b, _ := json.Marshal(s)
				if send(FrameResize, b) != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}
	for {
		typ, payload, err := ReadFrame(resp.Body)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("exec stream ended early: %w", err)
		}
		switch typ {
		case FrameStdout:
			if _, err := stdout.Write(payload); err != nil {
				return err
			}
		case FrameStderr:
			if stderr != nil {
				if _, err := stderr.Write(payload); err != nil {
					return err
				}
			}
		case FrameExit:
			var res ExecResult
			if err := json.Unmarshal(payload, &res); err != nil {
				return fmt.Errorf("invalid exec result: %w", err)
			}
			switch {
			case res.Error != "":
				return errors.New(res.Error)
			case res.Code != 0:
				return &kstream.ExitError{Code: res.Code}
			}
			return nil
		}
	}
}

// PortForwardRemote forwards one connection to a pod port through the agent
// reached by rt, like kstream.PortForward.
func PortForwardRemote(ctx context.Context, rt http.RoundTripper, id, namespace, pod string, port int, conn io.ReadWriteCloser) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	q := url.Values{"namespace": {namespace}, "pod": {pod}, "port": {strconv.Itoa(port)}}
	bodyR, bodyW := io.Pipe()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://kbx-agent"+PortForwardPath+url.PathEscape(id)+"?"+q.Encode(), bodyR)
	if err != nil {
		return err
	}
	go func() { // local -> pod
		_, err := io.Copy(bodyW, conn)
		bodyW.CloseWithError(err)
	}()
	resp, err := rt.RoundTrip(req)
	if err != nil {
		conn.Close()
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return statusError(resp)
	}
	_, copyErr := io.Copy(conn, resp.Body) // pod -> local
	conn.Close()
	if msg := resp.Trailer.Get(ErrorTrailer); msg != "" {
		return errors.New(msg)
	}
	if copyErr != nil && ctx.Err() == nil {
		return copyErr
	}
	return nil
}

// statusError turns an agent's or API server's error response into an error.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var st struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &st) == nil && st.Message != "" {
		return fmt.Errorf("%s (HTTP %d)", st.Message, resp.StatusCode)
	}
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, body)
}
