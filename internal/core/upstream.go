package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the other side of the device group: this machine as a
// desktop device of other Inboxes ("upstreams"), for example a Mac that
// belongs to the Inbox of a Linux server. Their asks, notices and results
// arrive through message.send/1 and wait for the owner in the panel (the
// menu bar of ANet Local, or ANet One); the owner's answers go back as
// message.send/1 calls. The same panel shows this Inbox's own requests.

// AddUpstream records an Inbox whose device group this machine joined.
func (c *Core) AddUpstream(aid, name string) error {
	if !contract.ValidAID(aid) {
		return fail("bad_aid", "not an AID: %s", aid)
	}
	if aid == c.self {
		return fail("bad_aid", "an Inbox cannot be its own upstream")
	}
	if name == "" {
		name = short(aid)
	}
	if err := c.st.PutUpstream(store.Upstream{AID: aid, Name: contract.Clip(name, 32)}); err != nil {
		return err
	}
	c.logf("member of the Inbox %s (%s)", name, short(aid))
	c.bumpPanel()
	return nil
}

// RemoveUpstream forgets an upstream Inbox.
func (c *Core) RemoveUpstream(aid string) error {
	err := c.st.RemoveUpstream(aid)
	c.bumpPanel()
	return err
}

// Upstreams lists the upstream Inboxes.
func (c *Core) Upstreams() ([]store.Upstream, error) { return c.st.Upstreams() }

// fromUpstream takes a message from an upstream Inbox.
func (c *Core) fromUpstream(u store.Upstream, m contract.Message) (contract.Ack, error) {
	ack := contract.Ack{ID: m.ID, State: "delivered"}
	switch m.Kind {
	case contract.KindAsk:
		if m.Ask == nil {
			return ack, fail("bad_ask", "an ask without ask")
		}
		if fresh, err := c.st.PutRemote(u.AID, m, "waiting"); err != nil {
			return ack, err
		} else if fresh {
			c.logf("ask %s from the Inbox %s: %s", m.ID, u.Name, contract.Clip(m.Text, 60))
		}
	case contract.KindClose:
		if m.Close != nil {
			v, _ := json.Marshal(m.Close)
			if r, ok, _ := c.st.Remote(u.AID, m.ReplyTo); ok && r.State != "answered" {
				c.st.SetRemote(u.AID, m.ReplyTo, "closed", string(v))
			}
		}
	case contract.KindNotice, contract.KindResult, contract.KindStatus, contract.KindText, contract.KindVoice, contract.KindQuick:
		if m.Kind == contract.KindStatus {
			// Progress replaces the previous status of the same task.
			m.ID = "st:" + m.ReplyTo
			if len(m.ID) > contract.MaxIDLen+8 {
				m.ID = m.ID[:contract.MaxIDLen+8]
			}
			c.st.ReplaceRemote(u.AID, m)
		} else if _, err := c.st.PutRemote(u.AID, m, "new"); err != nil {
			return ack, err
		}
	default:
		// read, answer and task are not for a member device.
	}
	c.bumpPanel()
	return ack, nil
}

// ------------------------------------------------------------- the panel

// PanelItem is a request or a message shown in the panel.
type PanelItem struct {
	ID        string           `json:"id"`
	Inbox     string           `json:"inbox"`      // the upstream's AID; "" for this machine's own Inbox
	InboxName string           `json:"inbox_name"` // the Inbox's name
	Msg       contract.Message `json:"message"`
	State     string           `json:"state"`             // asks: waiting, answering, answered, closed, expired
	Verdict   json.RawMessage  `json:"verdict,omitempty"` // asks: the acknowledgement of our answer, or the close
	Received  int64            `json:"received"`
}

// Panel is what the panel shows.
type Panel struct {
	Seq     int64            `json:"seq"`
	Name    string           `json:"name"`    // this Inbox
	Asks    []PanelItem      `json:"asks"`    // open requests and those decided in the last minute, highest risk first
	Recent  []PanelItem      `json:"recent"`  // notices and results, newest first
	Inboxes []store.Upstream `json:"inboxes"` // upstream Inboxes
}

func (c *Core) bumpPanel() {
	c.mu.Lock()
	c.panelSeq++
	close(c.panelSig)
	c.panelSig = make(chan struct{})
	c.mu.Unlock()
}

// WaitPanel returns the panel once its sequence number passes since, or
// when wait runs out.
func (c *Core) WaitPanel(ctx context.Context, since int64, wait time.Duration) (Panel, error) {
	deadline := time.Now().Add(wait)
	for {
		c.mu.Lock()
		seq, sig := c.panelSeq, c.panelSig
		c.mu.Unlock()
		if seq > since || time.Until(deadline) <= 0 {
			return c.Panel()
		}
		select {
		case <-sig:
		case <-time.After(time.Until(deadline)):
		case <-ctx.Done():
			return c.Panel()
		}
	}
}

// Panel returns the current panel.
func (c *Core) Panel() (Panel, error) {
	c.mu.Lock()
	seq := c.panelSeq
	c.mu.Unlock()
	ups, err := c.st.Upstreams()
	if err != nil {
		return Panel{}, err
	}
	names := map[string]string{"": c.cfg.Name}
	for _, u := range ups {
		names[u.AID] = u.Name
	}
	p := Panel{Seq: seq, Name: c.cfg.Name, Asks: []PanelItem{}, Recent: []PanelItem{}, Inboxes: ups}
	t := now()
	// This Inbox's own open requests.
	if asks, err := c.st.PendingAsks(); err == nil {
		for _, a := range asks {
			p.Asks = append(p.Asks, PanelItem{ID: a.Msg.ID, InboxName: c.cfg.Name, Msg: a.Msg, State: "waiting", Received: a.Msg.At})
		}
	}
	// The upstreams' requests: open ones, and those decided in the last
	// minute, so that the outcome stays visible for a moment.
	if rs, err := c.st.Remotes(true, nil, 50); err == nil {
		for _, r := range rs {
			if r.Msg.Ask == nil {
				continue
			}
			open := r.State == "waiting" || r.State == "answering"
			if open && t >= r.Msg.Ask.Expires {
				c.st.SetRemote(r.Inbox, r.ID, "expired", r.Verdict)
				r.State, open = "expired", false
			}
			if !open && t-r.Updated > 60 {
				continue
			}
			it := PanelItem{ID: r.ID, Inbox: r.Inbox, InboxName: names[r.Inbox], Msg: r.Msg, State: r.State, Received: r.Received}
			if r.Verdict != "" {
				it.Verdict = json.RawMessage(r.Verdict)
			}
			p.Asks = append(p.Asks, it)
		}
	}
	slices.SortStableFunc(p.Asks, func(a, b PanelItem) int {
		if ao, bo := a.State == "waiting", b.State == "waiting"; ao != bo {
			if ao {
				return -1
			}
			return 1
		}
		if a.Msg.Ask.Risk != b.Msg.Ask.Risk {
			return b.Msg.Ask.Risk - a.Msg.Ask.Risk
		}
		return int(a.Msg.Ask.Expires - b.Msg.Ask.Expires)
	})
	// Notices and results: the upstreams' and this Inbox's own.
	if rs, err := c.st.Remotes(false, nil, 12); err == nil {
		for _, r := range rs {
			p.Recent = append(p.Recent, PanelItem{ID: r.ID, Inbox: r.Inbox, InboxName: names[r.Inbox], Msg: r.Msg, State: r.State, Received: r.Received})
		}
	}
	if ms, err := c.st.RecentOut([]string{contract.KindNotice, contract.KindResult}, 12); err == nil {
		for _, m := range ms {
			p.Recent = append(p.Recent, PanelItem{ID: m.Msg.ID, InboxName: c.cfg.Name, Msg: m.Msg, Received: m.Received})
		}
	}
	slices.SortStableFunc(p.Recent, func(a, b PanelItem) int { return int(b.Received - a.Received) })
	if len(p.Recent) > 12 {
		p.Recent = p.Recent[:12]
	}
	return p, nil
}

// PanelAnswer is the owner's answer given in the panel (ANet Local's menu
// bar, ANet One). Choice, Hold, Inbox and ID are those of 1.0; the other
// fields answer the forms of 1.1. Via names the surface (default panel;
// ANet One's mobile remote control is remote-control).
type PanelAnswer struct {
	ID      string     `json:"id"`
	Inbox   string     `json:"inbox"` // "" for this Inbox's own request
	Choice  *int       `json:"choice,omitempty"`
	Hold    bool       `json:"hold"` // the owner pressed and held (required to allow a high-risk request)
	Choices []int      `json:"choices,omitempty"`
	Values  [][]string `json:"values,omitempty"`
	Text    string     `json:"text,omitempty"`
	Scope   string     `json:"scope,omitempty"`
	Until   int64      `json:"until,omitempty"`
	Auth    string     `json:"auth,omitempty"`
	Via     string     `json:"via,omitempty"`
}

// thisComputer is the device the panel answers as, for this Inbox's own
// requests: the owner at this computer.
func (c *Core) thisComputer() store.Device {
	return store.Device{AID: c.self, Kind: contract.DeviceDesktop, Name: c.cfg.Name, MaxRisk: 2,
		Features: []string{contract.FeatAsk, contract.FeatResult, contract.FeatStatus}}
}

// AnswerFromPanel answers a request shown in the panel. For this Inbox's
// own request the result of arbitration is returned at once; for an
// upstream's, the answer is sent and the panel shows the outcome when the
// upstream acknowledges it.
func (c *Core) AnswerFromPanel(a PanelAnswer) (contract.Ack, error) {
	via := a.Via
	if via == "" {
		via = contract.ViaPanel
	}
	scope := a.Scope
	if scope == "" {
		scope = contract.ScopeOnce
	}
	m := contract.Message{ID: contract.NewID("p-"), Kind: contract.KindAnswer, At: now(), ReplyTo: a.ID,
		Answer: &contract.Answer{Choice: a.Choice, Scope: scope, Until: a.Until, Auth: a.Auth, Hold: a.Hold, Text: a.Text,
			Choices: a.Choices, Values: a.Values, Via: via}}
	if err := contract.Validate(&m); err != nil {
		return contract.Ack{}, err
	}
	if a.Inbox == "" {
		ack := c.answer(c.thisComputer(), m)
		c.bumpPanel()
		return ack, nil
	}
	r, ok, err := c.st.Remote(a.Inbox, a.ID)
	if err != nil {
		return contract.Ack{}, err
	}
	if !ok || r.Msg.Ask == nil {
		return contract.Ack{}, fail(contract.ReasonUnknown, "no request %s", a.ID)
	}
	if r.State != "waiting" {
		return contract.Ack{}, fail(contract.ReasonClosed, "the request is %s", r.State)
	}
	if now() >= r.Msg.Ask.Expires {
		c.st.SetRemote(a.Inbox, a.ID, "expired", "")
		c.bumpPanel()
		return contract.Ack{}, fail(contract.ReasonExpired, "the request has expired")
	}
	if a.Choice != nil && (*a.Choice < 0 || *a.Choice >= len(r.Msg.Ask.Options)) {
		return contract.Ack{}, fail(contract.ReasonBadChoice, "no option %d", *a.Choice)
	}
	if a.Choice == nil && len(a.Choices) == 0 && len(a.Values) == 0 && a.Text == "" {
		return contract.Ack{}, fail(contract.ReasonBadChoice, "the answer chooses nothing")
	}
	body, _ := json.Marshal(m)
	if err := c.st.Enqueue(store.Delivery{Device: a.Inbox, MsgID: m.ID, Kind: contract.KindAnswer, Ref: a.ID, Body: body}); err != nil {
		return contract.Ack{}, err
	}
	c.st.SetRemote(a.Inbox, a.ID, "answering", "")
	c.bumpPanel()
	c.kickOutbox()
	return contract.Ack{ID: m.ID, State: "queued"}, nil
}

// SendFromPanel sends a one-line question to an agent: to an upstream
// Inbox (its scheduler runs the agent; the result comes back to the panel),
// or to this Inbox's own scheduler.
func (c *Core) SendFromPanel(inbox, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fail("text_required", "the question is empty")
	}
	m := contract.Message{ID: contract.NewID("q-"), Kind: contract.KindText, At: now(), Text: contract.Clip(text, 4000)}
	if inbox == "" {
		m.Thread = c.cfg.Thread
		if err := contract.Validate(&m); err != nil {
			return "", err
		}
		c.st.PutMessage(c.self, "in", m)
		c.newTask(c.self, c.cfg.Name, "panel", m, nil)
		c.bumpPanel()
		return m.ID, nil
	}
	if _, ok, _ := c.st.Upstream(inbox); !ok {
		return "", fail(contract.ReasonUnknown, "not a member of the Inbox %s", inbox)
	}
	if err := contract.Validate(&m); err != nil {
		return "", err
	}
	body, _ := json.Marshal(m)
	if err := c.st.Enqueue(store.Delivery{Device: inbox, MsgID: m.ID, Kind: contract.KindText, Body: body}); err != nil {
		return "", err
	}
	c.st.PutRemote(inbox, contract.Message{ID: m.ID, Kind: "sent", At: m.At, Text: m.Text}, "sent")
	c.kickOutbox()
	c.bumpPanel()
	return m.ID, nil
}

// settleUpstream records an upstream's acknowledgement of a message this
// machine sent it as a member device.
func (c *Core) settleUpstream(d store.Delivery, observed []byte, failed string) {
	if d.Kind != contract.KindAnswer {
		return
	}
	if failed != "" {
		// Not delivered: the request is open again here, so that the owner
		// can answer once more (or on another device).
		v, _ := json.Marshal(map[string]string{"error": failed})
		c.st.SetRemote(d.Device, d.Ref, "waiting", string(v))
		c.bumpPanel()
		return
	}
	var ack contract.Ack
	json.Unmarshal(observed, &ack)
	state := "closed"
	if ack.Accepted != nil && *ack.Accepted {
		state = "answered"
	} else if ack.Reason == contract.ReasonExpired {
		state = "expired"
	}
	c.st.SetRemote(d.Device, d.Ref, state, string(observed))
	c.logf("answer to %s at the Inbox %s: %s %s", d.Ref, short(d.Device), state, ack.Reason)
	c.bumpPanel()
}

// QueryUpstream asks an Inbox whose device group this machine belongs to
// (inbox.query/1), for a desktop application that shows that Inbox's
// tasks. It waits up to 20 seconds for the answer.
func (c *Core) QueryUpstream(ctx context.Context, aid string, q contract.Query) (json.RawMessage, error) {
	if _, ok, err := c.st.Upstream(aid); err != nil || !ok {
		return nil, fail(contract.ReasonUnknown, "no Inbox %s among this machine's upstreams", aid)
	}
	if q.Op == "" {
		return nil, fail("bad_op", "op is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	task, err := c.node.Invoke(ctx, aid, contract.CapQuery, q, nil, contract.NewID("q-"))
	for err == nil && !task.Terminal() {
		select {
		case <-ctx.Done():
			return nil, fail("timeout", "the Inbox did not answer in time")
		case <-time.After(250 * time.Millisecond):
		}
		task, err = c.node.Get(ctx, aid, task.ID)
	}
	if err != nil {
		return nil, fail("unreachable", "%v", err)
	}
	if task.State != "completed" {
		reason := task.Reason
		if reason == "" {
			reason = task.State
		}
		return nil, fail("refused", "%s", reason)
	}
	return task.Observed, nil
}
