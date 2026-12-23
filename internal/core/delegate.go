package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is delegation between the owner's own computers (contract
// 1.3, task.op "delegate"). An agent on computer A (ANet One) gives
// computer B a subtask: A's Inbox sends B's Inbox a task message with the
// hand-over briefing (at most 12 KiB), the project, the role and whether
// the agent wants the result. B accepts only from a computer of the
// owner's own device group (an Inbox this one is a member of, or a desktop
// of this Inbox's group), and only when the switch "accept work from
// agents on A" is on for A; it is off by default. B's task counts as work
// without the owner present: its requests follow B's away rules and reach
// the owner's devices with both titles. A delegated task does not delegate
// again (one hop). B sends the task's progress and its result back to A
// with reply_to naming the delegation. When B cannot be reached, the
// message waits; a delegation B has not accepted within 24 hours ends as
// unstarted.

const (
	sourceDelegate = "delegate"
	acceptPrefix   = "accept-work:"
	// MaxOpenDelegated is how many open subtasks one computer may have
	// delegated to this one.
	MaxOpenDelegated = 8
	// delegateGiveUp is how long a delegation may wait to be accepted.
	delegateGiveUp = 24 * 3600
	// delegateRetry is the delay before a delegation that could not be
	// handed over is sent again.
	delegateRetry = 3600
)

// Computer is another of the owner's computers: an Inbox this one is a
// member of (via upstream), or a desktop of this Inbox's group (via
// device).
type Computer struct {
	AID    string `json:"aid"`
	Name   string `json:"name"`
	Via    string `json:"via"`    // upstream or device
	Accept bool   `json:"accept"` // this computer accepts work from agents on it
	// Takes: the computer may be given subtasks (a desktop that declared
	// delegate; an upstream is assumed to, and refuses if it does not).
	Takes    bool  `json:"takes"`
	LastSeen int64 `json:"last_seen,omitempty"`
}

// Computers lists the owner's other computers.
func (c *Core) Computers() ([]Computer, error) {
	out := []Computer{}
	seen := map[string]bool{}
	ups, err := c.st.Upstreams()
	if err != nil {
		return nil, err
	}
	for _, u := range ups {
		if u.Peer || seen[u.AID] {
			continue
		}
		seen[u.AID] = true
		out = append(out, Computer{AID: u.AID, Name: u.Name, Via: "upstream", Accept: c.acceptsWork(u.AID), Takes: true})
	}
	devs, err := c.st.Devices()
	if err != nil {
		return nil, err
	}
	for _, d := range devs {
		if d.Kind != contract.DeviceDesktop || d.AID == c.self || seen[d.AID] {
			continue
		}
		seen[d.AID] = true
		out = append(out, Computer{AID: d.AID, Name: d.Name, Via: "device", Accept: c.acceptsWork(d.AID), LastSeen: d.LastSeen,
			Takes: d.Contract != "" && contract.AtLeast(d.Contract, "1.3") && d.Has(contract.FeatDelegate)})
	}
	return out, nil
}

// computer finds one of the owner's computers by AID or by name.
func (c *Core) computer(name string) (Computer, bool) {
	cs, _ := c.Computers()
	for _, x := range cs {
		if x.AID == name {
			return x, true
		}
	}
	for _, x := range cs {
		if strings.EqualFold(x.Name, name) {
			return x, true
		}
	}
	return Computer{}, false
}

func (c *Core) acceptsWork(aid string) bool { return c.st.Get(acceptPrefix+aid) == "1" }

// SetAcceptWork turns the switch "accept work from agents on <computer>"
// on or off.
func (c *Core) SetAcceptWork(name string, on bool) (Computer, error) {
	x, ok := c.computer(name)
	if !ok {
		return Computer{}, fail("unknown_computer", "%s is not one of the owner's computers known here", name)
	}
	if on {
		c.st.Set(acceptPrefix+x.AID, "1")
	} else {
		c.st.Delete(acceptPrefix + x.AID)
	}
	x.Accept = on
	c.st.Audit(x.AID, "accept_work", map[string]any{"on": on, "name": x.Name})
	c.logf("work from agents on %s: %s", x.Name, map[bool]string{true: "accepted", false: "not accepted"}[on])
	return x, nil
}

// forgetAcceptWork turns the switch for a computer off when it is no
// longer one of the owner's computers known here (its device or its
// upstream was removed), so that a computer paired again starts with the
// default, off.
func (c *Core) forgetAcceptWork(aid string) {
	if !c.acceptsWork(aid) {
		return
	}
	if _, ok := c.computer(aid); ok {
		return
	}
	c.st.Delete(acceptPrefix + aid)
	c.st.Audit(aid, "accept_work", map[string]any{"on": false, "removed": true})
	c.logf("work from agents on %s: not accepted (the computer was removed)", short(aid))
}

// ------------------------------------------------------------- sending

// DelegateRequest is an agent's subtask for another computer (from ANet
// One, for CreateSession with a computer).
type DelegateRequest struct {
	ID       string  `json:"id,omitempty"` // the caller's id for the delegation; a repeated request with it changes nothing
	Computer string  `json:"computer"`     // the computer's AID or name
	Title    string  `json:"title,omitempty"`
	Brief    string  `json:"brief"`
	Project  string  `json:"project,omitempty"`
	Role     string  `json:"role,omitempty"`
	Notify   *bool   `json:"notify,omitempty"`
	Parent   string  `json:"parent,omitempty"`  // the delegating task here
	Session  *OneRef `json:"session,omitempty"` // the delegating session of ANet One
}

// Delegate sends a subtask to another of the owner's computers.
func (c *Core) Delegate(r DelegateRequest) (store.Delegation, error) {
	x, ok := c.computer(r.Computer)
	if !ok {
		return store.Delegation{}, fail("unknown_computer", "%s is not one of the owner's computers known here", r.Computer)
	}
	if !x.Takes {
		return store.Delegation{}, fail("not_supported", "the Inbox on %s has not declared that it takes subtasks: it needs ANet Inbox 0.4 or later, which declares it when it starts", x.Name)
	}
	brief := strings.TrimSpace(c.mask(r.Brief))
	if brief == "" {
		return store.Delegation{}, fail("bad_brief", "a delegation needs a brief")
	}
	if len(brief) > contract.MaxBriefBytes {
		return store.Delegation{}, fail("too_large", "the brief is at most %d bytes", contract.MaxBriefBytes)
	}
	if r.ID != "" {
		if !contract.ValidToken(r.ID, contract.MaxIDLen) {
			return store.Delegation{}, fail("bad_id", "id must be 1–%d characters of [A-Za-z0-9._:-]", contract.MaxIDLen)
		}
		if d, ok, _ := c.st.Delegation(r.ID); ok {
			return d, nil
		}
	}
	// The rule of one hop is checked on the delegating task or session,
	// so a delegation names one of them, and a session must be known here.
	if r.Parent == "" && r.Session == nil {
		return store.Delegation{}, fail("bad_session", "a delegation names the delegating task (parent) or session")
	}
	parentSession := ""
	if r.Session != nil {
		if !r.Session.valid() {
			return store.Delegation{}, fail("bad_session", "session names a session of ANet One")
		}
		parentSession = c.oneKeyOf(*r.Session)
		if _, ok, _ := c.st.Session(parentSession); !ok {
			return store.Delegation{}, fail("bad_session", "the session %s/%s is not known here; publish it with POST /v1/one/sessions first", r.Session.Workspace, r.Session.Session)
		}
	}
	var parent store.Task
	if r.Parent != "" {
		t, ok, _ := c.st.Task(r.Parent)
		if !ok {
			return store.Delegation{}, fail("unknown_task", "no task %s", r.Parent)
		}
		parent = t
		if parentSession == "" {
			parentSession = t.Session
		}
	}
	if (r.Parent != "" && c.delegatedTask(r.Parent)) || c.delegatedChain(parentSession) {
		return store.Delegation{}, fail(contract.ReasonOneHop, "work delegated from another computer does not delegate again")
	}
	title := contract.Clip(firstLine(c.mask(r.Title)), contract.MaxTitleBytes)
	if title == "" {
		title = contract.Clip(firstLine(brief), contract.MaxTitleBytes)
	}
	id := r.ID
	if id == "" {
		id = contract.NewID("d-")
	}
	notify := r.Notify == nil || *r.Notify
	task := &contract.Task{Op: contract.OpDelegate, Title: title, Brief: brief, Project: r.Project, Role: r.Role, Notify: &notify,
		Parent: parent.ID, Ref: c.ref(parentSession)}
	if parent.ID != "" {
		task.ParentTitle = contract.Clip(c.titleOf(parent), contract.MaxTitleBytes)
	}
	m := contract.Message{ID: id, Kind: contract.KindTask, At: now(), Thread: oneThread, Text: title, Task: task}
	if err := contract.Validate(&m); err != nil {
		return store.Delegation{}, err
	}
	body, _ := json.Marshal(m)
	if len(body) > maxCallArgs {
		return store.Delegation{}, fail("too_large", "the delegation is %d bytes; message.send/1 takes at most %d", len(body), maxCallArgs)
	}
	h := sha256.Sum256([]byte(brief))
	d := store.Delegation{ID: id, Target: x.AID, Title: title, BriefHash: hex.EncodeToString(h[:16]), Project: r.Project, Role: r.Role,
		Notify: notify, ParentTask: parent.ID, ParentSession: parentSession, State: "sent", Body: string(body)}
	fresh, err := c.st.PutDelegation(d)
	if err != nil {
		return d, err
	}
	if !fresh {
		d, _, _ = c.st.Delegation(id)
		return d, nil
	}
	if err := c.st.Enqueue(store.Delivery{Device: x.AID, MsgID: id, Kind: contract.KindTask, Ref: id, Body: body}); err != nil {
		return d, err
	}
	c.st.Audit(id, "delegated", map[string]any{"to": x.AID, "name": x.Name, "project": r.Project, "role": r.Role, "parent": parent.ID, "brief_hash": d.BriefHash})
	c.logf("delegation %s to %s: %s", id, x.Name, contract.Clip(title, 80))
	c.kickOutbox()
	c.delegationSignal(parentSession)
	d, _, _ = c.st.Delegation(id)
	return d, nil
}

// maxCallArgs is the daemon's limit of the arguments of message.send/1.
const maxCallArgs = 16 << 10

// settleDelegation records the other computer's answer to a delegation
// (its acknowledgement: accepted, or refused with a reason), or a hand-over
// that failed: a refusal ends the delegation; anything else is tried again
// until the delegation gives up after 24 hours.
func (c *Core) settleDelegation(dl store.Delivery, observed []byte, failed string) {
	if dl.Kind != contract.KindTask {
		return
	}
	d, ok, _ := c.st.Delegation(dl.MsgID)
	if !ok || d.Target != dl.Device {
		return
	}
	if failed != "" {
		permanent := false
		for _, p := range permanentReasons {
			if strings.Contains(failed, p) {
				permanent = true
			}
		}
		if !permanent && now()-d.Created < delegateGiveUp {
			if d.State == "sent" {
				c.st.Enqueue(store.Delivery{Device: d.Target, MsgID: d.ID, Kind: contract.KindTask, Ref: d.ID, Body: []byte(d.Body), NextAt: now() + delegateRetry})
			}
			return
		}
		c.updateDelegation(d.ID, func(x *store.Delegation) bool {
			if x.State != "sent" {
				return false
			}
			x.State, x.Reason = "refused", contract.Clip(failed, 200)
			if !permanent {
				x.State, x.Reason = "unstarted", "unreachable"
			}
			return true
		})
		return
	}
	var ack contract.Ack
	json.Unmarshal(observed, &ack)
	c.updateDelegation(d.ID, func(x *store.Delegation) bool {
		if x.State != "sent" {
			return false
		}
		switch ack.Task {
		case "accepted":
			x.State, x.RemoteTask = "accepted", ack.TaskID
			if x.RemoteTask == "" {
				x.RemoteTask = x.ID
			}
		default:
			x.State, x.Reason = "refused", ack.Reason
			if x.Reason == "" {
				x.Reason = "refused"
			}
		}
		return true
	})
}

// delegationProgress records what the other computer reports of a
// delegated task: its progress, and its result.
func (c *Core) delegationProgress(from string, m contract.Message) bool {
	if m.ReplyTo == "" || (m.Kind != contract.KindStatus && m.Kind != contract.KindResult) {
		return false
	}
	d, ok, _ := c.st.Delegation(m.ReplyTo)
	if !ok || d.Target != from {
		return false
	}
	c.updateDelegation(d.ID, func(x *store.Delegation) bool {
		switch {
		case m.Kind == contract.KindResult && m.Result != nil:
			if x.State == m.Result.State && x.Result == m.Text {
				return false
			}
			x.State, x.Result = m.Result.State, contract.Clip(m.Text, contract.MaxTextRunes*4)
			if x.RemoteTask == "" {
				x.RemoteTask = x.ID
			}
		case m.Kind == contract.KindStatus && m.Status != nil && !x.Ended():
			step := m.Status.Step
			if x.State == "accepted" && x.Step == step {
				return false
			}
			x.State, x.Step = "accepted", step
		default:
			return false
		}
		return true
	})
	return true
}

func (c *Core) updateDelegation(id string, fn func(*store.Delegation) bool) {
	d, changed, err := c.st.UpdateDelegation(id, fn)
	if err != nil {
		c.logf("delegation %s: %v", id, err)
		return
	}
	if changed {
		c.st.Audit(id, "delegation_"+d.State, map[string]any{"reason": d.Reason})
		c.logf("delegation %s: %s %s", id, d.State, d.Reason)
		c.delegationSignal(d.ParentSession)
	}
}

// expireDelegations ends the delegations not accepted within 24 hours.
func (c *Core) expireDelegations() {
	ds, err := c.st.StaleDelegations(now() - delegateGiveUp)
	if err != nil {
		return
	}
	for _, d := range ds {
		c.st.CancelDelivery(d.ID, d.Target)
		c.updateDelegation(d.ID, func(x *store.Delegation) bool {
			if x.State != "sent" {
				return false
			}
			x.State, x.Reason = "unstarted", "unreachable"
			return true
		})
	}
}

// delegationSignal wakes those waiting for delegations, and the waiting
// reads of the parent session (its children changed).
func (c *Core) delegationSignal(parentSession string) {
	c.mu.Lock()
	close(c.delegSig)
	c.delegSig = make(chan struct{})
	c.mu.Unlock()
	if parentSession != "" {
		c.sessionChanged(parentSession)
	}
}

// DelegationsReply is the answer of the delegations ANet One reads.
type DelegationsReply struct {
	Delegations []store.Delegation `json:"delegations"`
	Rev         int64              `json:"rev"` // the cursor for the next read
	More        bool               `json:"more"`
}

// WaitDelegations returns the delegations changed after the revision
// since, waiting up to wait for a change.
func (c *Core) WaitDelegations(ctx context.Context, since int64, limit int, wait time.Duration) (DelegationsReply, error) {
	deadline := time.Now().Add(wait)
	for {
		c.mu.Lock()
		sig := c.delegSig
		c.mu.Unlock()
		ds, more, err := c.st.Delegations(since, limit)
		if err != nil {
			return DelegationsReply{}, err
		}
		left := time.Until(deadline)
		if len(ds) > 0 || left <= 0 {
			rev := c.st.DelegationRev()
			if more && len(ds) > 0 {
				rev = ds[len(ds)-1].Rev
			}
			return DelegationsReply{Delegations: ds, Rev: rev, More: more}, nil
		}
		select {
		case <-sig:
		case <-time.After(left):
		case <-ctx.Done():
			return DelegationsReply{Delegations: []store.Delegation{}, Rev: since}, nil
		}
	}
}

// Delegation returns one delegation.
func (c *Core) Delegation(id string) (store.Delegation, error) {
	d, ok, err := c.st.Delegation(id)
	if err != nil {
		return d, err
	}
	if !ok {
		return d, fail(contract.ReasonUnknown, "no delegation %s", id)
	}
	return d, nil
}

// CancelDelegation asks the other computer to cancel a delegated task; a
// delegation not yet accepted ends here at once.
func (c *Core) CancelDelegation(id string) (store.Delegation, error) {
	d, err := c.Delegation(id)
	if err != nil {
		return d, err
	}
	if d.Ended() {
		return d, fail(contract.ReasonTaskEnded, "the delegation %s has ended (%s)", id, d.State)
	}
	if d.State == "sent" {
		c.st.CancelDelivery(d.ID, d.Target)
	}
	m := contract.Message{ID: contract.NewID("x-"), Kind: contract.KindTask, At: now(), ReplyTo: id, Task: &contract.Task{Op: contract.OpCancel}}
	body, _ := json.Marshal(m)
	if err := c.st.Enqueue(store.Delivery{Device: d.Target, MsgID: m.ID, Kind: contract.KindTask, Ref: m.ID, Body: body}); err != nil {
		return d, err
	}
	c.kickOutbox()
	if d.State == "sent" {
		c.updateDelegation(id, func(x *store.Delegation) bool {
			x.State, x.Reason = "cancelled", "cancelled before it was accepted"
			return true
		})
	}
	return c.Delegation(id)
}

// ------------------------------------------------------------- receiving

// acceptDelegate handles task.op "delegate" from another of the owner's
// computers (from: its AID; name: its name here).
func (c *Core) acceptDelegate(from, name string, m contract.Message) contract.Ack {
	ack := contract.Ack{ID: m.ID, State: "delivered", Task: "refused"}
	refuse := func(reason string) contract.Ack {
		ack.Reason = reason
		c.st.Audit(m.ID, "delegation_refused", map[string]any{"from": from, "reason": reason})
		return ack
	}
	if !c.acceptsWork(from) {
		return refuse(contract.ReasonDelegationOff)
	}
	if t, ok, _ := c.st.Task(m.ID); ok {
		if t.Source == sourceDelegate && t.From == from {
			ack.Task, ack.Reason, ack.TaskID = "accepted", "", t.ID // the same delegation again
			return ack
		}
		return refuse("duplicate")
	}
	if c.st.OpenFrom(sourceDelegate, from) >= MaxOpenDelegated {
		return refuse(contract.ReasonTooMany)
	}
	tk := m.Task
	if tk.Parent == "" && tk.Ref == "" {
		// The sender checks one hop on the delegating task or session; a
		// delegation that names neither cannot have been checked.
		return refuse(contract.ReasonOneHop)
	}
	if reason := c.checkWork(tk.Project, tk.Role); reason != "" {
		return refuse(reason)
	}
	title := contract.Clip(firstLine(c.mask(tk.Title)), contract.MaxTitleBytes)
	if title == "" {
		title = contract.Clip(firstLine(c.mask(m.Text)), contract.MaxTitleBytes)
	}
	if title == "" {
		title = contract.Clip(firstLine(c.mask(tk.Brief)), contract.MaxTitleBytes)
	}
	thread := m.Thread
	if thread == "" {
		thread = c.cfg.Thread
	}
	t := store.Task{ID: m.ID, Thread: thread, From: from, Text: c.mask(tk.Brief), Title: title, State: "open", Origin: name, Source: sourceDelegate,
		Headless: true, ParentTitle: contract.Clip(tk.ParentTitle, contract.MaxTitleBytes), Project: tk.Project, Role: tk.Role,
		NoNotify: tk.Notify != nil && !*tk.Notify}
	if c.oneRegistered() {
		t.Route, t.App = routeOne, contract.AppANetOne
	}
	if _, err := c.st.PutTask(t); err != nil {
		return refuse("internal")
	}
	c.st.Audit(m.ID, "delegation_accepted", map[string]any{"from": from, "name": name, "project": t.Project, "role": t.Role, "route": t.Route})
	c.logf("subtask %s from the agents on %s: %s", t.ID, name, contract.Clip(title, 80))
	c.signalTasks()
	ack.Task, ack.Reason, ack.TaskID = "accepted", "", t.ID
	return ack
}

// delegateFrom tells whether a caller may delegate here: a desktop of the
// owner's group, or an Inbox of the owner's this one is a member of. It
// returns the caller's name.
func (c *Core) delegateFrom(caller string) (string, bool) {
	if u, ok, _ := c.st.Upstream(caller); ok {
		return u.Name, !u.Peer
	}
	if d, ok, _ := c.st.Device(caller); ok && d.Kind == contract.DeviceDesktop {
		return d.Name, true
	}
	return "", false
}

// returnDelegated sends a message about a delegated task (its progress, its
// result) to the computer that delegated it, unless the routing policy
// already queued it for that computer. Progress is coalesced to one
// message per ten seconds.
func (c *Core) returnDelegated(t store.Task, m contract.Message) {
	if t.Source != sourceDelegate || t.From == "" {
		return
	}
	if ds, err := c.st.DeliveriesFor(m.ID); err == nil && slices.ContainsFunc(ds, func(d store.Delivery) bool { return d.Device == t.From }) {
		return
	}
	body, _ := json.Marshal(m)
	d := store.Delivery{Device: t.From, MsgID: m.ID, Kind: m.Kind, Body: body}
	var err error
	if m.Kind == contract.KindStatus {
		d.CKey = "delegated:" + t.ID
		_, err = c.st.EnqueueCoalesced(d, 10)
	} else {
		err = c.st.Enqueue(d)
	}
	if err != nil {
		c.logf("return %s to %s: %v", m.ID, short(t.From), err)
		return
	}
	c.kickOutbox()
}
