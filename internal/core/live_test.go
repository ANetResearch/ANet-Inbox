package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const phone13AID = "bafyrei" + "iiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiii"

// phone13 is a phone of contract 1.3 with every feature.
var phone13 = append(append([]string{}, phone12...), contract.FeatLive, contract.FeatPresence, contract.FeatSubtasks, contract.FeatStart)

// liveGroup is sessionGroup with a phone of 1.3 that may read transcripts.
func liveGroup(t *testing.T, c *Core) store.Device {
	t.Helper()
	sessionGroup(t, c)
	addDevice(t, c, phone13AID, contract.DevicePhone, "Phone 13", phone13...)
	c.st.Declare(phone13AID, "1.3", phone13, contract.DefaultLimits(contract.DevicePhone), 2, "")
	patch(t, c, `{"transcripts":"compact"}`)
	return device(t, c, phone13AID)
}

// appendRecord adds a record of the agent to a transcript file.
func appendRecord(t *testing.T, tp, rec string) {
	t.Helper()
	f, err := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(rec + "\n"); err != nil {
		t.Fatal(err)
	}
}

func assistantText(uuid, msg, text string) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"timestamp":"2026-12-12T10:05:00.000Z","sessionId":%q,"message":{"id":%q,"role":"assistant","content":[{"type":"text","text":%q}]}}`,
		uuid, agentRef, msg, text)
}

func assistantTool(uuid, msg, id string) string {
	return fmt.Sprintf(`{"type":"assistant","uuid":%q,"timestamp":"2026-12-12T10:05:01.000Z","sessionId":%q,"message":{"id":%q,"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"make check"}}]}}`,
		uuid, agentRef, msg, id)
}

func toolResult(uuid, id string) string {
	return fmt.Sprintf(`{"type":"user","uuid":%q,"timestamp":"2026-12-12T10:05:02.000Z","sessionId":%q,"message":{"role":"user","content":[{"tool_use_id":%q,"type":"tool_result","content":"ok"}]}}`,
		uuid, agentRef, id)
}

func liveQuery(c *Core, d store.Device, q contract.Query) (contract.TranscriptReply, error) {
	q.Op = "transcript"
	return c.TranscriptLive(context.Background(), d, q)
}

func TestTranscriptCursor(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	tp := fixture(t)
	key := threeTurns(t, c, tp)[0].Session

	// Without since: the page of 1.2 with the cursor; a device of 1.2
	// gets no cursor.
	first, err := liveQuery(c, d, contract.Query{Session: key})
	if err != nil || len(first.Entries) != 20 || first.Epoch == "" || first.Rev == 0 || first.Reset {
		t.Fatalf("first page %+v %v", first, err)
	}
	old, _ := liveQuery(c, device(t, c, phone12AID), contract.Query{Session: key})
	if old.Epoch != "" || old.Rev != 0 {
		t.Fatalf("a 1.2 device got a cursor: %+v", old)
	}
	// Nothing changed: no entries, the same cursor.
	cur := contract.Cursor{Epoch: first.Epoch, Rev: first.Rev}
	same, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &cur})
	if err != nil || len(same.Entries) != 0 || same.Rev != first.Rev || same.More || same.Reset {
		t.Fatalf("unchanged %+v %v", same, err)
	}

	// A new reply and a tool call: two new entries, by seq.
	appendRecord(t, tp, assistantText("a-901", "msg_901", "All tests pass now."))
	appendRecord(t, tp, assistantTool("a-902", "msg_902", "toolu_901"))
	next, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &cur})
	if err != nil || len(next.Entries) != 2 || next.Entries[0].Seq != 21 || next.Entries[1].Seq != 22 || next.Rev <= cur.Rev {
		t.Fatalf("new entries %+v %v", next, err)
	}
	if next.Entries[0].Text != "All tests pass now." || next.Entries[1].Tool == nil || next.Entries[1].Tool.State != contract.ToolRunning {
		t.Fatalf("entries %+v", next.Entries)
	}
	// The tool call ends: the same entry, changed in place.
	cur = contract.Cursor{Epoch: next.Epoch, Rev: next.Rev}
	appendRecord(t, tp, toolResult("u-901", "toolu_901"))
	done, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &cur})
	if err != nil || len(done.Entries) != 1 || done.Entries[0].Seq != 22 || done.Entries[0].Tool.State != contract.ToolDone {
		t.Fatalf("changed in place %+v %v", done, err)
	}

	// Paging by revision: with limit 1, the first change and more.
	all := contract.Cursor{Epoch: first.Epoch, Rev: first.Rev}
	p1, _ := liveQuery(c, d, contract.Query{Session: key, Cursor: &all, Limit: 1})
	if len(p1.Entries) != 1 || p1.Entries[0].Seq != 21 || !p1.More || p1.Rev >= done.Rev {
		t.Fatalf("page 1 %+v", p1)
	}
	p2, _ := liveQuery(c, d, contract.Query{Session: key, Cursor: &contract.Cursor{Epoch: p1.Epoch, Rev: p1.Rev}, Limit: 1})
	if len(p2.Entries) != 1 || p2.Entries[0].Seq != 22 || p2.Entries[0].Tool.State != contract.ToolDone {
		t.Fatalf("page 2 %+v", p2)
	}

	// The reset rule: another epoch, a revision ahead of the transcript, a
	// revision older than the floor.
	for name, bad := range map[string]contract.Cursor{
		"epoch": {Epoch: "eother", Rev: done.Rev},
		"ahead": {Epoch: done.Epoch, Rev: done.Rev + 100},
	} {
		r, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &bad})
		if err != nil || !r.Reset || len(r.Entries) != 22 || r.Epoch != done.Epoch || r.Rev != done.Rev {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
	// since excludes before and after.
	if _, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &cur, Before: 5}); reason(err) != "bad_query" {
		t.Fatalf("since with before: %v", err)
	}
	// The file is rewritten shorter: the index starts again, in a new
	// epoch.
	b, _ := os.ReadFile(tp)
	lines := strings.SplitAfter(string(b), "\n")
	os.WriteFile(tp, []byte(strings.Join(lines[:10], "")), 0o600)
	r, _ := liveQuery(c, d, contract.Query{Session: key, Cursor: &contract.Cursor{Epoch: done.Epoch, Rev: done.Rev}})
	if !r.Reset || r.Epoch == done.Epoch || len(r.Entries) == 0 || len(r.Entries) >= 20 {
		t.Fatalf("replaced file %+v", r)
	}
}

func TestWaitingRead(t *testing.T) {
	old := waitTick
	waitTick = 20 * time.Millisecond
	defer func() { waitTick = old }()
	c := newCore(t)
	d := liveGroup(t, c)
	tp := fixture(t)
	key := threeTurns(t, c, tp)[0].Session
	first, _ := liveQuery(c, d, contract.Query{Session: key})
	cur := contract.Cursor{Epoch: first.Epoch, Rev: first.Rev}

	// Nothing changes: the read waits and answers with no entries.
	start := time.Now()
	r, err := liveQuery(c, d, contract.Query{Session: key, Cursor: &cur, WaitS: 1})
	if err != nil || len(r.Entries) != 0 || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("idle wait %+v %v after %v", r, err, time.Since(start))
	}
	// The agent writes: the waiting read answers at once with it.
	go func() {
		time.Sleep(100 * time.Millisecond)
		appendRecord(t, tp, assistantText("a-911", "msg_911", "Working on it."))
	}()
	start = time.Now()
	r, err = liveQuery(c, d, contract.Query{Session: key, Cursor: &cur, WaitS: 10})
	if err != nil || len(r.Entries) != 1 || r.Entries[0].Text != "Working on it." || time.Since(start) > 5*time.Second {
		t.Fatalf("woken %+v %v after %v", r, err, time.Since(start))
	}
	// A change that is not an entry (a turn ends) also answers.
	cur = contract.Cursor{Epoch: r.Epoch, Rev: r.Rev}
	go func() {
		time.Sleep(50 * time.Millisecond)
		c.Turn(sessionTurn("stop", tp))
	}()
	r, err = liveQuery(c, d, contract.Query{Session: key, Cursor: &cur, WaitS: 10})
	if err != nil || r.Rev <= cur.Rev || len(r.Entries) != 0 {
		t.Fatalf("state change %+v %v", r, err)
	}
	// A waiting read counts as presence on the session's turn.
	c.mu.Lock()
	p := c.presence[phone13AID]
	c.mu.Unlock()
	if !p.visible || p.focus == "" || now()-p.at > 5 {
		t.Fatalf("presence of a waiting read %+v", p)
	}
	// wait_s is bounded.
	if waitS(600) != contract.MaxWaitS*time.Second || waitS(-1) != 0 {
		t.Fatal("wait_s bound")
	}
}

func TestWaitingReadLimits(t *testing.T) {
	c := newCore(t)
	// One waiting read per device and session: a newer one ends the older.
	stop1, rel1, err := c.acquireWait(phone13AID, "s-a")
	if err != nil {
		t.Fatal(err)
	}
	_, rel2, err := c.acquireWait(phone13AID, "s-a")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stop1:
	default:
		t.Fatal("the older waiting read was not ended")
	}
	rel1() // releasing the older read leaves the newer one
	if len(c.waits[phone13AID]) != 1 {
		t.Fatalf("waits %v", c.waits)
	}
	// Four per device.
	var rels []func()
	for _, k := range []string{"s-b", "s-c", "s-d"} {
		_, r, err := c.acquireWait(phone13AID, k)
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, r)
	}
	if _, _, err := c.acquireWait(phone13AID, "s-e"); reason(err) != contract.ReasonWaitLimit {
		t.Fatalf("fifth waiting read: %v", err)
	}
	// Another device has its own four.
	if _, r, err := c.acquireWait(phoneAID, "s-e"); err != nil {
		t.Fatal(err)
	} else {
		r()
	}
	rel2()
	for _, r := range rels {
		r()
	}
	if len(c.waits) != 0 {
		t.Fatalf("waits left %v", c.waits)
	}
}

func TestSessionsCursor(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	tp := fixture(t)
	threeTurns(t, c, tp)
	ctx := context.Background()
	r, err := c.SessionsLive(ctx, d, contract.Query{Op: "sessions"})
	if err != nil || r.Epoch == "" || r.Rev == 0 || len(r.Sessions) != 1 || r.Sessions[0].Rev == 0 {
		t.Fatalf("sessions %+v %v", r, err)
	}
	// A device of 1.2 gets no cursor.
	if r12, _ := c.SessionsLive(ctx, device(t, c, phone12AID), contract.Query{Op: "sessions"}); r12.Epoch != "" || r12.Sessions[0].Rev != 0 {
		t.Fatalf("1.2 device %+v", r12)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		post := sessionTurn("deliver", tp)
		post.Activity = "Read: main.go"
		c.Turn(post)
	}()
	start := time.Now()
	r2, err := c.SessionsLive(ctx, d, contract.Query{Op: "sessions", Cursor: &contract.Cursor{Epoch: r.Epoch, Rev: r.Rev}, WaitS: 10})
	if err != nil || r2.Rev <= r.Rev || r2.Sessions[0].Last.Tool != "Read: main.go" || time.Since(start) > 5*time.Second {
		t.Fatalf("sessions after a change %+v %v", r2, err)
	}
	s, err := c.SessionLive(ctx, d, contract.Query{Op: "session", ID: r.Sessions[0].ID, Cursor: &contract.Cursor{Epoch: "ex", Rev: 1}, WaitS: 10})
	if err != nil || s.Epoch == "" || s.Rev == 0 {
		t.Fatalf("session with a foreign cursor %+v %v", s, err)
	}
}

// ------------------------------------------------------------- presence

func TestPresenceQuery(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	yes := true
	if _, err := c.Presence(device(t, c, phone12AID), contract.Query{Op: "presence", Visible: &yes}); reason(err) != "bad_op" {
		t.Fatalf("a device without presence: %v", err)
	}
	if _, err := c.Presence(d, contract.Query{Op: "presence", Focus: "not a task id"}); reason(err) != "bad_query" {
		t.Fatalf("bad focus: %v", err)
	}
	r, err := c.Presence(d, contract.Query{Op: "presence", Visible: &yes, Focus: "t-1"})
	if err != nil || !r.OK || r.Time == 0 {
		t.Fatalf("presence %+v %v", r, err)
	}
	out, err := c.Query(phone13AID, contract.Query{Op: "presence", Focus: "t-2"})
	if err != nil || !out.(contract.PresenceReply).OK {
		t.Fatalf("query presence %+v %v", out, err)
	}
	if c.presence[phone13AID].focus != "t-2" || !c.presence[phone13AID].visible {
		t.Fatalf("recorded %+v", c.presence[phone13AID])
	}
}

// priOf returns the priority a device was sent for a message.
func priOf(t *testing.T, c *Core, aid, id string) int {
	t.Helper()
	for _, q := range outbox(t, c, aid) {
		if q.Msg.ID == id {
			return q.Msg.Priority()
		}
	}
	return -1
}

func TestPresenceRouting(t *testing.T) {
	c := newCore(t)
	liveGroup(t, c)
	task, _, err := c.StartTask(TaskRequest{Title: "Build the release", App: contract.AppANetOne})
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := c.StartTask(TaskRequest{Title: "Another task", App: contract.AppANetOne, SourceRef: "other"})
	say := func() string {
		id, err := c.Say(task.ID, "The build is ready.", nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Nobody present: the policy decides as before.
	m := say()
	if priOf(t, c, phone13AID, m) != contract.PriNormal || priOf(t, c, phoneAID, m) != contract.PriNormal {
		t.Fatalf("absent: %d %d", priOf(t, c, phone13AID, m), priOf(t, c, phoneAID, m))
	}
	// The phone shows the task: every copy arrives without an alert.
	c.notePresence(phone13AID, true, task.ID, false, 0)
	m = say()
	for _, aid := range []string{phone13AID, phoneAID, macAID} {
		if p := priOf(t, c, aid, m); p != contract.PriSilent && p != -1 {
			t.Errorf("showing: %s got pri %d", aid[:12], p)
		}
	}
	// The phone shows another task: it alerts, the others do not.
	c.notePresence(phone13AID, true, other.ID, false, 0)
	m = say()
	if priOf(t, c, phone13AID, m) != contract.PriNormal || priOf(t, c, phoneAID, m) != contract.PriSilent {
		t.Fatalf("active elsewhere: %d %d", priOf(t, c, phone13AID, m), priOf(t, c, phoneAID, m))
	}
	// The desktop here is the most recent: no device alerts.
	time.Sleep(1100 * time.Millisecond)
	if err := c.ReportDesktopPresence(true, ""); err != nil {
		t.Fatal(err)
	}
	m = say()
	if priOf(t, c, phone13AID, m) != contract.PriSilent || priOf(t, c, phoneAID, m) != contract.PriSilent {
		t.Fatal("the desktop is active: phones alerted")
	}
	// A report older than 180 seconds no longer counts; an invisible
	// application does not count.
	c.mu.Lock()
	c.presence[c.self] = presence{visible: true, at: now() - contract.PresenceActiveS}
	c.presence[phone13AID] = presence{visible: false, at: now()}
	c.mu.Unlock()
	m = say()
	if priOf(t, c, phone13AID, m) != contract.PriNormal {
		t.Fatal("stale presence still counted")
	}
	// Requests keep the rules of before: urgent everywhere.
	c.notePresence(phone13AID, true, task.ID, false, 0)
	a, err := c.CreateAsk(AskRequest{Text: "Deploy?", Risk: 1, TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	if priOf(t, c, phone13AID, a.Msg.ID) != contract.PriUrgent {
		t.Fatal("a request lost its alert")
	}
	if err := c.ReportDesktopPresence(true, "bad focus"); err == nil {
		t.Fatal("a bad focus was accepted")
	}
}

// ------------------------------------------------------------- ANet One copies

func oneSession(id string) OneSession {
	return OneSession{OneRef: OneRef{Workspace: "ws-1", Session: id}, Title: "Write the report", Label: "Reports", State: contract.SessionWorking}
}

func oneEntry(seq int64, text string) OneEntry {
	return OneEntry{Entry: contract.Entry{Seq: seq, At: 1766480000 + seq, Turn: 1, Role: contract.RoleAgent, Text: text}}
}

func TestPublishedTranscript(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.OneRegister(OneHello{Version: "4.11.0"})
	// No device may read transcripts: nothing is kept.
	s, err := c.PublishSession(oneSession("sess-1"))
	if err != nil || s.Transcripts || s.Full || !contract.ValidSession(s.Session) || s.Ref != selfAID+"/"+s.Session {
		t.Fatalf("publish %+v %v", s, err)
	}
	r, err := c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Full: true, Entries: []OneEntry{oneEntry(1, "Hello")}})
	if err != nil || r.Stored != 0 || r.Transcripts || c.st.HasEntries(s.Session) {
		t.Fatalf("unwanted copy %+v %v", r, err)
	}
	d := liveGroup(t, c)
	s, _ = c.PublishSession(oneSession("sess-1"))
	if !s.Transcripts || !s.Full || s.ToolOutput {
		t.Fatalf("wanted %+v", s)
	}
	// Entries of another epoch without full: the Inbox asks for all.
	r, _ = c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Entries: []OneEntry{oneEntry(1, "Hello")}})
	if !r.Full || r.Stored != 0 {
		t.Fatalf("partial without a copy %+v", r)
	}
	long := strings.Repeat("x", contract.MaxEntryRunes+10) + " token ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	tool := OneEntry{Entry: contract.Entry{Seq: 3, Role: contract.RoleTool, Turn: 1, Tool: &contract.ToolRef{ID: "c1", Name: "Bash", Label: "make", State: contract.ToolRunning}},
		Input: `{"command":"make"}`, Output: "secret output", Rev: 7}
	r, err = c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Full: true, Entries: []OneEntry{oneEntry(1, "Hello ghp_abcdefghijklmnopqrstuvwxyz0123456789"), oneEntry(2, long), tool}})
	if err != nil || r.Stored != 3 || r.Full {
		t.Fatalf("full copy %+v %v", r, err)
	}
	page, err := c.Transcript(d, s.Session, 0, 0, 0)
	if err != nil || len(page.Entries) != 3 || page.Entries[0].Text != "Hello ghp_[redacted]" || !page.Entries[1].Cut ||
		len([]rune(page.Entries[1].Text)) != contract.MaxEntryRunes || page.Entries[2].Tool.State != contract.ToolRunning {
		t.Fatalf("published page %+v %v", page, err)
	}
	det, err := c.Entry(d, s.Session, 3)
	if err != nil || det.Input != `{"command":"make"}` || det.Output != "" {
		t.Fatalf("detail without output %+v %v", det, err)
	}
	// The same publication again changes nothing; an older revision of an
	// entry neither.
	r, _ = c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Entries: []OneEntry{tool}})
	if r.Stored != 0 {
		t.Fatalf("repeated publication stored %d", r.Stored)
	}
	older := tool
	older.Rev, older.Tool = 6, &contract.ToolRef{ID: "c1", Name: "Bash", Label: "make", State: contract.ToolError}
	if r, _ = c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Entries: []OneEntry{older}}); r.Stored != 0 {
		t.Fatal("an older revision replaced a newer one")
	}
	// A change in place and a removal reach a device's cursor.
	cur := contract.Cursor{Epoch: r.Epoch, Rev: r.Rev}
	newer := tool
	newer.Rev, newer.Tool = 8, &contract.ToolRef{ID: "c1", Name: "Bash", Label: "make", State: contract.ToolDone}
	r, err = c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Entries: []OneEntry{newer}, Removed: []int64{2}})
	if err != nil || r.Stored != 2 {
		t.Fatalf("change and removal %+v %v", r, err)
	}
	ch, err := liveQuery(c, d, contract.Query{Session: s.Session, Cursor: &cur})
	if err != nil || len(ch.Entries) != 1 || ch.Entries[0].Tool.State != contract.ToolDone || len(ch.Removed) != 1 || ch.Removed[0] != 2 {
		t.Fatalf("changes %+v %v", ch, err)
	}
	// Once the tombstone is forgotten (after seven days), a cursor from
	// before the removal no longer sees it: the device starts again.
	if n, err := c.st.PruneRemoved(now() + 1); err != nil || n != 1 {
		t.Fatalf("prune removed %d %v", n, err)
	}
	if r, _ := liveQuery(c, d, contract.Query{Session: s.Session, Cursor: &cur}); !r.Reset || len(r.Entries) != 2 {
		t.Fatalf("a cursor below the floor %+v", r)
	}
	if r, _ := liveQuery(c, d, contract.Query{Session: s.Session, Cursor: &contract.Cursor{Epoch: ch.Epoch, Rev: ch.Rev}}); r.Reset {
		t.Fatalf("a current cursor was reset %+v", r)
	}
	// Tool output is kept only when a device may read it.
	patch(t, c, `{"transcripts_tool_output":true}`)
	out := tool
	out.Seq, out.Rev = 4, 1
	c.PublishEntries(s.Session, OneEntries{Epoch: "e1", Entries: []OneEntry{out}})
	if det, _ := c.Entry(d, s.Session, 4); det.Output != "secret output" {
		t.Fatalf("allowed output %+v", det)
	}
	// Limits and refusals.
	for name, p := range map[string]OneEntries{
		"bad epoch": {Epoch: "", Entries: []OneEntry{oneEntry(9, "x")}},
		"bad seq":   {Epoch: "e1", Entries: []OneEntry{oneEntry(0, "x")}},
		"bad role":  {Epoch: "e1", Entries: []OneEntry{{Entry: contract.Entry{Seq: 9, Role: "robot"}}}},
		"no tool":   {Epoch: "e1", Entries: []OneEntry{{Entry: contract.Entry{Seq: 9, Role: contract.RoleTool}}}},
		"removed":   {Epoch: "e1", Removed: []int64{-1}},
		"too many":  {Epoch: "e1", Removed: make([]int64, MaxPublishEntries+1)},
	} {
		if _, err := c.PublishEntries(s.Session, p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := c.PublishEntries("s-aaaaaaaaaaaaaaaa", OneEntries{Epoch: "e1"}); reason(err) != contract.ReasonUnknownSession {
		t.Fatalf("unknown session: %v", err)
	}
	// The session in the list, with its project label and the transcript.
	list, _ := c.Sessions(d, "", 0, 0, false)
	var info contract.SessionInfo
	for _, x := range list.Sessions {
		if x.ID == s.Session {
			info = x
		}
	}
	if info.App != contract.AppANetOne || info.Label != "Reports" || !info.Transcript || info.State != contract.SessionWorking || info.Ref == "" {
		t.Fatalf("info %+v", info)
	}
	// When no device may read transcripts any longer, the copy goes.
	patch(t, c, `{"transcripts":"off"}`)
	if c.st.HasEntries(s.Session) {
		t.Fatal("the copy outlived the last transcript access")
	}
	patch(t, c, `{"transcripts":"compact"}`)
	if s2, _ := c.PublishSession(oneSession("sess-1")); !s2.Full {
		t.Fatal("after the copy was dropped, the Inbox does not ask for all")
	}
	// Deleting the session deletes the copy.
	if err := c.DeleteOneSession(s.Session); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c.st.Session(s.Session); ok {
		t.Fatal("the session outlived its deletion")
	}
	if err := c.DeleteOneSession(s.Session); reason(err) != contract.ReasonUnknownSession {
		t.Fatalf("deleted twice: %v", err)
	}
}

func TestPublishedSubtasks(t *testing.T) {
	c := newCore(t)
	d := liveGroup(t, c)
	parentTask, _, _ := c.StartTask(TaskRequest{Title: "Prepare the quarterly report", App: contract.AppANetOne, SourceRef: "p"})
	parent := oneSession("parent")
	parent.Task = parentTask.ID
	ps, err := c.PublishSession(parent)
	if err != nil {
		t.Fatal(err)
	}
	childTask, _, _ := c.StartTask(TaskRequest{Title: "Collect the figures", App: contract.AppANetOne, SourceRef: "c"})
	child := oneSession("child")
	child.Parent, child.Task = &OneRef{Workspace: "ws-1", Session: "parent"}, childTask.ID
	cs, err := c.PublishSession(child)
	if err != nil {
		t.Fatal(err)
	}
	ended := oneSession("child-2")
	ended.Parent, ended.State = &OneRef{Workspace: "ws-1", Session: "parent"}, contract.SessionEnded
	c.PublishSession(ended)
	// A request of the subtask carries the parent's title.
	a, err := c.CreateAsk(AskRequest{Text: "Use last year's template?", Risk: 0, TaskID: childTask.ID, Type: contract.AskApproval})
	if err != nil {
		t.Fatal(err)
	}
	var got13, got12 *contract.Task
	for _, q := range outbox(t, c, phone13AID) {
		if q.Msg.ID == a.Msg.ID {
			got13 = q.Msg.Task
		}
	}
	for _, q := range outbox(t, c, phone12AID) {
		if q.Msg.ID == a.Msg.ID {
			got12 = q.Msg.Task
		}
	}
	if got13 == nil || got13.Parent != parentTask.ID || got13.ParentTitle != "Prepare the quarterly report" || got13.Ref != cs.Ref {
		t.Fatalf("1.3 task object %+v", got13)
	}
	if got12 == nil || got12.Parent != "" || got12.ParentTitle != "" || got12.Ref != "" {
		t.Fatalf("1.2 task object %+v", got12)
	}
	// The parent session counts its children.
	one, err := c.Session(d, ps.Session, 0, 0)
	if err != nil || one.Session.Children == nil {
		t.Fatalf("parent %+v %v", one.Session, err)
	}
	ch := one.Session.Children
	if ch.Waiting != 1 || ch.Done != 1 || ch.Working != 0 || len(ch.Asks) != 1 || ch.Asks[0] != a.Msg.ID {
		t.Fatalf("children %+v", ch)
	}
	// roots leaves the subtasks out; a device without subtasks sees them all.
	roots, _ := c.SessionsLive(context.Background(), d, contract.Query{Op: "sessions", Roots: true})
	if len(roots.Sessions) != 1 || roots.Sessions[0].ID != ps.Session {
		t.Fatalf("roots %+v", roots.Sessions)
	}
	all, _ := c.SessionsLive(context.Background(), device(t, c, phone12AID), contract.Query{Op: "sessions", Roots: true})
	if len(all.Sessions) != 3 || all.Sessions[0].Children != nil || all.Sessions[0].Parent != "" {
		t.Fatalf("1.2 sessions %+v", all.Sessions)
	}
	// The tasks query names the parent for a device with subtasks.
	raw, _ := c.Query(phone13AID, contract.Query{Op: "tasks"})
	b, _ := json.Marshal(raw)
	if !strings.Contains(string(b), `"parent":"`+parentTask.ID+`"`) {
		t.Fatalf("tasks %s", b)
	}
	raw, _ = c.Query(phone12AID, contract.Query{Op: "tasks"})
	if b, _ := json.Marshal(raw); strings.Contains(string(b), `"parent"`) {
		t.Fatalf("1.2 tasks %s", b)
	}
	if _, err := c.PublishSession(OneSession{OneRef: OneRef{Workspace: "ws-1", Session: "x"}, State: "dreaming"}); reason(err) != "bad_state" {
		t.Fatalf("bad state: %v", err)
	}
	self := oneSession("loop")
	self.Parent = &OneRef{Workspace: "ws-1", Session: "loop"}
	if _, err := c.PublishSession(self); reason(err) != "bad_session" {
		t.Fatalf("own parent: %v", err)
	}
}
