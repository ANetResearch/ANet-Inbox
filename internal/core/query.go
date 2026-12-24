package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// QueryArgs are the arguments of inbox.query/1.
type QueryArgs = contract.Query

// AgentInfo is one entry of op "agents": a thread and what is happening in it.
type AgentInfo struct {
	Thread string `json:"thread"`
	Name   string `json:"name"`
	State  string `json:"state"` // idle, working (a task is open), waiting (a request is open)
	LastAt int64  `json:"last_at"`
}

// PendingInfo is the result of op "pending".
type PendingInfo struct {
	Asks  []contract.Message `json:"asks"`  // highest risk first, then the earliest expiry
	Tasks []store.Task       `json:"tasks"` // tasks that have not ended, oldest first
}

// DeviceInfo is one entry of op "devices".
type DeviceInfo struct {
	AID      string `json:"aid"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	LastSeen int64  `json:"last_seen"`
}

// maxQueryReply keeps an answer well below the service module's 1 MiB.
const maxQueryReply = 256 << 10

// Query answers inbox.query/1 for a device of the owner.
func (c *Core) Query(caller string, q QueryArgs) (any, error) {
	return c.QueryCtx(context.Background(), caller, q)
}

// QueryCtx is Query for a call that ends with ctx: a waiting read (1.3)
// ends with it.
func (c *Core) QueryCtx(ctx context.Context, caller string, q QueryArgs) (any, error) {
	d, owner, err := c.st.Device(caller)
	if err != nil {
		return nil, err
	}
	if owner && q.Op == "hello" {
		c.st.TouchDevice(caller)
		return c.hello(d, q)
	}
	if !owner {
		if ps := c.peers(caller); len(ps) == 1 && len(ps[0].threads(MayView)) > 0 {
			return c.peerQuery(ps[0], q)
		}
	}
	if !owner || d.Kind == contract.DeviceRegistrar {
		return nil, fail(contract.ReasonNotOwner, "only the owner's devices may query")
	}
	c.st.TouchDevice(caller)
	return c.ownerQuery(ctx, d, q)
}

// ownerQuery answers a query of the owner's device d.
func (c *Core) ownerQuery(ctx context.Context, d store.Device, q QueryArgs) (any, error) {
	switch q.Op {
	case "tasks":
		return c.queryTasks(d, q)
	case "task":
		return c.queryTask(q.ID)
	case "sync":
		return c.sync(d, q.Since)
	case "sessions":
		return c.SessionsLive(ctx, d, q)
	case "session":
		return c.SessionLive(ctx, d, q)
	case "transcript":
		return c.TranscriptLive(ctx, d, q)
	case "presence":
		return c.Presence(d, q)
	case "projects":
		return c.Projects(d)
	case "entry":
		return c.Entry(d, q.Session, q.Seq)
	case "agents":
		threads, err := c.st.Threads(50)
		if err != nil {
			return nil, err
		}
		state := map[string]string{}
		if ts, err := c.st.OpenTasks(); err == nil {
			for _, t := range ts {
				state[t.Thread] = "working"
			}
		}
		if as, err := c.st.PendingAsks(); err == nil {
			for _, a := range as {
				state[a.Msg.Thread] = "waiting"
			}
		}
		out := []AgentInfo{}
		for _, t := range threads {
			st := state[t.Thread]
			if st == "" {
				st = "idle"
			}
			out = append(out, AgentInfo{Thread: t.Thread, Name: c.agent(""), State: st, LastAt: t.LastAt})
		}
		return map[string]any{"agents": out}, nil
	case "pending":
		asks, err := c.st.PendingAsks()
		if err != nil {
			return nil, err
		}
		tasks, err := c.st.OpenTasks()
		if err != nil {
			return nil, err
		}
		p := PendingInfo{Asks: []contract.Message{}, Tasks: tasks}
		for _, a := range asks {
			p.Asks = append(p.Asks, a.Msg)
		}
		if p.Tasks == nil {
			p.Tasks = []store.Task{}
		}
		return p, nil
	case "messages":
		limit := q.Limit
		if limit <= 0 || limit > 50 {
			limit = 50
		}
		ms, err := c.st.MessagesBefore(q.Thread, q.Before, limit)
		if err != nil {
			return nil, err
		}
		// The oldest messages give way when the answer would be too large.
		for len(ms) > 1 {
			if b, _ := json.Marshal(ms); len(b) <= maxQueryReply {
				break
			}
			ms = ms[1:]
		}
		if ms == nil {
			ms = []store.Message{}
		}
		return map[string]any{"messages": ms}, nil
	case "get":
		m, ok, err := c.st.MessageByID(q.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fail(contract.ReasonUnknown, "no message %s", q.ID)
		}
		return m, nil
	case "devices":
		devs, err := c.st.Devices()
		if err != nil {
			return nil, err
		}
		out := []DeviceInfo{}
		for _, d := range devs {
			out = append(out, DeviceInfo{AID: d.AID, Kind: d.Kind, Name: d.Name, LastSeen: d.LastSeen})
		}
		return map[string]any{"devices": out}, nil
	}
	return nil, fail("bad_op", "unknown op %q", q.Op)
}

// Hello is the answer to op hello: what the Inbox implements, and what it
// now records for the device.
type Hello struct {
	Inbox  InboxInfo    `json:"inbox"`
	Device store.Device `json:"device"`
	Time   int64        `json:"time"`
	// Feature ring: the device's ring state, only when it declared ring.
	Ring *contract.RingReport `json:"ring,omitempty"`
}

// InboxInfo describes an Inbox to its devices.
type InboxInfo struct {
	AID      string   `json:"aid"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Contract string   `json:"contract"`
	Features []string `json:"features"`
}

// hello records what a device declares: its contract version, features
// (replacing the declared set, limited to those of the contract), limits
// and name; the highest risk it may allow can only be lowered. A registrar
// declares for the devices it registered.
func (c *Core) hello(caller store.Device, q contract.Query) (any, error) {
	d := caller
	if q.AID != "" && q.AID != caller.AID {
		t, ok, err := c.st.Device(q.AID)
		if err != nil {
			return nil, err
		}
		if !ok || caller.Kind != contract.DeviceRegistrar || t.Via != caller.AID {
			return nil, fail(contract.ReasonNotOwner, "a device declares for itself, a registrar for the devices it registered")
		}
		d = t
	}
	version := d.Contract
	if q.Contract != "" {
		if !contract.ValidToken(q.Contract, 8) || !strings.HasPrefix(q.Contract, "1.") {
			return nil, fail("bad_contract", "contract is a version of contract 1 (1.0 to 1.3)")
		}
		version = q.Contract
	}
	features := d.Features
	if q.Features != nil {
		features = []string{}
		for _, f := range q.Features {
			if slices.Contains(contract.DeviceFeatures, f) && !slices.Contains(features, f) {
				features = append(features, f)
			}
		}
	}
	lim := d.Limits
	maxRisk := d.MaxRisk
	if q.Limits != nil {
		l := *q.Limits
		def := contract.DefaultLimits(d.Kind)
		if l.Text <= 0 || l.Summary < 0 || l.Options < 0 || l.OptionBytes < 0 || l.Detail < 0 || l.Voice < 0 {
			return nil, fail("bad_limits", "limits out of range")
		}
		// As at pairing: no more text than the device kind holds.
		l.Text = min(l.Text, def.Text)
		lim = l
		maxRisk = min(maxRisk, max(l.MaxRisk, 0))
	}
	name := contract.Clip(strings.TrimSpace(q.Name), contract.MaxNameBytes)
	// The feature ring: only the device itself declares it. Declare sets
	// hello_at, which leaves every earlier declaration invalid; one that
	// stays in place is kept valid explicitly.
	row, had, _ := c.st.Ring(d.AID)
	wasValid := ringValid(d, row, had)
	if err := c.st.Declare(d.AID, version, features, lim, maxRisk, name); err != nil {
		return nil, err
	}
	d, _, _ = c.st.Device(d.AID)
	var report *contract.RingReport
	if d.AID == caller.AID {
		report = c.helloRing(d, q, wasValid)
	} else {
		if wasValid && d.Has(contract.FeatRing) {
			c.st.TouchRing(d.AID) // a registrar's hello never changes a declaration
		}
		report = c.ringReport(d)
	}
	c.st.Audit(d.AID, "device_hello", map[string]any{"contract": version, "features": features, "by": caller.AID, "ring": q.Ring != nil})
	return Hello{Inbox: c.inboxInfo(), Device: d, Time: now(), Ring: report}, nil
}

// TaskInfo is a task as the owner's devices see it.
type TaskInfo struct {
	ID       string           `json:"id"`
	Thread   string           `json:"thread"`
	Title    string           `json:"title"`
	Text     string           `json:"text,omitempty"`
	State    string           `json:"state"` // open, claimed, done, failed, cancelled
	App      string           `json:"app,omitempty"`
	Agent    string           `json:"agent,omitempty"`
	From     string           `json:"from,omitempty"`
	After    string           `json:"after,omitempty"`
	Created  int64            `json:"created"`
	Updated  int64            `json:"updated"`
	Progress *contract.Status `json:"progress,omitempty"`
	Result   string           `json:"result,omitempty"`
	Waiting  []string         `json:"waiting,omitempty"` // the open requests of the task
	// Held counts the owner's messages to an ended turn of an interactive
	// session that wait for its next turn ("delivered when the session
	// continues"); StartHeld starts them as a new task instead.
	Held int `json:"held,omitempty"`

	// Contract 1.3, for devices with the feature subtasks: the parent task,
	// the global reference of the task's session, and the project.
	Parent  string `json:"parent,omitempty"`
	Ref     string `json:"ref,omitempty"`
	Project string `json:"project,omitempty"`
}

func (c *Core) taskInfo(t store.Task) TaskInfo {
	ti := TaskInfo{ID: t.ID, Thread: t.Thread, Title: c.titleOf(t), State: t.State, App: t.App, Agent: t.Agent, From: t.Origin,
		After: t.After, Created: t.Created, Updated: t.Updated, Progress: t.Progress, Result: t.Result}
	if t.Text != ti.Title {
		ti.Text = t.Text
	}
	if asks, err := c.st.TaskAsks(t.ID); err == nil {
		for _, a := range asks {
			if a.State == "waiting" {
				ti.Waiting = append(ti.Waiting, a.Msg.ID)
			}
		}
	}
	if t.Ended() {
		ti.Held, _ = c.st.UntakenInputs(t.ID)
	}
	return ti
}

// Tasks lists the tasks the owner sees (not provisional ones): state open
// (not ended, the default), ended or all; updated at or after since.
func (c *Core) Tasks(state string, since int64, limit int) ([]TaskInfo, error) {
	if limit <= 0 || limit > 50 {
		limit = 50
	}
	switch state {
	case "", "open", "ended", "all":
	default:
		return nil, fail("bad_state", "state is open, ended or all")
	}
	ts, err := c.st.Tasks(store.TaskFilter{State: state, Since: since, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := []TaskInfo{}
	for _, t := range ts {
		out = append(out, c.taskInfo(t))
	}
	return out, nil
}

func (c *Core) queryTasks(d store.Device, q contract.Query) (any, error) {
	ts, err := c.Tasks(q.State, q.Since, q.Limit)
	if err != nil {
		return nil, err
	}
	if has13(d, contract.FeatSubtasks) {
		for i := range ts {
			if t, ok, _ := c.st.Task(ts[i].ID); ok {
				ts[i].Parent, ts[i].Ref, ts[i].Project = t.Parent, t.Ref, t.Project
				if ts[i].Ref == "" {
					ts[i].Ref = c.ref(t.Session)
				}
			}
		}
	}
	return map[string]any{"tasks": ts}, nil
}

// TaskDetail is a task with its messages, requests and the owner's texts.
type TaskDetail struct {
	Task     TaskInfo           `json:"task"`
	Messages []store.Message    `json:"messages"` // oldest first
	Asks     []contract.Message `json:"asks"`
	Inputs   []store.Input      `json:"inputs"`
}

// Task returns a task with what belongs to it, within the size of a query
// answer: the oldest messages give way first.
func (c *Core) Task(id string) (TaskDetail, error) {
	t, ok, err := c.st.Task(id)
	if err != nil {
		return TaskDetail{}, err
	}
	if !ok || t.Provisional {
		return TaskDetail{}, fail(contract.ReasonUnknown, "no task %s", id)
	}
	ms, err := c.st.TaskMessages(id, 50)
	if err != nil {
		return TaskDetail{}, err
	}
	td := TaskDetail{Task: c.taskInfo(t), Messages: ms, Asks: []contract.Message{}}
	if td.Messages == nil {
		td.Messages = []store.Message{}
	}
	if asks, err := c.st.TaskAsks(id); err == nil {
		for _, a := range asks {
			td.Asks = append(td.Asks, a.Msg)
		}
	}
	td.Inputs, _ = c.st.Inputs(id)
	if td.Inputs == nil {
		td.Inputs = []store.Input{}
	}
	for len(td.Messages) > 0 {
		if b, _ := json.Marshal(td); len(b) <= maxQueryReply {
			break
		}
		td.Messages = td.Messages[1:]
	}
	return td, nil
}

func (c *Core) queryTask(id string) (any, error) { return c.Task(id) }

// SyncReply is the answer to op sync: the messages queued for the device
// after the cursor, in order, and the cursor to send next.
type SyncReply struct {
	Messages []json.RawMessage `json:"messages"`
	Cursor   int64             `json:"cursor"`
	More     bool              `json:"more"`
	// Feature ring: the device's ring state, only when its declared
	// features include ring.
	Ring *contract.RingReport `json:"ring,omitempty"`
}

// sync gives a device the messages queued for it. A device that fetches
// its messages (feature pull) acknowledges, with the cursor it sends, all
// it received before; the others read what was queued for them.
func (c *Core) sync(d store.Device, since int64) (any, error) {
	ds, cursor, more, err := c.st.Sync(d.AID, d.Has(contract.FeatPull), since, maxQueryReply-4096)
	if err != nil {
		return nil, err
	}
	out := SyncReply{Messages: []json.RawMessage{}, Cursor: cursor, More: more, Ring: c.ringReport(d)}
	for _, x := range ds {
		out.Messages = append(out.Messages, json.RawMessage(x.Body))
	}
	return out, nil
}
