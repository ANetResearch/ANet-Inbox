package core

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/ring"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file rings the owner's phones (feature ring, ANet Inbox 0.4.1). A
// phone that fetches its messages declares ring with hello, with a ring
// secret of its own for this Inbox and the address of its push relay. For
// the events the owner should hear while away from this computer (a task
// finished or failed, a request, the agent needing the owner at the
// computer), the Inbox queues a ring for the phone: a short ring body
// built from the copy queued for it, masked. The ringer seals each ring
// with a key derived from the secret and posts it to the relay, which
// passes it to the phone as one alert push; when a request that rang ends
// elsewhere, a close ring replaces its banner.
//
// Copies and priorities are those of 0.4.0 for every device. For a phone
// that is armed, a ring replaces the content-free wake of the copy it
// announces (the wake would otherwise displace the ring in the storage of
// the push service); the wake is sent when the ring ends without the relay
// accepting it. Every other device receives exactly what it received from
// 0.4.0.

// Ring limits and times.
const (
	ringWorkers      = 4
	ringBurst        = 20  // rings per phone and ringBurstWindow; further events keep their wake
	ringBurstWindow  = 600 // seconds
	ringAttnWindow   = 600 // one attention ring per task and phone in this many seconds
	ringEventWindow  = 900 // the deadline of a result, attention and close ring after its event
	ringCheckEvery   = 60  // presence of an entry in check is evaluated this often
	ringRetestAfter  = 3600
	ringArmedActiveS = 75  // an armed phone counts as active this long after its presence report
	ringMaxPerDevice = 64  // entries handled per device and round
	hubHostTTL       = 600 // the hub's host is read again after this long
	hubHostRetry     = 30  // and after this long while the node does not answer
)

// ringRetry is the schedule of retries after a failure of the relay or the
// network: 2 s, 8 s, 30 s, 2 min, then every 5 min until the deadline.
var ringRetry = []int64{2, 8, 30, 120, 300}

// ringer is the ringer's state.
type ringer struct {
	mu   sync.Mutex
	held map[string]bool // devices a worker is handling
	sig  chan struct{}
	out  sync.WaitGroup // attempts in flight

	// post makes one ring call; tests replace it.
	post func(ctx context.Context, target string, call contract.RingCall) ring.Result
	rnd  io.Reader // nonces; nil: crypto/rand
	opts ring.Options

	hubMu   sync.Mutex
	hub     string // the host of the node's hub, as last read
	hubAt   int64
	hubFail bool                   // the last read failed: it is retried after hubHostRetry
	hubURL  func() (string, error) // the node's hub URL; tests replace it
}

func newRinger() ringer {
	return ringer{held: map[string]bool{}, sig: make(chan struct{}, 1)}
}

// SetRingOptions adjusts the client of ring calls (test rigs: their own
// roots, a relay on a private address). It takes effect before Run.
func (c *Core) SetRingOptions(o ring.Options) { c.rg.opts = o }

// kickRinger wakes the ringer at once.
func (c *Core) kickRinger() {
	select {
	case c.rg.sig <- struct{}{}:
	default:
	}
}

// sendDueRings lets the ringer handle what has become due (the run loop's
// tick).
func (c *Core) sendDueRings() { c.kickRinger() }

// runRinger runs the ringer's workers until ctx ends, then waits for the
// attempts in flight.
func (c *Core) runRinger(ctx context.Context) {
	if c.rg.post == nil {
		cl := ring.New(c.Version, c.rg.opts)
		c.rg.post = cl.Post
	}
	work := make(chan string)
	var wg sync.WaitGroup
	for range ringWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for dev := range work {
				c.ringDevice(ctx, dev)
				c.rg.mu.Lock()
				delete(c.rg.held, dev)
				c.rg.mu.Unlock()
			}
		}()
	}
	defer func() {
		close(work)
		wg.Wait()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.rg.sig:
		}
		devs, err := c.st.RingDevices(now())
		if err != nil {
			c.logf("ring: %v", err)
			continue
		}
		for _, d := range devs {
			c.rg.mu.Lock()
			busy := c.rg.held[d]
			if !busy {
				c.rg.held[d] = true
			}
			c.rg.mu.Unlock()
			if busy {
				continue
			}
			select {
			case work <- d:
			case <-ctx.Done():
				return
			}
		}
	}
}

// ringRound handles every device with work once, one after another (tests).
func (c *Core) ringRound(ctx context.Context) {
	if c.rg.post == nil {
		cl := ring.New(c.Version, c.rg.opts)
		c.rg.post = cl.Post
	}
	devs, _ := c.st.RingDevices(now())
	for _, d := range devs {
		c.ringDevice(ctx, d)
	}
}

// ------------------------------------------------------------- armed

// ringHosts are the hosts a ring may be posted to: the policy's
// ring_hosts, or the host of the node's hub ("" while it is not known).
func (c *Core) ringHosts(pol routing.Policy) []string {
	if len(pol.RingHosts) > 0 {
		return pol.RingHosts
	}
	if h := c.hubHost(); h != "" {
		return []string{h}
	}
	return nil
}

// hubHost is the host of the hub the node reports, read again every ten
// minutes, and after 30 s when the last read failed or gave no host; ""
// while the node has never reported it. A host once read stays until the
// node reports another: a failed read, or a status without a hub URL,
// keeps it.
func (c *Core) hubHost() string {
	c.rg.hubMu.Lock()
	defer c.rg.hubMu.Unlock()
	t := now()
	ttl := int64(hubHostTTL)
	if c.rg.hubFail {
		ttl = hubHostRetry
	}
	if c.rg.hubAt != 0 && t-c.rg.hubAt < ttl {
		return c.rg.hub
	}
	get := c.rg.hubURL
	if get == nil {
		get = func() (string, error) {
			s, err := c.node.Status()
			return s.HubURL, err
		}
	}
	raw, err := get()
	c.rg.hubAt = t
	h := ""
	if err == nil {
		h = hostOf(raw)
	}
	c.rg.hubFail = h == ""
	if h != "" {
		c.rg.hub = h
	}
	return c.rg.hub
}

// hostOf is the host of a URL in lower case ("" when it has none).
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "//" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// ringHostOK reports whether a ring may go to the host of url; while the
// node does not report its hub (and the policy names no hosts), a
// declaration accepted before keeps its host.
func (c *Core) ringHostOK(pol routing.Policy, raw string) bool {
	host, err := contract.RingHost(raw)
	if err != nil {
		return false
	}
	hosts := c.ringHosts(pol)
	return hosts == nil || slices.Contains(hosts, host)
}

// ringValid reports whether the declaration row is the device's current
// one: declared with ring by a phone that fetches, not older than its
// latest hello.
func ringValid(d store.Device, row store.Ring, ok bool) bool {
	return ok && Wakeable(d) && d.Has(contract.FeatRing) && row.DeclaredAt >= d.HelloAt
}

// ringArmed reports whether the Inbox rings the device now.
func (c *Core) ringArmed(d store.Device, row store.Ring, ok bool, pol routing.Policy) bool {
	if !pol.PhoneRing || !ringValid(d, row, ok) || !c.ringHostOK(pol, row.URL) {
		return false
	}
	switch row.State {
	case contract.RingArmed, contract.RingError:
		return true
	case contract.RingUnsupported:
		return now()-row.StateAt >= ringRetestAfter // the next ring tests the relay again
	}
	return false
}

// armedRings returns the declarations of the devices the Inbox rings now.
func (c *Core) armedRings(devs []store.Device, pol routing.Policy) map[string]store.Ring {
	var any bool
	for _, d := range devs {
		if d.Kind == contract.DevicePhone && d.Has(contract.FeatRing) {
			any = true
		}
	}
	if !any || !pol.PhoneRing {
		return nil
	}
	rows, err := c.st.Rings()
	if err != nil {
		return nil
	}
	out := map[string]store.Ring{}
	for _, d := range devs {
		if row, ok := rows[d.AID]; ok && c.ringArmed(d, row, true, pol) {
			out[d.AID] = row
		}
	}
	return out
}

// RingState is the ring state of a device as the Inbox's reports and the
// local interface give it, with the tag of its valid declaration ("" for
// none) and when the relay last reported on it. A declaration whose host
// is no longer among the ring hosts (the policy's ring_hosts changed, or
// the node reports another hub) is not rung, and reads none: the phone
// declares again and learns bad_url from the answer.
func (c *Core) RingState(d store.Device) (state, tag string, at int64) {
	row, ok, _ := c.st.Ring(d.AID)
	if !ringValid(d, row, ok) {
		return contract.RingNone, "", 0
	}
	pol := c.Policy()
	if !pol.PhoneRing {
		return contract.RingOff, row.Tag, row.StateAt
	}
	if !c.ringHostOK(pol, row.URL) {
		return contract.RingNone, "", 0
	}
	return row.State, row.Tag, row.StateAt
}

// ringReport is the member ring of a sync answer: present only for a
// device whose features include ring.
func (c *Core) ringReport(d store.Device) *contract.RingReport {
	if !d.Has(contract.FeatRing) {
		return nil
	}
	st, tag, _ := c.RingState(d)
	return &contract.RingReport{State: st, Tag: tag}
}

// ------------------------------------------------------------- hello

// helloRing applies the ring declaration of a hello the device made for
// itself, after its features were stored (Declare set hello_at, which
// leaves every earlier declaration invalid): it stores the declaration,
// keeps the one before (a stale seq), or deletes it (no ring among the
// features). It returns the report of the answer, nil without ring.
func (c *Core) helloRing(d store.Device, q contract.Query, wasValid bool) *contract.RingReport {
	if !d.Has(contract.FeatRing) {
		if err := c.st.DeleteRing(d.AID); err != nil {
			c.logf("ring %s: %v", short(d.AID), err)
		}
		return nil
	}
	pol := c.Policy()
	report := func(state string) *contract.RingReport {
		r := &contract.RingReport{State: state}
		if row, ok, _ := c.st.Ring(d.AID); ringValid(d, row, ok) {
			r.Tag = row.Tag
		}
		return r
	}
	if !Wakeable(d) {
		return report(contract.RingNotPull)
	}
	secret, host, state := q.Ring.Check()
	if state != "" {
		return report(state)
	}
	if hosts := c.ringHosts(pol); !slices.Contains(hosts, host) {
		return report(contract.RingBadURL)
	}
	if q.Ring.Seq <= 0 || q.Ring.Seq <= c.st.RingSeq(d.AID) {
		if wasValid {
			c.st.TouchRing(d.AID) // the declaration held stays
		}
		return report(contract.RingStale)
	}
	row := store.Ring{Device: d.AID, Secret: secret, URL: q.Ring.URL, Seq: q.Ring.Seq, Tag: contract.RingTag(secret, q.Ring.URL)}
	if err := c.st.PutRing(row); err != nil {
		c.logf("ring %s: %v", short(d.AID), err)
		return report(contract.RingError)
	}
	c.logf("ring declared by %s", short(d.AID))
	if !pol.PhoneRing {
		return report(contract.RingOff)
	}
	return report(contract.RingArmed)
}

// ------------------------------------------------------------- queueing

// ringScope is what deliver needs to ring the phones of one message.
type ringScope struct {
	armed map[string]store.Ring
	pol   routing.Policy
}

// ringAttn marks the urgent notice by which the agent tells the owner it
// needs them at the computer (an internal marker of the routing event,
// not part of the contract): it rings, within the per-task limit.
type ringAttn struct {
	key  string // what the per-task limit counts: the task, else the thread
	task string // the task whose rung requests keep it silent ("" for none)
}

// ringFor queues the ring a copy announces to an armed phone, when it
// rings, and reports whether the ring replaced the copy's wake. m is the
// message, out the copy shaped for d, r its route, wake whether 0.4.0
// would wake the phone for it.
func (c *Core) ringFor(d store.Device, m, out contract.Message, r routing.Route, sp spec, rs *ringScope, wake bool) bool {
	if rs == nil || rs.armed == nil {
		return false
	}
	if _, ok := rs.armed[d.AID]; !ok {
		return false
	}
	t := now()
	e := store.RingEntry{Device: d.AID, Msg: m.ID, State: store.RingDue, DueAt: t, Created: t}
	command := false
	switch {
	case out.Kind == contract.KindResult && sp.ev.Class == routing.Lifecycle && out.Result != nil &&
		(out.Result.State == contract.RingKindDone || out.Result.State == contract.RingKindFailed):
		if m.Task != nil && m.Task.Parent != "" {
			return false // a subtask's result arrives silently; its parent's rings
		}
		if out.Priority() < contract.PriNormal {
			return false // the owner is present, quiet hours, or presence silences it
		}
		e.Kind, e.Group, e.Ref, e.Deadline, e.Wake = out.Result.State, m.ID, m.ReplyTo, t+ringEventWindow, wake
	case out.Kind == contract.KindAsk && sp.ev.Class == routing.Decisions && out.Ask != nil:
		if r.Quiet {
			return false // quiet hours with asks: quiet
		}
		e.Kind, e.Group, e.Ref, e.Deadline = contract.RingKindAsk, m.ID, m.ID, min(out.Ask.Expires, t+contract.RingTTLS)
		e.LastInput = sp.lastInput
		command = sp.command
		switch {
		case r.HoldUntil > t:
			// Held to the end of quiet hours: presence is evaluated then.
			e.State, e.DueAt, e.Wake = store.RingCheck, r.HoldUntil, wake
		case sp.away:
			e.Wake = wake
		default:
			// The owner is at the computer: the copy and its wake as in
			// 0.4.0, and a check when the owner may have left.
			e.State, e.DueAt = store.RingCheck, t+ringCheckEvery
			if aw := int64(rs.pol.AwayAfter); sp.lastInput > 0 && aw > 0 && sp.lastInput+aw > e.DueAt {
				e.DueAt = sp.lastInput + aw
			}
		}
	case out.Kind == contract.KindNotice && sp.attn != nil:
		if out.Priority() < contract.PriNormal {
			return false
		}
		if !c.ringAttnAllowed(d.AID, *sp.attn, t) {
			return false
		}
		e.Kind, e.Group, e.Ref, e.Deadline, e.Wake = contract.RingKindAttention, m.ID, sp.attn.key, t+ringEventWindow, wake
	default:
		return false
	}
	if c.st.CountRings(d.AID, t-ringBurstWindow, contract.RingKindClose) >= ringBurst {
		c.logf("ring %s to %s: over %d rings in %d minutes; the wake stays", e.Kind, short(d.AID), ringBurst, ringBurstWindow/60)
		return false
	}
	body, err := c.ringBody(e.Kind, out, command, t)
	if err != nil {
		c.logf("ring %s to %s: %v", e.Kind, short(d.AID), err)
		return false
	}
	e.Body = body
	if fresh, err := c.st.QueueRing(e); err != nil || !fresh {
		return false
	}
	c.kickRinger()
	return e.Wake
}

// ringBody builds the ring body of a copy and returns its canonical text:
// the copy's strings masked once more, folded, with characters replaced
// and clipped (contract.RingFor).
func (c *Core) ringBody(kind string, out contract.Message, command bool, sent int64) ([]byte, error) {
	m := out
	m.Text, m.Agent = c.mask(m.Text), c.mask(m.Agent)
	if m.Task != nil {
		t := *m.Task
		t.Title = c.mask(t.Title)
		m.Task = &t
	}
	b, err := contract.RingFor(kind, &m, command)
	if err != nil {
		return nil, err
	}
	b.Sent = sent
	return b.Encode()
}

// ringAttnAllowed applies the limits of attention rings to a phone: one
// per task in ten minutes, and none while a rung request of the task waits.
func (c *Core) ringAttnAllowed(aid string, a ringAttn, t int64) bool {
	if c.st.CountRingsRef(aid, contract.RingKindAttention, a.key, t-ringAttnWindow) > 0 {
		return false
	}
	if a.task == "" {
		return true
	}
	es, _ := c.st.DeviceRings(aid, contract.RingKindAsk, store.RingSent, store.RingDue)
	for _, e := range es {
		if ask, ok, _ := c.st.Ask(e.Ref); ok && ask.State == "waiting" && ask.TaskID == a.task {
			return false
		}
	}
	return true
}

// ringAttention rings the armed phones for an agent that needs the owner
// at the computer within a task already shown (which sends no copy to
// phones): a ring on its own, while the owner is away, outside the phone's
// quiet hours and within the limits of attention rings.
func (c *Core) ringAttention(t store.Task, tr Turn) {
	if !c.ownerAway(tr.Headless, false, tr.IdleS) {
		return
	}
	devs, err := c.st.Devices()
	if err != nil {
		return
	}
	pol := c.Policy()
	armed := c.armedRings(devs, pol)
	if len(armed) == 0 {
		return
	}
	text := strings.TrimSpace(tr.Text)
	if text == "" {
		text = c.t("Waiting for input at the computer.", "正在电脑前等待输入。")
	}
	agent := tr.Agent
	if agent == "" {
		agent = c.agentOf(t)
	}
	pri := contract.PriUrgent
	m := contract.Message{ID: contract.NewID("n-"), Kind: contract.KindNotice, At: now(), ReplyTo: t.ID, Thread: t.Thread,
		Agent: contract.Clip(agent, contract.MaxNameBytes), Text: c.mask(text), Pri: &pri, Task: c.taskObject(t)}
	ev := c.taskEvent(t, routing.Notices, "")
	ev.Pri = contract.PriUrgent
	at := time.Unix(now(), 0).In(c.loc)
	attn := &ringAttn{key: t.ID, task: t.ID}
	// Presence as for every notice: when a device shows the task, nothing
	// rings; otherwise only the device active most recently may ring.
	showing, target := c.presenceRoute(m, armed)
	if showing {
		return
	}
	for _, d := range devs {
		if _, ok := armed[d.AID]; !ok || (target != "" && d.AID != target) {
			continue
		}
		r := pol.Route(ev, routeDevice(d), at)
		if !r.Send || r.Pri < contract.PriNormal {
			continue // the agent's or the application's switch, or quiet hours
		}
		c.ringFor(d, m, m, r, spec{ev: ev, attn: attn}, &ringScope{armed: armed, pol: pol}, false)
	}
}

// ringClose queues the close ring of a request that rang, for every phone
// whose relay accepted its ring except the one that answered it, and skips
// the request's rings still waiting to go.
func (c *Core) ringClose(a store.Ask, id, reason, byName string) {
	open, _ := c.st.RingsOf(contract.RingKindAsk, a.Msg.ID, store.RingDue, store.RingCheck)
	for _, e := range open {
		c.endRing(e, store.RingSkipped, "the request closed")
	}
	devs, _ := c.st.RingsSent(a.Msg.ID)
	if len(devs) == 0 {
		return
	}
	t := now()
	b, err := contract.RingCloseFor(id, a.Msg.ID, a.Msg.Agent, reason, byName, t)
	if err != nil {
		c.logf("close ring of %s: %v", a.Msg.ID, err)
		return
	}
	b.Sent = t
	body, err := b.Encode()
	if err != nil {
		return
	}
	pol := c.Policy()
	for _, aid := range devs {
		if aid == a.ByAID {
			continue
		}
		d, ok, _ := c.st.Device(aid)
		if !ok {
			continue
		}
		e := store.RingEntry{Device: aid, Msg: id, Kind: contract.RingKindClose, Group: a.Msg.ID, Ref: a.Msg.ID, Body: body,
			State: store.RingDue, DueAt: t, Deadline: t + ringEventWindow, Wake: pol.PhoneWake && Wakeable(d), Created: t}
		c.st.QueueRing(e)
	}
	c.kickRinger()
}

// lateClose queues the close ring of a request whose ring the relay
// accepted after the request had closed.
func (c *Core) lateClose(d store.Device, e store.RingEntry) {
	a, ok, _ := c.st.Ask(e.Ref)
	if !ok || a.State == "waiting" || a.ByAID == d.AID {
		return
	}
	reason := contract.CloseAnswered
	switch a.State {
	case "expired":
		reason = contract.CloseExpired
	case "cancelled":
		reason = contract.CloseCancelled
	}
	t := now()
	id := contract.NewID("c-")
	b, err := contract.RingCloseFor(id, a.Msg.ID, a.Msg.Agent, reason, a.ByName, t)
	if err != nil {
		return
	}
	b.Sent = t
	body, err := b.Encode()
	if err != nil {
		return
	}
	c.st.QueueRing(store.RingEntry{Device: d.AID, Msg: id, Kind: contract.RingKindClose, Group: a.Msg.ID, Ref: a.Msg.ID, Body: body,
		State: store.RingDue, DueAt: t, Deadline: t + ringEventWindow, Wake: c.Policy().PhoneWake && Wakeable(d), Created: t})
	c.kickRinger()
}

// ------------------------------------------------------------- ringing

// ringDevice handles a device's work that is due: its entries to check,
// then its entries due, strictly in order; it stops at the first entry
// that has to wait (a retry).
func (c *Core) ringDevice(ctx context.Context, aid string) {
	d, ok, err := c.st.Device(aid)
	if err != nil {
		return
	}
	if !ok {
		es, _ := c.st.OpenRings(aid)
		for _, e := range es {
			c.st.FinishRing(e.ID, store.RingSkipped)
		}
		return
	}
	checks, _ := c.st.CheckRings(aid, now())
	for _, e := range checks {
		c.ringCheck(d, e)
	}
	for range ringMaxPerDevice {
		if ctx.Err() != nil {
			return
		}
		e, ok, err := c.st.HeadRing(aid)
		if err != nil || !ok || e.DueAt > now() {
			return
		}
		if !c.ringAttempt(ctx, d, e) {
			return
		}
	}
}

// ringLive reports why an entry no longer rings ("" while it does): the
// device is no longer armed, or its request no longer waits.
func (c *Core) ringLive(d store.Device, e store.RingEntry) (string, string) {
	if now() >= e.Deadline {
		return store.RingDropped, "past its deadline"
	}
	row, ok, _ := c.st.Ring(d.AID)
	if !c.ringArmed(d, row, ok, c.Policy()) {
		return store.RingSkipped, "the phone is not armed"
	}
	switch e.Kind {
	case contract.RingKindAsk:
		if a, ok, _ := c.st.Ask(e.Ref); !ok || a.State != "waiting" || (a.Msg.Ask != nil && now() >= a.Msg.Ask.Expires) {
			return store.RingSkipped, "the request closed"
		}
	case contract.RingKindClose:
		if es, _ := c.st.DeviceRings(d.AID, contract.RingKindAsk, store.RingSent); !slices.ContainsFunc(es, func(x store.RingEntry) bool { return x.Ref == e.Ref }) {
			return store.RingSkipped, "the request did not ring"
		}
	}
	return "", ""
}

// ringCheck evaluates the presence of an entry in check: away, it is due
// now; present, it is checked again in a minute, and the wake it held back
// is sent now.
func (c *Core) ringCheck(d store.Device, e store.RingEntry) {
	if state, why := c.ringLive(d, e); state != "" {
		c.endRing(e, state, why)
		return
	}
	if c.awayNow(e) {
		e.State, e.DueAt = store.RingDue, now()
		c.st.UpdateRing(e)
		return
	}
	held := e.Wake
	e.Wake = false
	e.DueAt = now() + ringCheckEvery
	// The wake held back goes only when the entry is still open: an entry
	// that ended meanwhile (the request closed) sent its wake already.
	if ok, _ := c.st.UpdateRing(e); ok && held {
		c.ringWake(d, e)
	}
}

// awayNow decides presence for an entry when it is checked: a headless
// run is away; a report of the owner's presence, or input at the terminal
// within away_after_s, is present; otherwise away.
func (c *Core) awayNow(e store.RingEntry) bool {
	if e.LastInput < 0 {
		return true
	}
	if c.Present() {
		return false
	}
	if aw := int64(c.Policy().AwayAfter); e.LastInput > 0 && aw > 0 && now()-e.LastInput < aw {
		return false
	}
	return true
}

// ringAttempt makes one attempt of the entry due at the head of its
// device's queue. It reports whether the device's next entry may follow.
func (c *Core) ringAttempt(ctx context.Context, d store.Device, e store.RingEntry) bool {
	if state, why := c.ringLive(d, e); state != "" {
		c.endRing(e, state, why)
		return true
	}
	row, ok, _ := c.st.Ring(d.AID)
	if !ok {
		c.endRing(e, store.RingSkipped, "the phone is not armed")
		return true
	}
	var b contract.RingBody
	if err := json.Unmarshal(e.Body, &b); err != nil {
		c.endRing(e, store.RingDropped, "the stored ring does not read")
		return true
	}
	seal, col, token := contract.DeriveRing(row.Secret)
	b.Sent = now()
	text, err := b.Encode()
	if err != nil {
		c.endRing(e, store.RingDropped, "the ring does not encode")
		return true
	}
	collapse := contract.RingCollapse(col, e.Group)
	sealed, err := contract.SealRing(seal, collapse, text, c.rg.rnd)
	if err != nil {
		c.endRing(e, store.RingDropped, "the ring does not seal")
		return true
	}
	c.rg.out.Add(1)
	res := c.rg.post(ctx, row.URL, contract.NewRingCall(token, sealed, collapse))
	c.rg.out.Done()
	if ctx.Err() != nil {
		return false // shutting down: the entry stays due
	}
	switch res.Kind {
	case ring.Accepted:
		if ok, _ := c.st.FinishRing(e.ID, store.RingSent); ok {
			c.logf("ring %s to %s: sent", e.Kind, short(d.AID))
		} else if e.Kind == contract.RingKindAsk {
			// The request closed while its ring was on the way: the ring
			// counts as sent, and its close follows.
			c.st.SetRingEntryState(e.ID, store.RingSent)
			c.lateClose(d, e)
		}
		if row.State != contract.RingArmed {
			c.st.SetRingState(d.AID, contract.RingArmed)
		}
		return true
	case ring.Unknown:
		c.st.SetRingState(d.AID, contract.RingUnknown)
		c.endRing(e, store.RingDropped, "the relay does not know the phone's ring")
		others, _ := c.st.OpenRings(d.AID)
		for _, o := range others {
			c.endRing(o, store.RingDropped, "the relay does not know the phone's ring")
		}
		return false
	case ring.Unsupported:
		c.st.SetRingState(d.AID, contract.RingUnsupported)
		c.endRing(e, store.RingDropped, "the relay offers no rings")
		return true
	case ring.Refused:
		c.st.SetRingState(d.AID, contract.RingError)
		why := "the relay refused it"
		if res.Reason != "" && slices.Contains(contract.RingReasons, res.Reason) {
			why += " (" + res.Reason + ")"
		} else if res.Status != 0 {
			why += " (" + strconv.Itoa(res.Status) + ")"
		}
		c.endRing(e, store.RingDropped, why)
		return true
	}
	// Retry: rate limited, a failure of the relay or the network.
	delay := ringRetry[min(e.Tries, len(ringRetry)-1)]
	why := "the relay is rate limiting"
	if res.Kind == ring.RateLimited {
		if s := int64((res.RetryAfter + time.Second - 1) / time.Second); s > 0 {
			delay = s
		}
	} else if res.Err != nil {
		why = res.Err.Error()
	}
	next := now() + delay
	if next >= e.Deadline {
		c.endRing(e, store.RingDropped, why+"; past its deadline")
		return false
	}
	e.Tries++
	e.DueAt = next
	if ok, _ := c.st.UpdateRing(e); !ok {
		return false // the entry ended meanwhile (the request closed)
	}
	c.logf("ring %s to %s: %s; again in %d s", e.Kind, short(d.AID), why, delay)
	return false
}

// endRing ends an entry that did not reach the relay (dropped, skipped),
// and sends the wake the ring replaced, as stored when the entry ended (a
// check may have sent it already).
func (c *Core) endRing(e store.RingEntry, state, why string) {
	ok, wake, err := c.st.EndRing(e.ID, state)
	if err != nil || !ok {
		return
	}
	c.logf("ring %s to %s: %s, %s", e.Kind, short(e.Device), state, why)
	if !wake {
		return
	}
	if d, ok, _ := c.st.Device(e.Device); ok {
		c.ringWake(d, e)
	}
}

// ringWake sends the wake of 0.4.0 that a ring replaced.
func (c *Core) ringWake(d store.Device, e store.RingEntry) {
	if c.Waker == nil || !Wakeable(d) || !c.Policy().PhoneWake {
		return
	}
	c.Waker(d, Wake{Msg: e.Msg, At: now(), Urgent: e.Kind == contract.RingKindAsk || e.Kind == contract.RingKindClose})
}

// ------------------------------------------------------------- status

// RingCounts counts the rings the Inbox keeps (48 hours) by state: due,
// check, sent, dropped, skipped.
func (c *Core) RingCounts() map[string]int {
	out := map[string]int{store.RingDue: 0, store.RingCheck: 0, store.RingSent: 0, store.RingDropped: 0, store.RingSkipped: 0}
	for k, v := range c.st.RingCounts() {
		out[k] = v
	}
	return out
}

// DeviceRing is a device as the local interface lists it: for a phone,
// its ring state and when the relay last reported on it.
type DeviceRing struct {
	store.Device
	Ring   string `json:"ring,omitempty"`
	RingAt int64  `json:"ring_at,omitempty"`
}

// DevicesWithRing lists the devices of the group with the ring state of
// each phone.
func (c *Core) DevicesWithRing() ([]DeviceRing, error) {
	devs, err := c.st.Devices()
	if err != nil {
		return nil, err
	}
	out := []DeviceRing{}
	for _, d := range devs {
		x := DeviceRing{Device: d}
		if d.Kind == contract.DevicePhone {
			x.Ring, _, x.RingAt = c.RingState(d)
		}
		out = append(out, x)
	}
	return out, nil
}
