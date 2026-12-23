package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/redact"
)

// The rules of contract 1.3 that hold across features: masking of the
// copies ANet One publishes, the cursor of a first read, the slots of
// waiting reads, the pace of the list, the away logic, one hop and the
// switch of a removed computer.

func TestPublishedCredentialsFile(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	patch(t, c, `{"transcripts_tool_output":true}`)
	c.OneRegister(OneHello{Version: "4.11.0"})
	s, err := c.PublishSession(oneSession("sess-env"))
	if err != nil {
		t.Fatal(err)
	}
	write := OneEntry{Entry: contract.Entry{Seq: 1, Role: contract.RoleTool, Turn: 1, Tool: &contract.ToolRef{ID: "c1", Name: "Write", Label: ".env", State: contract.ToolDone}},
		Input:  `{"file_path":"/home/u/app/.env","content":"DB_PASS=hunter2xyz\nSTRIPE=rk_live_abcdefghijklmnop"}`,
		Diff:   "+DB_PASS=hunter2xyz\n+STRIPE=rk_live_abcdefghijklmnop\n",
		Output: "File written: DB_PASS=hunter2xyz"}
	plain := OneEntry{Entry: contract.Entry{Seq: 2, Role: contract.RoleTool, Turn: 1, Tool: &contract.ToolRef{ID: "c2", Name: "Edit", Label: "main.go", State: contract.ToolDone}},
		Input: `{"file_path":"/home/u/app/main.go","new_string":"x := 1"}`, Diff: "+x := 1\n", Output: "ok"}
	if r, err := c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Full: true, Entries: []OneEntry{write, plain}}); err != nil || r.Stored != 2 {
		t.Fatalf("publish %+v %v", r, err)
	}
	det, err := c.Entry(d, s.Session, 1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(det.Input, "hunter2") || !strings.Contains(det.Input, `"content":"`+redact.Mask+`"`) || det.Diff != "" || det.Output != redact.Mask {
		t.Fatalf("a write to a credentials file %+v", det)
	}
	// What is stored is masked too, not only what is read.
	es, _ := c.st.EntriesBySeq(s.Session, []int64{1})
	if len(es) != 1 || strings.Contains(es[0].Detail, "hunter2") {
		t.Fatalf("stored %+v", es)
	}
	// Another file keeps its diff and its output.
	if det, _ := c.Entry(d, s.Session, 2); det.Diff != "+x := 1\n" || det.Output != "ok" {
		t.Fatalf("an ordinary write %+v", det)
	}
}

func TestRedactSwitchedOnLater(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	patch(t, c, `{"redact":false,"transcripts_tool_output":true}`)
	c.OneRegister(OneHello{Version: "4.11.0"})
	s, _ := c.PublishSession(oneSession("sess-tok"))
	tok := "token ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	tool := OneEntry{Entry: contract.Entry{Seq: 2, Role: contract.RoleTool, Turn: 1, Tool: &contract.ToolRef{ID: "c1", Name: "Bash", Label: "echo " + tok, State: contract.ToolDone}},
		Input: `{"command":"echo ` + tok + `"}`, Output: tok}
	if _, err := c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Full: true, Entries: []OneEntry{oneEntry(1, tok), tool}}); err != nil {
		t.Fatal(err)
	}
	page, _ := c.Transcript(d, s.Session, 0, 0, 0)
	if len(page.Entries) != 2 || page.Entries[0].Text != tok {
		t.Fatalf("with redact off %+v", page)
	}
	// A Claude Code session read by a device that keeps a copy.
	tp := fixture(t)
	cc := threeTurns(t, c, tp)[0].Session
	ccFirst, err := liveQuery(c, d, contract.Query{Session: cc})
	if err != nil {
		t.Fatal(err)
	}
	oneFirst, _ := liveQuery(c, d, contract.Query{Session: s.Session})

	patch(t, c, `{"redact":true}`)
	page, _ = c.Transcript(d, s.Session, 0, 0, 0)
	if strings.Contains(page.Entries[0].Text, "0123456789") || strings.Contains(page.Entries[1].Tool.Label, "0123456789") {
		t.Fatalf("a stored copy was not masked on reading %+v", page.Entries)
	}
	det, _ := c.Entry(d, s.Session, 2)
	if strings.Contains(det.Input, "0123456789") || strings.Contains(det.Output, "0123456789") || strings.Contains(det.Text, "0123456789") {
		t.Fatalf("detail %+v", det)
	}
	// Every device's cursor is reset, so that its copy is fetched again.
	for name, x := range map[string]struct {
		key string
		cur contract.TranscriptReply
	}{"claude code": {cc, ccFirst}, "anet one": {s.Session, oneFirst}} {
		r, err := liveQuery(c, d, contract.Query{Session: x.key, Cursor: &contract.Cursor{Epoch: x.cur.Epoch, Rev: x.cur.Rev}})
		if err != nil || !r.Reset || len(r.Entries) == 0 || r.Epoch == x.cur.Epoch {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	// A change of another switch keeps the cursors.
	after, _ := liveQuery(c, d, contract.Query{Session: cc})
	patch(t, c, `{"away_after_s":120}`)
	if r, _ := liveQuery(c, d, contract.Query{Session: cc, Cursor: &contract.Cursor{Epoch: after.Epoch, Rev: after.Rev}}); r.Reset {
		t.Fatalf("an unrelated change reset the cursor %+v", r)
	}
}

func TestFirstReadCursor(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	tp := fixture(t)
	key := threeTurns(t, c, tp)[0].Session
	// The agent writes, and the indexer reads it, between the cursor and
	// the page of a first read.
	firstPageHook = func() {
		appendRecord(t, tp, assistantText("a-921", "msg_921", "Written meanwhile."))
		s, _, _ := c.st.Session(key)
		if err := c.indexTranscript(s); err != nil {
			t.Error(err)
		}
	}
	first, err := liveQuery(c, d, contract.Query{Session: key})
	firstPageHook = nil
	if err != nil {
		t.Fatal(err)
	}
	next, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &contract.Cursor{Epoch: first.Epoch, Rev: first.Rev}})
	if err != nil || next.Reset {
		t.Fatalf("next %+v %v", next, err)
	}
	found := false
	for _, e := range append(first.Entries, next.Entries...) {
		found = found || e.Text == "Written meanwhile."
	}
	if !found {
		t.Fatalf("the entry written meanwhile was lost: first %d entries, next %+v", len(first.Entries), next.Entries)
	}
}

func TestWaitSlotsPerQuery(t *testing.T) {
	c := newCore(t)
	// session and transcript of one session hold separate slots.
	stopT, relT, err := c.acquireWait(phone13AID, waitSlotKey("transcript", "s-a"))
	if err != nil {
		t.Fatal(err)
	}
	_, relS, err := c.acquireWait(phone13AID, waitSlotKey("session", "s-a"))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopT:
		t.Fatal("a waiting read of session ended the waiting read of transcript")
	default:
	}
	// They count together against the four of a device.
	_, relL, err := c.acquireWait(phone13AID, waitSlotKey("sessions", listKey))
	if err != nil {
		t.Fatal(err)
	}
	_, relB, err := c.acquireWait(phone13AID, waitSlotKey("transcript", "s-b"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.acquireWait(phone13AID, waitSlotKey("session", "s-b")); reason(err) != contract.ReasonWaitLimit {
		t.Fatalf("fifth: %v", err)
	}
	for _, r := range []func(){relT, relS, relL, relB} {
		r()
	}

	// Through the queries: a session read does not end a transcript read.
	c2 := newCore(t)
	d := liveGroup(t, c2)
	tp := fixture(t)
	key := threeTurns(t, c2, tp)[0].Session
	first, _ := liveQuery(c2, d, contract.Query{Session: key})
	sess, _ := c2.SessionLive(context.Background(), d, contract.Query{Op: "session", ID: key})
	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		liveQuery(c2, d, contract.Query{Session: key, Cursor: &contract.Cursor{Epoch: first.Epoch, Rev: first.Rev}, WaitS: 2})
		done <- time.Since(start)
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := c2.SessionLive(context.Background(), d, contract.Query{Op: "session", ID: key, Cursor: &contract.Cursor{Epoch: sess.Epoch, Rev: sess.Rev}, WaitS: 1}); err != nil {
		t.Fatal(err)
	}
	if took := <-done; took < 1800*time.Millisecond {
		t.Fatalf("the transcript read answered after %v", took)
	}
}

func TestListAnswersAreCoalesced(t *testing.T) {
	oldSettle, oldInterval := listSettle, listInterval
	listSettle, listInterval = 300*time.Millisecond, 900*time.Millisecond
	defer func() { listSettle, listInterval = oldSettle, oldInterval }()
	c := newCore(t)
	d := liveGroup(t, c)
	tp := fixture(t)
	threeTurns(t, c, tp)
	ctx := context.Background()
	activity := func(after time.Duration, label string) {
		go func() {
			time.Sleep(after)
			post := sessionTurn("deliver", tp)
			post.Activity = label
			c.Turn(post)
		}()
	}
	r, _ := c.SessionsLive(ctx, d, contract.Query{Op: "sessions"})
	// Two tools in quick succession: one answer, with the second.
	activity(50*time.Millisecond, "Read: a.go")
	activity(150*time.Millisecond, "Read: b.go")
	start := time.Now()
	r1, err := c.SessionsLive(ctx, d, contract.Query{Op: "sessions", Cursor: &contract.Cursor{Epoch: r.Epoch, Rev: r.Rev}, WaitS: 10})
	took := time.Since(start)
	if err != nil || r1.Sessions[0].Last.Tool != "Read: b.go" || took < 300*time.Millisecond || took > 5*time.Second {
		t.Fatalf("first answer %+v %v after %v", r1.Sessions[0].Last, err, took)
	}
	// The next answer of the same device comes at most once per interval.
	answered := time.Now()
	activity(20*time.Millisecond, "Read: c.go")
	r2, err := c.SessionsLive(ctx, d, contract.Query{Op: "sessions", Cursor: &contract.Cursor{Epoch: r1.Epoch, Rev: r1.Rev}, WaitS: 10})
	if err != nil || r2.Sessions[0].Last.Tool != "Read: c.go" || time.Since(answered) < 800*time.Millisecond {
		t.Fatalf("second answer %+v %v after %v", r2.Sessions[0].Last, err, time.Since(answered))
	}
	// Never after wait_s.
	activity(20*time.Millisecond, "Read: d.go")
	start = time.Now()
	c.SessionsLive(ctx, d, contract.Query{Op: "sessions", Cursor: &contract.Cursor{Epoch: r2.Epoch, Rev: r2.Rev}, WaitS: 1})
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("held past wait_s: %v", took)
	}
	// A cursor that is already behind answers at once.
	start = time.Now()
	c.SessionsLive(ctx, d, contract.Query{Op: "sessions", Cursor: &contract.Cursor{Epoch: r.Epoch, Rev: r.Rev}, WaitS: 10})
	if took := time.Since(start); took > 200*time.Millisecond {
		t.Fatalf("a stale cursor waited %v", took)
	}
}

func TestDesktopWindowIsNotOwnerPresence(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	idle := 1800
	if err := c.ReportDesktopPresence(true, ""); err != nil {
		t.Fatal(err)
	}
	if c.Present() {
		t.Fatal("a visible window counts as the owner at the computer")
	}
	q := AskRequest{Form: contract.FormQuestion, Text: "Which channel?", Options: []string{"Stable", "Beta"}, Thread: "claude:x", Source: "hook:claude", IdleS: &idle}
	if _, err := c.CreateAsk(q); err != nil {
		t.Fatalf("a question with the window on screen and the terminal idle: %v", err)
	}
	// The owner's own report still counts.
	c.ReportPresence(true, 60)
	if _, err := c.CreateAsk(q); err == nil || !strings.Contains(err.Error(), "owner_present") {
		t.Fatalf("reported present: %v", err)
	}
}

func TestDelegationNamesItsOrigin(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(upAID, "Server", false)
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: "x"}); reason(err) != "bad_session" {
		t.Fatalf("neither parent nor session: %v", err)
	}
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: "x", Session: &OneRef{Workspace: "ws-1", Session: "unknown"}}); reason(err) != "bad_session" {
		t.Fatalf("unknown session: %v", err)
	}
	// A session that runs delegated work does not delegate, named by its
	// session alone.
	c.OneRegister(OneHello{Version: "4.11.0"})
	c.SetAcceptWork("Server", true)
	if ack, _ := c.Receive(upAID, delegateMsg("d-in", "Compare the figures."), nil); ack.Task != "accepted" {
		t.Fatalf("accept %+v", ack)
	}
	s := oneSession("runs-d-in")
	s.Task = "d-in"
	if _, err := c.PublishSession(s); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: "More", Session: &OneRef{Workspace: "ws-1", Session: "runs-d-in"}}); reason(err) != contract.ReasonOneHop {
		t.Fatalf("second hop by session: %v", err)
	}
	// The receiver refuses a delegation that names neither.
	m := delegateMsg("d-bare", "Brief")
	m.Task.Parent, m.Task.Ref = "", ""
	if ack, _ := c.Receive(upAID, m, nil); ack.Task != "refused" || ack.Reason != contract.ReasonOneHop {
		t.Fatalf("bare delegation %+v", ack)
	}
}

func TestDelegationBriefIsDropped(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(upAID, "Server", false)
	parent, _, _ := c.StartTask(TaskRequest{Title: "Quarterly report", App: contract.AppANetOne})
	d, err := c.Delegate(DelegateRequest{ID: "d-1", Computer: upAID, Brief: "A confidential briefing.", Parent: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if x, _, _ := c.st.Delegation(d.ID); x.Body == "" {
		t.Fatal("the message is not kept while it waits to be accepted")
	}
	q := outbox(t, c, upAID)
	c.st.MarkDone(q[0].Seq, "")
	ack := []byte(`{"id":"d-1","state":"delivered","task":"accepted","task_id":"d-1"}`)
	c.settleDelegation(q[0].Delivery, ack, "")
	if x, _, _ := c.st.Delegation(d.ID); x.State != "accepted" || x.Body != "" {
		t.Fatalf("after acceptance %+v", x)
	}
	ds, _ := c.st.DeliveriesFor("d-1")
	for _, x := range ds {
		if strings.Contains(string(x.Body), "confidential") {
			t.Fatalf("the queue keeps the brief %+v", x)
		}
	}
}

func TestRemovedComputerLosesTheSwitch(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(upAID, "Server", false)
	if _, err := c.SetAcceptWork("Server", true); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveUpstream(upAID); err != nil {
		t.Fatal(err)
	}
	c.AddUpstream(upAID, "Server", false)
	if x, _ := c.computer(upAID); x.Accept {
		t.Fatal("an upstream joined again kept the switch")
	}
	// A desktop of the group too.
	c.SetAcceptWork(macAID, true)
	if err := c.RemoveDevice(macAID); err != nil {
		t.Fatal(err)
	}
	if c.acceptsWork(macAID) {
		t.Fatal("a removed desktop kept the switch")
	}
}

func TestChildOutcome(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	ps, _ := c.PublishSession(oneSession("parent"))
	for id, outcome := range map[string]string{"c-failed": "failed", "c-done": "done", "c-cancelled": "cancelled", "c-unknown": ""} {
		s := oneSession(id)
		s.Parent, s.State, s.Outcome = &OneRef{Workspace: "ws-1", Session: "parent"}, contract.SessionEnded, outcome
		if _, err := c.PublishSession(s); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	one, err := c.Session(d, ps.Session, 0, 0)
	if err != nil || one.Session.Children == nil {
		t.Fatalf("parent %+v %v", one.Session, err)
	}
	if ch := one.Session.Children; ch.Failed != 2 || ch.Done != 2 {
		t.Fatalf("children %+v", ch)
	}
	bad := oneSession("c-bad")
	bad.Outcome = "failed" // while working
	if _, err := c.PublishSession(bad); reason(err) != "bad_state" {
		t.Fatalf("outcome while working: %v", err)
	}
	bad.State, bad.Outcome = contract.SessionEnded, "exploded"
	if _, err := c.PublishSession(bad); reason(err) != "bad_state" {
		t.Fatalf("unknown outcome: %v", err)
	}
}
