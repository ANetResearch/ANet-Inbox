package core

import (
	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the presence of contract 1.3. A device of 1.3 with the
// feature presence reports, with the query presence, whether its
// application is on screen and which task it shows: when it becomes
// visible, when the task it shows changes, and every 60 seconds while it
// is visible. A waiting read counts as presence on what it reads. ANet One
// reports the presence of the desktop on this computer through the local
// interface.
//
// Presence decides where a notice alerts, never whether a message is
// delivered. For a notice, a text or a result about a task:
//
//  1. a device active within 180 seconds that shows the task: the message
//     reaches every device without an alert, and no phone is woken;
//  2. otherwise the device active most recently alerts, and the others
//     receive the message without an alert and are not woken;
//  3. with no device active, the routing policy decides as before (an
//     alert, a wake of a phone that fetches).
//
// Requests to the owner keep the rules of before (the away logic of
// requests and the policy's quiet hours): they reach every device that can
// answer them.

// presence is what a device last reported.
type presence struct {
	visible bool
	focus   string
	at      int64 // the Inbox's time of the report
}

// notePresence records a report of a device (aid; this Inbox's own AID
// for the desktop on this computer). A waiting read reports the device
// visible with what it reads, keeping a focus the device reported itself.
func (c *Core) notePresence(aid string, visible bool, focus string, fromWait bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.presence[aid]
	if fromWait && p.visible && now()-p.at < contract.PresenceActiveS && p.focus != "" && p.focus != focus {
		// The device shows another task than the one it reads.
		p.at = now()
		c.presence[aid] = p
		return
	}
	c.presence[aid] = presence{visible: visible, focus: focus, at: now()}
}

// forgetPresence drops what a device reported (it left the group).
func (c *Core) forgetPresence(aid string) {
	c.mu.Lock()
	delete(c.presence, aid)
	delete(c.listAnswered, aid)
	c.mu.Unlock()
}

// Presence answers the query presence of a device.
func (c *Core) Presence(d store.Device, q contract.Query) (contract.PresenceReply, error) {
	if !has13(d, contract.FeatPresence) {
		return contract.PresenceReply{}, fail("bad_op", "declare the feature presence with hello to report presence")
	}
	if q.Focus != "" && !contract.ValidToken(q.Focus, contract.MaxIDLen) {
		return contract.PresenceReply{}, fail("bad_query", "focus is a task or session id")
	}
	visible := q.Visible == nil || *q.Visible
	c.notePresence(d.AID, visible, q.Focus, false)
	return contract.PresenceReply{OK: true, Time: now()}, nil
}

// ReportDesktopPresence records the presence of ANet One on this computer:
// whether a window is on screen and the task or session it shows. It
// decides where notices alert (presenceRoute), and never whether the owner
// counts as away for requests: a window can stay on screen after the owner
// has left, so the away logic keeps to POST /v1/presence and the terminal's
// idle time.
func (c *Core) ReportDesktopPresence(visible bool, focus string) error {
	if focus != "" && !contract.ValidToken(focus, contract.MaxIDLen) {
		return fail("bad_focus", "focus is a task or session id")
	}
	c.notePresence(c.self, visible, focus, false)
	return nil
}

// presenceRoute is the presence rule for a message: showing when an
// active device shows its task, else the AID of the device active most
// recently ("" with none).
func (c *Core) presenceRoute(m contract.Message) (showing bool, target string) {
	switch m.Kind {
	case contract.KindNotice, contract.KindText, contract.KindResult:
	default:
		return false, ""
	}
	about := c.aboutIDs(m)
	t := now()
	c.mu.Lock()
	defer c.mu.Unlock()
	var best int64
	for aid, p := range c.presence {
		if !p.visible || t-p.at >= contract.PresenceActiveS {
			continue
		}
		if p.focus != "" && about[p.focus] {
			return true, aid
		}
		if p.at > best || (p.at == best && aid < target) {
			best, target = p.at, aid
		}
	}
	return false, target
}

// aboutIDs are the ids a message is about: its task, the task's session,
// its parent and the parent's session.
func (c *Core) aboutIDs(m contract.Message) map[string]bool {
	ids := map[string]bool{}
	add := func(id string) {
		if id != "" {
			ids[id] = true
		}
	}
	if m.ReplyTo == "" {
		return ids
	}
	add(m.ReplyTo)
	if t, ok, _ := c.st.Task(m.ReplyTo); ok {
		add(t.Session)
		if t.Parent != "" {
			add(t.Parent)
			if p, ok, _ := c.st.Task(t.Parent); ok {
				add(p.Session)
			}
		}
	}
	return ids
}
