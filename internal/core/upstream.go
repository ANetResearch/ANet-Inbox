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
// belongs to the Inbox of a Linux server. Their asks, notices, texts,
// statuses and results arrive through message.send/1; they wait for the
// owner in the panel (the menu bar of ANet Local, or ANet One), and their
// tasks are mirrored with each task's conversation. The owner's answers,
// messages, cancellations and new tasks go back as message.send/1 calls;
// the upstream's own history is read through inbox.query/1 (the query
// proxy). The same panel shows this Inbox's own requests.
//
// An upstream of the owner (another computer of the owner's) counts this
// machine as an owner desktop. An upstream marked peer belongs to another
// person, who gave this machine a collaborator grant: that Inbox decides
// what this machine may see and do, and this machine never sends it an
// answer that allows high risk or for longer than once.

// MemberFeatures are the features this Inbox declares when it joins an
// upstream's group as a desktop: those of 1.1, and delegate (1.3), as this
// Inbox takes subtasks from the agents of the upstream's computer when the
// owner allows it. An upstream older than 1.3 drops delegate as unknown.
var MemberFeatures = []string{contract.FeatAsk, contract.FeatResult, contract.FeatStatus, contract.FeatTask, contract.FeatQuestion, contract.FeatMulti, contract.FeatDelegate}

// AddUpstream records an Inbox whose device group this machine joined
// (peer: an Inbox of another person, through a collaborator grant), and
// puts it on the node's allow list so that it may call message.send/1
// here. When the node cannot be reached, the upstream is recorded all the
// same (ANet Local, for one, edits the allow list itself).
func (c *Core) AddUpstream(aid, name string, peer bool) error {
	if !contract.ValidAID(aid) {
		return fail("bad_aid", "not an AID: %s", aid)
	}
	if aid == c.self {
		return fail("bad_aid", "an Inbox cannot be its own upstream")
	}
	if name == "" {
		name = short(aid)
	}
	u := store.Upstream{AID: aid, Name: contract.Clip(name, 32), Peer: peer}
	if already, err := c.node.Allowed(aid); err != nil {
		c.logf("the node is not reachable; %s stays off its allow list: %v", short(aid), err)
	} else if !already {
		if err := c.node.AllowPeer(aid); err != nil {
			c.logf("allow %s: %v", short(aid), err)
		} else {
			u.AllowedByUs = true
		}
	}
	if err := c.st.PutUpstream(u); err != nil {
		return err
	}
	c.st.Audit(aid, "upstream_added", map[string]any{"name": u.Name, "peer": peer})
	c.logf("member of the Inbox %s (%s)%s", u.Name, short(aid), map[bool]string{true: " as a collaborator", false: ""}[peer])
	c.bumpPanel()
	return nil
}

// RemoveUpstream forgets an upstream Inbox with its mirror, and takes it
// off the node's allow list when this Inbox put it there and nothing else
// of the Inbox needs it.
func (c *Core) RemoveUpstream(aid string) error {
	u, ok, err := c.st.Upstream(aid)
	if err != nil {
		return err
	}
	if !ok {
		return fail(contract.ReasonUnknown, "no Inbox %s among this machine's upstreams", aid)
	}
	if err := c.st.RemoveUpstream(aid); err != nil {
		return err
	}
	c.st.Delete(upstreamDeclaredKey(aid))
	c.st.Delete(upstreamInfoKey(aid))
	c.forgetAcceptWork(aid)
	if u.AllowedByUs && !c.needsPeer(aid) {
		if err := c.node.RemovePeer(aid); err != nil {
			c.logf("remove %s from the allow list: %v", short(aid), err)
		}
	}
	c.st.Audit(aid, "upstream_removed", nil)
	c.bumpPanel()
	return nil
}

// needsPeer reports whether an AID is still on the allow list for the
// Inbox's own sake: a device of the group, an upstream, or a collaborator
// with a grant in force.
func (c *Core) needsPeer(aid string) bool {
	if _, ok, _ := c.st.Device(aid); ok {
		return true
	}
	if _, ok, _ := c.st.Upstream(aid); ok {
		return true
	}
	return len(c.peers(aid)) > 0
}

// Upstreams lists the upstream Inboxes.
func (c *Core) Upstreams() ([]store.Upstream, error) { return c.st.Upstreams() }

// JoinUpstream joins the device group of another of the owner's Inboxes
// with its pairing text (shown by `anet-inbox pair` there): it calls that
// Inbox's inbox.pair/1 with the proof of the code, naming this Inbox as a
// desktop of contract 1.1 with MemberFeatures, and records it as an
// upstream. The other Inbox is put on the node's allow list first, so that
// its first messages are not refused.
func (c *Core) JoinUpstream(ctx context.Context, text string) (store.Upstream, error) {
	p, err := contract.ParsePairText(text)
	if err != nil {
		return store.Upstream{}, fail("bad_pair", "%v", err)
	}
	if p.AID == c.self {
		return store.Upstream{}, fail("bad_pair", "the pairing text is this Inbox's own")
	}
	if p.Exp > 0 && now() > p.Exp {
		return store.Upstream{}, fail("no_window", "the pairing text has expired; open a new pairing window on the other computer")
	}
	already, err := c.node.Allowed(p.AID)
	if err != nil {
		return store.Upstream{}, fail("node_unavailable", "%v", err)
	}
	if !already {
		if err := c.node.AllowPeer(p.AID); err != nil {
			return store.Upstream{}, fail("node_refused", "%v", err)
		}
	}
	undo := func() {
		if !already && !c.needsPeer(p.AID) {
			c.node.RemovePeer(p.AID)
		}
	}
	lim := contract.DefaultLimits(contract.DeviceDesktop)
	args := contract.PairArgs{Proof: contract.PairProof(p.Code, c.self, p.AID), Devices: []contract.PairDevice{{
		AID: c.self, Kind: contract.DeviceDesktop, Name: c.cfg.Name, Features: MemberFeatures, Limits: &lim, Contract: contract.Version}}}
	raw, err := c.call(ctx, p.AID, contract.CapPair, args)
	if err != nil {
		undo()
		return store.Upstream{}, err
	}
	var reply contract.PairReply
	if json.Unmarshal(raw, &reply) != nil || !reply.OK {
		undo()
		return store.Upstream{}, fail("refused", "the other Inbox did not accept the pairing: %s", contract.Clip(string(raw), 200))
	}
	name := reply.Inbox.Name
	if name == "" {
		name = p.Name
	}
	if name == "" {
		name = short(p.AID)
	}
	u := store.Upstream{AID: p.AID, Name: contract.Clip(name, 32), AllowedByUs: !already}
	if err := c.st.PutUpstream(u); err != nil {
		return u, err
	}
	c.st.Set(upstreamDeclaredKey(p.AID), declaration(MemberFeatures))
	if reply.Inbox.Contract != "" {
		c.recordUpstreamInfo(p.AID, UpstreamInfo{Name: reply.Inbox.Name, Contract: reply.Inbox.Contract, Features: reply.Inbox.Features})
	}
	c.st.Audit(p.AID, "upstream_joined", map[string]any{"name": u.Name, "contract": reply.Inbox.Contract})
	c.logf("joined the device group of the Inbox %s (%s)", u.Name, short(p.AID))
	c.bumpPanel()
	u, _, _ = c.st.Upstream(p.AID)
	return u, nil
}

// HelloUpstream declares this Inbox to an upstream as a desktop of this
// Inbox's contract with MemberFeatures (inbox.query/1 hello), for a
// membership made by a program that registered it as contract 1.0. The
// features of 1.2 that the owner's application on this computer reads
// through the query proxy (session, transcript, resume) are added when it
// asks for them (features; nil keeps those asked for before). It returns
// the upstream's answer.
func (c *Core) HelloUpstream(ctx context.Context, aid string, features []string) (json.RawMessage, error) {
	u, ok, err := c.st.Upstream(aid)
	if err != nil || !ok {
		return nil, fail(contract.ReasonUnknown, "no Inbox %s among this machine's upstreams", aid)
	}
	feats := MemberFeatures
	if !u.Peer {
		feats = c.memberFeatures(aid, features)
	}
	lim := contract.DefaultLimits(contract.DeviceDesktop)
	raw, err := c.call(ctx, aid, contract.CapQuery, contract.Query{Op: "hello", Contract: contract.Version, Features: feats, Limits: &lim})
	if err == nil && !u.Peer {
		c.st.Set(upstreamDeclaredKey(aid), declaration(feats))
	}
	if err == nil {
		c.recordHello(aid, raw)
	}
	return raw, err
}

// upstreamDeclaredKey keeps what this Inbox last declared to an upstream
// (declaration).
func upstreamDeclaredKey(aid string) string { return "upstream-declared:" + aid }

// declaration is the contract and the features this Inbox declares.
func declaration(feats []string) string { return contract.Version + " " + strings.Join(feats, ",") }

// RedeclareUpstreams declares this Inbox again to each upstream it is a
// member of whose last declaration names another contract or other
// features than this version declares: after an upgrade, the upstream
// learns the new features (delegate among them) without a manual
// `upstreams hello`. An upstream that cannot be reached is tried again
// at the next run (hourly).
func (c *Core) RedeclareUpstreams(ctx context.Context) {
	ups, err := c.st.Upstreams()
	if err != nil {
		return
	}
	for _, u := range ups {
		if u.Peer || c.st.Get(upstreamDeclaredKey(u.AID)) == declaration(c.memberFeatures(u.AID, nil)) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := c.HelloUpstream(ctx, u.AID, nil); err != nil {
			c.logf("declare this Inbox to %s (%s) again: %v", u.Name, short(u.AID), err)
			continue
		}
		c.logf("declared this Inbox to %s (%s) as contract %s", u.Name, short(u.AID), contract.Version)
	}
}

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
		c.mirror(u, m)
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
			st := m
			st.ID = "st:" + m.ReplyTo
			if len(st.ID) > contract.MaxIDLen+8 {
				st.ID = st.ID[:contract.MaxIDLen+8]
			}
			c.st.ReplaceRemote(u.AID, st)
		} else if _, err := c.st.PutRemote(u.AID, m, "new"); err != nil {
			return ack, err
		}
		c.mirror(u, m)
	case contract.KindTask:
		// 1.3: the agents of the upstream give this computer a subtask, or
		// cancel one they gave; anything else is not for a member device.
		switch {
		case u.Peer || m.Task == nil || m.Task.Op == contract.OpNew:
			// Work is started from the owner's devices, and delegated by
			// the owner's own computers.
			ack.Task, ack.Reason = "refused", contract.ReasonNotOwner
		case m.Task.Op == contract.OpDelegate:
			ack = c.acceptDelegate(u.AID, u.Name, m)
		case m.Task.Op == contract.OpCancel:
			ack.Task, ack.Reason = "refused", contract.ReasonUnknown
			if t, ok, _ := c.st.Task(m.ReplyTo); ok && t.Source == sourceDelegate && t.From == u.AID && c.CancelTask(t.ID, u.Name) == nil {
				ack.Task, ack.Reason = "cancelled", ""
			}
		}
		return ack, nil
	default:
		// read and answer are not for a member device.
	}
	if !u.Peer && (m.Kind == contract.KindStatus || m.Kind == contract.KindResult) {
		c.delegationProgress(u.AID, m)
	}
	c.bumpPanel()
	return ack, nil
}

// mirror records what a message of an upstream tells about one of its
// tasks: a status gives the state and the latest step, a result ends the
// task, a request means it waits for the owner. A text or notice about a
// task adds to the task's conversation (kept with the message) and, with a
// task object, makes the task known.
func (c *Core) mirror(u store.Upstream, m contract.Message) {
	if m.ReplyTo == "" {
		return
	}
	t := store.RemoteTask{Inbox: u.AID, ID: m.ReplyTo, Thread: m.Thread, Agent: m.Agent}
	if o := m.Task; o != nil {
		t.Title, t.App, t.From, t.Host, t.Started, t.After = o.Title, o.App, o.From, o.Host, o.Started, o.After
	}
	switch m.Kind {
	case contract.KindStatus:
		if m.Status == nil {
			return
		}
		st := *m.Status
		t.State, t.Progress = st.State, &st
	case contract.KindResult:
		if m.Result == nil {
			return
		}
		t.State, t.Result = m.Result.State, m.Text
	case contract.KindAsk:
		t.State = "waiting"
	default:
		if m.Task == nil {
			if _, ok, _ := c.st.RemoteTask(u.AID, m.ReplyTo); !ok {
				return
			}
		}
	}
	if err := c.st.PutRemoteTask(t); err != nil {
		c.logf("mirror %s: %v", m.ReplyTo, err)
	}
}

// ------------------------------------------------------------- the panel

// PanelItem is a request or a message shown in the panel.
type PanelItem struct {
	ID        string           `json:"id"`
	Inbox     string           `json:"inbox"`      // the upstream's AID; "" for this machine's own Inbox
	InboxName string           `json:"inbox_name"` // the Inbox's name
	Msg       contract.Message `json:"message"`
	State     string           `json:"state"`             // asks: waiting, answering, answered, closed, expired, refused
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
// own request the result of arbitration is returned at once. For an
// upstream's, the answer is checked against the request's form here (the
// upstream arbitrates it again), sent through the delivery queue, and the
// panel shows the outcome when the upstream acknowledges it. To an
// upstream of another person, an answer that allows high risk or for longer
// than once is refused here.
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
	u, ok, err := c.st.Upstream(a.Inbox)
	if err != nil {
		return contract.Ack{}, err
	}
	if !ok {
		return contract.Ack{}, fail(contract.ReasonUnknown, "not a member of the Inbox %s", a.Inbox)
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
	if a.Choice == nil && len(a.Choices) == 0 && len(a.Values) == 0 && a.Text == "" {
		return contract.Ack{}, fail(contract.ReasonBadChoice, "the answer chooses nothing")
	}
	// The form is checked here so that the owner learns of a mistake at
	// once; the risk is the upstream's to judge, except that nothing allows
	// high risk, or for longer than once, at another person's Inbox.
	surface := contract.Surface{MaxRisk: 2, Details: true}
	if u.Peer {
		surface = contract.Surface{MaxRisk: 1, Details: false}
	}
	if _, reason := contract.Judge(r.Msg.Ask, m.Answer, surface, now()); reason != "" {
		return contract.Ack{}, fail(reason, "the answer does not fit the request")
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
	if err := c.st.Enqueue(store.Delivery{Device: inbox, MsgID: m.ID, Kind: contract.KindText, Ref: m.ID, Body: body}); err != nil {
		return "", err
	}
	c.st.PutRemote(inbox, contract.Message{ID: m.ID, Kind: "sent", At: m.At, Text: m.Text}, "sent")
	c.kickOutbox()
	c.bumpPanel()
	return m.ID, nil
}

// settleUpstream records an upstream's acknowledgement of a message this
// machine sent it as a member device: an answer (accepted; closed or
// expired; refused for a reason that leaves the request open for another
// answer; or refused because this machine may no longer answer), or a
// text or task (delivered or refused).
func (c *Core) settleUpstream(d store.Delivery, observed []byte, failed string) {
	switch d.Kind {
	case contract.KindAnswer, contract.KindText, contract.KindTask:
	default:
		return
	}
	if d.Ref == "" {
		return
	}
	if _, ok, _ := c.st.Upstream(d.Device); !ok {
		return
	}
	var ack contract.Ack
	json.Unmarshal(observed, &ack)
	if d.Kind != contract.KindAnswer {
		state := "delivered"
		// The code of a refusal or of a failed delivery, kept with the
		// message (a task started on that computer reads it again).
		reason := ack.Reason
		switch {
		case failed != "" && !permanent(failed):
			reason = "unreachable"
		case failed != "":
			reason = failureCode(failed)
		}
		if reason == "" {
			reason = "refused"
		}
		switch {
		case failed != "":
			state = "failed"
			observed, _ = json.Marshal(map[string]string{"error": failed, "reason": reason})
		case ack.Task == "refused" || ack.Reason != "":
			state = "refused"
		}
		c.st.SetRemote(d.Device, d.Ref, state, string(observed))
		if d.Kind == contract.KindTask && state != "delivered" {
			c.settleStarted(d, reason)
		}
		c.bumpPanel()
		return
	}
	if failed != "" {
		// Not delivered: the request is open again here, so that the owner
		// can answer once more (or on another device), unless the upstream
		// refused this machine as a caller (a grant that ended).
		v, _ := json.Marshal(map[string]string{"error": failed})
		state := "waiting"
		if strings.Contains(failed, contract.ReasonNotOwner) {
			state = "refused"
		}
		c.st.SetRemote(d.Device, d.Ref, state, string(v))
		c.bumpPanel()
		return
	}
	state := "closed"
	switch {
	case ack.Accepted != nil && *ack.Accepted:
		state = "answered"
	case ack.Reason == contract.ReasonExpired:
		state = "expired"
	case ack.Reason == contract.ReasonClosed || ack.Reason == contract.ReasonUnknown || ack.Reason == "":
	case ack.Reason == contract.ReasonNotOwner:
		state = "refused" // this machine may not answer it (any more)
	default:
		state = "waiting" // this answer was refused; another may still decide
	}
	c.st.SetRemote(d.Device, d.Ref, state, string(observed))
	c.logf("answer to %s at the Inbox %s: %s %s", d.Ref, short(d.Device), state, ack.Reason)
	c.bumpPanel()
}

// ------------------------------------------------------------- the query proxy

// ProxyOps are the inbox.query/1 operations that the query proxy passes to
// an upstream: those that read. hello and sync concern this machine's own
// membership and are made by the Inbox itself (HelloUpstream; the
// upstream calls this machine with its messages).
var ProxyOps = []string{"tasks", "task", "pending", "agents", "messages", "get", "devices", "sessions", "session", "transcript", "entry", "projects"}

// QueryUpstream asks an Inbox whose device group this machine belongs to
// (inbox.query/1), for a desktop application that shows that Inbox's
// tasks. It waits up to 20 seconds for the answer. An upstream of another
// person answers only for the threads its grant names.
func (c *Core) QueryUpstream(ctx context.Context, aid string, q contract.Query) (json.RawMessage, error) {
	if _, ok, err := c.st.Upstream(aid); err != nil || !ok {
		return nil, fail(contract.ReasonUnknown, "no Inbox %s among this machine's upstreams", aid)
	}
	if q.Op == "" {
		return nil, fail("bad_op", "op is required")
	}
	if !slices.Contains(ProxyOps, q.Op) {
		return nil, fail("bad_op", "the proxy passes the operations %s", strings.Join(ProxyOps, ", "))
	}
	out, err := c.call(ctx, aid, contract.CapQuery, q)
	switch q.Op {
	case "sessions", "session", "transcript", "entry":
		// The upstream's own codes: transcript_off, unknown_session, ...
		return out, refusal(err)
	}
	return out, err
}

// call makes a capability call to another node through this node and waits
// up to 20 seconds for its answer.
func (c *Core) call(ctx context.Context, aid, capability string, args any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	task, err := c.node.Invoke(ctx, aid, capability, args, nil, contract.NewID("q-"))
	for err == nil && !task.Terminal() {
		select {
		case <-ctx.Done():
			return nil, fail("timeout", "the Inbox did not answer in time")
		case <-time.After(250 * time.Millisecond):
		}
		task, err = c.node.Get(ctx, aid, task.ID)
	}
	if err != nil {
		return nil, &Error{Code: "unreachable", Msg: err.Error(), cause: err}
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

// ------------------------------------------------------------- mirrored tasks

// MirrorTask is a task of an upstream as the mirror holds it, with the
// requests of it that wait for an answer here.
type MirrorTask struct {
	store.RemoteTask
	InboxName string   `json:"inbox_name"`
	Peer      bool     `json:"peer,omitempty"` // the upstream belongs to another person
	Waiting   []string `json:"waiting,omitempty"`
}

// MirrorDetail is a mirrored task with its conversation: the upstream's
// requests, texts (the agent's, and the owner's from any device), result
// and latest status, and what this machine sent about it; oldest first.
type MirrorDetail struct {
	Task     MirrorTask     `json:"task"`
	Messages []store.Remote `json:"messages"`
}

func (c *Core) mirrorTask(t store.RemoteTask, names map[string]store.Upstream) MirrorTask {
	u := names[t.Inbox]
	return MirrorTask{RemoteTask: t, InboxName: u.Name, Peer: u.Peer, Waiting: c.st.OpenRemoteAsks(t.Inbox, t.ID)}
}

func (c *Core) upstreamsByAID() map[string]store.Upstream {
	out := map[string]store.Upstream{}
	if ups, err := c.st.Upstreams(); err == nil {
		for _, u := range ups {
			out[u.AID] = u
		}
	}
	return out
}

// UpstreamTasks lists mirrored tasks of one upstream (every upstream when
// inbox is empty): state open (default), ended or all, updated at or after
// since, at most limit (50 by default, at most 200), newest first.
func (c *Core) UpstreamTasks(inbox, state string, since int64, limit int) ([]MirrorTask, error) {
	switch state {
	case "", "open", "ended", "all":
	default:
		return nil, fail("bad_state", "state is open, ended or all")
	}
	names := c.upstreamsByAID()
	if _, ok := names[inbox]; inbox != "" && !ok {
		return nil, fail(contract.ReasonUnknown, "no Inbox %s among this machine's upstreams", inbox)
	}
	ts, err := c.st.RemoteTasks(inbox, state, since, limit)
	if err != nil {
		return nil, err
	}
	out := []MirrorTask{}
	for _, t := range ts {
		out = append(out, c.mirrorTask(t, names))
	}
	return out, nil
}

// UpstreamTask returns a mirrored task with its conversation (at most the
// newest 200 messages).
func (c *Core) UpstreamTask(inbox, id string) (MirrorDetail, error) {
	t, ok, err := c.st.RemoteTask(inbox, id)
	if err != nil {
		return MirrorDetail{}, err
	}
	if !ok {
		return MirrorDetail{}, fail(contract.ReasonUnknown, "no task %s of the Inbox %s in the mirror", id, inbox)
	}
	ms, err := c.st.RemoteTaskMessages(inbox, id, 200)
	if err != nil {
		return MirrorDetail{}, err
	}
	if ms == nil {
		ms = []store.Remote{}
	}
	return MirrorDetail{Task: c.mirrorTask(t, c.upstreamsByAID()), Messages: ms}, nil
}

// RefreshUpstreamTasks reads an upstream's task list through the query
// proxy (op tasks, state all) and records it in the mirror. It returns the
// number of tasks read.
func (c *Core) RefreshUpstreamTasks(ctx context.Context, inbox string) (int, error) {
	raw, err := c.QueryUpstream(ctx, inbox, contract.Query{Op: "tasks", State: "all", Limit: 50})
	if err != nil {
		return 0, err
	}
	var r struct {
		Tasks []TaskInfo `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return 0, fail("bad_reply", "the Inbox's task list is not readable")
	}
	for _, ti := range r.Tasks {
		c.mirrorInfo(inbox, ti)
	}
	c.bumpPanel()
	return len(r.Tasks), nil
}

// RefreshUpstreamTask reads one task of an upstream through the query proxy
// (op task) and records it in the mirror with its texts, results and
// requests; a request the upstream no longer lists as open is recorded as
// closed. It returns the mirrored task with its conversation.
func (c *Core) RefreshUpstreamTask(ctx context.Context, inbox, id string) (MirrorDetail, error) {
	raw, err := c.QueryUpstream(ctx, inbox, contract.Query{Op: "task", ID: id})
	if err != nil {
		return MirrorDetail{}, err
	}
	var td TaskDetail
	if err := json.Unmarshal(raw, &td); err != nil || td.Task.ID != id {
		return MirrorDetail{}, fail("bad_reply", "the Inbox's task is not readable")
	}
	c.mirrorInfo(inbox, td.Task)
	for _, sm := range td.Messages {
		m := sm.Msg
		switch m.Kind {
		case contract.KindText, contract.KindVoice, contract.KindQuick, contract.KindResult, contract.KindNotice:
			if m.ReplyTo == "" {
				m.ReplyTo = id // the message that submitted the task
			}
			if m.ID == "" || m.At == 0 {
				continue
			}
			c.st.PutRemote(inbox, m, "new")
		}
	}
	for _, m := range td.Asks {
		if m.Ask == nil {
			continue
		}
		state := "closed"
		if slices.Contains(td.Task.Waiting, m.ID) {
			state = "waiting"
		}
		if r, ok, _ := c.st.Remote(inbox, m.ID); ok {
			if state == "closed" && (r.State == "waiting" || r.State == "answering") {
				c.st.SetRemote(inbox, m.ID, "closed", r.Verdict)
			}
			continue
		}
		c.st.PutRemote(inbox, m, state)
	}
	c.bumpPanel()
	return c.UpstreamTask(inbox, id)
}

// mirrorInfo records a task as an upstream's task list describes it.
func (c *Core) mirrorInfo(inbox string, ti TaskInfo) {
	if ti.ID == "" {
		return
	}
	t := store.RemoteTask{Inbox: inbox, ID: ti.ID, Thread: ti.Thread, Title: ti.Title, App: ti.App, Agent: ti.Agent, From: ti.From,
		After: ti.After, Progress: ti.Progress, Result: ti.Result, Started: ti.Created}
	switch ti.State {
	case "open":
		t.State = "queued"
	case "claimed":
		t.State = "running"
		if len(ti.Waiting) > 0 {
			t.State = "waiting"
		}
	default:
		t.State = ti.State
	}
	if err := c.st.PutRemoteTask(t); err != nil {
		c.logf("mirror %s: %v", ti.ID, err)
	}
}

// ------------------------------------------------------------- the owner's actions

// sendUpstream queues a message for an upstream and records it in the
// mirror as sent; the upstream's acknowledgement settles it.
func (c *Core) sendUpstream(inbox string, m contract.Message) (string, error) {
	if _, ok, _ := c.st.Upstream(inbox); !ok {
		return "", fail(contract.ReasonUnknown, "not a member of the Inbox %s", inbox)
	}
	if err := contract.Validate(&m); err != nil {
		return "", err
	}
	body, _ := json.Marshal(m)
	if err := c.st.Enqueue(store.Delivery{Device: inbox, MsgID: m.ID, Kind: m.Kind, Ref: m.ID, Body: body}); err != nil {
		return "", err
	}
	c.st.PutRemote(inbox, m, "sent")
	c.kickOutbox()
	c.bumpPanel()
	return m.ID, nil
}

// SendToUpstreamTask sends the owner's text to a task of an upstream: the
// upstream gives it to the task's agent (or starts a follow-up when the
// task has ended, as its policy says).
func (c *Core) SendToUpstreamTask(inbox, id, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fail("bad_text", "empty text")
	}
	m := contract.Message{ID: contract.NewID("o-"), Kind: contract.KindText, At: now(), ReplyTo: id, Text: text}
	if t, ok, _ := c.st.RemoteTask(inbox, id); ok {
		m.Thread = t.Thread
	}
	return c.sendUpstream(inbox, m)
}

// CancelUpstreamTask asks an upstream to cancel one of its tasks.
func (c *Core) CancelUpstreamTask(inbox, id string) (string, error) {
	m := contract.Message{ID: contract.NewID("x-"), Kind: contract.KindTask, At: now(), ReplyTo: id, Task: &contract.Task{Op: "cancel"}}
	return c.sendUpstream(inbox, m)
}

// SubmitUpstreamTask gives an upstream a new task for the agents of a
// thread (its default thread when empty).
func (c *Core) SubmitUpstreamTask(inbox, thread, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", fail("bad_text", "empty text")
	}
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindTask, At: now(), Thread: thread, Text: text}
	return c.sendUpstream(inbox, m)
}

// asOwnerDevice reports whether a message from an upstream comes from it
// as one of this Inbox's own desktops: two of the owner's computers may
// each have joined the other's Inbox, and then each is both an upstream
// and a desktop of the other. What only a device sends to its Inbox (a
// task started there, task.op "new", or a cancel of one, and an answer to
// a request) is then taken as from that desktop; the rest (status, result,
// texts, read marks, requests, delegations) stays with the upstream, as
// before.
func (c *Core) asOwnerDevice(u store.Upstream, m contract.Message) bool {
	if u.Peer {
		return false
	}
	switch {
	case m.Kind == contract.KindAnswer:
	case m.Kind == contract.KindTask && m.Task != nil && (m.Task.Op == contract.OpNew || m.Task.Op == contract.OpCancel):
	default:
		return false
	}
	d, owner, err := c.st.Device(u.AID)
	return err == nil && owner && d.Kind == contract.DeviceDesktop
}
