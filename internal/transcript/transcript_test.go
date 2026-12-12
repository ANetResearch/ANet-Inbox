package transcript

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// The fixture testdata/session.jsonl is synthetic: records of the shapes
// Claude Code 2.1.339 writes (types, keys, flags), with made-up content.

// memIndex is an index in memory.
type memIndex struct {
	keys    map[string]int64
	entries map[int64]*store.IndexEntry
	turns   map[string]int // prompt id → turn
	near    map[int64]int  // time → turn
	summary string
}

func newMem() *memIndex {
	return &memIndex{keys: map[string]int64{}, entries: map[int64]*store.IndexEntry{}, turns: map[string]int{"p-1": 1, "p-2": 2, "p-3": 3}, near: map[int64]int{}}
}

func (m *memIndex) Key(k string) (int64, bool)        { s, ok := m.keys[k]; return s, ok }
func (m *memIndex) PutKey(k string, s int64) error    { m.keys[k] = s; return nil }
func (m *memIndex) TurnOfPrompt(p string) (int, bool) { n, ok := m.turns[p]; return n, ok }
func (m *memIndex) SetSummary(s string) error         { m.summary = s; return nil }
func (m *memIndex) SetState(s int64, st string) error { m.entries[s].State = st; return nil }
func (m *memIndex) AddEntry(e store.IndexEntry) error { m.entries[e.Seq] = &e; return nil }
func (m *memIndex) AddPart(s int64, p store.IndexPart) error {
	m.entries[s].Parts = append(m.entries[s].Parts, p)
	return nil
}
func (m *memIndex) Reset() error {
	for _, e := range m.entries {
		e.Parts = nil
	}
	return nil
}
func (m *memIndex) TurnNear(at int64, after int, slack int64) (int, bool) {
	for t, n := range m.near {
		if n > after && at >= t-slack && at <= t+slack {
			return n, true
		}
	}
	return 0, false
}

func (m *memIndex) list() []store.IndexEntry {
	var out []store.IndexEntry
	for _, e := range m.entries {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

func copyFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func indexAll(t *testing.T, path string, m *memIndex, st store.IndexState) store.IndexState {
	t.Helper()
	st, more, err := Index(path, st, m, 0)
	if err != nil || more {
		t.Fatalf("index: %v more=%v", err, more)
	}
	return st
}

func renderFile(t *testing.T, path string, es []store.IndexEntry, redact bool) []contract.Entry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return Render(f, es, Options{Redact: redact, Cwd: "/home/u/src/demo"})
}

// want is an entry in short form: role, turn, text or tool name, label and
// state, sub.
type want struct {
	role  string
	turn  int
	text  string
	tool  string
	label string
	state string
	sub   bool
}

func TestMapping(t *testing.T) {
	path := copyFixture(t)
	m := newMem()
	st := indexAll(t, path, m, store.IndexState{})
	got := renderFile(t, path, m.list(), true)
	wants := []want{
		{role: "user", turn: 1, text: "Run the tests and fix the failing one. The token is ghp_[redacted]"},
		{role: "agent", turn: 1, text: "I will run the tests first."},
		{role: "tool", turn: 1, tool: "Bash", label: "Run the tests", state: "error"},
		{role: "agent", turn: 1, text: "One test fails; I will fix the parser."},
		{role: "tool", turn: 1, tool: "Edit", label: "parse.go", state: "done"},
		{role: "tool", turn: 1, tool: "Write", label: ".env", state: "denied"},
		{role: "tool", turn: 1, tool: "Bash", label: "rm -rf build", state: "denied"},
		{role: "tool", turn: 1, tool: "Agent", label: "Review the parser", state: "done"},
		{role: "agent", turn: 1, text: "Reviewing.", sub: true},
		{role: "tool", turn: 1, tool: "Read", label: "parse.go", state: "done", sub: true},
		{role: "agent", turn: 1, text: "Fixed; all tests pass."},
		{role: "event", turn: 2, text: `Background command "make build" completed (exit code 0)`},
		{role: "agent", turn: 2, text: "The build finished."},
		{role: "event", turn: 2, text: "Command: /compact"},
		{role: "event", turn: 2, text: "Command output"},
		{role: "event", turn: 2, text: "Conversation compacted"},
		{role: "user", turn: 3, text: "Please also update the docs.\n[image]"},
		{role: "agent", turn: 3, text: "Set password=[redacted] in the test config, then continue."},
		{role: "tool", turn: 3, tool: "WebFetch", label: "docs.example.org", state: "running"},
		{role: "tool", turn: 3, tool: "Grep", label: "func Parse", state: "running"},
	}
	if len(got) != len(wants) {
		for _, e := range got {
			b, _ := json.Marshal(e)
			t.Log(string(b))
		}
		t.Fatalf("%d entries, want %d", len(got), len(wants))
	}
	for i, w := range wants {
		e := got[i]
		if e.Seq != int64(i+1) || e.Role != w.role || e.Turn != w.turn || e.Sub != w.sub || e.At == 0 {
			t.Errorf("entry %d: %+v, want %+v", i+1, e, w)
			continue
		}
		if w.tool != "" {
			if e.Tool == nil || e.Tool.Name != w.tool || e.Tool.Label != w.label || e.Tool.State != w.state || e.Tool.ID == "" || e.Text != "" {
				t.Errorf("entry %d: tool %+v, want %+v", i+1, e.Tool, w)
			}
			continue
		}
		if e.Text != w.text || e.Tool != nil {
			t.Errorf("entry %d: text %q, want %q", i+1, e.Text, w.text)
		}
	}
	for _, e := range got {
		b, _ := json.Marshal(e)
		for _, secret := range []string{"Private reasoning", "hunter2secret", "Made-up reminder", "must not be read", "Made-up output", "Made-up summary", "abcdefghijklmnopqrstuvwxyz0123456789"} {
			if strings.Contains(string(b), secret) {
				t.Errorf("entry %d carries %q", e.Seq, secret)
			}
		}
	}
	if m.summary != "Fix the failing parser test" {
		t.Errorf("summary %q", m.summary)
	}
	if st.Seq != 20 || st.Turn != 3 || st.File == "" {
		t.Errorf("state %+v", st)
	}
	// Without redaction the texts are as written.
	plain := renderFile(t, path, m.list(), false)
	if !strings.Contains(plain[0].Text, "0123456789") || !strings.Contains(plain[17].Text, "hunter2secret") {
		t.Errorf("unmasked %q %q", plain[0].Text, plain[17].Text)
	}
}

func TestIndexIsIncrementalAndCountsRecordsOnce(t *testing.T) {
	full, _ := os.ReadFile("testdata/session.jsonl")
	lines := strings.SplitAfter(string(full), "\n")
	path := filepath.Join(t.TempDir(), "s.jsonl")
	m := newMem()
	// The first record of message msg_2 is written, its other records later,
	// and the last line is still being written.
	head := strings.Join(lines[:8], "") + lines[8][:20]
	os.WriteFile(path, []byte(head), 0o600)
	st := indexAll(t, path, m, store.IndexState{})
	if st.Seq != 4 || st.Off != int64(len(strings.Join(lines[:8], ""))) {
		t.Fatalf("after the head: %+v", st)
	}
	f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(lines[8][20:] + strings.Join(lines[9:], ""))
	f.Close()
	st = indexAll(t, path, m, st)
	if st.Seq != 20 {
		t.Fatalf("after the rest: %+v", st)
	}
	// Reading again finds nothing new.
	again := indexAll(t, path, m, st)
	if again != st || len(m.entries) != 20 {
		t.Fatalf("read again: %+v, %d entries", again, len(m.entries))
	}
	// The same record written again (a duplicate line) is counted once.
	f, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(lines[1])
	f.Close()
	st = indexAll(t, path, m, st)
	if st.Seq != 20 || len(m.entries[1].Parts) != 1 {
		t.Fatalf("duplicate: %+v %+v", st, m.entries[1])
	}
	if got := renderFile(t, path, m.list(), true); got[3].Text != "One test fails; I will fix the parser." {
		t.Fatalf("merged across reads: %q", got[3].Text)
	}
}

func TestIndexBudget(t *testing.T) {
	path := copyFixture(t)
	m := newMem()
	st := store.IndexState{}
	rounds := 0
	for more := true; more; rounds++ {
		var err error
		st, more, err = Index(path, st, m, 2048)
		if err != nil {
			t.Fatal(err)
		}
	}
	if rounds < 4 || st.Seq != 20 {
		t.Fatalf("%d rounds, %+v", rounds, st)
	}
}

func TestReplacedFileKeepsNumbers(t *testing.T) {
	path := copyFixture(t)
	m := newMem()
	st := indexAll(t, path, m, store.IndexState{})
	// The agent rewrites the file: a new file with the same records, one
	// line dropped from the start and a new record at the end.
	full, _ := os.ReadFile(path)
	lines := strings.SplitAfter(string(full), "\n")
	extra := `{"type":"assistant","uuid":"a-020","timestamp":"2026-12-12T11:00:00.000Z","cwd":"/home/u/src/demo","isSidechain":false,"message":{"id":"msg_9","role":"assistant","content":[{"type":"text","text":"After the rewrite."}]}}` + "\n"
	os.Remove(path)
	os.WriteFile(path, []byte(strings.Join(lines[1:], "")+extra), 0o600)
	st2 := indexAll(t, path, m, st)
	if st2.File == st.File || st2.Seq != 21 {
		t.Fatalf("after the rewrite %+v (before %+v)", st2, st)
	}
	got := renderFile(t, path, m.list(), true)
	if len(got) != 21 || got[0].Seq != 1 || !strings.HasPrefix(got[0].Text, "Run the tests") || got[20].Text != "After the rewrite." || got[4].Tool.State != "done" {
		t.Fatalf("after the rewrite: %d entries, %+v / %+v", len(got), got[0], got[len(got)-1])
	}
	// A shorter file is read again from its start too.
	os.WriteFile(path, []byte(strings.Join(lines[:3], "")), 0o600)
	st3 := indexAll(t, path, m, st2)
	if st3.Off != int64(len(strings.Join(lines[:3], ""))) || st3.Seq != 21 {
		t.Fatalf("after a truncation %+v", st3)
	}
}

func TestGone(t *testing.T) {
	_, _, err := Index(filepath.Join(t.TempDir(), "none.jsonl"), store.IndexState{}, newMem(), 0)
	if !errors.Is(err, ErrGone) {
		t.Fatalf("%v", err)
	}
}

func TestTurnsByTime(t *testing.T) {
	// Records of an older version carry no prompt id: the turn is the one
	// the Inbox started within ten seconds of the prompt.
	path := filepath.Join(t.TempDir(), "s.jsonl")
	lines := []string{
		`{"type":"user","uuid":"x1","timestamp":"2026-12-12T10:00:00.000Z","message":{"role":"user","content":"First"}}`,
		`{"type":"assistant","uuid":"x2","timestamp":"2026-12-12T10:00:05.000Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"One"}]}}`,
		`{"type":"user","uuid":"x3","timestamp":"2026-12-12T10:05:00.000Z","message":{"role":"user","content":"Second"}}`,
		`{"type":"user","uuid":"x4","timestamp":"2026-12-12T10:30:00.000Z","message":{"role":"user","content":"Not recorded by the Inbox"}}`,
	}
	os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	m := newMem()
	ten, _ := time.Parse(time.RFC3339, "2026-12-12T10:00:00Z")
	m.near[ten.Unix()+1] = 4 // the Inbox's turn started a second later
	m.near[ten.Unix()+302] = 5
	indexAll(t, path, m, store.IndexState{})
	got := renderFile(t, path, m.list(), false)
	if len(got) != 4 || got[0].Turn != 4 || got[1].Turn != 4 || got[2].Turn != 5 || got[3].Turn != 5 {
		t.Fatalf("turns %+v", got)
	}
}

func TestDetail(t *testing.T) {
	path := copyFixture(t)
	m := newMem()
	indexAll(t, path, m, store.IndexState{})
	f, _ := os.Open(path)
	defer f.Close()
	o := Options{Redact: true, Cwd: "/home/u/src/demo"}
	es := m.list()
	// Edit: the input and a diff from its arguments; the output only when
	// asked for.
	d, ok := Detail(f, es[4], o, false)
	wantDiff := "--- a/parse.go\n+++ b/parse.go\n@@ -1,3 +1,3 @@\n func Parse() {\n-\treturn a\n+\treturn b\n }\n"
	if !ok || d.Tool.Name != "Edit" || !strings.Contains(d.Input, `"old_string"`) || d.Diff != wantDiff || d.Output != "" {
		t.Fatalf("edit %+v", d)
	}
	d, _ = Detail(f, es[4], o, true)
	if !strings.Contains(d.Output, "has been updated") {
		t.Fatalf("edit output %q", d.Output)
	}
	// Write to a file that holds credentials: what it writes is withheld,
	// and no diff is built.
	d, _ = Detail(f, es[5], o, true)
	if d.Diff != "" || strings.Contains(d.Input, "abcdefghij") || !strings.Contains(d.Input, ".env") {
		t.Fatalf("secret file %+v", d)
	}
	if d.Tool.State != "denied" || d.Output != "[redacted]" {
		t.Fatalf("output about a file that holds credentials %+v", d)
	}
	d, _ = Detail(f, es[6], o, true)
	if d.Tool.State != "denied" || !strings.Contains(d.Output, "denied this on iPhone: not now") || d.Diff != "" {
		t.Fatalf("denied output %+v", d)
	}
	// Without redaction the diff of such a file is built.
	d, _ = Detail(f, es[5], Options{Cwd: "/home/u/src/demo"}, false)
	if !strings.Contains(d.Diff, "+API_KEY=") {
		t.Fatalf("unmasked diff %q", d.Diff)
	}
	// A text entry in full.
	d, _ = Detail(f, es[17], o, false)
	if d.Text != "Set password=[redacted] in the test config, then continue." || d.Input != "" {
		t.Fatalf("text detail %+v", d)
	}
	// A tool output as text blocks.
	d, _ = Detail(f, es[7], o, true)
	if d.Output != "The parser looks right." {
		t.Fatalf("agent output %q", d.Output)
	}
}

func TestLongTextIsCut(t *testing.T) {
	long := strings.Repeat("é", contract.MaxEntryRunes+10)
	line, _ := json.Marshal(map[string]any{"type": "assistant", "uuid": "l1", "timestamp": "2026-12-12T10:00:00Z",
		"message": map[string]any{"id": "m", "content": []any{map[string]any{"type": "text", "text": long}}}})
	path := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(path, append(line, '\n'), 0o600)
	m := newMem()
	indexAll(t, path, m, store.IndexState{})
	got := renderFile(t, path, m.list(), false)
	if len(got) != 1 || !got[0].Cut || len([]rune(got[0].Text)) != contract.MaxEntryRunes || !strings.HasSuffix(got[0].Text, "…") {
		t.Fatalf("cut %v %d", got[0].Cut, len([]rune(got[0].Text)))
	}
	f, _ := os.Open(path)
	defer f.Close()
	// The entry in full holds up to 16 KiB.
	d, _ := Detail(f, m.list()[0], Options{}, false)
	if d.Cut || d.Text != long {
		t.Fatalf("detail %v %d", d.Cut, len(d.Text))
	}
}

func TestLongRecordIsSkipped(t *testing.T) {
	small := `{"type":"user","uuid":"k1","timestamp":"2026-12-12T10:00:00Z","message":{"role":"user","content":"Hello"}}` + "\n"
	// A line longer than the limit is read and counted, not returned.
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("y", 100)+"\n"+small), 16)
	line, n, complete, err := nextLine(r, 50)
	if line != nil || n != 101 || !complete || err != nil {
		t.Fatalf("long line %q %d %v %v", line, n, complete, err)
	}
	line, n, complete, _ = nextLine(r, 50)
	if line != nil || !complete {
		t.Fatalf("a line over the limit %q", line)
	}
	line, n, complete, _ = nextLine(bufio.NewReader(strings.NewReader(small)), MaxRecord)
	if string(line) != strings.TrimSuffix(small, "\n") || n != int64(len(small)) || !complete {
		t.Fatalf("line %q %d %v", line, n, complete)
	}
	// The end of the file without a newline is not a line yet.
	if _, _, complete, _ = nextLine(bufio.NewReader(strings.NewReader("{\"type\"")), MaxRecord); complete {
		t.Fatal("an unfinished line was complete")
	}
}

func TestLabels(t *testing.T) {
	cwd := "/home/u/src/demo"
	for _, c := range []struct {
		name, input, label, activity string
	}{
		{"Bash", `{"command":"go test ./...","description":"Run the tests"}`, "Run the tests", "Bash: Run the tests"},
		{"Bash", `{"command":"\n  make   build\nmake test"}`, "make build", "Bash: make build"},
		{"Read", `{"file_path":"/home/u/src/demo/internal/a.go"}`, "internal/a.go", "Read: internal/a.go"},
		{"Edit", `{"file_path":"/etc/hosts"}`, "/etc/hosts", "Edit: /etc/hosts"},
		{"Write", `{"file_path":"/home/u/src/demo-other/x.go"}`, "/home/u/src/demo-other/x.go", "Write: /home/u/src/demo-other/x.go"},
		{"Grep", `{"pattern":"func  Parse","path":"."}`, "func Parse", "Grep: func Parse"},
		{"Glob", `{"pattern":"**/*.go"}`, "**/*.go", "Glob: **/*.go"},
		{"WebFetch", `{"url":"https://example.org:8443/a?b=c"}`, "example.org", "WebFetch: example.org"},
		{"Task", `{"description":"Find the bug","prompt":"long"}`, "Find the bug", "Task: Find the bug"},
		{"Agent", `{"description":"Review","prompt":"long"}`, "Review", "Agent: Review"},
		{"TodoWrite", `{"todos":[]}`, "TodoWrite", "TodoWrite"},
		{"mcp__anet__ask", `{}`, "mcp__anet__ask", "mcp__anet__ask"},
		{"Bash", `not json`, "Bash", "Bash"},
	} {
		if got := ToolLabel(c.name, json.RawMessage(c.input), cwd); got != c.label {
			t.Errorf("%s %s: label %q, want %q", c.name, c.input, got, c.label)
		}
		if got := Activity(c.name, json.RawMessage(c.input), cwd); got != c.activity {
			t.Errorf("%s %s: activity %q, want %q", c.name, c.input, got, c.activity)
		}
	}
	long := Activity("Bash", json.RawMessage(`{"command":"`+strings.Repeat("x", 300)+`"}`), cwd)
	if len(long) > contract.MaxActivityBytes || !strings.HasSuffix(long, "…") {
		t.Errorf("long activity %d %q", len(long), long)
	}
}

func TestEventLabels(t *testing.T) {
	for _, c := range []struct {
		text, label string
		injected    bool
	}{
		{"<task-notification>\n<task-id>b1</task-id>\n<summary>Background command \"x\" completed</summary>\n</task-notification>", `Background command "x" completed`, true},
		{"<task-notification>\n<task-id>b1</task-id>\n<status>completed</status>\n</task-notification>", "Background task finished", true},
		{"<command-name>/review</command-name>\n<command-args>main</command-args>", "Command: /review", false},
		{"<local-command-stdout>ok</local-command-stdout>", "Command output", true},
		{"<bash-input>ls -la</bash-input>", "Shell: ls -la", false},
		{"<bash-stdout>x</bash-stdout><bash-stderr></bash-stderr>", "Shell output", true},
		{"<system-reminder>x</system-reminder>", "System reminder", true},
		{"<div>typed by the owner</div>", "Notification", false},
		{"Plain prompt", "Notification", false},
	} {
		if got := EventLabel(c.text); got != c.label {
			t.Errorf("%q: %q, want %q", c.text, got, c.label)
		}
		if got := Injected(c.text); got != c.injected {
			t.Errorf("%q: injected %v", c.text, got)
		}
	}
}

func TestDiff(t *testing.T) {
	for _, c := range []struct {
		name, tool, input, want string
	}{
		{"edit with context", "Edit", `{"old_string":"a\nb\nc\nd\ne\nf\ng\nh\ni\nj\n","new_string":"a\nb\nc\nd\nE\nf\ng\nh\ni\nj\n"}`,
			"--- a/x.go\n+++ b/x.go\n@@ -2,7 +2,7 @@\n b\n c\n d\n-e\n+E\n f\n g\n h\n"},
		{"two hunks", "Edit", `{"old_string":"1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12","new_string":"one\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve"}`,
			"--- a/x.go\n+++ b/x.go\n@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+twelve\n"},
		{"write", "Write", `{"content":"x\ny\n"}`, "--- a/x.go\n+++ b/x.go\n@@ -0,0 +1,2 @@\n+x\n+y\n"},
		{"multiedit", "MultiEdit", `{"edits":[{"old_string":"a","new_string":"b"},{"old_string":"c","new_string":""}]}`,
			"--- a/x.go\n+++ b/x.go\n@@ -1 +1 @@\n-a\n+b\n@@ -1 +0,0 @@\n-c\n"},
		{"no change", "Edit", `{"old_string":"a","new_string":"a"}`, ""},
		{"other tool", "Bash", `{"command":"ls"}`, ""},
	} {
		if got := Diff(c.tool, json.RawMessage(c.input), "x.go"); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	// Excerpts too large to compare are shown removed and added whole.
	big := strings.Repeat("line\n", 3000)
	in, _ := json.Marshal(map[string]string{"old_string": big, "new_string": big + "more\n"})
	if d := Diff("Edit", in, "x"); strings.Count(d, "\n-line") != 3000 || !strings.Contains(d, "+more") {
		t.Errorf("large diff of %d bytes", len(d))
	}
}

func TestDetailCutIsReported(t *testing.T) {
	big := strings.Repeat("x\n", contract.MaxDetailBytes)
	in, _ := json.Marshal(map[string]any{"file_path": "/w/a.txt", "old_string": "a\n", "new_string": big})
	line, _ := json.Marshal(map[string]any{"type": "assistant", "uuid": "d1", "timestamp": "2026-12-12T10:00:00Z",
		"message": map[string]any{"id": "m", "content": []any{map[string]any{"type": "tool_use", "id": "toolu_d", "name": "Edit", "input": json.RawMessage(in)}}}})
	path := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(path, append(line, '\n'), 0o600)
	m := newMem()
	indexAll(t, path, m, store.IndexState{})
	f, _ := os.Open(path)
	defer f.Close()
	d, ok := Detail(f, m.list()[0], Options{Cwd: "/w"}, false)
	if !ok || !d.InputCut || !d.DiffCut || !d.Cut || len(d.Input) > contract.MaxDetailBytes || len(d.Diff) > contract.MaxDetailBytes {
		t.Fatalf("cut %v %v %v %d %d", d.Cut, d.InputCut, d.DiffCut, len(d.Input), len(d.Diff))
	}
}
