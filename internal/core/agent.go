package core

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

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
	title := contract.Clip(firstLine(r.Title), contract.MaxTitleBytes)
	if title == "" {
		title = c.agent(r.Agent)
	}
	t = store.Task{ID: contract.NewID("t-"), Thread: r.Thread, Text: title, Title: title, State: "claimed", Source: r.Source, SourceRef: ref,
		App: r.App, Agent: contract.Clip(c.agent(r.Agent), contract.MaxNameBytes), Headless: r.Headless, Provisional: r.Provisional}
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
	if !t.Provisional {
		c.announce(t, "")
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
	st.Step = contract.Clip(strings.Join(strings.Fields(st.Step), " "), contract.MaxStepBytes)
	if t.Ended() {
		return nil // a late report of an ended task goes nowhere
	}
	c.st.SetTaskProgress(id, st)
	if t.Provisional {
		if ev != routing.EvMilestone {
			return nil
		}
		t = c.promote(t)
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
		Pri: pri, Text: text, Task: c.taskObject(t)}
	if err := contract.Validate(&m); err != nil {
		return "", err
	}
	c.st.PutMessage("", "out", m)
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
