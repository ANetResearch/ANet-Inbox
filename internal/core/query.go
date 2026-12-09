package core

import (
	"encoding/json"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// QueryArgs are the arguments of inbox.query/1.
type QueryArgs struct {
	Op     string `json:"op"`               // agents, pending, messages, get, devices
	Thread string `json:"thread,omitempty"` // messages
	Before int64  `json:"before,omitempty"` // messages: received before this time (0: the newest)
	Limit  int    `json:"limit,omitempty"`  // messages: at most 50
	ID     string `json:"id,omitempty"`     // get
}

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
	d, owner, err := c.st.Device(caller)
	if err != nil {
		return nil, err
	}
	if !owner || d.Kind == contract.DeviceRegistrar {
		return nil, fail(contract.ReasonNotOwner, "only the owner's devices may query")
	}
	c.st.TouchDevice(caller)
	switch q.Op {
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
