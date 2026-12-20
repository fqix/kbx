// Package askpass lets ssh ask the Theseus GUI for passwords, OTP codes and host
// key confirmations.
//
// The GUI runs a Server on a private unix socket and passes its address and a
// one-time token to ssh through the environment, with SSH_ASKPASS pointing at
// the Theseus binary itself. When ssh runs that binary to ask something, Theseus sees
// the environment, switches to client mode (RunClient), forwards the prompt
// over the socket and prints the answer for ssh.
package askpass

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	envSocket = "THESEUS_ASKPASS_SOCKET"
	envToken  = "THESEUS_ASKPASS_TOKEN"
	// answerTimeout bounds how long ssh waits for the user.
	answerTimeout = 5 * time.Minute
)

// Kind tells the GUI how to ask.
const (
	KindSecret  = "secret"  // password, passphrase or OTP: masked input
	KindConfirm = "confirm" // yes/no, such as an unknown host key
)

// Request is one question from ssh.
type Request struct {
	Prompt string `json:"prompt"`
	Kind   string `json:"kind"`
}

// Handler answers a request; ok=false means the user cancelled.
type Handler func(ctx context.Context, req Request) (answer string, ok bool)

type wireRequest struct {
	Token  string `json:"token"`
	Prompt string `json:"prompt"`
}

type wireResponse struct {
	OK     bool   `json:"ok"`
	Answer string `json:"answer"`
}

// Server receives askpass requests on a private unix socket.
type Server struct {
	dir     string
	socket  string
	token   string
	exe     string
	handler Handler
	ln      net.Listener
	wg      sync.WaitGroup
}

// NewServer starts a Server. exe is the program ssh should run as SSH_ASKPASS
// (normally the Theseus binary itself).
func NewServer(exe string, h Handler) (*Server, error) {
	dir, err := os.MkdirTemp("", "theseus-askpass-")
	if err != nil {
		return nil, fmt.Errorf("create askpass dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("set askpass dir mode: %w", err)
	}
	tok := make([]byte, 32)
	if _, err := rand.Read(tok); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("generate askpass token: %w", err)
	}
	s := &Server{dir: dir, socket: filepath.Join(dir, "s"), token: hex.EncodeToString(tok), exe: exe, handler: h}
	if s.ln, err = net.Listen("unix", s.socket); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("listen on askpass socket: %w", err)
	}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Env returns the environment to give ssh so it asks through this server.
func (s *Server) Env() []string {
	return []string{
		"SSH_ASKPASS=" + s.exe,
		"SSH_ASKPASS_REQUIRE=force",
		envSocket + "=" + s.socket,
		envToken + "=" + s.token,
	}
}

// Close stops the server and removes the socket.
func (s *Server) Close() error {
	err := s.ln.Close()
	s.wg.Wait()
	os.RemoveAll(s.dir)
	return err
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := bufio.NewReader(io.LimitReader(conn, 64*1024)).ReadBytes('\n')
	if err != nil {
		return
	}
	var req wireRequest
	if json.Unmarshal(line, &req) != nil || subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
		return // not our ssh: drop silently
	}
	_ = conn.SetReadDeadline(time.Time{})
	ctx, cancel := context.WithTimeout(context.Background(), answerTimeout)
	defer cancel()
	answer, ok := s.handler(ctx, Request{Prompt: req.Prompt, Kind: kindOf(req.Prompt)})
	data, _ := json.Marshal(wireResponse{OK: ok, Answer: answer})
	_, _ = conn.Write(append(data, '\n'))
}

// kindOf guesses from OpenSSH's prompt whether it wants yes/no.
func kindOf(prompt string) string {
	p := strings.ToLower(prompt)
	if strings.Contains(p, "(yes/no") || strings.Contains(p, "continue connecting") {
		return KindConfirm
	}
	return KindSecret
}

// ClientMode reports whether this process was started by ssh as SSH_ASKPASS.
func ClientMode() bool {
	return os.Getenv(envSocket) != "" && os.Getenv(envToken) != ""
}

// RunClient forwards the prompt (args[0], as ssh passes it) to the GUI and
// writes the answer to stdout. It returns the process exit code: non-zero
// tells ssh the user cancelled.
func RunClient(args []string, stdout, stderr io.Writer) int {
	prompt := strings.Join(args, " ")
	conn, err := net.DialTimeout("unix", os.Getenv(envSocket), 5*time.Second)
	if err != nil {
		fmt.Fprintln(stderr, "Theseus askpass: cannot reach Theseus:", err)
		return 1
	}
	defer conn.Close()
	data, _ := json.Marshal(wireRequest{Token: os.Getenv(envToken), Prompt: prompt})
	if _, err := conn.Write(append(data, '\n')); err != nil {
		fmt.Fprintln(stderr, "Theseus askpass:", err)
		return 1
	}
	_ = conn.SetReadDeadline(time.Now().Add(answerTimeout + 10*time.Second))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		fmt.Fprintln(stderr, "Theseus askpass: no answer:", err)
		return 1
	}
	var resp wireResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		fmt.Fprintln(stderr, "Theseus askpass: bad answer:", err)
		return 1
	}
	if !resp.OK {
		return 1
	}
	fmt.Fprintln(stdout, resp.Answer)
	return 0
}

// Broker connects a Server to a UI: each request gets an ID, is announced
// through notify, and waits until Answer is called with that ID.
type Broker struct {
	notify func(id string, req Request)
	mu     sync.Mutex
	next   int
	wait   map[string]chan wireResponse
}

// NewBroker creates a Broker; notify typically emits a GUI event.
func NewBroker(notify func(id string, req Request)) *Broker {
	return &Broker{notify: notify, wait: map[string]chan wireResponse{}}
}

// Handle is a Handler that waits for the UI's answer.
func (b *Broker) Handle(ctx context.Context, req Request) (string, bool) {
	b.mu.Lock()
	b.next++
	id := fmt.Sprintf("ask-%d", b.next)
	ch := make(chan wireResponse, 1)
	b.wait[id] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.wait, id)
		b.mu.Unlock()
	}()
	b.notify(id, req)
	select {
	case r := <-ch:
		return r.Answer, r.OK
	case <-ctx.Done():
		return "", false
	}
}

// ErrUnknownRequest means the request was already answered or timed out.
var ErrUnknownRequest = errors.New("askpass request is no longer pending")

// Answer delivers the user's answer; ok=false cancels.
func (b *Broker) Answer(id, answer string, ok bool) error {
	b.mu.Lock()
	ch, found := b.wait[id]
	b.mu.Unlock()
	if !found {
		return ErrUnknownRequest
	}
	ch <- wireResponse{OK: ok, Answer: answer}
	return nil
}
