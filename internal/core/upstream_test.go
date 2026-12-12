package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	var ce *contract.Error
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// fromUp delivers a message from the upstream upAID.
func fromUp(t *testing.T, c *Core, m contract.Message) {
	t.Helper()
	if m.At == 0 {
		m.At = now()
	}
	if _, err := c.Receive(upAID, m, nil); err != nil {
		t.Fatalf("receive %s: %v", m.ID, err)
	}
}

func upAsk(id, task, form string, risk int, options ...string) contract.Message {
	a := &contract.Ask{Type: contract.AskApproval, Risk: risk, Options: options, Deny: len(options) - 1, Expires: now() + 300, Form: form}
	switch form {
	case contract.FormMulti:
		a.Type, a.Multi = contract.AskChoice, &contract.Range{Min: 1, Max: 2}
	case contract.FormQuestion:
		a.Type, a.Free = contract.AskChoice, 20
	}
	return contract.Message{ID: id, Kind: contract.KindAsk, Text: "Decide", ReplyTo: task, Thread: "claude:srv", Agent: "Claude Code", Ask: a}
}

func TestMirrorOfUpstreamTasks(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Server", false)
	obj := &contract.Task{Title: "Update the firmware version", App: "claude-code", Host: "Server", Started: now()}
	fromUp(t, c, contract.Message{ID: "m-s1", Kind: contract.KindStatus, ReplyTo: "t-up1", Thread: "claude:srv", Agent: "Claude Code",
		Status: &contract.Status{State: "running", Ev: contract.EvStarted}, Task: obj})
	fromUp(t, c, contract.Message{ID: "m-s2", Kind: contract.KindStatus, ReplyTo: "t-up1", Thread: "claude:srv", Agent: "Claude Code",
		Status: &contract.Status{State: "running", Ev: contract.EvMilestone, Step: "Run the tests", N: 2, Of: 3}, Task: obj})
	fromUp(t, c, contract.Message{ID: "m-t1", Kind: contract.KindText, ReplyTo: "t-up1", Thread: "claude:srv", Agent: "Claude Code",
		Text: "The tests pass.", Task: obj})
	rt, ok, _ := c.st.RemoteTask(upAID, "t-up1")
	if !ok || rt.State != "running" || rt.Title != obj.Title || rt.App != "claude-code" || rt.Host != "Server" || rt.Progress.Step != "Run the tests" {
		t.Fatalf("mirrored %+v", rt)
	}
	// A request: the task waits; a close and a resumed status: running.
	fromUp(t, c, upAsk("a-up1", "t-up1", "", 1, "Allow once", "Deny"))
	ts, _ := c.UpstreamTasks("", "open", 0, 0)
	if len(ts) != 1 || ts[0].State != "waiting" || ts[0].InboxName != "Server" || len(ts[0].Waiting) != 1 {
		t.Fatalf("tasks %+v", ts)
	}
	fromUp(t, c, contract.Message{ID: "c-1", Kind: contract.KindClose, ReplyTo: "a-up1", Close: &contract.Close{Reason: contract.CloseAnswered, By: "Card"}})
	fromUp(t, c, contract.Message{ID: "m-s3", Kind: contract.KindStatus, ReplyTo: "t-up1", Thread: "claude:srv",
		Status: &contract.Status{State: "running", Ev: contract.EvResumed}, Task: obj})
	// The owner's text from another device of the upstream's group.
	fromUp(t, c, contract.Message{ID: "m-o1", Kind: contract.KindText, ReplyTo: "t-up1", Thread: "claude:srv", Text: "Also tag it.", Task: obj})
	fromUp(t, c, contract.Message{ID: "r-1", Kind: contract.KindResult, ReplyTo: "t-up1", Thread: "claude:srv", Agent: "Claude Code",
		Text: "Done: version 0.6.0.", Result: &contract.Result{State: "done"}, Task: obj})
	// A late status does not reopen an ended task.
	fromUp(t, c, contract.Message{ID: "m-s4", Kind: contract.KindStatus, ReplyTo: "t-up1", Thread: "claude:srv",
		Status: &contract.Status{State: "running", Ev: contract.EvMilestone, Step: "late"}, Task: obj})
	td, err := c.UpstreamTask(upAID, "t-up1")
	if err != nil {
		t.Fatal(err)
	}
	if td.Task.State != "done" || td.Task.Result != "Done: version 0.6.0." || len(td.Task.Waiting) != 0 {
		t.Fatalf("ended %+v", td.Task)
	}
	// The conversation, oldest first; the latest status is kept beside it.
	var kinds []string
	statuses := 0
	for _, m := range td.Messages {
		if m.Msg.Kind == contract.KindStatus {
			statuses++
			continue
		}
		kinds = append(kinds, m.Msg.Kind+":"+m.State)
	}
	if statuses != 1 {
		t.Fatalf("%d statuses", statuses)
	}
	want := "[text:new ask:closed text:new result:new]"
	if got := jsonish(kinds); got != want {
		t.Fatalf("conversation %s, want %s", got, want)
	}
	if ts, _ := c.UpstreamTasks("", "open", 0, 0); len(ts) != 0 {
		t.Fatalf("open %+v", ts)
	}
	if ts, _ := c.UpstreamTasks(upAID, "ended", 0, 0); len(ts) != 1 {
		t.Fatalf("ended %+v", ts)
	}
	if _, err := c.UpstreamTasks(upAID, "later", 0, 0); code(err) != "bad_state" {
		t.Fatalf("bad state: %v", err)
	}
	// A text about a task the mirror does not know, without a task object,
	// is kept for the panel but makes no task.
	fromUp(t, c, contract.Message{ID: "m-x", Kind: contract.KindText, ReplyTo: "t-unknown", Text: "hello"})
	if _, ok, _ := c.st.RemoteTask(upAID, "t-unknown"); ok {
		t.Fatal("a task from a bare text")
	}
	// Leaving the upstream drops its mirror.
	if err := c.RemoveUpstream(upAID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.st.RemoteTask(upAID, "t-up1"); ok {
		t.Fatal("the mirror outlived the membership")
	}
	if _, err := c.UpstreamTask(upAID, "t-up1"); code(err) != contract.ReasonUnknown {
		t.Fatalf("gone: %v", err)
	}
	if err := c.RemoveUpstream(upAID); code(err) != contract.ReasonUnknown {
		t.Fatalf("removed twice: %v", err)
	}
}

func jsonish(v []string) string {
	out := "["
	for i, s := range v {
		if i > 0 {
			out += " "
		}
		out += s
	}
	return out + "]"
}

func TestAnswersToUpstreamForms(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Server", false)
	fromUp(t, c, upAsk("a-m", "t-1", contract.FormMulti, 0, "Linux", "macOS", "Windows", "Skip"))
	fromUp(t, c, upAsk("a-q", "t-1", contract.FormQuestion, 0, "Stable", "Skip"))
	fromUp(t, c, upAsk("a-h", "t-1", "", 2, "Allow once", "Deny"))
	for _, x := range []struct {
		a    PanelAnswer
		want string
	}{
		{PanelAnswer{ID: "a-m", Inbox: upAID, Choices: []int{0, 1, 2}}, contract.ReasonBadValues},
		{PanelAnswer{ID: "a-m", Inbox: upAID, Choices: []int{3}}, contract.ReasonBadValues},
		{PanelAnswer{ID: "a-q", Inbox: upAID, Text: "a free answer far longer than twenty bytes"}, contract.ReasonTextTooLong},
		{PanelAnswer{ID: "a-q", Inbox: upAID, Choice: ptr(7)}, contract.ReasonBadChoice},
		{PanelAnswer{ID: "a-h", Inbox: upAID, Choice: ptr(0)}, contract.ReasonNeedsHold},
		{PanelAnswer{ID: "a-h", Inbox: upAID}, "bad_answer"},
		{PanelAnswer{ID: "a-none", Inbox: upAID, Choice: ptr(0)}, contract.ReasonUnknown},
		{PanelAnswer{ID: "a-m", Inbox: macAID, Choice: ptr(0)}, contract.ReasonUnknown},
	} {
		if _, err := c.AnswerFromPanel(x.a); code(err) != x.want {
			t.Errorf("%+v: %v, want %s", x.a, err, x.want)
		}
	}
	// Valid answers of each form go to the upstream as they are.
	for _, a := range []PanelAnswer{
		{ID: "a-m", Inbox: upAID, Choices: []int{0, 2}},
		{ID: "a-q", Inbox: upAID, Text: "Pre-release"},
		{ID: "a-h", Inbox: upAID, Choice: ptr(0), Hold: true},
	} {
		if ack, err := c.AnswerFromPanel(a); err != nil || ack.State != "queued" {
			t.Fatalf("%+v: %+v %v", a, ack, err)
		}
	}
	ds, _ := c.st.DeliveriesTo(upAID)
	if len(ds) != 3 {
		t.Fatalf("queued %d", len(ds))
	}
	var m contract.Message
	json.Unmarshal(ds[0].Body, &m)
	if m.Kind != contract.KindAnswer || m.ReplyTo != "a-m" || jsonInts(m.Answer.Choices) != "[0 2]" || m.Answer.Via != contract.ViaPanel {
		t.Fatalf("answer %+v", m.Answer)
	}
	if r, _, _ := c.st.Remote(upAID, "a-m"); r.State != "answering" {
		t.Fatalf("state %s", r.State)
	}
	// To another person's Inbox: never high risk, never more than once.
	c.AddUpstream(macAID, "Colleague", true)
	if u, _, _ := c.st.Upstream(macAID); !u.Peer {
		t.Fatal("not a peer")
	}
	m2 := upAsk("a-p1", "t-9", "", 2, "Allow once", "Deny")
	m2.At = now()
	c.Receive(macAID, m2, nil)
	m3 := upAsk("a-p2", "t-9", "", 0, "Allow once", "Deny")
	m3.At = now()
	m3.Ask.Scopes = []string{contract.ScopeOnce, contract.ScopeTask}
	c.Receive(macAID, m3, nil)
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-p1", Inbox: macAID, Choice: ptr(0), Hold: true}); code(err) != contract.ReasonNeedsHold {
		t.Fatalf("high risk to a peer: %v", err)
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-p2", Inbox: macAID, Choice: ptr(0), Scope: contract.ScopeTask}); code(err) != contract.ReasonScopeNotAllowed {
		t.Fatalf("scope task to a peer: %v", err)
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-p1", Inbox: macAID, Choice: ptr(1)}); err != nil {
		t.Fatalf("a peer's request can be denied: %v", err)
	}
}

func jsonInts(v []int) string {
	b, _ := json.Marshal(v)
	s := string(b)
	out := ""
	for _, r := range s {
		if r == ',' {
			r = ' '
		}
		out += string(r)
	}
	return out
}

func TestSettleUpstreamAnswers(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Server", false)
	for i, x := range []struct {
		ack  string
		fail string
		want string
	}{
		{`{"accepted":true,"by":"Mac"}`, "", "answered"},
		{`{"accepted":false,"reason":"closed","by":"Card"}`, "", "closed"},
		{`{"accepted":false,"reason":"expired"}`, "", "expired"},
		{`{"accepted":false,"reason":"needs_hold"}`, "", "waiting"},
		{`{"accepted":false,"reason":"scope_not_allowed"}`, "", "waiting"},
		{`{"accepted":false,"reason":"not_owner"}`, "", "refused"},
		{``, "unreachable", "waiting"},
	} {
		id := "a-s" + string(rune('a'+i))
		fromUp(t, c, upAsk(id, "t-1", "", 1, "Allow once", "Deny"))
		c.AnswerFromPanel(PanelAnswer{ID: id, Inbox: upAID, Choice: ptr(0)})
		ds, _ := c.st.DeliveriesTo(upAID)
		d := ds[len(ds)-1]
		c.settleUpstream(d, []byte(x.ack), x.fail)
		if r, _, _ := c.st.Remote(upAID, id); r.State != x.want {
			t.Errorf("%s %s: %s, want %s", x.ack, x.fail, r.State, x.want)
		}
	}
	// The owner's messages to a task: delivered or refused.
	id, err := c.SendToUpstreamTask(upAID, "t-1", "Also update the notes.")
	if err != nil {
		t.Fatal(err)
	}
	ds, _ := c.st.DeliveriesTo(upAID)
	d := ds[len(ds)-1]
	var m contract.Message
	json.Unmarshal(d.Body, &m)
	if d.Ref != id || m.Kind != contract.KindText || m.ReplyTo != "t-1" || m.Text != "Also update the notes." {
		t.Fatalf("message %+v", m)
	}
	c.settleUpstream(d, []byte(`{"id":"x","state":"delivered","task":"input"}`), "")
	if r, _, _ := c.st.Remote(upAID, id); r.State != "delivered" || r.TaskID != "t-1" {
		t.Fatalf("delivered %+v", r)
	}
	id2, _ := c.CancelUpstreamTask(upAID, "t-1")
	ds, _ = c.st.DeliveriesTo(upAID)
	d = ds[len(ds)-1]
	json.Unmarshal(d.Body, &m)
	if m.Kind != contract.KindTask || m.Task == nil || m.Task.Op != "cancel" || m.ReplyTo != "t-1" {
		t.Fatalf("cancel %+v", m)
	}
	c.settleUpstream(d, []byte(`{"id":"x","state":"delivered","task":"refused","reason":"unknown_request"}`), "")
	if r, _, _ := c.st.Remote(upAID, id2); r.State != "refused" {
		t.Fatalf("refused %+v", r)
	}
	if _, err := c.SubmitUpstreamTask(upAID, "sched:build", "Build the release"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendToUpstreamTask(macAID, "t-1", "x"); code(err) != contract.ReasonUnknown {
		t.Fatalf("not an upstream: %v", err)
	}
	if _, err := c.SendToUpstreamTask(upAID, "t-1", " "); code(err) != "bad_text" {
		t.Fatalf("empty: %v", err)
	}
}

func TestQueryProxyOps(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Server", false)
	for _, op := range []string{"hello", "sync", "", "drop"} {
		if _, err := c.QueryUpstream(context.Background(), upAID, contract.Query{Op: op}); code(err) != "bad_op" {
			t.Errorf("op %q: %v", op, err)
		}
	}
	if _, err := c.QueryUpstream(context.Background(), macAID, contract.Query{Op: "tasks"}); code(err) != contract.ReasonUnknown {
		t.Errorf("not an upstream: %v", err)
	}
	// A read operation is passed on (and fails here, for want of a node).
	if _, err := c.QueryUpstream(context.Background(), upAID, contract.Query{Op: "tasks"}); code(err) != "unreachable" {
		t.Errorf("tasks: %v", err)
	}
	if _, err := c.JoinUpstream(context.Background(), "not a pairing text"); code(err) != "bad_pair" {
		t.Errorf("join: %v", err)
	}
	own := contract.PairText{AID: selfAID, Code: "ABCDEFGHJK", Name: "x", Exp: now() + 60}
	if _, err := c.JoinUpstream(context.Background(), own.String()); code(err) != "bad_pair" {
		t.Errorf("join itself: %v", err)
	}
	old := contract.PairText{AID: upAID, Code: "ABCDEFGHJK", Name: "x", Exp: now() - 1}
	if _, err := c.JoinUpstream(context.Background(), old.String()); code(err) != "no_window" {
		t.Errorf("expired text: %v", err)
	}
	_ = store.Upstream{}
}
