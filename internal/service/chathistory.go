package service

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fqix/theseus/internal/chat"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/store"
)

// Saved chats: encrypted files in the data directory, one per chat, written
// when an answer starts and when it ends.

// ChatRecord is a chat as the user sees it.
type ChatRecord struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Pinned    bool       `json:"pinned,omitempty"`
	Provider  string     `json:"provider"` // name of the config that answered last
	ConnID    string     `json:"conn_id,omitempty"`
	Templates []string   `json:"templates,omitempty"`
	Skills    []string   `json:"skills,omitempty"`
	Updated   time.Time  `json:"updated"`
	Items     []ChatItem `json:"items"`
	Seq       int        `json:"seq"` // of the last ChatEvent in it
}

// Roles of a ChatItem
const (
	ChatUser      = "user"
	ChatAssistant = "assistant"
)

// ChatItem is one message.
type ChatItem struct {
	Role        string           `json:"role"`
	Text        string           `json:"text,omitempty"`        // of the user
	Attachments []ChatAttachment `json:"attachments,omitempty"` // of the user
	At          time.Time        `json:"at"`

	// of an answer
	Parts     []ChatPart `json:"parts,omitempty"`
	Model     string     `json:"model,omitempty"`
	Running   bool       `json:"running,omitempty"`
	Error     string     `json:"error,omitempty"`     // why it failed
	Stopped   bool       `json:"stopped,omitempty"`   // by the user
	Truncated bool       `json:"truncated,omitempty"` // at the model's output limit
	Ms        int64      `json:"ms,omitempty"`        // how long it took
	Input     int        `json:"input,omitempty"`     // tokens
	Output    int        `json:"output,omitempty"`
}

// ChatPart is a piece of an answer: text, reasoning, a note that the
// conversation was compacted, or a tool call when Tool is set.
type ChatPart struct {
	Text      string `json:"text,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Compacted bool   `json:"compacted,omitempty"`
	Call      string `json:"call,omitempty"`
	Tool      string `json:"tool,omitempty"`
	Args      string `json:"args,omitempty"`
	Result    string `json:"result,omitempty"`
	Done      bool   `json:"done,omitempty"` // the call has a result
	Failed    bool   `json:"failed,omitempty"`
	Ms        int64  `json:"ms,omitempty"`
	Preview   string `json:"preview,omitempty"`  // of a change the user had to confirm
	Decision  string `json:"decision,omitempty"` // ChatApproved or ChatDeclined
}

// Decisions on a change
const (
	ChatApproved = "approved"
	ChatDeclined = "declined"
)

// ChatSummary is an entry of the chat history.
type ChatSummary struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Pinned   bool      `json:"pinned,omitempty"`
	Provider string    `json:"provider"`
	Updated  time.Time `json:"updated"`
	Status   string    `json:"status"`
}

// States of a chat: what its last answer is doing
const (
	ChatRunning = "running"
	ChatWaiting = "waiting" // for the user to confirm a change
	ChatFailed  = "failed"
	ChatHalted  = "stopped"
	ChatDone    = "done"
)

func (r *ChatRecord) summary() ChatSummary {
	out := ChatSummary{ID: r.ID, Title: r.Title, Pinned: r.Pinned, Provider: r.Provider, Updated: r.Updated, Status: ChatDone}
	if len(r.Items) == 0 {
		return out
	}
	last := r.Items[len(r.Items)-1]
	switch {
	case last.Running && slices.ContainsFunc(last.Parts, func(p ChatPart) bool { return p.Preview != "" && p.Decision == "" && !p.Done }):
		out.Status = ChatWaiting
	case last.Running:
		out.Status = ChatRunning
	case last.Error != "":
		out.Status = ChatFailed
	case last.Stopped:
		out.Status = ChatHalted
	}
	return out
}

// transcript keeps the ChatRecord of a chat in memory up to date.
type transcript struct {
	order   sync.Mutex // held while an event is recorded and sent on
	mu      sync.Mutex
	rec     ChatRecord
	deleted bool
}

const chatTitleRunes = 60

// start adds a message and the answer to come.
func (t *transcript) start(conf model.ChatConfig, cfg *store.Config, msg ChatMessage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := &t.rec
	now := time.Now()
	r.Provider, r.Updated = conf.Name, now
	r.Templates, r.Skills = msg.Templates, msg.Skills
	if _, ok := cfg.Connection(msg.ConnID); ok {
		r.ConnID = msg.ConnID
	}
	if r.Title == "" {
		text := msg.Text
		if strings.TrimSpace(text) == "" && len(msg.Attachments) > 0 {
			text = msg.Attachments[0].Name
		}
		r.Title = chatTitle(text)
	}
	r.Items = append(r.Items,
		ChatItem{Role: ChatUser, Text: msg.Text, Attachments: msg.Attachments, At: now},
		ChatItem{Role: ChatAssistant, At: now, Running: true, Model: conf.Model})
}

func chatTitle(text string) string {
	title := []rune(strings.Join(strings.Fields(text), " "))
	return string(title[:min(len(title), chatTitleRunes)])
}

// checkCut returns an error unless i is a message of the user.
func (t *transcript) checkCut(i int) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if i < 0 || i >= len(t.rec.Items) || t.rec.Items[i].Role != ChatUser {
		return errors.New("the message to replace does not exist any more")
	}
	return nil
}

// cut drops the messages from i on.
func (t *transcript) cut(i int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rec.Items = t.rec.Items[:i]
}

// apply adds an event to the running answer, and the chat's ID and the event's
// number to the event. It returns false when no answer is running: a tool an
// agent called may return after the answer was stopped.
func (t *transcript) apply(id string, e *ChatEvent) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := len(t.rec.Items); n == 0 || !t.rec.Items[n-1].Running {
		return false
	}
	t.rec.Seq++
	e.Chat, e.Seq = id, t.rec.Seq
	it := &t.rec.Items[len(t.rec.Items)-1]
	last := &ChatPart{Compacted: true} // not to be added to
	if n := len(it.Parts); n > 0 {
		last = &it.Parts[n-1]
	}
	switch e.Type {
	case ChatText:
		if last.Text == "" {
			it.Parts = append(it.Parts, ChatPart{})
			last = &it.Parts[len(it.Parts)-1]
		}
		last.Text += e.Text
	case ChatReasoning:
		if last.Reasoning == "" {
			it.Parts = append(it.Parts, ChatPart{})
			last = &it.Parts[len(it.Parts)-1]
		}
		last.Reasoning += e.Text
	case ChatCompacted:
		it.Parts = append(it.Parts, ChatPart{Compacted: true})
	case ChatToolCall:
		it.Parts = append(it.Parts, ChatPart{Call: e.Call, Tool: e.Tool, Args: e.Text})
	case ChatUsage:
		it.Input, it.Output = e.Input, e.Output
	case ChatEnd, ChatTruncated, ChatStopped:
		t.rec.Updated = time.Now()
		it.Running, it.Ms = false, time.Since(it.At).Milliseconds()
		it.Error, it.Truncated, it.Stopped = e.Text, e.Type == ChatTruncated, e.Type == ChatStopped
		e.Ms = it.Ms
	case ChatConfirm, ChatDecision, ChatToolResult:
		i := slices.IndexFunc(it.Parts, func(p ChatPart) bool { return p.Tool != "" && p.Call == e.Call })
		if i < 0 {
			return true
		}
		switch p := &it.Parts[i]; e.Type {
		case ChatConfirm:
			p.Preview = e.Text
		case ChatDecision:
			p.Decision = e.Text
		default:
			p.Result, p.Done, p.Failed, p.Ms = e.Text, true, e.Error, e.Ms
		}
	}
	return true
}

// snapshot returns a copy that later events do not change.
func (t *transcript) snapshot() ChatRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec := t.rec
	rec.Items = slices.Clone(rec.Items)
	for i := range rec.Items {
		rec.Items[i].Parts = slices.Clone(rec.Items[i].Parts)
	}
	return rec
}

func (t *transcript) drop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.deleted = true
}

// save writes a chat in memory to its file, unless it was deleted.
func (s *ChatService) save(t *transcript) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.deleted {
		return nil
	}
	return s.write(&t.rec)
}

func (s *ChatService) write(rec *ChatRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if err := s.core.opts.Store.PutChat(rec.ID, b); err != nil {
		return err
	}
	s.index.Store(rec.ID, rec.summary())
	return nil
}

// read reads a chat from its file.
func (s *ChatService) read(id string) (ChatRecord, error) {
	var rec ChatRecord
	b, err := s.core.opts.Store.GetChat(id)
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return rec, fmt.Errorf("read the chat: %w", err)
	}
	rec.ID = id
	if n := len(rec.Items); n > 0 && rec.Items[n-1].Running { // Theseus ended during the answer
		rec.Items[n-1].Running, rec.Items[n-1].Stopped = false, true
	}
	return rec, nil
}

// History lists the saved chats: the pinned ones first, then the latest.
func (s *ChatService) History() ([]ChatSummary, error) {
	if err := s.core.secretsAvailable(); err != nil {
		return nil, err
	}
	ids, err := s.core.opts.Store.ChatIDs()
	if err != nil {
		return nil, err
	}
	live := map[string]ChatSummary{}
	s.mu.Lock()
	for id, c := range s.chats {
		c.log.mu.Lock()
		if len(c.log.rec.Items) > 0 {
			live[id] = c.log.rec.summary()
		}
		c.log.mu.Unlock()
	}
	s.mu.Unlock()
	out := []ChatSummary{}
	for _, id := range ids {
		sum, ok := live[id]
		if !ok {
			known, cached := s.index.Load(id)
			if !cached {
				rec, err := s.read(id)
				if err != nil {
					continue // unreadable, e.g. written with another master key
				}
				known = rec.summary()
				s.index.Store(id, known)
			}
			sum = known.(ChatSummary)
		}
		out = append(out, sum)
	}
	slices.SortFunc(out, func(a, b ChatSummary) int {
		if a.Pinned != b.Pinned {
			if a.Pinned {
				return -1
			}
			return 1
		}
		return b.Updated.Compare(a.Updated)
	})
	return out, nil
}

// Open returns a chat as it is now. Sending to its ID continues it.
func (s *ChatService) Open(id string) (ChatRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record(id)
}

func (s *ChatService) record(id string) (ChatRecord, error) {
	if c := s.chats[id]; c != nil {
		if rec := c.log.snapshot(); len(rec.Items) > 0 {
			return rec, nil
		}
	}
	return s.read(id)
}

// Rename gives a chat another title.
func (s *ChatService) Rename(id, title string) error {
	if title = chatTitle(title); title == "" {
		return errors.New("a name is required")
	}
	return s.edit(id, func(r *ChatRecord) { r.Title = title })
}

// Pin keeps a chat at the top of the history.
func (s *ChatService) Pin(id string, pinned bool) error {
	return s.edit(id, func(r *ChatRecord) { r.Pinned = pinned })
}

func (s *ChatService) edit(id string, f func(*ChatRecord)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.chats[id]; c != nil {
		c.log.mu.Lock()
		f(&c.log.rec)
		c.log.mu.Unlock()
		return s.save(c.log)
	}
	rec, err := s.read(id)
	if err != nil {
		return err
	}
	f(&rec)
	return s.write(&rec)
}

// Delete deletes a chat, stopping its answer.
func (s *ChatService) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.chats[id]; c != nil {
		c.log.drop()
		s.drop(c)
	}
	s.index.Delete(id)
	return s.core.opts.Store.DeleteChat(id)
}

// Export asks where to save a chat, or one of its answers, and writes it as
// Markdown. It returns the path, or "" when cancelled.
func (s *ChatService) Export(id string, item *int, dialogTitle string) (string, error) {
	rec, err := s.Open(id)
	if err != nil {
		return "", err
	}
	if item != nil {
		if *item < 0 || *item >= len(rec.Items) {
			return "", errors.New("the message does not exist any more")
		}
		rec.Items = rec.Items[*item : *item+1]
	}
	if s.core.opts.SaveFile == nil {
		return "", errors.New("no file dialog")
	}
	path, err := s.core.opts.SaveFile(dialogTitle, "theseus-chat-"+rec.Updated.Format("20060102-1504")+".md")
	if err != nil || path == "" {
		return "", err
	}
	// it may hold data read from clusters
	if err := os.WriteFile(path, []byte(chatMarkdown(&rec)), 0o600); err != nil {
		return "", fmt.Errorf("export the chat: %w", err)
	}
	return path, nil
}

func chatMarkdown(rec *ChatRecord) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s, %s\n", rec.Title, rec.Provider, rec.Updated.Format("2006-01-02 15:04"))
	for _, it := range rec.Items {
		if it.Role == ChatUser {
			fmt.Fprintf(&b, "\n## User\n\n%s\n", it.Text)
			for _, a := range it.Attachments {
				fmt.Fprintf(&b, "\n> Attached: %s\n", a.Name)
			}
			continue
		}
		b.WriteString("\n## Assistant\n")
		for _, p := range it.Parts {
			if p.Tool == "" {
				if p.Text != "" { // the reasoning is left out
					fmt.Fprintf(&b, "\n%s\n", strings.TrimSpace(p.Text))
				}
				continue
			}
			fmt.Fprintf(&b, "\n<details><summary>%s</summary>\n\n%s", p.Tool, fenced("json", p.Args))
			if p.Preview != "" {
				fmt.Fprintf(&b, "\nChange (%s):\n\n%s", cmp.Or(p.Decision, "not confirmed"), fenced("diff", p.Preview))
			}
			if p.Done {
				b.WriteString("\n" + fenced("", p.Result))
			}
			b.WriteString("\n</details>\n")
		}
		switch {
		case it.Error != "":
			fmt.Fprintf(&b, "\n> Error: %s\n", strings.ReplaceAll(it.Error, "\n", "\n> "))
		case it.Stopped:
			b.WriteString("\n> Stopped.\n")
		case it.Truncated:
			b.WriteString("\n> Cut off at the model's output limit.\n")
		}
	}
	return b.String()
}

// fenced wraps text in a code block whose fence does not occur in it.
func fenced(lang, text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + lang + "\n" + strings.TrimRight(text, "\n") + "\n" + fence + "\n"
}

// What a model that has not seen a chat is told of it, in bytes
const (
	maxEarlier       = 60_000
	maxEarlierResult = 4_000 // of one tool result or attached file
	earlierResults   = 2     // answers whose tool results are told; older ones are outdated
)

// earlier retells the chat for a model that has not seen it: the text of both
// sides, which tools were used and what the latest of them returned.
func (t *transcript) earlier() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var b strings.Builder
	for i, it := range t.rec.Items {
		if it.Role == ChatUser {
			fmt.Fprintf(&b, "User: %s\n", it.Text)
			for _, a := range it.Attachments {
				if a.MediaType != "" {
					fmt.Fprintf(&b, "[attached image %q, not shown again]\n", a.Name)
				} else {
					fmt.Fprintf(&b, "[attached file %q]\n%s\n", a.Name, chat.Shorten(a.Data, maxEarlierResult))
				}
			}
			b.WriteString("\n")
			continue
		}
		recent := len(t.rec.Items)-i <= 2*earlierResults
		b.WriteString("Assistant:")
		for _, p := range it.Parts {
			switch {
			case p.Tool == "":
				b.WriteString(" " + strings.TrimSpace(p.Text))
				continue
			case p.Decision != "":
				fmt.Fprintf(&b, "\n[%s %s, %s by the user]", p.Tool, p.Args, p.Decision)
			default:
				fmt.Fprintf(&b, "\n[%s %s]", p.Tool, p.Args)
			}
			if recent && p.Done {
				fmt.Fprintf(&b, "\n%s\n", chat.Shorten(p.Result, maxEarlierResult))
			}
		}
		b.WriteString("\n\n")
	}
	text := strings.TrimSpace(b.String())
	if cut := len(text) - maxEarlier; cut > 0 {
		text = "(start left out)\n" + strings.ToValidUTF8(text[cut:], "")
	}
	return text
}
