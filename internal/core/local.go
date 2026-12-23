package core

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file serves the owner's applications on this computer (ANet One)
// with contract 1.2 through the local interface: the queries of
// inbox.query/1, the resumption of a session, and the features this Inbox
// declares to its upstreams.

// localClientKey keeps what the owner's application on this computer
// declared with hello.
const localClientKey = "local:client"

// LocalClient is the owner's application on this computer as the queries
// see it: a desktop of the contract the application declared with hello
// (by default this Inbox's version, with every feature), named after the
// Inbox. Its switches are those of the class desktop, or of a device
// override for this Inbox's own AID.
func (c *Core) LocalClient() store.Device {
	d := store.Device{AID: c.self, Kind: contract.DeviceDesktop, Name: c.cfg.Name, MaxRisk: 2, Contract: contract.Version,
		Features: slices.Clone(contract.DeviceFeatures), Limits: contract.DefaultLimits(contract.DeviceDesktop)}
	var v struct {
		Contract string   `json:"contract"`
		Features []string `json:"features"`
	}
	if raw := c.st.Get(localClientKey); raw != "" && json.Unmarshal([]byte(raw), &v) == nil {
		d.Contract, d.Features = v.Contract, v.Features
	}
	return d
}

// LocalQuery answers an inbox.query/1 query of the owner's application on
// this computer, as the node query answers a device. hello records what
// the application declares; sync, which reads a device's queue, is not
// offered.
func (c *Core) LocalQuery(q QueryArgs) (any, error) {
	return c.LocalQueryCtx(context.Background(), q)
}

// LocalQueryCtx is LocalQuery for a call that ends with ctx (a waiting
// read of 1.3).
func (c *Core) LocalQueryCtx(ctx context.Context, q QueryArgs) (any, error) {
	switch q.Op {
	case "hello":
		if q.Contract != "" && (!contract.ValidToken(q.Contract, 8) || !strings.HasPrefix(q.Contract, "1.")) {
			return nil, fail("bad_contract", "contract is a version of contract 1 (1.0 to 1.3)")
		}
		d := c.LocalClient()
		if q.Contract != "" {
			d.Contract = q.Contract
		}
		if q.Features != nil {
			d.Features = []string{}
			for _, f := range q.Features {
				if slices.Contains(contract.DeviceFeatures, f) && !slices.Contains(d.Features, f) {
					d.Features = append(d.Features, f)
				}
			}
		}
		b, _ := json.Marshal(map[string]any{"contract": d.Contract, "features": d.Features})
		c.st.Set(localClientKey, string(b))
		return Hello{Inbox: c.inboxInfo(), Device: d, Time: now()}, nil
	case "sync":
		return nil, fail("bad_op", "sync reads a device's queue; the local interface has none")
	}
	if q.Op == "presence" {
		visible := q.Visible == nil || *q.Visible
		return contract.PresenceReply{OK: true, Time: now()}, c.ReportDesktopPresence(visible, q.Focus)
	}
	return c.ownerQuery(ctx, c.LocalClient(), q)
}

// TaskText is the answer to the owner's text to a task from this
// computer: the message's id, what became of it (task: input, accepted,
// refused), and for a text that resumed a session, resumed and the new
// turn's id (turn; absent when the turn did not start within ten
// seconds).
type TaskText struct {
	ID      string `json:"id"`
	Task    string `json:"task"`
	State   string `json:"state,omitempty"` // sent, for an upstream's task
	Resumed bool   `json:"resumed,omitempty"`
	Turn    string `json:"turn,omitempty"`
}

// ResumeTask sends the owner's text from this computer to a turn of a
// session with resume (contract 1.2): a turn of the session still open
// takes it as any text; an ended session is resumed when the switch
// resume allows it for the class desktop. Refusals are errors with the
// codes resume_off, session_busy, unknown_session and no_agent.
func (c *Core) ResumeTask(id, text string) (TaskText, error) {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return TaskText{}, fail("unknown_task", "no task %s", id)
	}
	if strings.TrimSpace(text) == "" {
		return TaskText{}, fail("bad_text", "empty text")
	}
	d := c.LocalClient()
	if t.Session == "" || !has12(d, contract.FeatResume) {
		mid, state, err := c.SendToTask(id, text)
		return TaskText{ID: mid, Task: state}, err
	}
	m := contract.Message{ID: contract.NewID("o-"), Kind: contract.KindText, At: now(), ReplyTo: id, Thread: t.Thread, Text: text, Resume: true}
	if err := contract.Validate(&m); err != nil {
		return TaskText{}, err
	}
	ack, handled := c.resume(d, t, m)
	if !handled {
		mid, state, err := c.SendToTask(id, text)
		return TaskText{ID: mid, Task: state}, err
	}
	c.st.PutMessage(c.self, "in", m)
	if ack.Task == "refused" {
		return TaskText{ID: m.ID, Task: ack.Task}, fail(ack.Reason, "the session cannot be resumed: %s", ack.Reason)
	}
	return TaskText{ID: m.ID, Task: ack.Task, Resumed: ack.Resumed, Turn: ack.TaskID}, nil
}

// ResumeUpstreamTask sends the owner's text with resume to a turn of an
// upstream's session and waits for the upstream's acknowledgement (up to
// 20 seconds), so that the answer carries resumed and the new turn. The
// upstream decides as for any device of 1.2 (it needs this Inbox to have
// declared resume, see HelloUpstream). Not offered for an upstream of
// another person.
func (c *Core) ResumeUpstreamTask(ctx context.Context, inbox, id, text string) (TaskText, error) {
	u, ok, _ := c.st.Upstream(inbox)
	if !ok {
		return TaskText{}, fail(contract.ReasonUnknown, "not a member of the Inbox %s", inbox)
	}
	if u.Peer {
		return TaskText{}, fail(contract.ReasonResumeOff, "the sessions of another person's Inbox are not resumed from here")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return TaskText{}, fail("bad_text", "empty text")
	}
	m := contract.Message{ID: contract.NewID("o-"), Kind: contract.KindText, At: now(), ReplyTo: id, Text: text, Resume: true}
	if t, ok, _ := c.st.RemoteTask(inbox, id); ok {
		m.Thread = t.Thread
	}
	if err := contract.Validate(&m); err != nil {
		return TaskText{}, err
	}
	raw, err := c.call(ctx, inbox, contract.CapMessage, m)
	if err != nil {
		return TaskText{}, refusal(err)
	}
	var ack contract.Ack
	if json.Unmarshal(raw, &ack) != nil {
		return TaskText{}, fail("bad_answer", "the Inbox's answer is not an acknowledgement")
	}
	c.st.PutRemote(inbox, m, "sent")
	c.bumpPanel()
	if ack.Task == "refused" {
		reason := ack.Reason
		if reason == "" {
			reason = "refused"
		}
		return TaskText{ID: m.ID, Task: ack.Task, State: "sent"}, fail(reason, "the session cannot be resumed: %s", reason)
	}
	return TaskText{ID: m.ID, Task: ack.Task, State: "sent", Resumed: ack.Resumed, Turn: ack.TaskID}, nil
}

// codeLike is the form of a refusal code.
var codeLike = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)

// refusal turns an upstream's refusal of a call into an error with the
// upstream's own code (transcript_off, unknown_session, ...) when the
// refusal names one.
func refusal(err error) error {
	e, ok := err.(*Error)
	if !ok || e.Code != "refused" {
		return err
	}
	code, _, _ := strings.Cut(strings.TrimSpace(e.Msg), ":")
	if !codeLike.MatchString(code) {
		return err
	}
	return fail(code, "the Inbox refused: %s", e.Msg)
}

// upstreamFeaturesKey keeps the features of 1.2 this Inbox declared to an
// upstream with hello.
func upstreamFeaturesKey(aid string) string { return "upstream-features:" + aid }

// memberExtras are the features the owner's application may ask this
// Inbox to declare to an upstream: those of 1.2 and 1.3 it reads through
// the query proxy.
var memberExtras = []string{contract.FeatSession, contract.FeatTranscript, contract.FeatResume, contract.FeatLive, contract.FeatSubtasks, contract.FeatStart}

// memberFeatures are the features this Inbox declares to an upstream:
// MemberFeatures and those of 1.2 the owner's application asked for
// (session, transcript, resume), remembered for the next hello.
func (c *Core) memberFeatures(aid string, asked []string) []string {
	var extra []string
	if asked == nil {
		json.Unmarshal([]byte(c.st.Get(upstreamFeaturesKey(aid))), &extra)
	} else {
		for _, f := range asked {
			if slices.Contains(memberExtras, f) && !slices.Contains(extra, f) {
				extra = append(extra, f)
			}
		}
		b, _ := json.Marshal(extra)
		c.st.Set(upstreamFeaturesKey(aid), string(b))
	}
	return append(slices.Clone(MemberFeatures), extra...)
}
