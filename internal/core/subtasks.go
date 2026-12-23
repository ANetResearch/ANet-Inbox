package core

import (
	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the subtasks of contract 1.3. A task is a subtask when its
// parent names another task (task.parent); a session is a subtask when its
// parent names another session. Subtasks are the sessions ANet One starts
// for a task, and the tasks this Inbox delegated to the owner's other
// computers. A device with the feature subtasks reads a task's parent and
// global reference in the task object, a session's children in the
// answers of sessions and session, and a subtask's request with the
// parent's title; a device without it sees each subtask as a task of its
// own, as before.

// maxAncestors bounds the walk up a chain of parents.
const maxAncestors = 16

// children summarises the subtasks of a session: its child sessions and
// the tasks it delegated, counted in the four states shown to the owner,
// with the children's open requests. Nil when it has none.
func (c *Core) children(s store.Session) *contract.Children {
	kids, _ := c.st.SessionChildren(s.ID)
	dels, _ := c.st.DelegationsOf(s.ID)
	if len(kids) == 0 && len(dels) == 0 {
		return nil
	}
	out := &contract.Children{Asks: []string{}}
	for _, k := range kids {
		waiting, _ := c.st.OpenSessionAsks(k.ID)
		out.Asks = append(out.Asks, waiting...)
		last, ok, _ := c.st.Task(k.LastTask)
		switch sessionState(k, waiting, last, ok) {
		case contract.SessionWaiting:
			out.Waiting++
		case contract.SessionWorking:
			out.Working++
		default:
			switch {
			case k.Outcome == "failed" || k.Outcome == "cancelled":
				out.Failed++
			case k.Outcome == "done":
				out.Done++
			case ok && (last.State == "failed" || last.State == "cancelled"):
				out.Failed++
			default:
				out.Done++
			}
		}
	}
	for _, d := range dels {
		switch d.State {
		case "sent", "accepted":
			out.Working++
		case "done":
			out.Done++
		default:
			out.Failed++
		}
	}
	return out
}

// parentTitle is the title of a task's parent: the title a delegating
// computer sent, else the title of the parent task here.
func (c *Core) parentTitle(t store.Task) string {
	if t.ParentTitle != "" {
		return t.ParentTitle
	}
	if t.Parent == "" {
		return ""
	}
	if p, ok, _ := c.st.Task(t.Parent); ok {
		return contract.Clip(c.titleOf(p), contract.MaxTitleBytes)
	}
	return ""
}

// ref is the global reference of a session of this Inbox.
func (c *Core) ref(session string) string {
	if session == "" {
		return ""
	}
	return c.self + "/" + session
}

// delegatedChain reports whether a session, or one of its ancestors, runs
// a task delegated from another computer: such work does not delegate
// again (one hop).
func (c *Core) delegatedChain(key string) bool {
	for i := 0; key != "" && i < maxAncestors; i++ {
		s, ok, _ := c.st.Session(key)
		if !ok {
			return false
		}
		if s.Delegated {
			return true
		}
		if t, ok, _ := c.st.Task(s.LastTask); ok && t.Source == sourceDelegate {
			return true
		}
		key = s.Parent
	}
	return false
}

// delegatedTask reports whether a task, or one of its parents, was
// delegated from another computer.
func (c *Core) delegatedTask(id string) bool {
	for i := 0; id != "" && i < maxAncestors; i++ {
		t, ok, _ := c.st.Task(id)
		if !ok {
			return false
		}
		if t.Source == sourceDelegate || (t.Session != "" && c.delegatedChain(t.Session)) {
			return true
		}
		id = t.Parent
	}
	return false
}
