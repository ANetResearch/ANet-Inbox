package core

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the turns of interactive agent sessions, as an agent's
// hooks report them: a turn starts when the owner submits a prompt and
// stops when the agent finishes answering. A turn is a provisional task;
// the owner's messages to it are delivered at the agent's next tool call
// or at the end of the turn, and held for the session's next turn once it
// has ended.

// Turn is an event of an interactive agent session.
type Turn struct {
	// start, stop, fail, interrupt, end: the lifecycle of a turn and of
	// the session; deliver: take the owner's messages; plan: the agent's
	// plan changed; idle: the session waits for the owner; attention: the
	// agent needs the owner at the computer.
	Event     string `json:"event"`
	Source    string `json:"source,omitempty"`
	SourceRef string `json:"source_ref,omitempty"` // the session
	TaskID    string `json:"task_id,omitempty"`    // a run bound to a task (the scheduler's): the task, not the session's turns
	Thread    string `json:"thread,omitempty"`
	Agent     string `json:"agent,omitempty"`
	App       string `json:"app,omitempty"`
	Title     string `json:"title,omitempty"` // start: the prompt (its first line is the title)
	Text      string `json:"text,omitempty"`  // stop, fail: the summary; attention: what the agent needs
	Headless  bool   `json:"headless,omitempty"`
	// Deliver, with start and stop: take the owner's messages for the
	// session; a stop that takes any leaves the turn open.
	Deliver bool        `json:"deliver,omitempty"`
	Plan    *PlanUpdate `json:"plan,omitempty"`
	IdleS   *int        `json:"idle_s,omitempty"` // seconds since the last input at the session's terminal, when known

	// Contract 1.2: what the hooks know of the session.
	Transcript string `json:"transcript,omitempty"` // the agent's transcript file
	Cwd        string `json:"cwd,omitempty"`        // the session's working directory
	PromptID   string `json:"prompt_id,omitempty"`  // start: the agent's id of the prompt
	Activity   string `json:"activity,omitempty"`   // deliver: the tool the agent ran, "Name: label"
}

// TurnResult is the task of a turn and the owner's messages taken for it.
type TurnResult struct {
	Task    store.Task
	Inbound []store.Input
}

// PlanItem is one item of an agent's own plan (Claude Code's task list).
type PlanItem struct {
	ID      string `json:"id"`
	Subject string `json:"subject,omitempty"`
	Active  string `json:"active,omitempty"` // the form shown while it runs ("Running the tests")
	Status  string `json:"status,omitempty"` // pending, in_progress, completed, deleted
}

// PlanUpdate changes the plan of a task: the whole list (Replace), or the
// items it names.
type PlanUpdate struct {
	Replace bool       `json:"replace,omitempty"`
	Items   []PlanItem `json:"items"`
}

const maxPlanItems = 100

// TurnEvent applies a turn event and returns the task of the turn.
func (c *Core) TurnEvent(tr Turn) (store.Task, error) {
	r, err := c.Turn(tr)
	return r.Task, err
}

// Turn applies a turn event. A turn reaches the devices only when it runs
// long enough, asks, reports a milestone or speaks, so that short
// exchanges at the computer stay at the computer.
func (c *Core) Turn(tr Turn) (TurnResult, error) {
	if tr.TaskID != "" {
		return c.boundTurn(tr)
	}
	if tr.SourceRef == "" {
		return TurnResult{}, fail("bad_turn", "source_ref names the session")
	}
	if tr.Source == "" {
		tr.Source = tr.App
	}
	if tr.Source == "" {
		tr.Source = "local"
	}
	ref := hashRef(tr.Source, tr.SourceRef)
	key := c.touchSession(tr, ref)
	// 1.3: the session changed; what the agent wrote is indexed now, so
	// that a device's waiting read learns of it.
	if tr.Event != "deliver" || tr.Activity != "" {
		defer c.sessionChanged(key)
	}
	defer c.indexSoon(key)
	open, ok, err := c.st.AgentTask(tr.Source, ref)
	if err != nil {
		return TurnResult{}, err
	}
	take := func() []store.Input {
		ins, err := c.st.TakeSessionInputs(tr.Source, ref)
		if err != nil {
			c.logf("turn: %v", err)
		}
		return ins
	}
	switch tr.Event {
	case "start":
		t := open
		if !ok {
			c.st.Delete(sessionEndedKey(tr.Source, ref)) // a resumed session
			req := TaskRequest{Thread: tr.Thread, Agent: tr.Agent, App: tr.App, Source: tr.Source, SourceRef: tr.SourceRef, Headless: tr.Headless, Provisional: true}
			c.sessionTurn(key, tr, &req)
			if t, _, err = c.StartTask(req); err != nil {
				return TurnResult{}, err
			}
		}
		res := TurnResult{Task: t}
		if tr.Deliver {
			res.Inbound = take()
		}
		return res, nil
	case "deliver":
		if tr.Activity != "" {
			c.recordActivity(key, open, ok, tr.Activity)
		}
		return TurnResult{Task: open, Inbound: take()}, nil
	case "plan":
		if ok && tr.Plan != nil {
			err := c.applyPlan(open, *tr.Plan)
			t, _, _ := c.st.Task(open.ID)
			return TurnResult{Task: t}, err
		}
		return TurnResult{Task: open}, nil
	case "attention":
		c.attention(open, ok, tr)
		return TurnResult{Task: open}, nil
	case "stop", "fail", "interrupt", "end", "idle":
	default:
		return TurnResult{}, fail("bad_turn", "event is start, stop, fail, interrupt, end, idle, deliver, plan or attention")
	}
	if tr.Event == "end" {
		// Messages to the session's ended turns are no longer held for it,
		// and the grants for the rest of the session end.
		c.st.Set(sessionEndedKey(tr.Source, ref), strconv.FormatInt(now(), 10))
		c.st.EndSession(key)
		c.st.RevokeSessionGrants(key)
	}
	if !ok {
		return TurnResult{}, nil
	}
	if tr.Event == "stop" && tr.Deliver {
		if ins := take(); len(ins) > 0 {
			return TurnResult{Task: open, Inbound: ins}, nil // the turn goes on with the owner's messages
		}
	}
	if tr.Event == "idle" && !open.Provisional {
		// The session waits for a prompt while its turn is open: the turn
		// was interrupted. A turn already shown ends with the next stop.
		return TurnResult{Task: open}, nil
	}
	state, text := "done", tr.Text
	switch tr.Event {
	case "fail":
		state = "failed"
	case "interrupt", "idle":
		state, text = "cancelled", c.t("Interrupted", "已中断")
	case "end":
		state, text = "cancelled", c.t("The session ended", "会话已结束")
	}
	if text == "" {
		text = c.t("Done", "完成")
	}
	if state == "cancelled" {
		c.withdrawAsks(open.ID)
	}
	if err := c.finish(open.ID, state, text, "", tr.IdleS); err != nil {
		return TurnResult{Task: open}, err
	}
	t, _, _ := c.st.Task(open.ID)
	return TurnResult{Task: t}, nil
}

// boundTurn applies a turn event of a run that works on a given task (a
// run the scheduler started): the run's lifecycle is the scheduler's, so
// only the owner's messages, the plan and the agent's needs apply.
func (c *Core) boundTurn(tr Turn) (TurnResult, error) {
	t, ok, err := c.st.Task(tr.TaskID)
	if err != nil || !ok {
		return TurnResult{}, fail("unknown_task", "no task %s", tr.TaskID)
	}
	res := TurnResult{Task: t}
	switch tr.Event {
	case "deliver", "start", "stop":
		if tr.Event == "deliver" || tr.Deliver {
			res.Inbound, err = c.st.TakeInputs(t.ID)
		}
	case "plan":
		if tr.Plan != nil && !t.Ended() {
			err = c.applyPlan(t, *tr.Plan)
		}
	case "attention":
		c.attention(t, !t.Ended(), tr)
	}
	return res, err
}

// withdrawAsks withdraws the open requests of a task.
func (c *Core) withdrawAsks(id string) {
	asks, err := c.st.TaskAsks(id)
	if err != nil {
		return
	}
	for _, a := range asks {
		if a.State == "waiting" {
			c.CancelAsk(a.Msg.ID)
		}
	}
}

// attention tells the owner that the agent needs them at the computer: the
// task shown waiting, or, without a task shown, an urgent notice while the
// owner is away. Either rings the armed phones while the owner is away
// (feature ring), at most once per task in ten minutes.
func (c *Core) attention(t store.Task, open bool, tr Turn) {
	if open && !t.Provisional {
		c.TaskStatus(t.ID, contract.Status{State: "waiting", Ev: contract.EvWaiting})
		c.ringAttention(t, tr)
		return
	}
	if !c.ownerAway(tr.Headless, false, tr.IdleS) {
		return
	}
	text := strings.TrimSpace(tr.Text)
	if text == "" {
		text = c.t("Waiting for input at the computer.", "正在电脑前等待输入。")
	}
	pri := contract.PriUrgent
	agent := tr.Agent
	if agent == "" {
		agent = c.agent("")
	}
	attn := &ringAttn{key: "thread:" + c.thread(tr.Thread)}
	if open {
		attn.key, attn.task = t.ID, t.ID // a provisional turn
	}
	c.Notify(NoticeRequest{Title: agent, Text: text, Thread: tr.Thread, Agent: agent, Pri: &pri, attn: attn})
}

// ownerAway decides whether the owner is away from this computer: a
// headless run always is; a report of presence from a desktop application
// or the caller, or input at the session's terminal within the policy's
// away_after_s, means present; without any of these the owner counts as
// away.
func (c *Core) ownerAway(headless, present bool, idle *int) bool {
	if headless {
		return true
	}
	if present || c.Present() {
		return false
	}
	if after := c.Policy().AwayAfter; idle != nil && after > 0 && *idle >= 0 && *idle < after {
		return false
	}
	return true
}

func sessionEndedKey(source, ref string) string { return "session-ended:" + source + ":" + ref }

// heldForSession reports whether the owner's messages to an ended task wait
// for the session's next turn: the task is a turn of an interactive
// session reported by an agent's hooks, and the session has not ended.
func (c *Core) heldForSession(t store.Task) bool {
	return strings.HasPrefix(t.Source, "hook:") && t.SourceRef != "" && c.st.Get(sessionEndedKey(t.Source, t.SourceRef)) == ""
}

// promptTitle is the title of a turn: the first line of the prompt that
// is not markup (a notification an agent feeds back as a prompt).
func promptTitle(prompt string) string {
	for _, l := range strings.Split(prompt, "\n") {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "<") {
			return l
		}
	}
	return ""
}

// ------------------------------------------------------------- plans

func planKey(id string) string { return "plan:" + id }

// applyPlan updates the plan of a task and reports a milestone when the
// item in progress changed: the step is the item, n/of its place in the
// plan. A milestone shows a provisional task.
func (c *Core) applyPlan(t store.Task, u PlanUpdate) error {
	var items []PlanItem
	if raw := c.st.Get(planKey(t.ID)); raw != "" {
		json.Unmarshal([]byte(raw), &items)
	}
	if u.Replace {
		items = nil
	}
	for _, it := range u.Items {
		it.Subject = contract.Clip(strings.Join(strings.Fields(it.Subject), " "), contract.MaxStepBytes)
		it.Active = contract.Clip(strings.Join(strings.Fields(it.Active), " "), contract.MaxStepBytes)
		found := false
		for i := range items {
			if items[i].ID == it.ID && it.ID != "" {
				found = true
				if it.Subject != "" {
					items[i].Subject = it.Subject
				}
				if it.Active != "" {
					items[i].Active = it.Active
				}
				if it.Status != "" {
					items[i].Status = it.Status
				}
			}
		}
		if !found && it.Status != "deleted" {
			if it.Status == "" {
				it.Status = "pending"
			}
			items = append(items, it)
		}
	}
	kept := items[:0]
	for _, it := range items {
		if it.Status != "deleted" {
			kept = append(kept, it)
		}
	}
	items = kept
	if len(items) > maxPlanItems {
		items = items[len(items)-maxPlanItems:]
	}
	b, _ := json.Marshal(items)
	c.st.Set(planKey(t.ID), string(b))
	n, of, step := planProgress(items)
	if step == "" {
		return nil
	}
	if p := t.Progress; p != nil && p.Ev == contract.EvMilestone && p.N == n && p.Of == of && p.Step == c.mask(step) {
		return nil
	}
	return c.TaskStatus(t.ID, contract.Status{State: "running", Ev: contract.EvMilestone, Step: step, N: n, Of: of})
}

// planProgress returns the place of the current item in a plan and its
// text: the item in progress, else the next pending one once some are
// done; nothing before work starts or after it ends.
func planProgress(items []PlanItem) (n, of int, step string) {
	done := 0
	var cur, next *PlanItem
	for i := range items {
		switch items[i].Status {
		case "completed":
			done++
		case "in_progress":
			if cur == nil {
				cur = &items[i]
			}
		default:
			if next == nil {
				next = &items[i]
			}
		}
	}
	if cur == nil && done > 0 {
		cur = next
	}
	if cur == nil {
		return 0, len(items), ""
	}
	step = cur.Subject
	if step == "" {
		step = cur.Active
	}
	return min(done+1, len(items)), len(items), step
}
