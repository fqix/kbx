package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Every change is confirmed by the user, unless they turned that off: the tool
// does a dry run first, the client shows what it says and asks, and only then
// the change is made. A client that cannot ask gets no changes done.

const (
	confirmID      = "confirm"
	confirmTTL     = 30 * time.Minute
	maxConfirmText = 4000
)

// asked is a question the user has not answered yet.
type asked struct {
	call    string // the tool and its arguments
	expires time.Time
}

// addWriteTool registers a tool that changes a cluster. dryRun points at the
// argument that makes a call only a preview.
func addWriteTool[In any](srv *mcp.Server, s *Server, t *mcp.Tool, dryRun func(*In) *bool, h mcp.ToolHandlerFor[In, any]) {
	mcp.AddTool(srv, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		if *dryRun(&in) || !s.mustConfirm() {
			return h(ctx, req, in)
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return fail(err)
		}
		call := t.Name + " " + string(raw)
		if req.Params.RequestState != "" {
			if err := s.answered(req, call); err != nil {
				return fail(err)
			}
			return h(ctx, req, in)
		}
		preview := in
		*dryRun(&preview) = true
		res, _, err := h(ctx, req, preview)
		if err != nil || res == nil || res.IsError {
			return res, nil, err // it would fail, so there is nothing to confirm
		}
		shown := resultText(res)
		summary, _ := res.Meta[summaryKey].(string)
		if !canAsk(req) {
			return fail(coded(CodeNotConfirmed, "nothing was changed: the user has to confirm each change, and this MCP client cannot ask them. "+
				"Tell the user what you want to do; they can turn the question off in Theseus under "+s.opts.Client.Settings+". The change would have been:\n"+shown))
		}
		return &mcp.CallToolResult{
			InputRequests: mcp.InputRequestMap{confirmID: &mcp.ElicitParams{
				Mode:            "form",
				Message:         confirmText(t.Title, connectionOf(raw), shown, summary, !strings.HasPrefix(t.Name, "theseus_helm_")),
				RequestedSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			}},
			RequestState: s.ask(call),
		}, nil, nil
	})
}

// mustConfirm reports whether changes need the user's confirmation. It is read
// on every call, like the rest of the policy.
func (s *Server) mustConfirm() bool {
	if s.opts.ConfirmsWrites {
		return false
	}
	cfg, err := s.opts.Config.LoadConfig()
	return err != nil || !cfg.MCP.SkipConfirm
}

// canAsk reports whether the client can show a form to the user.
func canAsk(req *mcp.CallToolRequest) bool {
	caps := req.ClientCapabilities()
	// a client that names no mode means forms
	return caps != nil && caps.Elicitation != nil && (caps.Elicitation.Form != nil || caps.Elicitation.URL == nil)
}

// ask remembers a question and returns the token its answer has to bring.
func (s *Server) ask(call string) string {
	token := rand.Text()
	now := time.Now()
	s.askedMu.Lock()
	defer s.askedMu.Unlock()
	for k, a := range s.asked {
		if now.After(a.expires) {
			delete(s.asked, k)
		}
	}
	if s.asked == nil {
		s.asked = map[string]asked{}
	}
	s.asked[token] = asked{call: call, expires: now.Add(confirmTTL)}
	return token
}

// answered checks that the user accepted this very call. A question is
// answered once.
func (s *Server) answered(req *mcp.CallToolRequest, call string) error {
	s.askedMu.Lock()
	a, ok := s.asked[req.Params.RequestState]
	delete(s.asked, req.Params.RequestState)
	s.askedMu.Unlock()
	if !ok || a.call != call || time.Now().After(a.expires) {
		return coded(CodeNotConfirmed, "nothing was changed: the confirmation is not for this change, or it is too old; call the tool again")
	}
	r, ok := req.Params.InputResponses[confirmID].(*mcp.ElicitResult)
	switch {
	case ok && r.Action == "accept":
		return nil
	case ok && r.Action == "decline":
		return coded(CodeNotConfirmed, "nothing was changed: the user declined this change. Do not try it again or another way; ask what they want instead")
	}
	// closed without an answer, or nobody was there to be asked, as in claude -p
	return coded(CodeNotConfirmed, "nothing was changed: the user did not answer whether to make this change; the MCP client may not have been able to show the question. Do not try another way; tell the user what you wanted to do")
}

// connectionOf reads the connection from the arguments of a call.
func connectionOf(args []byte) string {
	var in struct {
		Connection string `json:"connection"`
	}
	_ = json.Unmarshal(args, &in)
	return in.Connection
}

func resultText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

// What Claude Code shows of a question: three lines, each cut off at the width
// of the terminal.
const (
	confirmLines = 2 // after the first one, which says what is asked
	confirmWidth = 100
)

// confirmText is the question. Its first lines say where and what is changed,
// or that this is not all of it; the whole preview follows for clients that
// show more. The preview holds text of the model and of the cluster: control
// characters could hide a part of it. diff says that the preview is one of
// renderChanges; read as a diff, any other text could leave out lines.
func confirmText(title, connection, shown, summary string, diff bool) string {
	shown, summary = strings.TrimSpace(printable(shown)), printable(summary)
	whole := summary != ""
	if !whole {
		summary = changedLines(shown, diff, false)
		if whole = len(wrap(summary)) <= confirmLines; !whole {
			summary = changedLines(shown, diff, true)
		}
	}
	lines := wrap(summary)
	whole = whole && len(lines) <= confirmLines
	first := "Theseus on " + printable(connection) + ": " + title + "?"
	if whole {
		return first + "\n" + strings.Join(lines, "\n")
	}
	if n := len(shown); n > maxConfirmText {
		cut := strings.ToValidUTF8(shown[:maxConfirmText], "")
		shown = cut + fmt.Sprintf("\n... %d more bytes are not shown", n-len(cut))
	}
	return first + " (NOT ALL SHOWN: decline and ask for a dry run to read it)\n" + strings.Join(lines, "\n") + "\n\n" + shown
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return '\uFFFD'
		}
		return r
	}, s)
}

// changedLines puts what a preview changes on one line, without the notes
// about the dry run and the unchanged lines of a diff. short also leaves out
// the content of new objects.
func changedLines(shown string, diff, short bool) string {
	var parts []string
	inDiff, created := false, false
	for line := range strings.Lines(shown) {
		line = strings.TrimRight(line, "\n")
		if diff && strings.HasPrefix(line, "@@ ") {
			inDiff, created = true, strings.HasPrefix(line, "@@ -0,0 ")
			continue
		}
		inDiff = inDiff && line != "" && strings.ContainsRune("+- ", rune(line[0]))
		if inDiff && (line[0] == ' ' || short && created) {
			continue
		}
		for _, note := range []string{" (dry run, nothing stored)", " (dry run, nothing deleted)"} {
			line = strings.Replace(line, note, "", 1)
		}
		if line = strings.Join(strings.Fields(line), " "); line != "" && line != "+" && line != "-" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " | ")
}

// wrap breaks a text into lines of confirmWidth columns, at spaces if it can.
func wrap(s string) []string {
	var lines []string
	start, space, width := 0, -1, 0
	for i, r := range s {
		w := 1
		if r >= 0x1100 { // roughly the characters that take two columns
			w = 2
		}
		if width+w > confirmWidth || r == '\n' {
			end, next := i, i
			if r != '\n' && space > start+confirmWidth/2 {
				end, next = space, space+1
			}
			lines = append(lines, s[start:end])
			start, space, width = next, -1, 0
			for _, c := range s[start:i] {
				if width++; c >= 0x1100 {
					width++
				}
			}
			if r == '\n' {
				start = i + 1
				continue
			}
		}
		if r == ' ' {
			space = i
		}
		width += w
	}
	if start < len(s) {
		lines = append(lines, s[start:])
	}
	return lines
}

// summaryKey carries what a dry run does in one line, for the question.
const summaryKey = "theseus/summary"

// textFor is text with a line that says all that the user has to know of it.
func textFor(s, summary string) (*mcp.CallToolResult, any, error) {
	res, _, _ := text(s)
	res.Meta = mcp.Meta{summaryKey: summary}
	return res, nil, nil
}
