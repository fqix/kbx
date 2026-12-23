package mcpserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLogs(t *testing.T) {
	const pod = "/api/v1/namespaces/default/pods/"
	numbered := func(n int) []string {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = fmt.Sprintf("line %d", i+1)
			if (i+1)%1000 == 0 {
				lines[i] += " ERROR"
			}
		}
		return lines
	}
	logOf := func(lines []string) func(*http.Request) (int, string) {
		return func(r *http.Request) (int, string) {
			out := lines
			if v := r.URL.Query().Get("tailLines"); v != "" { // as the kubelet does
				n, _ := strconv.Atoi(v)
				from := len(lines)
				for ; from > 0 && n > 0; from-- {
					n -= 1 + len(lines[from-1])/(16<<10) // long lines are stored in pieces, which count
				}
				out = lines[from:]
			}
			if len(out) == 0 {
				return 200, ""
			}
			return 200, strings.Join(out, "\n") + "\n"
		}
	}
	pieces := numbered(30)
	pieces[25], pieces[26] = strings.Repeat("y", 20<<10), strings.Repeat("z", 20<<10)
	cfg := fakeCluster(t, map[string]func(*http.Request) (int, string){
		pod + "long/log":   logOf(numbered(5000)),
		pod + "short/log":  logOf(numbered(3)),
		pod + "empty/log":  logOf(nil),
		pod + "wide/log":   logOf([]string{"first", strings.Repeat("x", 200<<10) + " ERROR", "last ERROR"}),
		pod + "big/log":    logOf([]string{strings.Repeat("a", 40<<10), strings.Repeat("b", 40<<10), "end"}),
		pod + "pieces/log": logOf(pieces),
		pod + "open/log":   answer("one\ntwo ERROR"), // the last line is still being written
	})
	cs := connect(t, cfg)
	for name, c := range map[string]struct {
		args      map[string]any
		want, not []string
		isErr     bool
	}{
		"all of it":            {args: map[string]any{"pod": "short"}, want: []string{"line 1\nline 2\nline 3"}, not: []string{"..."}},
		"as many as there are": {args: map[string]any{"pod": "short", "tail": 3}, want: []string{"line 1\nline 2\nline 3"}, not: []string{"..."}},
		"says there are more":  {args: map[string]any{"pod": "long", "since": "1h"}, want: []string{"only the last 200 lines", "\nline 4801\n", "line 5000"}, not: []string{"line 4800"}},
		"nothing":              {args: map[string]any{"pod": "empty"}, want: []string{"(no log lines)"}},
		"finds early lines":    {args: map[string]any{"pod": "long", "grep": "ERROR"}, want: []string{"5 of 5000 lines match", "\nline 1000 ERROR\nline 2000 ERROR\n", "line 5000 ERROR"}, not: []string{"line 999", "only the last"}},
		"last matches":         {args: map[string]any{"pod": "long", "grep": "(?i)error$", "tail": 2}, want: []string{"5 of 5000 lines match", "only the last 2 are", "line 4000 ERROR\nline 5000 ERROR"}, not: []string{"line 3000"}},
		"no match":             {args: map[string]any{"pod": "long", "grep": "panic"}, want: []string{"none of 5000 lines matches"}},
		"nothing to search":    {args: map[string]any{"pod": "empty", "grep": "panic"}, want: []string{"(no log lines)"}},
		"bad pattern":          {args: map[string]any{"pod": "long", "grep": "("}, want: []string{"invalid grep"}, isErr: true},
		"unfinished line":      {args: map[string]any{"pod": "open", "grep": "ERROR"}, want: []string{"1 of 2 lines match", "two ERROR"}},
		"very long line":       {args: map[string]any{"pod": "wide", "grep": "ERROR"}, want: []string{"1 of 3 lines match", "last ERROR", "lines longer than 64 KiB: 1,"}, not: []string{"xxx"}},
		"long lines":           {args: map[string]any{"pod": "pieces", "tail": 10}, want: []string{"only the last 10 lines", "\nline 21\n", "line 30"}, not: []string{"line 20"}},
		"keeps the newest":     {args: map[string]any{"pod": "big"}, want: []string{"incomplete", "bbb", "end"}, not: []string{"aaa"}},
	} {
		t.Run(name, func(t *testing.T) {
			c.args["connection"] = "dev"
			out, isErr := callText(t, cs, "theseus_logs", c.args)
			if isErr != c.isErr {
				t.Fatalf("isError = %v: %.300s", isErr, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("want %q in %.400s", w, out)
				}
			}
			for _, n := range c.not {
				if strings.Contains(out, n) {
					t.Errorf("do not want %q in %.400s", n, out)
				}
			}
			if len(out) > 70<<10 {
				t.Errorf("%d bytes", len(out))
			}
		})
	}
}

// A search that runs out of time has not seen the newest lines, and says so.
func TestLogsTimeout(t *testing.T) {
	r := io.MultiReader(strings.NewReader("a ERROR\nb\n"), failingReader{context.DeadlineExceeded})
	l, err := readLog(r, regexp.MustCompile("ERROR"), 200)
	if err != context.DeadlineExceeded {
		t.Fatalf("got %v", err)
	}
	out := l.render(true, 200, true)
	for _, w := range []string{"1 of 2 lines match", "before the newest lines", "\na ERROR"} {
		if !strings.Contains(out, w) {
			t.Errorf("want %q in %q", w, out)
		}
	}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }
