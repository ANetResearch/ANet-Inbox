package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the agent side of contract 1.1: tasks that an agent
// declares itself (an interactive session, a turn, an ANet One session),
// their lifecycle and progress, and the agent's texts to the owner.

// TaskRequest declares an agent task.
type TaskRequest struct {
	Thread    string `json:"thread,omitempty"`
	Agent     string `json:"agent,omitempty"`
	App       string `json:"app,omitempty"`    // claude-code, anet-one, mcp, cli, scheduler
	Source    string `json:"source,omitempty"` // hook:claude, mcp, cli, anet-one, ...; default: the application
	Title     string `json:"title,omitempty"`
	SourceRef string `json:"source_ref,omitempty"` // the source's own reference (a session id): one open task per reference
	Headless  bool   `json:"headless,omitempty"`
	// A provisional task is not shown to devices until it has run for
	// VisibleAfter seconds (default: the policy's visible_after_s), asks a
	// decision, reports a milestone or says something.
	Provisional  bool `json:"provisional,omitempty"`
	VisibleAfter int  `json:"visible_after_s,omitempty"`
	// Attach: when the thread already has a task its agent works on (the
	// turn a session's hooks opened), that task is shown and returned
	// instead of a new one.
	Attach bool `json:"attach,omitempty"`
	// Parent names the task this one is a subtask of (1.3).
	Parent string `json:"parent,omitempty"`

	// A turn of an agent session (set by Turn, never by a caller).
	session, prompt, origin, promptID, from, fromName string
	turn                                              int
	resumed                                           *pendingResume
}

var apps = []string{contract.AppClaudeCode, contract.AppANetOne, contract.AppMCP, contract.AppCLI, contract.AppScheduler}

// hashRef keeps only a hash of a source's reference, so that a session id
// is never stored or sent.
func hashRef(source, ref string) string {
	if ref == "" {
		return ""
	}
	h := sha256.Sum256([]byte(source + "\x00" + ref))
	return hex.EncodeToString(h[:16])
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// StartTask creates an agent task, or returns the open task of the same
// source reference (fresh is false). A task that is not provisional is
// announced at once.
func (c *Core) StartTask(r TaskRequest) (t store.Task, fresh bool, err error) {
	r.Thread = c.thread(r.Thread)
	if !contract.ValidToken(r.Thread, contract.MaxThreadLen) {
		return t, false, fail("bad_thread", "thread must be 1–%d characters of [A-Za-z0-9._:-]", contract.MaxThreadLen)
	}
	if r.App != "" && !slicesContains(apps, r.App) {
		return t, false, fail("bad_app", "unknown application %q", r.App)
	}
	if r.Parent != "" {
		if _, ok, _ := c.st.Task(r.Parent); !ok {
			return t, false, fail("unknown_task", "no parent task %s", r.Parent)
		}
	}
	if r.Source == "" {
		r.Source = r.App
	}
	if r.Source == "" {
		r.Source = "local"
	}
	ref := hashRef(r.Source, r.SourceRef)
	if ref != "" {
		if old, ok, err := c.st.AgentTask(r.Source, ref); err != nil || ok {
			return old, false, err
		}
	}
	if r.Attach {
		if open, ok, err := c.OpenAgentTask(r.Thread); err != nil || ok {
			return c.promote(open), false, err
		}
	}
	title := contract.Clip(firstLine(c.mask(r.Title)), contract.MaxTitleBytes)
	if title == "" {
		title = c.agent(r.Agent)
	}
	t = store.Task{ID: contract.NewID("t-"), Thread: r.Thread, Text: title, Title: title, State: "claimed", Source: r.Source, SourceRef: ref,
		App: r.App, Agent: contract.Clip(c.agent(r.Agent), contract.MaxNameBytes), Headless: r.Headless, Provisional: r.Provisional,
		Session: r.session, Turn: r.turn, Prompt: r.prompt, PromptOrigin: r.origin, PromptID: r.promptID, From: r.from, Origin: r.fromName,
		Parent: r.Parent}
	if t.Provisional {
		after := r.VisibleAfter
		if after <= 0 {
			after = c.Policy().VisibleAfter
		}
		t.PromoteAt = now() + int64(after)
	}
	if _, err := c.st.PutTask(t); err != nil {
		return t, false, err
	}
	t, _, _ = c.st.Task(t.ID)
	c.st.Audit(t.ID, "task_started", map[string]any{"thread": t.Thread, "app": t.App, "source": t.Source, "provisional": t.Provisional})
	if t.Session != "" {
		c.startedTurn(t.Session, t)
	}
	if !t.Provisional {
		c.announce(t, "")
	}
	if r.resumed != nil {
		r.resumed.turn <- t.ID
	}
	return t, true, nil
}

func slicesContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// promote shows a provisional task and announces it.
func (c *Core) promote(t store.Task) store.Task {
	if !t.Provisional || t.Ended() {
		return t
	}
	if shown, err := c.st.ShowTask(t.ID); err != nil || !shown {
		return t
	}
	t.Provisional = false
	c.announce(t, "")
	return t
}

// promoteDue shows the provisional tasks whose time has come.
func (c *Core) promoteDue() {
	ts, err := c.st.DueProvisional(now())
	if err != nil {
		return
	}
	for _, t := range ts {
		c.promote(t)
	}
}

// announce tells the devices that a task started: a status (ev started)
// to devices that show progress, the card subset to the others. which
// limits the devices: "status", "others", or "" for all.
func (c *Core) announce(t store.Task, which string) {
	st := contract.Status{State: "running", Ev: contract.EvStarted}
	c.st.SetTaskProgress(t.ID, st)
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindStatus, At: now(), ReplyTo: t.ID, Thread: t.Thread, Agent: c.agentOf(t),
		Status: &st, Task: c.taskObject(t)}
	if contract.Validate(&m) != nil {
		return
	}
	sp := spec{ev: c.taskEvent(t, routing.Lifecycle, routing.EvStarted), notice: c.statusNotice(t)}
	switch which {
	case "status":
		sp.filter = func(d store.Device) bool { return d.Has(contract.FeatStatus) }
	case "others":
		sp.filter = func(d store.Device) bool { return !d.Has(contract.FeatStatus) }
	}
	c.deliver(m, sp)
}

// maxSteps is the number of milestones a task keeps.
const maxSteps = 50

// TaskStatus records and routes a status of a task. Ev "" is a 1.0
// progress report: a milestone while running, waiting when the state is
// waiting.
func (c *Core) TaskStatus(id string, st contract.Status) error {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return fail("unknown_task", "no task %s", id)
	}
	if st.State == "" {
		st.State = "running"
	}
	if st.State != "running" && st.State != "waiting" && st.State != "queued" {
		return fail("bad_status", "a status reports running, waiting or queued; a task ends with finish")
	}
	if st.Ev == "" {
		st.Ev = contract.EvMilestone
		if st.State == "waiting" {
			st.Ev = contract.EvWaiting
		}
	}
	class, ev := routing.Progress, st.Ev
	switch st.Ev {
	case contract.EvStarted, contract.EvWaiting, contract.EvResumed:
		class = routing.Lifecycle
	case contract.EvStep, contract.EvMilestone:
	default:
		return fail("bad_status", "unknown event %q", st.Ev)
	}
	if st.Pct != nil && (*st.Pct < 0 || *st.Pct > 100) {
		return fail("bad_status", "pct is 0–100")
	}
	st.Step = contract.Clip(strings.Join(strings.Fields(c.mask(st.Step)), " "), contract.MaxStepBytes)
	if t.Ended() {
		return nil // a late report of an ended task goes nowhere
	}
	if t.Provisional {
		if ev != routing.EvMilestone {
			c.st.SetTaskProgress(id, st)
			return nil
		}
		t = c.promote(t) // announces the start, then the milestone follows
	}
	c.st.SetTaskProgress(id, st)
	if st.Ev == contract.EvMilestone && st.Step != "" {
		c.st.AddTaskStep(id, store.Step{Step: st.Step, N: st.N, Of: st.Of, At: now()}, maxSteps)
	}
	if st.Ev == contract.EvStarted {
		c.announce(t, "")
		return nil
	}
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindStatus, At: now(), ReplyTo: t.ID, Thread: t.Thread, Agent: c.agentOf(t),
		Status: &st, Task: c.taskObject(t)}
	if err := contract.Validate(&m); err != nil {
		return err
	}
	_, err = c.deliver(m, spec{ev: c.taskEvent(t, class, ev), notice: c.statusNotice(t)})
	c.returnDelegated(t, m)
	c.sessionChanged(t.Session)
	return err
}

// Say sends a text from the agent of a task to the owner's devices.
func (c *Core) Say(id, text string, pri *int) (string, error) {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return "", fail("unknown_task", "no task %s", id)
	}
	if t.Ended() {
		return "", fail(contract.ReasonTaskEnded, "the task %s has ended", id)
	}
	if strings.TrimSpace(text) == "" {
		return "", fail("bad_text", "empty text")
	}
	t = c.promote(t)
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindText, At: now(), ReplyTo: t.ID, Thread: t.Thread, Agent: c.agentOf(t),
		Pri: pri, Text: c.mask(text), Task: c.taskObject(t)}
	if err := contract.Validate(&m); err != nil {
		return "", err
	}
	c.st.PutMessage("", "out", withoutSession(m))
	ev := c.taskEvent(t, routing.Conversation, routing.EvAgent)
	ev.Pri = m.Priority()
	_, err = c.deliver(m, spec{ev: ev})
	c.signalMessages()
	return m.ID, err
}

// ------------------------------------------------------------- presence

// ReportPresence records whether the owner is at this computer (a desktop
// application that had focus reports present). A report lasts ttl
// seconds (default 60, at most 600).
func (c *Core) ReportPresence(present bool, ttl int) {
	if ttl <= 0 {
		ttl = 60
	}
	ttl = min(ttl, 600)
	c.mu.Lock()
	defer c.mu.Unlock()
	if present {
		c.presentUntil = now() + int64(ttl)
	} else {
		c.presentUntil = 0
	}
}

// Present reports whether the owner was reported at this computer.
func (c *Core) Present() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return now() < c.presentUntil
}

// ------------------------------------------------------------- owner actions

// CancelTask ends a task on the owner's behalf: its open requests are
// withdrawn, its agent learns it from Inbound, and the devices receive the
// result "cancelled".
func (c *Core) CancelTask(id, by string) error {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return fail("unknown_task", "no task %s", id)
	}
	if t.Ended() {
		return fail(contract.ReasonTaskEnded, "the task %s has ended", id)
	}
	if asks, err := c.st.TaskAsks(id); err == nil {
		for _, a := range asks {
			if a.State == "waiting" {
				c.CancelAsk(a.Msg.ID)
			}
		}
	}
	text := c.t("Cancelled", "已取消")
	if by != "" {
		text = c.t("Cancelled on ", "已在此设备上取消：") + by
	}
	c.st.Audit(id, "task_cancelled", map[string]any{"by": by})
	return c.Finish(id, "cancelled", text, "")
}

// SendToTask gives the owner's text, written at this computer (ANet One,
// the panel), to a task.
func (c *Core) SendToTask(id, text string) (string, string, error) {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return "", "", fail("unknown_task", "no task %s", id)
	}
	if strings.TrimSpace(text) == "" {
		return "", "", fail("bad_text", "empty text")
	}
	m := contract.Message{ID: contract.NewID("o-"), Kind: contract.KindText, At: now(), ReplyTo: id, Thread: t.Thread, Text: text}
	if err := contract.Validate(&m); err != nil {
		return "", "", err
	}
	c.st.PutMessage(c.self, "in", m)
	state, reason := c.toTask(t, c.thisComputer(), m, nil)
	c.signalMessages()
	if state == "refused" {
		return m.ID, state, fail(reason, "the task %s has ended", id)
	}
	return m.ID, state, nil
}

// StartHeld starts the owner's messages held for an ended turn of an
// interactive session as a new task of the same thread, which the
// scheduler or an agent takes like any task from a device. It returns the
// new task.
func (c *Core) StartHeld(id string) (string, error) {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return "", fail("unknown_task", "no task %s", id)
	}
	if !t.Ended() {
		return "", fail("task_open", "the task %s is running; its agent receives the messages", id)
	}
	ins, err := c.st.TakeInputs(id)
	if err != nil {
		return "", err
	}
	if len(ins) == 0 {
		return "", fail("nothing_held", "no message waits for the task %s", id)
	}
	var texts []string
	for _, in := range ins {
		if s := strings.TrimSpace(in.Text); s != "" {
			texts = append(texts, s)
		}
	}
	from, name := ins[0].FromAID, ins[0].FromName
	if from == "" {
		from, name = c.self, c.cfg.Name
	}
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindText, At: now(), Thread: t.Thread,
		Text: contract.Clip(strings.Join(texts, "\n\n"), contract.MaxTextRunes)}
	if err := contract.Validate(&m); err != nil {
		return "", err
	}
	if state := c.newTaskAfter(from, name, m, nil, t.ID); state != "accepted" {
		return "", fail("refused", "the task could not be stored")
	}
	c.st.Audit(m.ID, "held_started", map[string]any{"after": t.ID, "messages": len(ins)})
	return m.ID, nil
}

// OpenAgentTask returns the task an agent of a thread works on: the newest
// claimed task of the thread (a turn of a session in that directory, or a
// task the agent declared).
func (c *Core) OpenAgentTask(thread string) (store.Task, bool, error) {
	t, ok, err := c.st.OpenTask(c.thread(thread))
	if err != nil || !ok || t.State != "claimed" {
		return store.Task{}, false, err
	}
	return t, true, nil
}

// Inbound is what reached a task for its agent: the owner's texts not yet
// taken, and whether the task has ended (cancelled by the owner).
type Inbound struct {
	Inputs []store.Input `json:"inputs"`
	State  string        `json:"state"`
	Ended  bool          `json:"ended"`
}

// WaitInbound takes the owner's texts to a task, waiting up to wait for
// one to arrive or for the task to end.
func (c *Core) WaitInbound(ctx context.Context, id string, wait time.Duration) (Inbound, error) {
	deadline := time.Now().Add(wait)
	for {
		ch := c.Changed()
		t, ok, err := c.st.Task(id)
		if err != nil || !ok {
			return Inbound{}, fail("unknown_task", "no task %s", id)
		}
		ins, err := c.st.TakeInputs(id)
		if err != nil {
			return Inbound{}, err
		}
		if ins == nil {
			ins = []store.Input{}
		}
		in := Inbound{Inputs: ins, State: t.State, Ended: t.Ended()}
		left := time.Until(deadline)
		if len(ins) > 0 || in.Ended || left <= 0 {
			return in, nil
		}
		select {
		case <-ch:
		case <-time.After(left):
		case <-ctx.Done():
			return in, nil
		}
	}
}
