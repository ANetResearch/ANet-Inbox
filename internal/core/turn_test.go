package core

import (
	"strings"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

func hookTurn(event, session string) Turn {
	return Turn{Event: event, App: contract.AppClaudeCode, Source: "hook:claude", SourceRef: session, Thread: "claude:anet-card", Agent: "Claude Code"}
}

func TestOwnerMessagesReachTheSession(t *testing.T) {
	c := newCore(t)
	group(t, c)
	start := hookTurn("start", "sess-1")
	start.Title = "<task-notification>\nRelease 0.6\nwith notes"
	tr, err := c.Turn(start)
	if err != nil || tr.Task.Title != "Background task finished" || tr.Task.PromptOrigin != contract.OriginSystem || tr.Task.Prompt != "" || !tr.Task.Provisional {
		t.Fatalf("start %+v %v", tr.Task, err)
	}
	// A text from the card to the thread reaches the open turn.
	ack, _ := c.Receive(cardAID, contract.Message{ID: "m-1", Kind: contract.KindText, At: 1, Thread: "claude:anet-card", Text: "Also update the notes"}, nil)
	if ack.Task != "input" {
		t.Fatalf("ack %+v", ack)
	}
	// The next tool boundary takes it, once.
	res, _ := c.Turn(hookTurn("deliver", "sess-1"))
	if len(res.Inbound) != 1 || res.Inbound[0].Text != "Also update the notes" || res.Inbound[0].FromName != "Card" {
		t.Fatalf("deliver %+v", res.Inbound)
	}
	if res, _ := c.Turn(hookTurn("deliver", "sess-1")); len(res.Inbound) != 0 {
		t.Fatal("delivered twice")
	}
	// A message pending at the end of the turn keeps the turn going.
	c.SendToTask(tr.Task.ID, "And tag it")
	stop := hookTurn("stop", "sess-1")
	stop.Deliver, stop.Text = true, "Released."
	res, _ = c.Turn(stop)
	if len(res.Inbound) != 1 || res.Task.Ended() {
		t.Fatalf("stop with a message %+v %+v", res.Inbound, res.Task)
	}
	res, _ = c.Turn(stop)
	if len(res.Inbound) != 0 || res.Task.State != "done" {
		t.Fatalf("stop %+v", res.Task)
	}
	// After the turn, a reply is held for the session, not a new task.
	ack, _ = c.Receive(phoneAID, contract.Message{ID: "m-2", Kind: contract.KindText, At: 2, ReplyTo: tr.Task.ID, Text: "Publish it tomorrow"}, nil)
	if ack.Task != "input" {
		t.Fatalf("held ack %+v", ack)
	}
	if _, ok, _ := c.st.Task("m-2"); ok {
		t.Fatal("a held message started a task")
	}
	if ti := c.taskInfo(mustTask(t, c, tr.Task.ID)); ti.Held != 1 {
		t.Fatalf("held %d", ti.Held)
	}
	// The session's next prompt receives it.
	next := hookTurn("start", "sess-1")
	next.Deliver, next.Title = true, "Next"
	res, _ = c.Turn(next)
	if res.Task.ID == tr.Task.ID || len(res.Inbound) != 1 || res.Inbound[0].Text != "Publish it tomorrow" {
		t.Fatalf("next turn %+v %+v", res.Task, res.Inbound)
	}
	c.Turn(hookTurn("stop", "sess-1"))

	// Held, then started as a new task by the owner.
	c.Receive(phoneAID, contract.Message{ID: "m-3", Kind: contract.KindText, At: 3, ReplyTo: res.Task.ID, Text: "Write the announcement"}, nil)
	id, err := c.StartHeld(res.Task.ID)
	f, ok, _ := c.st.Task(id)
	if err != nil || !ok || f.After != res.Task.ID || f.State != "open" || f.Text != "Write the announcement" || f.Origin != "iPhone" {
		t.Fatalf("started %+v %v", f, err)
	}
	if _, err := c.StartHeld(res.Task.ID); err == nil || !strings.Contains(err.Error(), "nothing_held") {
		t.Fatalf("again: %v", err)
	}
	// Once the session ended, a reply follows the policy for ended tasks.
	c.Turn(hookTurn("end", "sess-1"))
	ack, _ = c.Receive(phoneAID, contract.Message{ID: "m-4", Kind: contract.KindText, At: 4, ReplyTo: res.Task.ID, Text: "One more thing"}, nil)
	if ack.Task != "accepted" {
		t.Fatalf("after the session %+v", ack)
	}
	// A resumed session holds messages again.
	c.Turn(hookTurn("start", "sess-1"))
	if c.st.Get(sessionEndedKey("hook:claude", hashRef("hook:claude", "sess-1"))) != "" {
		t.Fatal("the resumed session is still marked ended")
	}
}

func mustTask(t *testing.T, c *Core, id string) store.Task {
	t.Helper()
	tk, ok, err := c.st.Task(id)
	if err != nil || !ok {
		t.Fatalf("task %s: %v", id, err)
	}
	return tk
}

func TestPlanMilestones(t *testing.T) {
	c := newCore(t)
	group(t, c)
	tr, _ := c.Turn(hookTurn("start", "sess-p"))
	plan := func(items ...PlanItem) {
		t.Helper()
		turn := hookTurn("plan", "sess-p")
		turn.Plan = &PlanUpdate{Items: items}
		if _, err := c.Turn(turn); err != nil {
			t.Fatal(err)
		}
	}
	plan(PlanItem{ID: "1", Subject: "Bump the version"}, PlanItem{ID: "2", Subject: "Run the tests"}, PlanItem{ID: "3", Subject: "Tag"})
	if mustTask(t, c, tr.Task.ID).Provisional == false {
		t.Fatal("a plan without work started showed the task")
	}
	plan(PlanItem{ID: "1", Status: "in_progress"})
	got := mustTask(t, c, tr.Task.ID)
	if got.Provisional || got.Progress == nil || got.Progress.Step != "Bump the version" || got.Progress.N != 1 || got.Progress.Of != 3 {
		t.Fatalf("first milestone %+v %+v", got, got.Progress)
	}
	plan(PlanItem{ID: "1", Status: "completed"})
	if p := mustTask(t, c, tr.Task.ID).Progress; p.Step != "Run the tests" || p.N != 2 {
		t.Fatalf("next %+v", p)
	}
	plan(PlanItem{ID: "3", Status: "deleted"})
	if p := mustTask(t, c, tr.Task.ID).Progress; p.Of != 2 {
		t.Fatalf("deleted %+v", p)
	}
	// A whole list (TodoWrite) replaces the plan.
	turn := hookTurn("plan", "sess-p")
	turn.Plan = &PlanUpdate{Replace: true, Items: []PlanItem{{ID: "0", Subject: "Read", Status: "completed"}, {ID: "1", Subject: "Write", Active: "Writing", Status: "in_progress"}}}
	c.Turn(turn)
	if p := mustTask(t, c, tr.Task.ID).Progress; p.Step != "Write" || p.N != 2 || p.Of != 2 {
		t.Fatalf("replaced %+v", p)
	}
	c.Turn(hookTurn("stop", "sess-p"))
	if c.st.Get(planKey(tr.Task.ID)) != "" {
		t.Fatal("the plan outlived its task")
	}
}

func TestPresenceFromTheTerminal(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	idle := func(s int) *int { return &s }
	q := AskRequest{Form: contract.FormQuestion, Text: "Which channel?", Options: []string{"Stable", "Beta"}, Thread: "claude:x", Source: "hook:claude"}
	q.IdleS = idle(5)
	if _, err := c.CreateAsk(q); err == nil || !strings.Contains(err.Error(), "owner_present") {
		t.Fatalf("typed 5 s ago: %v", err)
	}
	q.IdleS = idle(600)
	if _, err := c.CreateAsk(q); err != nil {
		t.Fatalf("idle 10 min: %v", err)
	}
	q.IdleS = nil
	if _, err := c.CreateAsk(q); err != nil {
		t.Fatalf("unknown: %v", err)
	}
	// The owner turns the terminal signal off.
	c.PatchPolicy([]byte(`{"away_after_s": 0}`))
	q.IdleS = idle(5)
	if _, err := c.CreateAsk(q); err != nil {
		t.Fatalf("signal off: %v", err)
	}
	// Approvals go to the devices by default, present or not.
	if _, err := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, Thread: "claude:x", IdleS: idle(1)}); err != nil {
		t.Fatalf("approval: %v", err)
	}
}

func TestAsksJoinTheSessionTurn(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	tr, _ := c.Turn(hookTurn("start", "sess-a"))
	a, err := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, Thread: "claude:anet-card", Source: "hook:claude", SourceRef: "sess-a"})
	if err != nil || a.TaskID != tr.Task.ID {
		t.Fatalf("ask %+v %v", a, err)
	}
	// An interrupted turn withdraws its open requests.
	c.Turn(hookTurn("interrupt", "sess-a"))
	if got, _, _ := c.st.Ask(a.Msg.ID); got.State != "cancelled" {
		t.Fatalf("request after interrupt %s", got.State)
	}
	// The session waiting for input ends a provisional turn without a
	// trace on the devices; a turn already shown waits for its stop.
	c.Turn(hookTurn("start", "sess-b"))
	before := len(outbox(t, c, cardAID))
	res, _ := c.Turn(hookTurn("idle", "sess-b"))
	if res.Task.State != "cancelled" || len(outbox(t, c, cardAID)) != before {
		t.Fatalf("idle %+v", res.Task)
	}
	shown, _ := c.Turn(hookTurn("start", "sess-c"))
	c.promote(shown.Task)
	if res, _ := c.Turn(hookTurn("idle", "sess-c")); res.Task.Ended() {
		t.Fatal("idle ended a turn that was shown")
	}
}

func TestBoundRunsKeepTheirTask(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	c.Receive(cardAID, contract.Message{ID: "m-t", Kind: contract.KindTask, At: 1, Thread: "sched", Text: "Run the tests"}, nil)
	task, ok, _ := c.NextTask(t.Context(), "sched", 0)
	if !ok {
		t.Fatal("no task")
	}
	c.Receive(cardAID, contract.Message{ID: "m-f", Kind: contract.KindText, At: 2, ReplyTo: task.ID, Text: "Only the host tests"}, nil)
	res, err := c.Turn(Turn{Event: "deliver", TaskID: task.ID})
	if err != nil || len(res.Inbound) != 1 {
		t.Fatalf("deliver %+v %v", res.Inbound, err)
	}
	// Stop and start of a bound run do not end or open tasks.
	c.Turn(Turn{Event: "stop", TaskID: task.ID, Deliver: true})
	if mustTask(t, c, task.ID).Ended() {
		t.Fatal("a bound run's stop ended the scheduler's task")
	}
	plan := Turn{Event: "plan", TaskID: task.ID, Plan: &PlanUpdate{Items: []PlanItem{{ID: "1", Subject: "Build", Status: "in_progress"}, {ID: "2", Subject: "Test"}}}}
	c.Turn(plan)
	if p := mustTask(t, c, task.ID).Progress; p == nil || p.Step != "Build" || p.Of != 2 {
		t.Fatalf("bound plan %+v", p)
	}
}

func TestAttention(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	idle := 3
	at := hookTurn("attention", "sess-n")
	at.Text, at.IdleS = "Claude needs your input", &idle
	c.Turn(at)
	if q := outbox(t, c, cardAID); len(q) != 0 {
		t.Fatalf("present owner was notified: %s", kinds(q))
	}
	at.IdleS = nil
	c.Turn(at)
	if q := outbox(t, c, cardAID); len(q) != 1 || q[0].Msg.Kind != contract.KindNotice || q[0].Msg.Priority() != contract.PriUrgent {
		t.Fatalf("away %s", kinds(q))
	}
}
