package core

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file applies the owner's routing policy (package routing) to every
// message the Inbox sends to the device group.

// Policy returns the routing policy in force.
func (c *Core) Policy() routing.Policy {
	c.polMu.RLock()
	defer c.polMu.RUnlock()
	return c.pol
}

// PatchPolicy changes the routing policy with a JSON merge patch and
// stores it. The change applies to the next message.
// The copies of ANet One sessions are deleted when the change leaves no
// device that may read transcripts.
func (c *Core) PatchPolicy(patch []byte) (routing.Policy, error) {
	var was bool
	p, err := func() (routing.Policy, error) {
		c.polMu.Lock()
		defer c.polMu.Unlock()
		was = c.pol.Redact
		p, err := routing.Patch(c.pol, patch)
		if err != nil {
			return c.pol, fail("bad_policy", "%v", err)
		}
		return p, c.storePolicy(p, patch)
	}()
	if err == nil {
		c.policyChanged(was, p)
	}
	return p, err
}

// ResetPolicy restores the default routing policy.
func (c *Core) ResetPolicy() (routing.Policy, error) {
	var was bool
	p, err := func() (routing.Policy, error) {
		c.polMu.Lock()
		defer c.polMu.Unlock()
		was = c.pol.Redact
		p := routing.Default()
		return p, c.storePolicy(p, []byte(`{"reset":true}`))
	}()
	if err == nil {
		c.policyChanged(was, p)
	}
	return p, err
}

// policyChanged applies a change of the policy to what is stored: the
// copies of ANet One sessions are deleted when no device may read
// transcripts any longer, and a change of the switch redact, which alters
// how entries read, resets every session's cursor, so that the devices
// that keep a copy of a transcript (contract 1.3, live) fetch it again.
func (c *Core) policyChanged(redactWas bool, p routing.Policy) {
	c.dropUnwanted()
	if p.Redact == redactWas {
		return
	}
	n, err := c.st.ResetCursors()
	if err != nil {
		c.logf("reset the cursors of the sessions: %v", err)
		return
	}
	if n > 0 {
		c.logf("redaction switched %s: the cursors of %d sessions were reset", map[bool]string{true: "on", false: "off"}[p.Redact], n)
	}
	c.wakeAllSessions()
}

func (c *Core) storePolicy(p routing.Policy, change []byte) error {
	b, _ := json.Marshal(p)
	if err := c.st.SetRouting(string(b)); err != nil {
		return err
	}
	c.pol = p
	c.st.Audit("routing", "policy_changed", json.RawMessage(change))
	c.logf("routing policy changed")
	return nil
}

// receiver is a device as contract.Shape sees it.
func receiver(d store.Device) contract.Receiver {
	return contract.Receiver{Kind: d.Kind, Contract: d.Contract, Features: d.Features, Limits: limitsOf(d)}
}

// routeDevice is d as the routing policy sees it.
func routeDevice(d store.Device) routing.Device {
	return routing.Device{AID: d.AID, Kind: d.Kind, Alerts: d.Kind == contract.DeviceCard && !d.Has(contract.FeatQuiet)}
}

// spec says how deliver offers a message to the device group.
type spec struct {
	ev     routing.Event           // the routing event; Class "" offers the message without the policy (closes, read marks, digests, replies to one device)
	onlyTo map[string]bool         // nil: every device of the group
	filter func(store.Device) bool // nil: every device
	// notice gives the card subset: what a device without the feature
	// status receives instead of a status, if anything.
	notice func(m contract.Message, d store.Device) (contract.Message, bool)

	// The feature ring. A request: whether the owner is away, the time of
	// the owner's last input (lastInput) and whether it is a command
	// approval whose text is the whole command. attn marks the notice of
	// an agent that needs the owner at the computer.
	away      bool
	lastInput int64
	command   bool
	attn      *ringAttn
}

// deliver queues m for the devices of the group, each copy routed by the
// policy and shaped for its device. It returns the number of copies.
func (c *Core) deliver(m contract.Message, sp spec) (int, error) {
	devs, err := c.st.Devices()
	if err != nil {
		return 0, err
	}
	// The queue sends in order. Cards and phones fetch from the hub; a
	// desktop that receives the message may wake them on the local network
	// at once, so their copies go first and are waiting when they look.
	slices.SortStableFunc(devs, func(a, b store.Device) int { return fanoutRank(a.Kind) - fanoutRank(b.Kind) })
	pol := c.Policy()
	at := time.Unix(now(), 0).In(c.loc)
	tx := contract.TextsFor(c.cfg.Lang)
	urgent := urgentGate{c: c, thread: m.Thread}
	// Presence (1.3) decides which device alerts for a notice, a text or a
	// result; requests keep the rules of before.
	var rs *ringScope
	if sp.ev.Class != "" {
		rs = &ringScope{armed: c.armedRings(devs, pol), pol: pol}
	}
	showing, target := false, ""
	if sp.ev.Class != "" && sp.ev.Class != routing.Decisions {
		showing, target = c.presenceRoute(m, rs.armed)
	}
	n := 0
	for _, d := range devs {
		if d.Kind == contract.DeviceRegistrar || (sp.onlyTo != nil && !sp.onlyTo[d.AID]) || (sp.filter != nil && !sp.filter(d)) {
			continue
		}
		r := routing.Route{Send: true, Pri: m.Priority()}
		if sp.ev.Class != "" {
			r = pol.Route(sp.ev, routeDevice(d), at)
			if !r.Send {
				continue
			}
		}
		msg := m
		if msg.Kind == contract.KindStatus && !d.Has(contract.FeatStatus) {
			if sp.notice == nil {
				continue
			}
			nm, ok := sp.notice(m, d)
			if !ok {
				continue
			}
			msg = nm
		}
		if sp.ev.Class != "" {
			msg = applyRoute(msg, r, sp.ev, &urgent)
			if (showing || (target != "" && d.AID != target)) && msg.Pri != nil {
				silent := contract.PriSilent
				msg.Pri, r.Wake = &silent, false
			}
			if d.Kind == contract.DeviceCard && msg.Task != nil && !pol.CardTitles(msg.Thread) {
				t := *msg.Task
				t.Title = msg.Agent
				msg.Task = &t
			}
		}
		if msg.Task != nil && msg.Task.Prompt != "" && !pol.Access(routeDevice(d)).Prompts {
			t := *msg.Task
			t.Prompt = "" // the owner's switch prompts
			msg.Task = &t
		}
		out, ok := contract.Shape(msg, receiver(d), tx)
		if !ok {
			continue
		}
		if r.Budget {
			pri, keep := c.budgets.Admit(d.AID, out.Priority(), out.Agent, pol.CardBudget, now())
			if !keep {
				continue
			}
			if pri != out.Priority() {
				out.Pri = &pri
			}
		}
		ref := ""
		switch m.Kind {
		case contract.KindAsk:
			ref = m.ID
		case contract.KindClose:
			ref = m.ReplyTo
		}
		body, _ := json.Marshal(out)
		del := store.Delivery{Device: d.AID, MsgID: m.ID, Kind: out.Kind, Ref: ref, Body: body, CKey: r.CKey, NextAt: r.HoldUntil}
		if d.Has(contract.FeatPull) {
			del.State = "pull"
		}
		if r.CKey != "" {
			_, err = c.st.EnqueueCoalesced(del, r.Every)
		} else {
			err = c.st.Enqueue(del)
		}
		if err != nil {
			return n, err
		}
		wake := r.Wake && c.Waker != nil && Wakeable(d)
		if c.ringFor(d, m, out, r, sp, rs, wake) {
			wake = false // the ring replaces the wake (sent if the ring does not go)
		}
		if wake {
			c.Waker(d, Wake{Msg: m.ID, At: max(now(), r.HoldUntil), Urgent: sp.ev.Class == routing.Decisions})
		}
		n++
	}
	n += c.deliverPeers(m, sp, pol)
	c.kickOutbox()
	return n, nil
}

// urgentGate applies the limit of urgent messages per thread once per
// message, for the first receiver that would get it urgently.
type urgentGate struct {
	c       *Core
	thread  string
	checked bool
	ok      bool
}

func (u *urgentGate) allow() bool {
	if !u.checked {
		u.checked, u.ok = true, u.c.allowUrgent(u.thread)
	}
	return u.ok
}

// applyRoute gives a copy of m the priority the route sets, or marks a
// request as quiet.
func applyRoute(m contract.Message, r routing.Route, ev routing.Event, urgent *urgentGate) contract.Message {
	switch m.Kind {
	case contract.KindAsk:
		if r.Quiet && m.Ask != nil {
			a := *m.Ask
			a.Quiet = true
			m.Ask = &a
		}
	case contract.KindNotice, contract.KindText, contract.KindResult:
		pri := r.Pri
		// Notices passed the urgent limit when they were made.
		if pri == contract.PriUrgent && ev.Class != routing.Decisions && ev.Class != routing.Notices && !urgent.allow() {
			pri = contract.PriNormal
		}
		m.Pri = &pri
	}
	return m
}

// fanout queues m for the devices (all, or onlyTo) without the routing
// policy: closes, read marks and replies to one device.
func (c *Core) fanout(m contract.Message, onlyTo map[string]bool) (int, error) {
	return c.deliver(m, spec{onlyTo: onlyTo})
}

// sendDigests sends each card whose budget window ended with messages held
// back one notice that counts them.
func (c *Core) sendDigests() {
	for _, d := range c.budgets.Due(now()) {
		text := fmt.Sprintf(c.t("%d updates", "%d 条更新"), d.Count)
		if d.Agent != "" {
			text = fmt.Sprintf(c.t("%d updates from %s", "%[2]s 有 %[1]d 条更新"), d.Count, d.Agent)
		}
		c.tellPri(d.Device, c.cfg.Thread, text, contract.PriNormal)
	}
}

// taskEvent is the routing event of a message about a task.
func (c *Core) taskEvent(t store.Task, class, ev string) routing.Event {
	took := now() - t.Created
	if t.Created == 0 {
		took = 0
	}
	return routing.Event{Class: class, Ev: ev, Thread: t.Thread, App: t.App, TaskID: t.ID, TaskFrom: t.From, TaskTook: took}
}

// taskObject is the task object of contract 1.1 for messages about t.
func (c *Core) taskObject(t store.Task) *contract.Task {
	o := &contract.Task{Title: contract.Clip(c.titleOf(t), contract.MaxTitleBytes), App: t.App, From: t.Origin,
		Host: contract.Clip(c.cfg.Name, contract.MaxNameBytes), Started: t.Created, After: t.After}
	if t.Session != "" {
		// 1.2: for receivers with the feature session (contract.Shape).
		o.Session, o.Turn, o.Origin = t.Session, t.Turn, t.PromptOrigin
		if o.Origin == "" {
			o.Origin = contract.OriginOwner
		}
		if o.Origin == contract.OriginOwner {
			o.Prompt = t.Prompt
		}
	}
	// 1.3: for receivers with the feature subtasks (contract.Shape).
	o.Parent, o.Ref, o.ParentTitle = t.Parent, t.Ref, c.parentTitle(t)
	if o.Ref == "" {
		o.Ref = c.ref(t.Session)
	}
	return o
}

func (c *Core) titleOf(t store.Task) string {
	if t.Title != "" {
		return t.Title
	}
	return firstLine(t.Text)
}

func (c *Core) agentOf(t store.Task) string {
	if t.Agent != "" {
		return t.Agent
	}
	if a := c.agent(""); a != "" {
		return a
	}
	return "Agent"
}

// statusNotice is the card subset: what a device without the feature
// status receives for a status: "Started: <title>" and, when progress
// reaches it, "<agent> 3/5: <step>", both silent.
func (c *Core) statusNotice(t store.Task) func(contract.Message, store.Device) (contract.Message, bool) {
	return func(m contract.Message, d store.Device) (contract.Message, bool) {
		st := m.Status
		if st == nil {
			return m, false
		}
		var text string
		switch st.Ev {
		case contract.EvStarted:
			title := c.titleOf(t)
			if d.Kind == contract.DeviceCard && !c.Policy().CardTitles(t.Thread) {
				title = c.agentOf(t)
			}
			text = c.t("Started: ", "已开始：") + title
		case contract.EvMilestone, contract.EvStep:
			if st.Step == "" {
				return m, false
			}
			text = c.agentOf(t) + ": " + st.Step
			if st.Of > 0 {
				text = fmt.Sprintf("%s %d/%d: %s", c.agentOf(t), st.N, st.Of, st.Step)
			}
		default:
			return m, false
		}
		pri := contract.PriSilent
		return contract.Message{ID: m.ID, Kind: contract.KindNotice, At: m.At, Thread: m.Thread, Agent: m.Agent,
			Pri: &pri, Text: text, Task: m.Task}, true
	}
}
