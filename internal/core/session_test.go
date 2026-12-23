package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	phone12AID = "bafyrei" + "hhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhh"
	agentRef   = "0b6c1a52-7d3e-4f10-9a21-5c8e2b4d6f00"
)

// phone12 is a phone of contract 1.2 with every feature of 1.2.
var phone12 = append(strings.Split(phone11, ","), "pull", contract.FeatSession, contract.FeatTranscript, contract.FeatResume)

// sessionGroup is group with a phone of 1.2.
func sessionGroup(t *testing.T, c *Core) store.Device {
	t.Helper()
	group(t, c)
	addDevice(t, c, phone12AID, contract.DevicePhone, "Phone", phone12...)
	c.st.Declare(phone12AID, "1.2", phone12, contract.DefaultLimits(contract.DevicePhone), 2, "")
	d, _, _ := c.st.Device(phone12AID)
	return d
}

func device(t *testing.T, c *Core, aid string) store.Device {
	t.Helper()
	d, ok, _ := c.st.Device(aid)
	if !ok {
		t.Fatalf("no device %s", aid)
	}
	return d
}

// sessionTurn is a hook event of the session agentRef, whose transcript is tp.
func sessionTurn(event, tp string) Turn {
	tr := hookTurn(event, agentRef)
	tr.Transcript, tr.Cwd = tp, "/home/u/src/demo"
	return tr
}

func patch(t *testing.T, c *Core, p string) {
	t.Helper()
	if _, err := c.PatchPolicy([]byte(p)); err != nil {
		t.Fatal(err)
	}
}

func reason(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// fixture copies the synthetic transcript of the transcript package.
func fixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../transcript/testdata/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), agentRef+".jsonl")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// threeTurns plays the hook events of the fixture's three prompts.
func threeTurns(t *testing.T, c *Core, tp string) []store.Task {
	t.Helper()
	var out []store.Task
	for i, title := range []string{
		"Run the tests and fix the failing one. The token is ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"<task-notification>\n<task-id>b1</task-id>\n<summary>Background command \"make build\" completed (exit code 0)</summary>\n</task-notification>",
		"Please also update the docs.",
	} {
		start := sessionTurn("start", tp)
		start.Title, start.PromptID = title, []string{"p-1", "p-2", "p-3"}[i]
		tr, err := c.Turn(start)
		if err != nil {
			t.Fatal(err)
		}
		c.promote(tr.Task)
		if i < 2 {
			stop := sessionTurn("stop", tp)
			stop.Text = "Done " + start.PromptID
			c.Turn(stop)
		}
		out = append(out, mustTask(t, c, tr.Task.ID))
	}
	return out
}

func TestSessionFieldsPerReceiver(t *testing.T) {
	c := newCore(t)
	sessionGroup(t, c)
	tp := fixture(t)
	ts := threeTurns(t, c, tp)
	if ts[0].Turn != 1 || ts[1].Turn != 2 || ts[2].Turn != 3 || ts[0].Session != ts[2].Session || !contract.ValidSession(ts[0].Session) {
		t.Fatalf("turns %+v", ts)
	}
	if ts[0].Prompt != "Run the tests and fix the failing one. The token is ghp_[redacted]" || ts[1].PromptOrigin != contract.OriginSystem || ts[1].Prompt != "" {
		t.Fatalf("prompts %q %q", ts[0].Prompt, ts[1].Prompt)
	}
	// The phone of 1.2 reads the session fields; the prompt of an owner
	// turn travels, that of a system turn does not.
	seen := 0
	for _, q := range outbox(t, c, phone12AID) {
		if q.Msg.Task == nil || q.Msg.ReplyTo != ts[0].ID {
			continue
		}
		seen++
		tk := q.Msg.Task
		if tk.Session != ts[0].Session || tk.Turn != 1 || tk.Origin != contract.OriginOwner || tk.Prompt != ts[0].Prompt {
			t.Errorf("1.2 phone: %+v", tk)
		}
	}
	if seen == 0 {
		t.Fatal("the 1.2 phone received nothing of the first turn")
	}
	for _, q := range outbox(t, c, phone12AID) {
		if q.Msg.Task != nil && q.Msg.ReplyTo == ts[1].ID && (q.Msg.Task.Origin != contract.OriginSystem || q.Msg.Task.Prompt != "") {
			t.Errorf("system turn: %+v", q.Msg.Task)
		}
	}
	// Receivers of 1.0 and 1.1 receive what they received before 1.2.
	for _, aid := range []string{phoneAID, macAID, cardAID} {
		for _, q := range outbox(t, c, aid) {
			for _, k := range []string{`"session"`, `"turn"`, `"prompt"`, `"origin"`, `0123456789`} {
				if strings.Contains(string(q.Body), k) {
					t.Errorf("%s received %s: %s", aid[:12], k, q.Body)
				}
			}
		}
	}
	// The switch prompts keeps the prompt from the phones.
	patch(t, c, `{"classes":{"phone":{"prompts":false}}}`)
	c.Turn(sessionTurn("stop", tp))
	start := sessionTurn("start", tp)
	start.Title = "Another prompt"
	tr, _ := c.Turn(start)
	c.promote(tr.Task)
	for _, q := range outbox(t, c, phone12AID) {
		if q.Msg.ReplyTo == tr.Task.ID && q.Msg.Task != nil && (q.Msg.Task.Prompt != "" || q.Msg.Task.Session == "") {
			t.Errorf("prompts off: %+v", q.Msg.Task)
		}
	}
	// What the Inbox keeps of a message as sent has no session fields.
	ms, _ := c.st.Messages(ts[0].Thread, 0, 100)
	for _, m := range ms {
		if m.Msg.Task != nil && (m.Msg.Task.Session != "" || m.Msg.Task.Prompt != "") {
			t.Errorf("stored with session fields: %+v", m.Msg.Task)
		}
	}
}

func TestSessionQueries(t *testing.T) {
	c := newCore(t)
	d := sessionGroup(t, c)
	tp := fixture(t)
	ts := threeTurns(t, c, tp)
	key := ts[0].Session
	post := sessionTurn("deliver", tp)
	post.Activity = "Bash: go test ./..."
	c.Turn(post)

	// Devices without the feature, and the switch.
	if _, err := c.Sessions(device(t, c, phoneAID), "", 0, 0, false); reason(err) != "bad_op" {
		t.Fatalf("1.1 phone: %v", err)
	}
	r, err := c.Sessions(d, "", 0, 0, false)
	if err != nil || len(r.Sessions) != 1 {
		t.Fatalf("sessions %+v %v", r, err)
	}
	s := r.Sessions[0]
	if s.ID != key || s.State != contract.SessionWorking || s.Turns != 3 || s.Task != ts[2].ID || s.Label != "demo" || s.Host != "Test" ||
		s.Title != "Run the tests and fix the failing one. The token is ghp_[redacted]" || s.Last.Prompt != "Please also update the docs." ||
		s.Last.Tool != "Bash: go test ./..." || s.Transcript || s.Resumable {
		t.Fatalf("session %+v", s)
	}
	b, _ := json.Marshal(r)
	for _, secret := range []string{agentRef, tp, "/home/u/src", "0123456789"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("sessions carry %q", secret)
		}
	}
	one, err := c.Session(d, key, 0, 2)
	if err != nil || len(one.Turns) != 2 || !one.More || one.Turns[0].N != 3 || one.Turns[1].N != 2 {
		t.Fatalf("session %+v %v", one, err)
	}
	if tn := one.Turns[1]; tn.Origin != contract.OriginSystem || tn.Prompt != "" || tn.State != "done" || tn.Result != "Done p-2" {
		t.Fatalf("system turn %+v", tn)
	}
	older, _ := c.Session(d, key, 2, 2)
	if len(older.Turns) != 1 || older.Turns[0].N != 1 || older.Turns[0].Prompt == "" || older.More {
		t.Fatalf("older turns %+v", older.Turns)
	}
	if _, err := c.Session(d, "s-aaaaaaaaaaaaaaaa", 0, 0); reason(err) != contract.ReasonUnknownSession {
		t.Fatalf("unknown session: %v", err)
	}
	patch(t, c, `{"devices":{"`+phone12AID+`":{"sessions":false}}}`)
	if _, err := c.Sessions(d, "", 0, 0, false); reason(err) != contract.ReasonSessionsOff {
		t.Fatalf("sessions off: %v", err)
	}
	patch(t, c, `{"devices":{"`+phone12AID+`":{"sessions":null}}}`)

	// Transcripts are off by default.
	if _, err := c.Transcript(d, key, 0, 0, 0); reason(err) != contract.ReasonTranscriptOff {
		t.Fatalf("transcript off: %v", err)
	}
	patch(t, c, `{"transcripts":"compact"}`)
	if r, _ := c.Sessions(d, "", 0, 0, false); !r.Sessions[0].Transcript {
		t.Fatal("the transcript is not offered")
	}
	page, err := c.Transcript(d, key, 0, 0, 0)
	if err != nil || len(page.Entries) != 20 || page.First != 1 || page.Last != 20 || page.More {
		t.Fatalf("transcript %d entries %+v %v", len(page.Entries), page, err)
	}
	// The turns of the entries follow the prompt ids.
	for _, e := range page.Entries {
		want := 1
		switch {
		case e.Seq >= 17:
			want = 3
		case e.Seq >= 12:
			want = 2
		}
		if e.Turn != want {
			t.Errorf("entry %d in turn %d, want %d", e.Seq, e.Turn, want)
		}
	}
	if !strings.Contains(page.Entries[0].Text, "ghp_[redacted]") {
		t.Errorf("not masked: %q", page.Entries[0].Text)
	}
	// Pages: the newest, older ones, newer ones.
	if p, _ := c.Transcript(d, key, 0, 0, 5); p.First != 16 || p.Last != 20 || !p.More {
		t.Fatalf("newest page %+v", p)
	}
	if p, _ := c.Transcript(d, key, 16, 0, 5); p.First != 11 || p.Last != 15 || !p.More {
		t.Fatalf("older page %+v", p)
	}
	if p, _ := c.Transcript(d, key, 3, 0, 5); p.First != 1 || p.Last != 2 || p.More {
		t.Fatalf("oldest page %+v", p)
	}
	if p, _ := c.Transcript(d, key, 0, 18, 5); p.First != 19 || p.Last != 20 || p.More {
		t.Fatalf("newer page %+v", p)
	}
	if p, _ := c.Transcript(d, key, 0, 20, 5); len(p.Entries) != 0 || p.First != 0 || p.More {
		t.Fatalf("nothing newer %+v", p)
	}
	if _, err := c.Transcript(d, key, 5, 2, 5); reason(err) != "bad_query" {
		t.Fatalf("before and after: %v", err)
	}
	// One entry in full; the output of a tool only with its switch.
	e, err := c.Entry(d, key, 5)
	if err != nil || e.Tool == nil || e.Tool.Name != "Edit" || e.Diff == "" || e.Output != "" {
		t.Fatalf("entry %+v %v", e, err)
	}
	patch(t, c, `{"transcripts_tool_output":true}`)
	if e, _ := c.Entry(d, key, 5); !strings.Contains(e.Output, "has been updated") {
		t.Fatalf("output %+v", e)
	}
	if _, err := c.Entry(d, key, 99); reason(err) != contract.ReasonUnknown {
		t.Fatalf("unknown entry: %v", err)
	}
	// A transcript that no longer exists.
	os.Remove(tp)
	if _, err := c.Transcript(d, key, 0, 0, 0); reason(err) != contract.ReasonTranscriptGone {
		t.Fatalf("gone: %v", err)
	}
	if r, _ := c.Sessions(d, "", 0, 0, false); r.Sessions[0].Transcript {
		t.Fatal("a missing transcript is offered")
	}
}

func TestTranscriptAnswerFitsIn256KiB(t *testing.T) {
	c := newCore(t)
	d := sessionGroup(t, c)
	patch(t, c, `{"transcripts":"compact"}`)
	// 120 replies of 4000 three-byte characters: about 1.4 MB of entries.
	tp := filepath.Join(t.TempDir(), "long.jsonl")
	f, _ := os.Create(tp)
	text := strings.Repeat("言", 4000)
	for i := 0; i < 120; i++ {
		line, _ := json.Marshal(map[string]any{"type": "assistant", "uuid": "u" + string(rune('a'+i/26)) + string(rune('a'+i%26)), "timestamp": "2026-12-12T10:00:00Z",
			"message": map[string]any{"id": "m" + string(rune('a'+i/26)) + string(rune('a'+i%26)), "content": []any{map[string]any{"type": "text", "text": text}}}})
		f.Write(append(line, '\n'))
	}
	f.Close()
	c.Turn(sessionTurn("start", tp))
	key := c.SessionKey(contract.AppClaudeCode, agentRef)
	size := func(r contract.TranscriptReply) int {
		b, _ := json.Marshal(r)
		return len(b)
	}
	newest, err := c.Transcript(d, key, 0, 0, 0)
	if err != nil || size(newest) > contract.MaxAnswerBytes || !newest.More || newest.Last != 120 || len(newest.Entries) < 10 {
		t.Fatalf("newest page: %d bytes, %d entries %d..%d, %v", size(newest), len(newest.Entries), newest.First, newest.Last, err)
	}
	// Reading backwards continues below the first entry, with no gap.
	older, _ := c.Transcript(d, key, newest.First, 0, 0)
	if older.Last != newest.First-1 || size(older) > contract.MaxAnswerBytes {
		t.Fatalf("older page %d..%d", older.First, older.Last)
	}
	// Reading forwards gives way at the newest end.
	fwd, _ := c.Transcript(d, key, 0, 10, 0)
	if fwd.First != 11 || !fwd.More || size(fwd) > contract.MaxAnswerBytes {
		t.Fatalf("forward page %d..%d more=%v", fwd.First, fwd.Last, fwd.More)
	}
	for _, e := range newest.Entries {
		if !e.Cut && len([]rune(e.Text)) > contract.MaxEntryRunes {
			t.Fatalf("entry %d of %d characters", e.Seq, len([]rune(e.Text)))
		}
	}
}

func TestResultsAlertPhonesOnlyWhenAway(t *testing.T) {
	c := newCore(t)
	sessionGroup(t, c)
	tp := fixture(t)
	for _, c2 := range []struct {
		idle int
		pri  int
	}{{5, contract.PriSilent}, {3600, contract.PriNormal}} {
		start := sessionTurn("start", tp)
		start.Title = "Build"
		tr, _ := c.Turn(start)
		c.promote(tr.Task)
		stop := sessionTurn("stop", tp)
		stop.Text, stop.IdleS = "Built.", &c2.idle
		c.Turn(stop)
		found := false
		for _, q := range outbox(t, c, phone12AID) {
			if q.Msg.Kind == contract.KindResult && q.Msg.ReplyTo == tr.Task.ID {
				found = true
				if q.Msg.Priority() != c2.pri {
					t.Errorf("idle %d s: priority %d, want %d", c2.idle, q.Msg.Priority(), c2.pri)
				}
			}
		}
		if !found {
			t.Fatalf("idle %d s: no result", c2.idle)
		}
	}
}

// fakeResumer stands in for the scheduler's resumer: a run plays the hook
// event of the session's next prompt.
type fakeResumer struct {
	c    *Core
	tp   string
	mu   sync.Mutex
	runs []ResumeRun
	busy bool
	err  error
}

func (f *fakeResumer) Resume(r ResumeRun) error {
	f.mu.Lock()
	f.runs = append(f.runs, r)
	f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		start := sessionTurn("start", f.tp)
		start.Title, start.Headless = r.Prompt, true
		f.c.Turn(start)
	}()
	return nil
}

func (f *fakeResumer) Running(string) bool { return f.busy }

func TestResume(t *testing.T) {
	c := newCore(t)
	d := sessionGroup(t, c)
	tp := fixture(t)
	f := &fakeResumer{c: c, tp: tp}
	c.Resumer = f
	start := sessionTurn("start", tp)
	start.Title = "Write the notes"
	tr, _ := c.Turn(start)
	c.promote(tr.Task)
	text := func(id string) contract.Ack {
		ack, err := c.Receive(phone12AID, contract.Message{ID: id, Kind: contract.KindText, At: now(), ReplyTo: tr.Task.ID, Text: "Continue with the docs", Resume: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return ack
	}
	// An open turn takes the text as any text.
	if ack := text("m-r1"); ack.Task != "input" || ack.Resumed {
		t.Fatalf("open turn %+v", ack)
	}
	stop := sessionTurn("stop", tp)
	stop.Text = "Done."
	c.Turn(stop)
	key := tr.Task.Session
	if ack := text("m-r2"); ack.Task != "refused" || ack.Reason != contract.ReasonResumeOff {
		t.Fatalf("switch off %+v", ack)
	}
	patch(t, c, `{"classes":{"phone":{"resume":true}}}`)
	// The session has not ended and reported a moment ago: its terminal
	// holds it.
	if ack := text("m-r3"); ack.Reason != contract.ReasonSessionBusy {
		t.Fatalf("held by the terminal %+v", ack)
	}
	if s, _ := c.Sessions(d, "", 0, 0, false); s.Sessions[0].Resumable {
		t.Fatal("resumable while held")
	}
	c.Turn(sessionTurn("end", tp))
	if s, _ := c.Sessions(d, "", 0, 0, false); !s.Sessions[0].Resumable || s.Sessions[0].State != contract.SessionEnded {
		t.Fatalf("after the end %+v", s.Sessions[0])
	}
	f.busy = true
	if ack := text("m-r4"); ack.Reason != contract.ReasonSessionBusy {
		t.Fatalf("a run going on %+v", ack)
	}
	f.busy = false
	ack := text("m-r5")
	if ack.Task != "accepted" || !ack.Resumed || ack.TaskID == "" || ack.Reason != "" {
		t.Fatalf("resumed %+v", ack)
	}
	if len(f.runs) != 1 || f.runs[0].AgentRef != agentRef || f.runs[0].Cwd != "/home/u/src/demo" || f.runs[0].Session != key || f.runs[0].Prompt != "Continue with the docs" {
		t.Fatalf("runs %+v", f.runs)
	}
	nt := mustTask(t, c, ack.TaskID)
	if nt.Session != key || nt.Turn != 2 || nt.Origin != "Phone" || nt.From != phone12AID || nt.Provisional || nt.PromptOrigin != contract.OriginOwner {
		t.Fatalf("the resumed turn %+v", nt)
	}
	// The devices without the feature cannot resume, and a turn of no
	// session takes the text as any text.
	ack, _ = c.Receive(phoneAID, contract.Message{ID: "m-r6", Kind: contract.KindText, At: now(), ReplyTo: tr.Task.ID, Text: "Go", Resume: true}, nil)
	if ack.Resumed {
		t.Fatalf("1.1 phone resumed %+v", ack)
	}
	// A run that cannot start.
	c.Turn(sessionTurn("end", tp))
	f.err = errors.New("claude is not on PATH")
	if ack := text("m-r7"); ack.Reason != contract.ReasonNoAgent {
		t.Fatalf("no agent %+v", ack)
	}
}

func TestResumeWithoutTurn(t *testing.T) {
	c := newCore(t)
	sessionGroup(t, c)
	tp := fixture(t)
	f := &fakeResumer{c: c, tp: tp, err: nil}
	c.Resumer = f
	patch(t, c, `{"resume":true}`)
	start := sessionTurn("start", tp)
	start.Title = "Write"
	tr, _ := c.Turn(start)
	c.promote(tr.Task)
	c.Turn(sessionTurn("stop", tp))
	c.Turn(sessionTurn("end", tp))
	// The run ends before its first turn: the device learns it.
	resumeWait = 100 * time.Millisecond
	t.Cleanup(func() { resumeWait = 10 * time.Second })
	c.Resumer = resumerFunc(func(r ResumeRun) error { return nil })
	ack, _ := c.Receive(phone12AID, contract.Message{ID: "m-w1", Kind: contract.KindText, At: now(), ReplyTo: tr.Task.ID, Text: "Go on", Resume: true}, nil)
	if !ack.Resumed || ack.TaskID != "" {
		t.Fatalf("ack %+v", ack)
	}
	key := c.SessionKey(contract.AppClaudeCode, agentRef)
	c.ResumeEnded(key, errors.New("claude ended: exit status 1"))
	found := false
	for _, q := range outbox(t, c, phone12AID) {
		if strings.Contains(q.Msg.Text, "could not be continued") {
			found = true
		}
	}
	if !found {
		t.Fatal("the device was not told")
	}
}

type resumerFunc func(ResumeRun) error

func (f resumerFunc) Resume(r ResumeRun) error { return f(r) }
func (f resumerFunc) Running(string) bool      { return false }
