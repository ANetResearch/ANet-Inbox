package core

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file starts work on another of the owner's computers from this one
// (contract 1.3, "Run on" in the owner's application): it reads the
// projects of a computer whose device group this Inbox joined, with the
// query projects, and starts a task there with task.op "new", optionally
// in one of those projects. Both are what a device of 1.3 with the feature
// start sends; the other computer's Inbox answers from its own registration
// of ANet One and decides as for any desktop of its group (unknown_project,
// unknown_role, not_owner). Computers that joined this Inbox (via device)
// and collaborators' computers are not reached this way.
//
// Whether a computer starts work in projects is read from its answer to
// hello (contract 1.3 and the feature start), kept here and asked again
// after an hour, or after ten minutes while it does not.

const (
	upstreamInfoPrefix = "upstream-inbox:"
	// infoFresh is how long a computer's declaration of start is trusted.
	infoFresh = 3600
	// infoRecheck is how long a computer that does not start work in
	// projects is believed before it is asked again (it may be upgraded).
	infoRecheck = 600
	// runOnBudget bounds a read of projects or a start, hello included.
	runOnBudget = 20 * time.Second
)

// UpstreamInfo is what an upstream Inbox said of itself in its last answer
// to hello (or to the pairing).
type UpstreamInfo struct {
	Name     string   `json:"name,omitempty"`
	Version  string   `json:"version,omitempty"`
	Contract string   `json:"contract"`
	Features []string `json:"features"`
	At       int64    `json:"at"`
}

// starts reports whether the Inbox starts tasks in projects (1.3, start).
func (u UpstreamInfo) starts() bool {
	return u.Contract != "" && contract.AtLeast(u.Contract, "1.3") && slices.Contains(u.Features, contract.FeatStart)
}

func upstreamInfoKey(aid string) string { return upstreamInfoPrefix + aid }

// recordUpstreamInfo keeps what an upstream said of itself.
func (c *Core) recordUpstreamInfo(aid string, info UpstreamInfo) {
	info.At = now()
	if info.Features == nil {
		info.Features = []string{}
	}
	b, _ := json.Marshal(info)
	c.st.Set(upstreamInfoKey(aid), string(b))
}

// recordHello keeps the upstream's answer to hello.
func (c *Core) recordHello(aid string, raw json.RawMessage) {
	var h struct {
		Inbox InboxInfo `json:"inbox"`
	}
	if json.Unmarshal(raw, &h) != nil || h.Inbox.Contract == "" {
		return
	}
	c.recordUpstreamInfo(aid, UpstreamInfo{Name: h.Inbox.Name, Version: h.Inbox.Version, Contract: h.Inbox.Contract, Features: h.Inbox.Features})
}

func (c *Core) cachedUpstreamInfo(aid string) (UpstreamInfo, bool) {
	var info UpstreamInfo
	s := c.st.Get(upstreamInfoKey(aid))
	if s == "" || json.Unmarshal([]byte(s), &info) != nil {
		return UpstreamInfo{}, false
	}
	return info, true
}

// upstreamInfo returns what an upstream declares, asking it with hello when
// what is kept here is missing or old.
func (c *Core) upstreamInfo(ctx context.Context, aid string) (UpstreamInfo, error) {
	if info, ok := c.cachedUpstreamInfo(aid); ok {
		age := now() - info.At
		if (info.starts() && age < infoFresh) || (!info.starts() && age < infoRecheck) {
			return info, nil
		}
	}
	if _, err := c.HelloUpstream(ctx, aid, nil); err != nil {
		err = refusal(err)
		if errCode(err) == "bad_op" {
			// An Inbox of contract 1.0 does not know hello.
			c.recordUpstreamInfo(aid, UpstreamInfo{Contract: "1.0"})
			info, _ := c.cachedUpstreamInfo(aid)
			return info, nil
		}
		return UpstreamInfo{}, err
	}
	info, ok := c.cachedUpstreamInfo(aid)
	if !ok {
		return UpstreamInfo{}, fail("bad_reply", "the Inbox's answer to hello is not readable")
	}
	return info, nil
}

func errCode(err error) string {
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

// runOnComputer finds a computer whose device group this Inbox joined, by
// AID or by name.
func (c *Core) runOnComputer(name string) (Computer, error) {
	name = strings.TrimSpace(name)
	if ups, err := c.st.Upstreams(); err == nil {
		for _, u := range ups {
			if u.Peer && (u.AID == name || strings.EqualFold(u.Name, name)) {
				return Computer{}, fail(contract.ReasonNotOwner, "%s belongs to another person; tasks are given to it within that person's grant", u.Name)
			}
		}
	}
	x, ok := c.computer(name)
	if !ok {
		return Computer{}, fail("unknown_computer", "%s is not one of the owner's computers known here", name)
	}
	if x.Via != "upstream" {
		return Computer{}, fail("not_supported", "%s joined this Inbox; work is started on a computer whose Inbox this one joined: join the Inbox on %s from here (Add a computer), or start the task on %s", x.Name, x.Name, x.Name)
	}
	return x, nil
}

func notStarting(x Computer, info UpstreamInfo) error {
	return fail("not_supported", "the Inbox on %s (contract %s) does not start tasks in projects: it needs ANet Inbox 0.4 or later", x.Name, info.Contract)
}

// ComputerProjects is what another computer offers to start work in.
type ComputerProjects struct {
	Computer Computer `json:"computer"`
	Version  string   `json:"version,omitempty"` // the other Inbox's version
	Contract string   `json:"contract"`
	Features []string `json:"features"`
	contract.ProjectsReply
}

// ComputerProjects reads the projects of another of the owner's computers:
// the projects its ANet One opened within 30 days and its folder ANet
// Tasks, with its agent roles.
func (c *Core) ComputerProjects(ctx context.Context, name string) (ComputerProjects, error) {
	x, err := c.runOnComputer(name)
	if err != nil {
		return ComputerProjects{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, runOnBudget)
	defer cancel()
	info, err := c.upstreamInfo(ctx, x.AID)
	if err != nil {
		return ComputerProjects{}, err
	}
	if !info.starts() {
		return ComputerProjects{}, notStarting(x, info)
	}
	raw, err := c.QueryUpstream(ctx, x.AID, contract.Query{Op: "projects"})
	if err != nil {
		err = refusal(err)
		if errCode(err) == "bad_op" {
			// The computer no longer answers the query (an older version).
			c.st.Delete(upstreamInfoKey(x.AID))
			return ComputerProjects{}, notStarting(x, info)
		}
		return ComputerProjects{}, err
	}
	out := ComputerProjects{Computer: x, Version: info.Version, Contract: info.Contract, Features: info.Features}
	if json.Unmarshal(raw, &out.ProjectsReply) != nil {
		return ComputerProjects{}, fail("bad_reply", "the projects of %s are not readable", x.Name)
	}
	if out.Projects == nil {
		out.Projects = []contract.Project{}
	}
	if out.Roles == nil {
		out.Roles = []contract.Role{}
	}
	return out, nil
}

// ComputerTaskRequest is a task the owner starts on another computer.
type ComputerTaskRequest struct {
	Computer string `json:"computer"`          // the computer's AID or name
	Text     string `json:"text"`              // the instruction
	Project  string `json:"project,omitempty"` // a project of ComputerProjects; "" for the folder ANet Tasks
	Role     string `json:"role,omitempty"`    // an agent role of ComputerProjects
	Title    string `json:"title,omitempty"`   // defaults to the text's first line
}

// ComputerTask is the outcome of a start on another computer.
type ComputerTask struct {
	ID       string   `json:"id"` // the message, and the task's id on the other computer
	Computer Computer `json:"computer"`
	// State: accepted (the other computer started the task), refused (it
	// did not; Reason gives its code), queued (it did not answer in time:
	// the message is sent again until it does, and its answer is recorded
	// with the computer's tasks).
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// StartOnComputer starts a task on another of the owner's computers.
func (c *Core) StartOnComputer(ctx context.Context, r ComputerTaskRequest) (ComputerTask, error) {
	text := strings.TrimSpace(r.Text)
	if text == "" {
		return ComputerTask{}, fail("bad_text", "a task needs text")
	}
	if r.Project != "" && !contract.ValidToken(r.Project, contract.MaxTokenBytes) {
		return ComputerTask{}, fail("bad_project", "project is a key of the computer's projects")
	}
	if r.Role != "" && !contract.ValidToken(r.Role, contract.MaxTokenBytes) {
		return ComputerTask{}, fail("bad_role", "role is a key of the computer's roles")
	}
	x, err := c.runOnComputer(r.Computer)
	if err != nil {
		return ComputerTask{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, runOnBudget)
	defer cancel()
	info, err := c.upstreamInfo(ctx, x.AID)
	if err != nil {
		return ComputerTask{}, err
	}
	if !info.starts() {
		return ComputerTask{}, notStarting(x, info)
	}
	title := contract.Clip(firstLine(r.Title), contract.MaxTitleBytes)
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindTask, At: now(), Text: text,
		Task: &contract.Task{Op: contract.OpNew, Project: r.Project, Role: r.Role, Title: title}}
	if err := contract.Validate(&m); err != nil {
		return ComputerTask{}, err
	}
	body, _ := json.Marshal(m)
	if len(body) > maxCallArgs {
		return ComputerTask{}, fail("too_large", "the task is %d bytes; message.send/1 takes at most %d", len(body), maxCallArgs)
	}
	if title == "" {
		title = contract.Clip(firstLine(text), contract.MaxTitleBytes)
	}
	// The task is known here at once, waiting for the computer's answer.
	c.st.PutRemote(x.AID, m, "sent")
	c.st.PutRemoteTask(store.RemoteTask{Inbox: x.AID, ID: m.ID, Title: title, From: c.cfg.Name, State: "queued", Started: now()})
	c.st.Audit(m.ID, "task_sent", map[string]any{"to": x.AID, "name": x.Name, "project": r.Project, "role": r.Role})
	out := ComputerTask{ID: m.ID, Computer: x}
	defer c.bumpPanel()

	raw, err := c.call(ctx, x.AID, contract.CapMessage, m)
	if err != nil {
		reason := errCode(refusal(err))
		if errCode(err) == "refused" && permanent(err.Error()) {
			c.refusedOnComputer(x, m.ID, reason, err.Error())
			out.State, out.Reason, out.Message = "refused", reason, err.Error()
			return out, nil
		}
		// Not answered in time: the outbox sends the same message until the
		// computer answers; it starts the task once (the id is the same).
		if err := c.st.Enqueue(store.Delivery{Device: x.AID, MsgID: m.ID, Kind: contract.KindTask, Ref: m.ID, Body: body}); err != nil {
			return out, err
		}
		c.kickOutbox()
		c.logf("task %s for %s: queued (%v)", m.ID, x.Name, err)
		out.State, out.Message = "queued", err.Error()
		return out, nil
	}
	var ack contract.Ack
	json.Unmarshal(raw, &ack)
	if ack.Task == "accepted" {
		c.st.SetRemote(x.AID, m.ID, "delivered", string(raw))
		c.logf("task %s started on %s: %s", m.ID, x.Name, contract.Clip(title, 80))
		out.State = "accepted"
		return out, nil
	}
	reason := ack.Reason
	if reason == "" {
		reason = "refused"
	}
	c.st.SetRemote(x.AID, m.ID, "refused", string(raw))
	c.refusedOnComputer(x, m.ID, reason, "")
	out.State, out.Reason = "refused", reason
	return out, nil
}

// permanent reports whether a failed call cannot succeed when repeated.
func permanent(reason string) bool {
	return slices.ContainsFunc(permanentReasons, func(p string) bool { return strings.Contains(reason, p) })
}

// refusedOnComputer ends the task this computer started on another one,
// as known here, when that computer did not accept it.
func (c *Core) refusedOnComputer(x Computer, id, reason, detail string) {
	if detail != "" {
		v, _ := json.Marshal(map[string]string{"error": detail})
		c.st.SetRemote(x.AID, id, "refused", string(v))
	}
	c.st.PutRemoteTask(store.RemoteTask{Inbox: x.AID, ID: id, State: "failed",
		Result: c.t(x.Name+" did not accept the task: "+reason, x.Name+" 未接受此任务："+reason)})
	c.logf("task %s refused by %s: %s", id, x.Name, reason)
}

// settleStarted ends a task started on another computer (StartOnComputer)
// that was queued, once that computer refuses it or it cannot be
// delivered.
func (c *Core) settleStarted(d store.Delivery, reason string) {
	rt, ok, _ := c.st.RemoteTask(d.Device, d.Ref)
	if !ok || rt.State != "queued" {
		return
	}
	u, ok, _ := c.st.Upstream(d.Device)
	if !ok {
		return
	}
	c.refusedOnComputer(Computer{AID: u.AID, Name: u.Name, Via: "upstream"}, d.Ref, reason, "")
}
