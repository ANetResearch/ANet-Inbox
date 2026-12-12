package core

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	phoneAID  = "bafyrei" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	macAID    = "bafyrei" + "ffffffffffffffffffffffffffffffffffffffffffffffffffff"
	card2AID  = "bafyrei" + "gggggggggggggggggggggggggggggggggggggggggggggggggggg"
	phone11   = "ask,result,status,read,context,voice,task,question,multi"
	member10  = "ask,result,status"
	cardFeats = "ask"
)

// group adds a card (1.0), a phone (1.1) and a desktop member (1.0, as
// ANet Local registers a Mac).
func group(t *testing.T, c *Core) {
	t.Helper()
	addCard(t, c)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", strings.Split(phone11, ",")...)
	c.st.Declare(phoneAID, "1.1", strings.Split(phone11, ","), contract.DefaultLimits(contract.DevicePhone), 2, "")
	addDevice(t, c, macAID, contract.DeviceDesktop, "Mac", strings.Split(member10, ",")...)
}

type queued struct {
	store.Delivery
	Msg contract.Message
}

// outbox returns what is queued for a device and not withdrawn.
func outbox(t *testing.T, c *Core, aid string) []queued {
	t.Helper()
	ds, err := c.st.DeliveriesTo(aid)
	if err != nil {
		t.Fatal(err)
	}
	var out []queued
	for _, d := range ds {
		if d.State == "cancelled" {
			continue
		}
		var m contract.Message
		if err := json.Unmarshal(d.Body, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, queued{d, m})
	}
	return out
}

func kinds(q []queued) string {
	var out []string
	for _, x := range q {
		s := x.Msg.Kind
		if x.Msg.Status != nil && x.Msg.Status.Ev != "" {
			s += ":" + x.Msg.Status.Ev
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func TestAgentTaskReachesEachDeviceAsRouted(t *testing.T) {
	c := newCore(t)
	group(t, c)
	task, fresh, err := c.StartTask(TaskRequest{Thread: "claude:anet-card", Agent: "Claude Code", App: "claude-code", Title: "Update the firmware version\nand more", SourceRef: "session-1"})
	if err != nil || !fresh || task.Title != "Update the firmware version" {
		t.Fatalf("start %+v %v %v", task, fresh, err)
	}
	if again, fresh, _ := c.StartTask(TaskRequest{Thread: "claude:anet-card", App: "claude-code", SourceRef: "session-1"}); fresh || again.ID != task.ID {
		t.Fatal("the same source reference made a second task")
	}
	if task.SourceRef == "session-1" || task.SourceRef == "" {
		t.Fatalf("the source reference is stored as given: %q", task.SourceRef)
	}
	c.TaskStatus(task.ID, contract.Status{Ev: contract.EvMilestone, Step: "Run the host tests", N: 1, Of: 3})
	c.TaskStatus(task.ID, contract.Status{Ev: contract.EvStep, Step: "Bash: make test"}) // not routed by default
	if _, err := c.Say(task.ID, "The **tests** pass.", nil); err != nil {
		t.Fatal(err)
	}
	// The start and the milestone share one place in the queue: the
	// milestone replaced the start that was still waiting.
	if phone := outbox(t, c, phoneAID); kinds(phone) != "status:milestone,text" {
		t.Fatalf("phone before the result: %s", kinds(phone))
	}
	if err := c.Finish(task.ID, "done", "Version 0.6.0 is set.", ""); err != nil {
		t.Fatal(err)
	}
	// The card: the agent's text and the result as a silent notice (a short
	// task it did not submit); no status, no start.
	card := outbox(t, c, cardAID)
	if kinds(card) != "text,notice" {
		t.Fatalf("card: %s", kinds(card))
	}
	if card[0].Msg.Text != "The tests pass." || card[0].Msg.Task != nil {
		t.Fatalf("card text %+v", card[0].Msg)
	}
	if card[1].Msg.Text != "Done: Version 0.6.0 is set." || card[1].Msg.Priority() != 0 {
		t.Fatalf("card result %+v", card[1].Msg)
	}
	// The phone (1.1): the text and the result, with the task object; the
	// result withdrew the start and the milestone that were still waiting.
	phone := outbox(t, c, phoneAID)
	if kinds(phone) != "text,result" {
		t.Fatalf("phone: %s", kinds(phone))
	}
	for _, q := range phone {
		if q.Msg.Task == nil || q.Msg.Task.Title != "Update the firmware version" || q.Msg.Task.Host != "Test" || q.Msg.Task.App != "claude-code" {
			t.Fatalf("phone task object %+v", q.Msg)
		}
	}
	if phone[1].Msg.Priority() != 1 {
		t.Fatalf("phone result priority %d", phone[1].Msg.Priority())
	}
	// The 1.0 member: the same messages, without the task object.
	mac := outbox(t, c, macAID)
	if kinds(mac) != "text,result" {
		t.Fatalf("member: %s", kinds(mac))
	}
	for _, q := range mac {
		if q.Msg.Task != nil {
			t.Fatalf("a 1.0 member received the task object: %+v", q.Msg)
		}
	}
	if got, _, _ := c.st.Task(task.ID); got.State != "done" || got.Progress == nil {
		t.Fatalf("task %+v", got)
	}
	if _, err := c.Say(task.ID, "late", nil); err == nil {
		t.Fatal("an ended task said something")
	}
}

func TestDeviceTaskOnTheCardThatSentIt(t *testing.T) {
	c := newCore(t)
	group(t, c)
	addDevice(t, c, card2AID, contract.DeviceCard, "Card 2", contract.FeatAsk)
	ack, _ := c.Receive(cardAID, contract.Message{ID: "m-1", Kind: contract.KindText, At: 1, Thread: "agent", Text: "Run the tests"}, nil)
	if ack.Task != "accepted" {
		t.Fatalf("ack %+v", ack)
	}
	task, ok, _ := c.NextTask(t.Context(), "agent", 0)
	if !ok {
		t.Fatal("no task")
	}
	c.Started(task, "Scheduler")
	card := outbox(t, c, cardAID)
	if kinds(card) != "notice" || card[0].Msg.Text != "Started: Run the tests" || card[0].Msg.Priority() != 0 {
		t.Fatalf("card %s %+v", kinds(card), card)
	}
	if other := outbox(t, c, card2AID); len(other) != 0 {
		t.Fatalf("the other card was told of the start: %s", kinds(other))
	}
	// The 1.0 member receives the status without the event of 1.1.
	if mac := outbox(t, c, macAID); kinds(mac) != "status" || mac[0].Msg.Status.State != "running" {
		t.Fatalf("member: %s", kinds(mac))
	}
	if err := c.Finish(task.ID, "done", "21 tests passed.", "Scheduler"); err != nil {
		t.Fatal(err)
	}
	// The result replaces the start that was still waiting.
	card = outbox(t, c, cardAID)
	if kinds(card) != "notice" || card[0].Msg.Text != "Done: 21 tests passed." || card[0].Msg.Priority() != 1 {
		t.Fatalf("card result %+v", card)
	}
	if other := outbox(t, c, card2AID); kinds(other) != "notice" || other[0].Msg.Priority() != 0 {
		t.Fatalf("the other card: %s", kinds(other))
	}
	if mac := outbox(t, c, macAID); kinds(mac) != "result" {
		t.Fatalf("member: %s", kinds(mac))
	}
	if task, _, _ := c.st.Task("m-1"); task.Origin != "Card" || task.Source != "device" || task.Agent != "Scheduler" {
		t.Fatalf("origin %+v", task)
	}
}

func TestQuietHoursHoldRequestsForCards(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	c.SetLocation(zoneAt(23))
	// Only a card, a request that expires before 07:30: nobody can answer.
	if _, err := c.CreateAsk(AskRequest{Text: "Edit a.go", Risk: 1}); err == nil || !strings.Contains(err.Error(), "no_surface") {
		t.Fatalf("err %v, want no_surface", err)
	}
	// A request that lives past the quiet hours is held for the card.
	a, err := c.CreateAsk(AskRequest{Text: "Edit b.go", Risk: 1, TTL: contract.MaxTTL})
	if err != nil {
		t.Fatal(err)
	}
	q := outbox(t, c, cardAID)
	if len(q) != 1 || q[0].NextAt <= now()+3600 {
		t.Fatalf("held %+v", q)
	}
	if due, _ := c.st.DueDeliveries(now()+60, 10); len(due) != 0 {
		t.Fatal("a held request is due")
	}
	end := time.Unix(q[0].NextAt, 0).In(c.loc)
	if end.Hour() != 7 || end.Minute() != 30 {
		t.Fatalf("held until %v", end)
	}
	// The phone still gets requests at once; notices lose their alert on
	// the card only.
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", contract.FeatAsk)
	c.CreateAsk(AskRequest{Text: "Edit c.go", Risk: 1})
	if q := outbox(t, c, phoneAID); len(q) != 1 || q[0].NextAt > now() {
		t.Fatalf("phone %+v", q)
	}
	pri := 2
	c.Notify(NoticeRequest{Text: "Build failed", Pri: &pri})
	if q := outbox(t, c, cardAID); q[len(q)-1].Msg.Priority() != 0 {
		t.Fatalf("card notice at night %+v", q[len(q)-1].Msg)
	}
	if q := outbox(t, c, phoneAID); q[len(q)-1].Msg.Priority() != 2 {
		t.Fatalf("phone notice at night %+v", q[len(q)-1].Msg)
	}
	// Answered elsewhere: the held copy is withdrawn with the request.
	c.AnswerFromPanel(PanelAnswer{ID: a.Msg.ID, Choice: ptr(1)})
	for _, x := range outbox(t, c, cardAID) {
		if x.Msg.ID == a.Msg.ID {
			t.Fatalf("the held request was not withdrawn: %+v", x)
		}
	}
	// Owner choice: deliver quietly instead. A card whose firmware does not
	// declare quiet would alert: it keeps the request until the morning.
	if _, err := c.PatchPolicy([]byte(`{"quiet": {"card": {"asks": "quiet"}}}`)); err != nil {
		t.Fatal(err)
	}
	b, err := c.CreateAsk(AskRequest{Text: "Edit d.go", Risk: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range outbox(t, c, cardAID) {
		if x.Msg.ID == b.Msg.ID && x.NextAt <= now() {
			t.Fatalf("quiet request to a card without quiet %+v", x)
		}
	}
	addDevice(t, c, cardAID, contract.DeviceCard, "Card", contract.FeatAsk, contract.FeatQuiet)
	b, err = c.CreateAsk(AskRequest{Text: "Edit e.go", Risk: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range outbox(t, c, cardAID) {
		if x.Msg.ID == b.Msg.ID && (x.Msg.Ask == nil || !x.Msg.Ask.Quiet || x.NextAt > now()) {
			t.Fatalf("quiet request %+v", x)
		}
	}
}

func TestProgressCoalescesAndResultWithdrawsIt(t *testing.T) {
	c := newCore(t)
	group(t, c)
	if _, err := c.PatchPolicy([]byte(`{"classes": {"card": {"progress": true}}}`)); err != nil {
		t.Fatal(err)
	}
	ack, _ := c.Receive(cardAID, contract.Message{ID: "m-1", Kind: contract.KindText, At: 1, Thread: "agent", Text: "Build it"}, nil)
	if ack.Task != "accepted" {
		t.Fatal(ack)
	}
	task, _, _ := c.NextTask(t.Context(), "agent", 0)
	c.Started(task, "Agent")
	for i, step := range []string{"Configure", "Compile", "Link"} {
		if err := c.TaskStatus(task.ID, contract.Status{Ev: contract.EvMilestone, Step: step, N: i + 1, Of: 3}); err != nil {
			t.Fatal(err)
		}
	}
	// The card's start notice was waiting and is replaced by the last
	// milestone; the phone keeps one waiting status per task.
	card := outbox(t, c, cardAID)
	if len(card) != 1 || card[0].Msg.Text != "Agent 3/3: Link" || card[0].Msg.Priority() != 0 {
		t.Fatalf("card %+v", card)
	}
	if phone := outbox(t, c, phoneAID); kinds(phone) != "status:milestone" || outbox(t, c, phoneAID)[0].Msg.Status.N != 3 {
		t.Fatalf("phone %s", kinds(phone))
	}
	c.Finish(task.ID, "failed", "The linker failed.", "Agent")
	card = outbox(t, c, cardAID)
	if kinds(card) != "notice" || card[0].Msg.Text != "Failed: The linker failed." || card[0].Msg.Priority() != 2 {
		t.Fatalf("card after the result %+v", card)
	}
	if phone := outbox(t, c, phoneAID); kinds(phone) != "result" {
		t.Fatalf("phone after the result %s", kinds(phone))
	}
}

func TestCardBudgetAndDigest(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	for i := 0; i < 8; i++ {
		c.Notify(NoticeRequest{Text: "update", Agent: "Builder", Thread: "build"})
	}
	alerting := 0
	for _, q := range outbox(t, c, cardAID) {
		if q.Msg.Priority() > 0 {
			alerting++
		}
	}
	if alerting != 6 || len(outbox(t, c, cardAID)) != 8 {
		t.Fatalf("%d alerting of %d", alerting, len(outbox(t, c, cardAID)))
	}
	clock := store.Now
	defer func() { store.Now = clock }()
	later := now() + 3601
	store.Now = func() int64 { return later }
	c.sendDigests()
	q := outbox(t, c, cardAID)
	if last := q[len(q)-1].Msg; last.Text != "2 updates from Builder" || last.Priority() != 1 {
		t.Fatalf("digest %+v", last)
	}
	// Requests are never counted or held back.
	for i := 0; i < 3; i++ {
		if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 0}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProvisionalTasks(t *testing.T) {
	c := newCore(t)
	group(t, c)
	short, _, _ := c.StartTask(TaskRequest{Thread: "claude:x", App: "claude-code", Title: "Fix a typo", SourceRef: "s1", Provisional: true})
	c.TaskStatus(short.ID, contract.Status{Ev: contract.EvStep, Step: "Edit"})
	c.Finish(short.ID, "done", "Fixed.", "")
	for _, aid := range []string{cardAID, phoneAID, macAID} {
		if q := outbox(t, c, aid); len(q) != 0 {
			t.Fatalf("a short turn reached %s: %s", aid, kinds(q))
		}
	}
	long, _, _ := c.StartTask(TaskRequest{Thread: "claude:x", App: "claude-code", Title: "Refactor", SourceRef: "s2", Provisional: true})
	c.promoteDue()
	if q := outbox(t, c, phoneAID); len(q) != 0 {
		t.Fatal("shown before its time")
	}
	clock := store.Now
	defer func() { store.Now = clock }()
	later := now() + int64(c.Policy().VisibleAfter)
	store.Now = func() int64 { return later }
	c.promoteDue()
	if q := outbox(t, c, phoneAID); kinds(q) != "status:started" {
		t.Fatalf("phone %s", kinds(q))
	}
	store.Now = clock
	// A milestone shows a provisional task at once.
	m, _, _ := c.StartTask(TaskRequest{Thread: "claude:y", App: "claude-code", Title: "Plan", SourceRef: "s3", Provisional: true})
	c.TaskStatus(m.ID, contract.Status{Ev: contract.EvMilestone, Step: "Read the code", N: 1, Of: 2})
	if got, _, _ := c.st.Task(m.ID); got.Provisional {
		t.Fatal("a milestone did not show the task")
	}
	// So does a request.
	r, _, _ := c.StartTask(TaskRequest{Thread: "claude:z", App: "claude-code", Title: "Deploy", SourceRef: "s4", Provisional: true})
	if _, err := c.CreateAsk(AskRequest{Text: "Bash: deploy", Risk: 1, TaskID: r.ID, Thread: "claude:z"}); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := c.st.Task(r.ID); got.Provisional || got.Progress == nil || got.Progress.Ev != contract.EvWaiting {
		t.Fatalf("task with a request %+v", got)
	}
	waiting := false
	for _, q := range outbox(t, c, macAID) {
		waiting = waiting || (q.Msg.Status != nil && q.Msg.Status.State == "waiting")
	}
	if !waiting {
		t.Fatalf("member did not see the task waiting: %s", kinds(outbox(t, c, macAID)))
	}
	_ = long
}

func TestDecisionModes(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	if _, err := c.PatchPolicy([]byte(`{"agents": [{"thread": "mcp:*", "approvals": "never"}, {"thread": "claude:*", "approvals": "away"}, {"thread": "*"}]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "mcp:release"}); err == nil || !strings.Contains(err.Error(), "no_surface") {
		t.Fatalf("never: %v", err)
	}
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "claude:a", Present: true}); err == nil || !strings.Contains(err.Error(), "owner_present") {
		t.Fatalf("away, present: %v", err)
	}
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "claude:a", Present: true, Headless: true}); err != nil {
		t.Fatalf("away, headless: %v", err)
	}
	c.ReportPresence(true, 60)
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "claude:a"}); err == nil {
		t.Fatal("away, reported present: sent")
	}
	c.ReportPresence(false, 0)
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "claude:a"}); err != nil {
		t.Fatalf("away, reported away: %v", err)
	}
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "other", Present: true}); err != nil {
		t.Fatalf("always: %v", err)
	}
	// The application switch.
	c.PatchPolicy([]byte(`{"apps": {"cli": false}}`))
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "other", Source: "cli"}); err == nil {
		t.Fatal("application switched off: sent")
	}
	// A device switched off for decisions does not count.
	c.PatchPolicy([]byte(`{"devices": {"` + cardAID + `": {"decisions": false}}}`))
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1, Thread: "other"}); err == nil {
		t.Fatal("the only device is switched off: sent")
	}
	if _, err := c.PatchPolicy([]byte(`{"quiet": {"card": {"from": "late"}}}`)); err == nil {
		t.Fatal("a bad policy was stored")
	}
	if c.Policy().Quiet["card"].From != "22:00" {
		t.Fatal("a refused change took effect")
	}
	if p, _ := c.ResetPolicy(); len(p.Devices) != 0 {
		t.Fatal("reset")
	}
}

func TestPullDeviceAndWake(t *testing.T) {
	c := newCore(t)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", contract.FeatAsk, contract.FeatPull, contract.FeatStatus)
	c.st.Declare(phoneAID, "1.1", []string{contract.FeatAsk, contract.FeatPull, contract.FeatStatus}, contract.DefaultLimits(contract.DevicePhone), 2, "")
	var woken []string
	c.Waker = func(d store.Device, w Wake) { woken = append(woken, w.Msg) }
	a, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1})
	if err != nil {
		t.Fatal(err)
	}
	q := outbox(t, c, phoneAID)
	if len(q) != 1 || q[0].State != "pull" {
		t.Fatalf("pull %+v", q)
	}
	if due, _ := c.st.DueDeliveries(now()+10, 10); len(due) != 0 {
		t.Fatal("the Inbox would call a device that fetches")
	}
	if len(woken) != 1 || woken[0] != a.Msg.ID {
		t.Fatalf("woken %v", woken)
	}
	c.PatchPolicy([]byte(`{"phone_wake": false}`))
	c.CreateAsk(AskRequest{Text: "y", Risk: 1})
	if len(woken) != 1 {
		t.Fatal("woken with the switch off")
	}
}

func TestOwnerTextsToTasks(t *testing.T) {
	c := newCore(t)
	group(t, c)
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:anet-card", Agent: "Claude Code", App: "claude-code", Title: "Release", SourceRef: "s"})
	say, _ := c.Say(task.ID, "Shall I tag it?", nil)
	// The card answers the agent's text: input to the task, copied to the
	// phone (which reads tasks), not to the card or the 1.0 member.
	ack, err := c.Receive(cardAID, contract.Message{ID: "m-o1", Kind: contract.KindText, At: 1, ReplyTo: say, Text: "Yes, tag 0.6.0"}, nil)
	if err != nil || ack.Task != "input" {
		t.Fatalf("ack %+v %v", ack, err)
	}
	in, _ := c.st.Inputs(task.ID)
	if len(in) != 1 || in[0].Text != "Yes, tag 0.6.0" || in[0].FromName != "Card" {
		t.Fatalf("inputs %+v", in)
	}
	phone := outbox(t, c, phoneAID)
	last := phone[len(phone)-1].Msg
	if last.ID != "m-o1" || last.Agent != "" || last.ReplyTo != task.ID || last.Task == nil || last.Priority() != 0 {
		t.Fatalf("copy on the phone %+v", last)
	}
	for _, aid := range []string{cardAID, macAID} {
		for _, q := range outbox(t, c, aid) {
			if q.Msg.ID == "m-o1" {
				t.Fatalf("the owner's text was copied to %s", aid)
			}
		}
	}
	// After the task ended, a reply starts a follow-up task.
	c.Finish(task.ID, "done", "Tagged.", "")
	ack, _ = c.Receive(phoneAID, contract.Message{ID: "m-o2", Kind: contract.KindText, At: 2, ReplyTo: task.ID, Text: "Now publish it"}, nil)
	if ack.Task != "accepted" {
		t.Fatalf("follow-up ack %+v", ack)
	}
	f, ok, _ := c.st.Task("m-o2")
	if !ok || f.After != task.ID || f.Thread != "claude:anet-card" || f.Origin != "iPhone" {
		t.Fatalf("follow-up %+v", f)
	}
	// With the switch off, the reply is refused.
	c.PatchPolicy([]byte(`{"followups": false}`))
	ack, _ = c.Receive(phoneAID, contract.Message{ID: "m-o3", Kind: contract.KindText, At: 3, ReplyTo: task.ID, Text: "And announce it"}, nil)
	if ack.Task != "refused" || ack.Reason != contract.ReasonTaskEnded {
		t.Fatalf("refusal %+v", ack)
	}
}
