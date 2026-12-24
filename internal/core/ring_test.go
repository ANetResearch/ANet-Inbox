package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/ring"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// The tests of the feature ring (ANet Inbox 0.4.1): declarations, the
// routing of rings, the ringer and presence.

const (
	ringURL   = "https://hub.example.org/push/v1/ring"
	phone2AID = "bafyrei" + "jjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjjj"
)

func ringSecret(b byte) [32]byte {
	var s [32]byte
	for i := range s {
		s[i] = b + byte(i)
	}
	return s
}

// relayCall is one ring call the fake relay received.
type relayCall struct {
	URL  string
	Call contract.RingCall
}

// fakeRelay answers ring calls: Accepted unless reply says otherwise.
type fakeRelay struct {
	mu    sync.Mutex
	calls []relayCall
	reply func(n int, call contract.RingCall) ring.Result
	delay time.Duration
}

func (r *fakeRelay) post(ctx context.Context, url string, call contract.RingCall) ring.Result {
	r.mu.Lock()
	r.calls = append(r.calls, relayCall{url, call})
	n := len(r.calls)
	reply, delay := r.reply, r.delay
	r.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	if reply != nil {
		return reply(n, call)
	}
	return ring.Result{Kind: ring.Accepted, Status: 202}
}

func (r *fakeRelay) all() []relayCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]relayCall{}, r.calls...)
}

// wakeLog records the wakes the routing policy asks for.
type wakeLog struct {
	mu   sync.Mutex
	list []string // aid:msg
}

func (w *wakeLog) add(d store.Device, x Wake) {
	w.mu.Lock()
	w.list = append(w.list, d.AID+":"+x.Msg)
	w.mu.Unlock()
}

func (w *wakeLog) for_(aid, msg string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, x := range w.list {
		if x == aid+":"+msg {
			n++
		}
	}
	return n
}

func (w *wakeLog) count(aid string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, x := range w.list {
		if strings.HasPrefix(x, aid+":") {
			n++
		}
	}
	return n
}

// ringCore is a core whose node reports the hub hub.example.org, with a
// phone of 1.3 that declared ring, a fake relay and a record of wakes.
func ringCore(t *testing.T) (*Core, *fakeRelay, *wakeLog, *int64) {
	t.Helper()
	c := newCore(t)
	clock := goldenT0
	at(t, &clock)
	c.SetLocation(zoneFor(clock, 12))
	c.rg.hubURL = func() (string, error) { return "https://hub.example.org", nil }
	relay := &fakeRelay{}
	c.rg.post = relay.post
	wl := &wakeLog{}
	c.Waker = wl.add
	addDevice(t, c, phone13AID, contract.DevicePhone, "Phone 13", phone13...)
	if r := ringHello(t, c, phone13AID, ringSecret(1), ringURL, 1000); r == nil || r.State != contract.RingArmed {
		t.Fatalf("declaration %+v", r)
	}
	return c, relay, wl, &clock
}

// ringHello is the hello of a phone of 1.3 with a ring declaration.
func ringHello(t *testing.T, c *Core, aid string, secret [32]byte, url string, seq int64) *contract.RingReport {
	t.Helper()
	q := contract.Query{Op: "hello", Contract: "1.3", Features: append(append([]string{}, phone13...), contract.FeatRing),
		Ring: &contract.RingDecl{Key: contract.RingKey(secret), URL: url, Seq: seq}}
	return helloReport(t, c, aid, q)
}

func helloReport(t *testing.T, c *Core, aid string, q contract.Query) *contract.RingReport {
	t.Helper()
	res, err := c.Query(aid, q)
	if err != nil {
		t.Fatal(err)
	}
	return res.(Hello).Ring
}

func syncReport(t *testing.T, c *Core, aid string) *contract.RingReport {
	t.Helper()
	res, err := c.Query(aid, contract.Query{Op: "sync"})
	if err != nil {
		t.Fatal(err)
	}
	return res.(SyncReply).Ring
}

// rings returns what is queued for a device, oldest first.
func rings(t *testing.T, c *Core, aid string) []store.RingEntry {
	t.Helper()
	var out []store.RingEntry
	for _, k := range contract.RingKinds {
		es, err := c.st.DeviceRings(aid, k)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, es...)
	}
	slices.SortFunc(out, func(a, b store.RingEntry) int { return int(a.ID - b.ID) })
	return out
}

func ringOf(t *testing.T, c *Core, aid, msg string) (store.RingEntry, bool) {
	t.Helper()
	for _, e := range rings(t, c, aid) {
		if e.Msg == msg {
			return e, true
		}
	}
	return store.RingEntry{}, false
}

// opened opens a ring call with a secret, checking the binding of the
// collapse value.
func opened(t *testing.T, secret [32]byte, call contract.RingCall) contract.RingBody {
	t.Helper()
	seal, col, token := contract.DeriveRing(secret)
	if call.V != 1 || call.Token != contract.NewRingCall(token, nil, "").Token {
		t.Fatalf("call %+v", call)
	}
	sealed, err := contract.DecodeRingSealed(call.Body)
	if err != nil {
		t.Fatal(err)
	}
	text, err := contract.OpenRing(seal, call.Collapse, sealed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := contract.ParseRing(text)
	if err != nil {
		t.Fatal(err)
	}
	if contract.RingCollapse(col, b.Group()) != call.Collapse {
		t.Fatalf("collapse of %s", b.ID)
	}
	return b
}

func idle(s int) *int { return &s }

// agentTask is a shown task of Claude Code.
func agentTask(t *testing.T, c *Core, title string) store.Task {
	t.Helper()
	task, _, err := c.StartTask(TaskRequest{Thread: "claude:proj", Agent: "Claude Code", App: "claude-code", Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func lastMsg(t *testing.T, c *Core, aid string) contract.Message {
	t.Helper()
	q := outbox(t, c, aid)
	if len(q) == 0 {
		t.Fatal("nothing queued")
	}
	return q[len(q)-1].Msg
}

// ------------------------------------------------------------- hello

func TestRingDeclaration(t *testing.T) {
	c, _, _, clock := ringCore(t)
	var logs []string
	var lmu sync.Mutex
	c.logf = func(f string, a ...any) { lmu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); lmu.Unlock() }
	s1 := ringSecret(1)
	d, _, _ := c.st.Device(phone13AID)
	if !d.Has(contract.FeatRing) {
		t.Fatal("hello dropped the feature ring")
	}
	row, ok, _ := c.st.Ring(phone13AID)
	if !ok || row.Tag != contract.RingTag(s1, ringURL) || row.Seq != 1000 {
		t.Fatalf("row %+v", row)
	}
	if r := syncReport(t, c, phone13AID); r == nil || r.State != contract.RingArmed || r.Tag != row.Tag {
		t.Fatalf("sync %+v", r)
	}
	// A newer declaration replaces it; one not newer is stale and the one
	// held stays valid.
	*clock += 10
	s2 := ringSecret(50)
	if r := ringHello(t, c, phone13AID, s2, ringURL, 2000); r.State != contract.RingArmed || r.Tag != contract.RingTag(s2, ringURL) {
		t.Fatalf("replace %+v", r)
	}
	*clock += 10
	if r := ringHello(t, c, phone13AID, ringSecret(9), ringURL, 2000); r.State != contract.RingStale || r.Tag != contract.RingTag(s2, ringURL) {
		t.Fatalf("stale %+v", r)
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingArmed || r.Tag != contract.RingTag(s2, ringURL) {
		t.Fatalf("after stale %+v", r)
	}
	// Refusals answer hello and leave the device not armed.
	bad := []struct {
		key, url, want string
	}{
		{"short", ringURL, contract.RingBadKey},
		{contract.RingKey(s1) + "A", ringURL, contract.RingBadKey},
		{contract.RingKey(s1), "http://hub.example.org/push/v1/ring", contract.RingBadURL},
		{contract.RingKey(s1), "https://203.0.113.7/push/v1/ring", contract.RingBadURL},
		{contract.RingKey(s1), "https://other.example.org/push/v1/ring", contract.RingBadURL},
		{contract.RingKey(s1), "https://hub.example.org/push/v1/ring/x", contract.RingBadURL},
		{contract.RingKey(s1), "https://hub.example.org/push/v1/ring?a=1", contract.RingBadURL},
		{contract.RingKey(s1), "https://u@hub.example.org/push/v1/ring", contract.RingBadURL},
		{contract.RingKey(s1), "https://hub.example.org/push/v1/ring#f", contract.RingBadURL},
		{contract.RingKey(s1), "https://" + strings.Repeat("a", 190) + ".org/push/v1/ring", contract.RingBadURL},
	}
	for i, b := range bad {
		*clock += 10
		q := contract.Query{Op: "hello", Contract: "1.3", Features: append(append([]string{}, phone13...), contract.FeatRing),
			Ring: &contract.RingDecl{Key: b.key, URL: b.url, Seq: int64(3000 + i)}}
		if r := helloReport(t, c, phone13AID, q); r.State != b.want || r.Tag != "" {
			t.Errorf("%s %s: %+v", b.key, b.url, r)
		}
		if r := syncReport(t, c, phone13AID); r.State != contract.RingNone {
			t.Errorf("after a refusal: %+v", r)
		}
	}
	// The feature without the object.
	*clock += 10
	if r := helloReport(t, c, phone13AID, contract.Query{Op: "hello", Contract: "1.3", Features: append(append([]string{}, phone13...), contract.FeatRing)}); r.State != contract.RingBadKey {
		t.Fatalf("no object %+v", r)
	}
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, ringURL, 9000); r.State != contract.RingArmed {
		t.Fatalf("again %+v", r)
	}
	// Not a phone that fetches.
	addCard(t, c)
	if r := ringHello(t, c, cardAID, s1, ringURL, 1); r.State != contract.RingNotPull {
		t.Fatalf("card %+v", r)
	}
	addDevice(t, c, phoneAID, contract.DevicePhone, "Old phone", "ask", "result")
	q := contract.Query{Op: "hello", Contract: "1.3", Features: []string{"ask", "result", contract.FeatRing}, Ring: &contract.RingDecl{Key: contract.RingKey(s1), URL: ringURL, Seq: 1}}
	if r := helloReport(t, c, phoneAID, q); r.State != contract.RingNotPull {
		t.Fatalf("without pull %+v", r)
	}
	// A registrar's hello for a device it registered changes no
	// declaration.
	addDevice(t, c, regAID, contract.DeviceRegistrar, "ANet Local")
	c.st.PutDevice(store.Device{AID: phone2AID, Kind: contract.DevicePhone, Name: "Phone 2", Features: phone13, Limits: contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2, Via: regAID, Added: now()})
	*clock += 10
	if r := ringHello(t, c, phone2AID, s1, ringURL, 100); r.State != contract.RingArmed {
		t.Fatalf("phone 2 %+v", r)
	}
	*clock += 10
	reg := contract.Query{Op: "hello", AID: phone2AID, Contract: "1.3", Features: append(append([]string{}, phone13...), contract.FeatRing),
		Ring: &contract.RingDecl{Key: contract.RingKey(s2), URL: ringURL, Seq: 200}}
	if r := helloReport(t, c, regAID, reg); r == nil || r.State != contract.RingArmed || r.Tag != contract.RingTag(s1, ringURL) {
		t.Fatalf("registrar %+v", r)
	}
	if row, _, _ := c.st.Ring(phone2AID); row.Seq != 100 {
		t.Fatalf("a registrar changed the declaration: %+v", row)
	}
	reg.Features, reg.Ring = phone13, nil
	helloReport(t, c, regAID, reg)
	if _, ok, _ := c.st.Ring(phone2AID); !ok {
		t.Fatal("a registrar deleted the declaration")
	}
	// A hello without ring deletes the declaration; neither answer reports.
	*clock += 10
	if r := helloReport(t, c, phone13AID, contract.Query{Op: "hello", Contract: "1.3", Features: phone13}); r != nil {
		t.Fatalf("without ring %+v", r)
	}
	if _, ok, _ := c.st.Ring(phone13AID); ok {
		t.Fatal("the declaration stayed")
	}
	if r := syncReport(t, c, phone13AID); r != nil {
		t.Fatalf("sync without ring %+v", r)
	}
	// A seq once declared stays used.
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, ringURL, 9000); r.State != contract.RingStale {
		t.Fatalf("seq after deletion %+v", r)
	}
	// The switch phone_ring.
	*clock += 10
	ringHello(t, c, phone13AID, s1, ringURL, 9001)
	patch(t, c, `{"phone_ring": false}`)
	if r := syncReport(t, c, phone13AID); r.State != contract.RingOff {
		t.Fatalf("off %+v", r)
	}
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, ringURL, 9002); r.State != contract.RingOff || r.Tag == "" {
		t.Fatalf("hello off %+v", r)
	}
	patch(t, c, `{"phone_ring": true}`)
	// The policy's ring hosts replace the hub's host.
	patch(t, c, `{"ring_hosts": ["relay.example.net"]}`)
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, ringURL, 9003); r.State != contract.RingBadURL {
		t.Fatalf("outside ring_hosts %+v", r)
	}
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, "https://relay.example.net:8443/push/v1/ring", 9004); r.State != contract.RingArmed {
		t.Fatalf("ring_hosts %+v", r)
	}
	if _, err := c.PatchPolicy([]byte(`{"ring_hosts": ["10.0.0.1"]}`)); err == nil {
		t.Fatal("an IP address in ring_hosts")
	}
	patch(t, c, `{"ring_hosts": []}`)
	// Without the node's hub, declarations are refused.
	c.rg.hubURL = func() (string, error) { return "", fmt.Errorf("node down") }
	c.rg.hubAt, c.rg.hub = 0, ""
	*clock += 10
	if r := ringHello(t, c, phone13AID, s1, ringURL, 9005); r.State != contract.RingBadURL {
		t.Fatalf("hub unknown %+v", r)
	}

	// The secret is in no record, answer, audit entry or log.
	devs, _ := c.Query(phone13AID, contract.Query{Op: "devices"})
	hello, _ := c.Query(phone13AID, contract.Query{Op: "hello", Contract: "1.3", Features: append(append([]string{}, phone13...), contract.FeatRing),
		Ring: &contract.RingDecl{Key: contract.RingKey(s1), URL: ringURL, Seq: 9006}})
	list, _ := c.DevicesWithRing()
	audit, _ := c.st.AuditTrail(1000)
	var all []string
	for _, v := range []any{devs, hello, list, audit, c.Status()} {
		b, _ := json.Marshal(v)
		all = append(all, string(b))
	}
	lmu.Lock()
	all = append(all, logs...)
	lmu.Unlock()
	for _, s := range [][32]byte{s1, s2} {
		key := contract.RingKey(s)
		for _, text := range all {
			if strings.Contains(text, key) || strings.Contains(text, key[:20]) {
				t.Fatalf("the ring secret appears in %.200s", text)
			}
		}
	}
	if ds := fmt.Sprintf("%v %#v", contract.RingDecl{Key: contract.RingKey(s1), URL: ringURL}, contract.RingDecl{Key: contract.RingKey(s1)}); strings.Contains(ds, contract.RingKey(s1)) {
		t.Fatal(ds)
	}
}

func TestRingReportAfterDowngrade(t *testing.T) {
	c, _, _, clock := ringCore(t)
	// A device without ring gets no report.
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", phone13...)
	c.st.Declare(phoneAID, "1.3", phone13, contract.DefaultLimits(contract.DevicePhone), 2, "")
	if r := syncReport(t, c, phoneAID); r != nil {
		t.Fatalf("report without ring %+v", r)
	}
	if b, _ := json.Marshal(SyncReply{Messages: []json.RawMessage{}}); strings.Contains(string(b), "ring") {
		t.Fatal(string(b))
	}
	// A hello under 0.4.0 (which stores the features and sets hello_at
	// without touching the ring table) leaves the declaration invalid.
	*clock += 5
	c.st.Declare(phone13AID, "1.3", append(append([]string{}, phone13...), contract.FeatRing), contract.DefaultLimits(contract.DevicePhone), 2, "")
	if r := syncReport(t, c, phone13AID); r == nil || r.State != contract.RingNone || r.Tag != "" {
		t.Fatalf("after a 0.4.0 hello %+v", r)
	}
	task := agentTask(t, c, "Build")
	c.Finish(task.ID, "done", "Built.", "")
	if es := rings(t, c, phone13AID); len(es) != 0 {
		t.Fatalf("rang with an invalid declaration: %+v", es)
	}
}

// ------------------------------------------------------------- results

func TestRingResults(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", phone13...)
	c.st.Declare(phoneAID, "1.3", phone13, contract.DefaultLimits(contract.DevicePhone), 2, "")

	// Finished while the owner is away: a ring replaces the wake.
	t1 := agentTask(t, c, "Fix the flaky login test")
	c.Finish(t1.ID, "done", "The test waited on a stale fixture;\nit is fixed and all 214 tests pass.", "")
	res := lastMsg(t, c, phone13AID)
	if res.Kind != contract.KindResult || res.Priority() != contract.PriNormal {
		t.Fatalf("copy %+v", res)
	}
	e, ok := ringOf(t, c, phone13AID, res.ID)
	if !ok || e.Kind != "done" || e.State != store.RingDue || !e.Wake || e.Deadline != *clock+900 {
		t.Fatalf("entry %+v", e)
	}
	if wl.for_(phone13AID, res.ID) != 0 || wl.for_(phoneAID, res.ID) != 1 {
		t.Fatalf("wakes %v", wl.list)
	}
	c.ringRound(t.Context())
	calls := relay.all()
	if len(calls) != 1 || calls[0].URL != ringURL {
		t.Fatalf("calls %+v", calls)
	}
	b := opened(t, ringSecret(1), calls[0].Call)
	if b.Kind != "done" || b.ID != res.ID || b.Ref != t1.ID || b.Title != "Fix the flaky login test" || b.Agent != "Claude Code" ||
		b.Body != "The test waited on a stale fixture; it is fixed and all 214 tests pass." || b.Urgency != 1 || b.Sent != *clock || b.Task != "" {
		t.Fatalf("body %+v", b)
	}
	if e, _ := ringOf(t, c, phone13AID, res.ID); e.State != store.RingSent {
		t.Fatalf("after 202 %+v", e)
	}

	// Present at the terminal: silent copy, no ring, no wake.
	for _, state := range []string{"done", "failed"} {
		tk := agentTask(t, c, "Typing "+state)
		c.FinishIdle(tk.ID, state, "x", "", idle(5))
		m := lastMsg(t, c, phone13AID)
		if m.Priority() != contract.PriSilent {
			t.Fatalf("%s while typing %+v", state, m)
		}
		if _, ok := ringOf(t, c, phone13AID, m.ID); ok || wl.for_(phone13AID, m.ID) != 0 {
			t.Fatalf("%s while typing rang", state)
		}
	}
	// Failed while away: urgency 2.
	t2 := agentTask(t, c, "Deploy")
	c.finish(t2.ID, "failed", "Claude Code stopped: a server error.", "", nil)
	m := lastMsg(t, c, phone13AID)
	if e, ok := ringOf(t, c, phone13AID, m.ID); !ok || e.Kind != "failed" {
		t.Fatalf("failed %+v", e)
	}
	// Cancelled, text, notice, progress, a subtask's result: no ring; the
	// wakes are those of 0.4.0.
	before := len(rings(t, c, phone13AID))
	t3 := agentTask(t, c, "Cancel me")
	c.Finish(t3.ID, "cancelled", "Stopped.", "")
	t4 := agentTask(t, c, "Talk")
	id, _ := c.Say(t4.ID, "Halfway there", nil)
	nid, _, _ := c.Notify(NoticeRequest{Text: "The disk is almost full", Thread: "claude:proj"})
	urgent := contract.PriUrgent
	uid, _, _ := c.Notify(NoticeRequest{Text: "Urgent from MCP", Thread: "claude:other", Pri: &urgent})
	c.TaskStatus(t4.ID, contract.Status{State: "running", Ev: contract.EvMilestone, Step: "Build", N: 1, Of: 2})
	sub, _, _ := c.StartTask(TaskRequest{Thread: "claude:proj", Agent: "Claude Code", App: "claude-code", Title: "Subtask", Parent: t4.ID})
	c.Finish(sub.ID, "done", "Sub done.", "")
	if n := len(rings(t, c, phone13AID)); n != before {
		t.Fatalf("rings for cancelled, text, notice, progress or a subtask: %+v", rings(t, c, phone13AID)[before:])
	}
	for _, x := range []string{id, nid, uid} {
		if wl.for_(phone13AID, x) != 1 {
			t.Fatalf("the wake of %s: %v", x, wl.list)
		}
	}

	// Presence: the phone shows the task, so the result is silent and does
	// not ring; another device active more recently keeps the alert.
	t5 := agentTask(t, c, "Watched")
	c.Presence(device(t, c, phone13AID), contract.Query{Op: "presence", Focus: t5.ID})
	c.Finish(t5.ID, "done", "Watched done.", "")
	m = lastMsg(t, c, phone13AID)
	if _, ok := ringOf(t, c, phone13AID, m.ID); ok || m.Priority() != contract.PriSilent {
		t.Fatalf("a shown task rang %+v", m)
	}
	*clock += 10
	c.Presence(device(t, c, phoneAID), contract.Query{Op: "presence"})
	t6 := agentTask(t, c, "Elsewhere")
	c.Finish(t6.ID, "done", "Done elsewhere.", "")
	m = lastMsg(t, c, phone13AID)
	if _, ok := ringOf(t, c, phone13AID, m.ID); ok {
		t.Fatal("a phone not the most recently active rang")
	}
}

func TestRingBurstCap(t *testing.T) {
	c, _, wl, _ := ringCore(t)
	var ids []string
	for i := range ringBurst + 2 {
		tk := agentTask(t, c, fmt.Sprintf("Task %d", i))
		c.Finish(tk.ID, "done", "ok", "")
		ids = append(ids, lastMsg(t, c, phone13AID).ID)
	}
	if n := len(rings(t, c, phone13AID)); n != ringBurst {
		t.Fatalf("%d rings", n)
	}
	for _, id := range ids[ringBurst:] {
		if wl.for_(phone13AID, id) != 1 {
			t.Fatalf("an event beyond the cap lost its wake: %v", wl.list)
		}
	}
}

// ------------------------------------------------------------- requests

func TestRingRequests(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	tk := agentTask(t, c, "Release")
	// Away: at once, the wake replaced.
	a, err := c.CreateAsk(AskRequest{Text: "Bash: npm test -- --runInBand", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Tool: "Bash",
		Command: "npm test -- --runInBand", Detail: `{"command":"npm test -- --runInBand"}`, Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := ringOf(t, c, phone13AID, a.Msg.ID)
	if !ok || e.State != store.RingDue || !e.Wake || e.Kind != "ask" || e.Deadline != a.Msg.Ask.Expires {
		t.Fatalf("entry %+v", e)
	}
	if wl.for_(phone13AID, a.Msg.ID) != 0 {
		t.Fatal("the wake was sent beside the ring")
	}
	if m := lastMsg(t, c, phone13AID); m.ID != a.Msg.ID || m.Priority() != contract.PriUrgent {
		t.Fatalf("copy %+v", m)
	}
	c.ringRound(t.Context())
	b := opened(t, ringSecret(1), relay.all()[0].Call)
	if b.Kind != "ask" || b.Ref != a.Msg.ID || b.Task != tk.ID || b.Title != "Release" || b.Body != "Bash: npm test -- --runInBand" ||
		b.Ask == nil || b.Ask.Type != "approval" || b.Ask.Risk != 1 || b.Ask.Deny != 1 || b.Ask.Clipped || b.Ask.Expires != a.Msg.Ask.Expires {
		t.Fatalf("body %+v %+v", b, b.Ask)
	}
	// A file write keeps its content in detail: clipped.
	w, _ := c.CreateAsk(AskRequest{Text: "Write: config.yaml", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Tool: "Write", Detail: "content", Source: "hook:claude"})
	c.ringRound(t.Context())
	calls := relay.all()
	if b := opened(t, ringSecret(1), calls[len(calls)-1].Call); b.Ref != w.Msg.ID || !b.Ask.Clipped {
		t.Fatalf("write %+v", b.Ask)
	}
	// A two requests of one task have their own collapse values.
	if calls[len(calls)-1].Call.Collapse == calls[0].Call.Collapse {
		t.Fatal("two requests share a collapse value")
	}

	// Present at creation: copy and wake as in 0.4.0, an entry to check
	// when the owner may have left.
	p, _ := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, IdleS: idle(5), Source: "hook:claude"})
	e, _ = ringOf(t, c, phone13AID, p.Msg.ID)
	if e.State != store.RingCheck || e.Wake || e.DueAt != *clock-5+120 || e.LastInput != *clock-5 {
		t.Fatalf("present %+v", e)
	}
	if lm := lastMsg(t, c, phone13AID); wl.for_(phone13AID, p.Msg.ID) != 1 || lm.Priority() != contract.PriUrgent {
		t.Fatal("the request lost its copy or wake")
	}
	n := len(relay.all())
	*clock += 100
	c.ringRound(t.Context())
	if len(relay.all()) != n {
		t.Fatal("rang before the owner left")
	}
	*clock += 15 // the last input was 120 s ago
	c.ringRound(t.Context())
	if len(relay.all()) != n+1 {
		t.Fatal("no ring after the owner left")
	}
	if b := opened(t, ringSecret(1), relay.all()[n].Call); b.Ref != p.Msg.ID {
		t.Fatalf("ring %+v", b)
	}
	// Present again at the check: no ring.
	q, _ := c.CreateAsk(AskRequest{Text: "Bash: make install", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, IdleS: idle(5), Source: "hook:claude"})
	c.ReportPresence(true, 600)
	*clock += 200
	c.ringRound(t.Context())
	e, _ = ringOf(t, c, phone13AID, q.Msg.ID)
	if e.State != store.RingCheck || e.DueAt != *clock+60 || len(relay.all()) != n+1 {
		t.Fatalf("present at the check %+v", e)
	}
	c.ReportPresence(false, 0)
	// A headless run is away even with presence reported.
	c.ReportPresence(true, 600)
	h, _ := c.CreateAsk(AskRequest{Text: "Bash: ls", Risk: 1, Thread: tk.Thread, Headless: true, Source: "scheduler"})
	if e, _ := ringOf(t, c, phone13AID, h.Msg.ID); e.State != store.RingDue {
		t.Fatalf("headless %+v", e)
	}
	c.ReportPresence(false, 0)
	_ = a
}

func TestRingRequestsInQuietHours(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	// Quiet hours of the phone from now to an hour later.
	loc := zoneFor(*clock, 23) // 23:xx
	c.SetLocation(loc)
	patch(t, c, `{"quiet":{"phone":{"on":true,"from":"22:00","to":"23:59","asks":"hold"}}}`)
	held, _ := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, Thread: "claude:proj", Source: "hook:claude", TTL: 86400})
	e, ok := ringOf(t, c, phone13AID, held.Msg.ID)
	if !ok || e.State != store.RingCheck || !e.Wake || e.DueAt <= *clock {
		t.Fatalf("held %+v", e)
	}
	if wl.for_(phone13AID, held.Msg.ID) != 0 {
		t.Fatal("the held wake was queued beside the ring")
	}
	end := e.DueAt
	// A second held request, cancelled before the end: skipped, its wake
	// sent.
	gone, _ := c.CreateAsk(AskRequest{Text: "Bash: make clean", Risk: 1, Thread: "claude:proj", Source: "hook:claude", TTL: 86400})
	c.CancelAsk(gone.Msg.ID)
	if e, _ := ringOf(t, c, phone13AID, gone.Msg.ID); e.State != store.RingSkipped || wl.for_(phone13AID, gone.Msg.ID) != 1 {
		t.Fatalf("withdrawn while held %+v", e)
	}
	// A third, made while the owner typed: held as well, and presence is
	// evaluated again at the end (the owner has long left by then).
	third, _ := c.CreateAsk(AskRequest{Text: "Bash: make docs", Risk: 1, Thread: "claude:proj", Source: "hook:claude", TTL: 86400, IdleS: idle(1)})
	if e, _ := ringOf(t, c, phone13AID, third.Msg.ID); e.State != store.RingCheck || e.DueAt != end || !e.Wake {
		t.Fatalf("held while present %+v", e)
	}
	*clock = end
	patch(t, c, `{"quiet":{"phone":{"on":false}}}`)
	c.ringRound(t.Context())
	var refs []string
	for _, call := range relay.all() {
		refs = append(refs, opened(t, ringSecret(1), call.Call).Ref)
	}
	if fmt.Sprint(refs) != fmt.Sprint([]string{held.Msg.ID, third.Msg.ID}) {
		t.Fatalf("at the end of quiet hours: %v", refs)
	}
	// asks: quiet: no ring, no wake.
	patch(t, c, `{"quiet":{"phone":{"on":true,"from":"23:00","to":"22:00","asks":"quiet"}}}`)
	quiet, _ := c.CreateAsk(AskRequest{Text: "Bash: true", Risk: 1, Thread: "claude:proj", Source: "hook:claude"})
	if _, ok := ringOf(t, c, phone13AID, quiet.Msg.ID); ok || wl.for_(phone13AID, quiet.Msg.ID) != 0 {
		t.Fatal("a quiet request rang")
	}
	// asks: deliver: at once.
	patch(t, c, `{"quiet":{"phone":{"on":true,"from":"23:00","to":"22:00","asks":"deliver"}}}`)
	del, _ := c.CreateAsk(AskRequest{Text: "Bash: false", Risk: 1, Thread: "claude:proj", Source: "hook:claude"})
	if e, _ := ringOf(t, c, phone13AID, del.Msg.ID); e.State != store.RingDue {
		t.Fatalf("deliver %+v", e)
	}
}

func TestRingHeldPresentAtTheEnd(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	c.SetLocation(zoneFor(*clock, 23))
	patch(t, c, `{"quiet":{"phone":{"on":true,"from":"22:00","to":"23:59","asks":"hold"}}}`)
	a, _ := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, Thread: "claude:proj", Source: "hook:claude", TTL: 86400})
	e, _ := ringOf(t, c, phone13AID, a.Msg.ID)
	*clock = e.DueAt
	c.ReportPresence(true, 600)
	c.ringRound(t.Context())
	if len(relay.all()) != 0 {
		t.Fatal("rang while the owner was present")
	}
	e, _ = ringOf(t, c, phone13AID, a.Msg.ID)
	if e.State != store.RingCheck || e.Wake || wl.for_(phone13AID, a.Msg.ID) != 1 {
		t.Fatalf("present at the end %+v, wakes %v", e, wl.list)
	}
	c.ReportPresence(false, 0)
	*clock += 60
	c.ringRound(t.Context())
	if len(relay.all()) != 1 {
		t.Fatal("no ring once the owner left")
	}
}

// ------------------------------------------------------------- attention

func TestRingAttention(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	// The notice branch: no task shown.
	at := Turn{Event: "attention", Source: "hook:claude", SourceRef: "sess-a", Thread: "claude:proj", Agent: "Claude Code", Text: "Claude needs your input"}
	c.Turn(at)
	n := lastMsg(t, c, phone13AID)
	e, ok := ringOf(t, c, phone13AID, n.ID)
	if !ok || e.Kind != "attention" || !e.Wake || wl.for_(phone13AID, n.ID) != 0 {
		t.Fatalf("notice branch %+v", e)
	}
	// Within ten minutes: the copy, no second ring.
	*clock += 60
	c.Turn(at)
	n2 := lastMsg(t, c, phone13AID)
	if n2.ID == n.ID {
		t.Fatal("no second notice")
	}
	if _, ok := ringOf(t, c, phone13AID, n2.ID); ok || wl.for_(phone13AID, n2.ID) != 1 {
		t.Fatal("a second attention rang within ten minutes")
	}
	// Present: no notice, no ring.
	*clock += 700
	at.IdleS = idle(3)
	c.Turn(at)
	if lastMsg(t, c, phone13AID).ID != n2.ID {
		t.Fatal("notice while present")
	}
	at.IdleS = nil
	c.Turn(at)
	if e, ok := ringOf(t, c, phone13AID, lastMsg(t, c, phone13AID).ID); !ok || e.Kind != "attention" {
		t.Fatal("no ring after ten minutes")
	}

	// The shown-task branch: no copy to phones, a ring on its own.
	start := Turn{Event: "start", Source: "hook:claude", SourceRef: "sess-s", Thread: "claude:shown", Agent: "Claude Code", Title: "Refactor the parser"}
	tr, _ := c.Turn(start)
	c.promote(tr.Task)
	before := len(outbox(t, c, phone13AID))
	sa := Turn{Event: "attention", Source: "hook:claude", SourceRef: "sess-s", Thread: "claude:shown", Agent: "Claude Code", Text: "Approve the edit at the terminal"}
	c.Turn(sa)
	for _, q := range outbox(t, c, phone13AID)[before:] {
		if q.Msg.Kind == contract.KindNotice {
			t.Fatal("the shown-task branch sent a notice")
		}
	}
	var att []store.RingEntry
	for _, e := range rings(t, c, phone13AID) {
		if e.Kind == "attention" && e.Ref == tr.Task.ID {
			att = append(att, e)
		}
	}
	if len(att) != 1 || att[0].Wake {
		t.Fatalf("shown-task ring %+v", att)
	}
	relay.mu.Lock()
	relay.calls = nil
	relay.mu.Unlock()
	c.ringRound(t.Context())
	var got []contract.RingBody
	for _, call := range relay.all() {
		got = append(got, opened(t, ringSecret(1), call.Call))
	}
	i := slices.IndexFunc(got, func(b contract.RingBody) bool { return b.ID == att[0].Msg })
	if i < 0 || got[i].Ref != tr.Task.ID || got[i].Task != tr.Task.ID || got[i].Title != "Refactor the parser" || got[i].Body != "Approve the edit at the terminal" || got[i].Urgency != 2 {
		t.Fatalf("shown-task body %+v", got)
	}
	// None while a rung request of the task waits, even after ten minutes.
	*clock += 700
	ask, _ := c.CreateAsk(AskRequest{Text: "Bash: rm build", Risk: 1, Thread: "claude:shown", Source: "hook:claude", SourceRef: "sess-s"})
	if ask.TaskID != tr.Task.ID {
		t.Fatalf("request of %s", ask.TaskID)
	}
	c.ringRound(t.Context())
	k := len(rings(t, c, phone13AID))
	c.Turn(sa)
	if len(rings(t, c, phone13AID)) != k {
		t.Fatal("attention rang while a rung request waited")
	}
}

// ------------------------------------------------------------- closes

func TestRingCloses(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	addDevice(t, c, phone2AID, contract.DevicePhone, "Phone 2", phone13...)
	if r := ringHello(t, c, phone2AID, ringSecret(100), ringURL, 1); r.State != contract.RingArmed {
		t.Fatal(r)
	}
	tk := agentTask(t, c, "Release")
	a, _ := c.CreateAsk(AskRequest{Text: "Bash: make tag", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Source: "hook:claude"})
	c.ringRound(t.Context())
	if len(relay.all()) != 2 {
		t.Fatalf("%d calls", len(relay.all()))
	}
	// Phone 13 answers: the close rings phone 2 only.
	zero := 0
	*clock += 5
	if ack, _ := c.Receive(phone13AID, contract.Message{ID: "m-ans", Kind: contract.KindAnswer, At: *clock, ReplyTo: a.Msg.ID, Answer: &contract.Answer{Choice: &zero}}, nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("answer %+v", ack)
	}
	var closes []store.RingEntry
	for _, aid := range []string{phone13AID, phone2AID} {
		for _, e := range rings(t, c, aid) {
			if e.Kind == "close" {
				closes = append(closes, e)
			}
		}
	}
	if len(closes) != 1 || closes[0].Device != phone2AID || !closes[0].Wake || closes[0].Deadline != *clock+900 {
		t.Fatalf("closes %+v", closes)
	}
	c.ringRound(t.Context())
	last := relay.all()[len(relay.all())-1]
	b := opened(t, ringSecret(100), last.Call)
	if b.Kind != "close" || b.Ref != a.Msg.ID || b.Close.Reason != "answered" || b.Close.By != "Phone 13" || b.Urgency != 0 || b.Title != "" || b.Body != "" {
		t.Fatalf("close %+v", b)
	}
	_, col2, _ := contract.DeriveRing(ringSecret(100))
	if last.Call.Collapse != contract.RingCollapse(col2, a.Msg.ID) {
		t.Fatal("the close does not share its request's collapse value")
	}
	// A request whose ring has not gone yet when it closes: skipped, its
	// wake sent, and no close ring.
	relay.reply = func(int, contract.RingCall) ring.Result { return ring.Result{Kind: ring.Retry} }
	b2, _ := c.CreateAsk(AskRequest{Text: "Bash: make docs", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Source: "hook:claude"})
	c.ringRound(t.Context()) // fails: retried later
	relay.reply = nil
	*clock += 1
	c.CancelAsk(b2.Msg.ID)
	for _, aid := range []string{phone13AID, phone2AID} {
		if e, _ := ringOf(t, c, aid, b2.Msg.ID); e.State != store.RingSkipped || wl.for_(aid, b2.Msg.ID) != 1 {
			t.Fatalf("a request ring retried after its close %+v", e)
		}
	}
	for _, aid := range []string{phone13AID, phone2AID} {
		for _, e := range rings(t, c, aid) {
			if e.Kind == "close" && e.Ref == b2.Msg.ID {
				t.Fatal("a close ring for a request that did not ring")
			}
		}
	}
	// A request withdrawn while its ring is on the way: the ring counts as
	// sent and its close follows.
	var late store.Ask
	relay.reply = func(n int, call contract.RingCall) ring.Result {
		if late.Msg.ID != "" {
			c.CancelAsk(late.Msg.ID)
		}
		return ring.Result{Kind: ring.Accepted, Status: 202}
	}
	late, _ = c.CreateAsk(AskRequest{Text: "Bash: make late", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Source: "hook:claude"})
	c.ringRound(t.Context())
	relay.reply = nil
	if e, _ := ringOf(t, c, phone13AID, late.Msg.ID); e.State != store.RingSent {
		t.Fatalf("late %+v", e)
	}
	var lateClose []store.RingEntry
	for _, e := range rings(t, c, phone13AID) {
		if e.Kind == "close" && e.Ref == late.Msg.ID {
			lateClose = append(lateClose, e)
		}
	}
	if len(lateClose) != 1 || lateClose[0].State != store.RingSent {
		t.Fatalf("late close %+v", lateClose)
	}
	// Expired and withdrawn requests close with their reasons.
	ex, _ := c.CreateAsk(AskRequest{Text: "Bash: sleep", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, TTL: 60, Source: "hook:claude"})
	wd, _ := c.CreateAsk(AskRequest{Text: "Bash: wait", Risk: 1, TaskID: tk.ID, Thread: tk.Thread, Source: "hook:claude"})
	c.ringRound(t.Context())
	c.CancelAsk(wd.Msg.ID)
	*clock += 61
	c.expireAsks()
	reasons := map[string]string{}
	relay.mu.Lock()
	relay.calls = nil
	relay.mu.Unlock()
	c.ringRound(t.Context())
	_, _, tok1 := contract.DeriveRing(ringSecret(1))
	for _, call := range relay.all() {
		if call.Call.Token != contract.NewRingCall(tok1, nil, "").Token {
			continue
		}
		if b := opened(t, ringSecret(1), call.Call); b.Kind == "close" {
			reasons[b.Ref] = b.Close.Reason
		}
	}
	if reasons[ex.Msg.ID] != "expired" || reasons[wd.Msg.ID] != "cancelled" {
		t.Fatalf("reasons %v", reasons)
	}
}

// ------------------------------------------------------------- the ringer

func TestRingerOutcomes(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	finish := func(title string) string {
		tk := agentTask(t, c, title)
		c.Finish(tk.ID, "done", "ok", "")
		return lastMsg(t, c, phone13AID).ID
	}
	// 400: dropped with its wake, state error; the next event still rings.
	relay.reply = func(int, contract.RingCall) ring.Result {
		return ring.Result{Kind: ring.Refused, Status: 400, Reason: contract.RingReasonBadBody}
	}
	m1 := finish("One")
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m1); e.State != store.RingDropped || wl.for_(phone13AID, m1) != 1 {
		t.Fatalf("400 %+v", e)
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingError {
		t.Fatalf("report %+v", r)
	}
	relay.reply = nil
	m2 := finish("Two")
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m2); e.State != store.RingSent {
		t.Fatalf("after an error %+v", e)
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingArmed {
		t.Fatalf("report %+v", r)
	}

	// Retries: 2 s, 8 s, 30 s, 2 min, then every 5 min until the
	// deadline, then dropped with the wake.
	relay.reply = func(int, contract.RingCall) ring.Result { return ring.Result{Kind: ring.Retry} }
	m3 := finish("Three")
	m4 := finish("Four") // waits behind Three
	t0 := *clock
	var delays []int64
	for range 8 {
		c.ringRound(t.Context())
		e, _ := ringOf(t, c, phone13AID, m3)
		if e.State != store.RingDue {
			break
		}
		delays = append(delays, e.DueAt-*clock)
		*clock = e.DueAt
	}
	if fmt.Sprint(delays) != "[2 8 30 120 300 300]" {
		t.Fatalf("delays %v", delays)
	}
	if e, _ := ringOf(t, c, phone13AID, m3); e.State != store.RingDropped || wl.for_(phone13AID, m3) != 1 || *clock-t0 > 900 {
		t.Fatalf("after the deadline %+v", e)
	}
	for _, call := range relay.all() {
		if b := opened(t, ringSecret(1), call.Call); b.ID == m4 {
			t.Fatal("a later ring went before an earlier one of the same phone")
		}
	}
	// 429: again after Retry-After.
	relay.reply = func(int, contract.RingCall) ring.Result {
		return ring.Result{Kind: ring.RateLimited, Status: 429, RetryAfter: 30 * time.Second}
	}
	*clock += 1000 // m4 is past its deadline now
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m4); e.State != store.RingDropped || wl.for_(phone13AID, m4) != 1 {
		t.Fatalf("past the deadline %+v", e)
	}
	m5 := finish("Five")
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m5); e.State != store.RingDue || e.DueAt != *clock+30 || e.Tries != 1 {
		t.Fatalf("429 %+v", e)
	}
	relay.reply = nil
	*clock += 30
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m5); e.State != store.RingSent {
		t.Fatalf("after 429 %+v", e)
	}

	// 404 unknown_ring: dropped with the device's other entries and their
	// wakes; the phone is not armed until it declares again.
	relay.reply = func(int, contract.RingCall) ring.Result {
		return ring.Result{Kind: ring.Unknown, Status: 404, Reason: contract.RingReasonUnknown}
	}
	m6, m7 := finish("Six"), finish("Seven")
	c.ringRound(t.Context())
	for _, m := range []string{m6, m7} {
		if e, _ := ringOf(t, c, phone13AID, m); e.State != store.RingDropped || wl.for_(phone13AID, m) != 1 {
			t.Fatalf("unknown_ring %+v", e)
		}
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingUnknown {
		t.Fatalf("report %+v", r)
	}
	m8 := finish("Eight")
	if _, ok := ringOf(t, c, phone13AID, m8); ok || wl.for_(phone13AID, m8) != 1 {
		t.Fatal("rang a phone the relay does not know")
	}
	relay.reply = nil
	*clock += 1
	ringHello(t, c, phone13AID, ringSecret(1), ringURL, 5000)
	m9 := finish("Nine")
	if _, ok := ringOf(t, c, phone13AID, m9); !ok {
		t.Fatal("not armed again after the declaration")
	}
	c.ringRound(t.Context())

	// 404 without a reason: unsupported, not armed for an hour.
	relay.reply = func(int, contract.RingCall) ring.Result { return ring.Result{Kind: ring.Unsupported, Status: 404} }
	m10 := finish("Ten")
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m10); e.State != store.RingDropped || wl.for_(phone13AID, m10) != 1 {
		t.Fatalf("unsupported %+v", e)
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingUnsupported {
		t.Fatalf("report %+v", r)
	}
	m11 := finish("Eleven")
	if _, ok := ringOf(t, c, phone13AID, m11); ok {
		t.Fatal("rang an unsupported relay within the hour")
	}
	*clock += 3600
	relay.reply = nil
	m12 := finish("Twelve")
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m12); e.State != store.RingSent {
		t.Fatalf("after an hour %+v", e)
	}
	if r := syncReport(t, c, phone13AID); r.State != contract.RingArmed {
		t.Fatalf("report %+v", r)
	}
	// A phone no longer armed when its ring is due: skipped, the wake sent.
	m13 := finish("Thirteen")
	patch(t, c, `{"phone_ring": false}`)
	c.ringRound(t.Context())
	if e, _ := ringOf(t, c, phone13AID, m13); e.State != store.RingSkipped || wl.for_(phone13AID, m13) != 1 {
		t.Fatalf("not armed %+v", e)
	}
}

func TestRingerOrderAndWorkers(t *testing.T) {
	c, relay, _, _ := ringCore(t)
	addDevice(t, c, phone2AID, contract.DevicePhone, "Phone 2", phone13...)
	ringHello(t, c, phone2AID, ringSecret(100), ringURL, 1)
	const p3 = "bafyrei" + "kkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkkk"
	addDevice(t, c, p3, contract.DevicePhone, "Phone 3", phone13...)
	ringHello(t, c, p3, ringSecret(150), ringURL, 1)
	secrets := map[string][32]byte{phone13AID: ringSecret(1), phone2AID: ringSecret(100), p3: ringSecret(150)}
	tokens := map[string]string{}
	for aid, s := range secrets {
		_, _, tok := contract.DeriveRing(s)
		tokens[contract.NewRingCall(tok, nil, "").Token] = aid
	}
	var mu sync.Mutex
	inflight := map[string]int{}
	overlap := false
	relay.reply = func(n int, call contract.RingCall) ring.Result {
		aid := tokens[call.Token]
		mu.Lock()
		inflight[aid]++
		if inflight[aid] > 1 {
			overlap = true
		}
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		inflight[aid]--
		mu.Unlock()
		return ring.Result{Kind: ring.Accepted, Status: 202}
	}
	var order []string
	for i := range 6 {
		tk := agentTask(t, c, fmt.Sprintf("Task %d", i))
		c.Finish(tk.ID, "done", "ok", "")
		order = append(order, lastMsg(t, c, phone13AID).ID)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { c.runRinger(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for len(relay.all()) < 18 && time.Now().Before(deadline) {
		c.kickRinger()
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if len(relay.all()) != 18 || overlap {
		t.Fatalf("%d calls, overlap %v", len(relay.all()), overlap)
	}
	got := map[string][]string{}
	for _, call := range relay.all() {
		aid := tokens[call.Call.Token]
		got[aid] = append(got[aid], opened(t, secrets[aid], call.Call).ID)
	}
	for aid := range secrets {
		if fmt.Sprint(got[aid]) != fmt.Sprint(order) {
			t.Fatalf("order for %s: %v, want %v", short(aid), got[aid], order)
		}
	}
}

func TestRingsSurviveARestart(t *testing.T) {
	c, _, _, _ := ringCore(t)
	tk := agentTask(t, c, "Build")
	c.Finish(tk.ID, "done", "Built.", "")
	id := lastMsg(t, c, phone13AID).ID
	path := filepath.Join(c.lay.Root, "inbox.db")
	st2, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	c2 := New(st2, c.node, c.lay, c.cfg, selfAID, t.Logf)
	c2.rg.hubURL = c.rg.hubURL
	relay := &fakeRelay{}
	c2.rg.post = relay.post
	c2.ringRound(t.Context())
	if calls := relay.all(); len(calls) != 1 || opened(t, ringSecret(1), calls[0].Call).ID != id {
		t.Fatalf("after a restart: %d calls", len(calls))
	}
}

func TestRingRemovedDevice(t *testing.T) {
	c, _, _, _ := ringCore(t)
	tk := agentTask(t, c, "Build")
	c.Finish(tk.ID, "done", "Built.", "")
	c.st.RemoveDevice(phone13AID)
	if _, ok, _ := c.st.Ring(phone13AID); ok || len(rings(t, c, phone13AID)) != 0 || c.st.RingSeq(phone13AID) != 0 {
		t.Fatal("the store kept the rings of a removed device")
	}
}

func TestRingLogsCarryNoContent(t *testing.T) {
	c, relay, _, clock := ringCore(t)
	var logs []string
	var mu sync.Mutex
	c.logf = func(f string, a ...any) { mu.Lock(); logs = append(logs, fmt.Sprintf(f, a...)); mu.Unlock() }
	relay.reply = func(n int, _ contract.RingCall) ring.Result {
		if n == 1 {
			return ring.Result{Kind: ring.Retry, Err: fmt.Errorf("dial: connection refused")}
		}
		return ring.Result{Kind: ring.Accepted, Status: 202}
	}
	tk := agentTask(t, c, "Rotate the key of host db-7")
	c.Finish(tk.ID, "done", "Rotated the secret token.", "")
	c.ringRound(t.Context())
	*clock += 2
	c.ringRound(t.Context())
	_, _, token := contract.DeriveRing(ringSecret(1))
	tok := contract.NewRingCall(token, nil, "").Token
	mu.Lock()
	defer mu.Unlock()
	if len(logs) == 0 {
		t.Fatal("no logs")
	}
	for _, l := range logs {
		for _, s := range []string{"db-7", "Rotated", ringURL, "hub.example.org", tok, contract.RingKey(ringSecret(1)), relay.all()[0].Call.Body[:40]} {
			if strings.Contains(l, s) {
				t.Fatalf("log %q carries %q", l, s)
			}
		}
	}
}

// ------------------------------------------------------------- presence

func TestRingPresence(t *testing.T) {
	c, _, _, clock := ringCore(t)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", phone13...)
	c.st.Declare(phoneAID, "1.3", phone13, contract.DefaultLimits(contract.DevicePhone), 2, "")
	devs, _ := c.st.Devices()
	armed := c.armedRings(devs, c.Policy())
	if _, ok := armed[phone13AID]; !ok || len(armed) != 1 {
		t.Fatalf("armed %v", armed)
	}
	tk := agentTask(t, c, "Build")
	m := contract.Message{ID: "r-x", Kind: contract.KindResult, ReplyTo: tk.ID}
	// An armed phone counts as active for 75 s, another for 180 s.
	c.Presence(device(t, c, phone13AID), contract.Query{Op: "presence"})
	*clock += 76
	if _, target := c.presenceRoute(m, armed); target != "" {
		t.Fatalf("an armed phone active after 76 s: %s", target)
	}
	if _, target := c.presenceRoute(m, nil); target != phone13AID {
		t.Fatalf("a phone not armed after 76 s: %q", target)
	}
	// A waiting read that ends after "not visible" does not count.
	start := c.notePresence(phoneAID, true, "", true, nowSeq)
	no := false
	c.Presence(device(t, c, phoneAID), contract.Query{Op: "presence", Visible: &no})
	c.notePresence(phoneAID, true, "", true, start)
	c.mu.Lock()
	p := c.presence[phoneAID]
	c.mu.Unlock()
	if p.visible {
		t.Fatal("a waiting read brought the phone back")
	}
	// A later waiting read counts again.
	start = c.notePresence(phoneAID, true, "", true, nowSeq)
	c.notePresence(phoneAID, true, "", true, start)
	c.mu.Lock()
	p = c.presence[phoneAID]
	c.mu.Unlock()
	if !p.visible {
		t.Fatal("a new waiting read did not count")
	}
	// The report ends the device's waiting reads.
	stop, release, err := c.acquireWait(phoneAID, waitSlotKey("sessions", listKey))
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	c.Presence(device(t, c, phoneAID), contract.Query{Op: "presence", Visible: &no})
	select {
	case <-stop:
	default:
		t.Fatal("the waiting read goes on")
	}
	if _, _, err := c.acquireWait(phoneAID, waitSlotKey("sessions", listKey)); err != nil {
		t.Fatal(err)
	}
}

func TestRingDevicesAndStatus(t *testing.T) {
	c, _, _, _ := ringCore(t)
	addCard(t, c)
	tk := agentTask(t, c, "Build")
	c.Finish(tk.ID, "done", "Built.", "")
	list, err := c.DevicesWithRing()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		switch d.AID {
		case phone13AID:
			if d.Ring != contract.RingArmed || d.RingAt == 0 {
				t.Fatalf("phone %+v", d)
			}
		case cardAID:
			if d.Ring != "" {
				t.Fatalf("card %+v", d)
			}
		}
	}
	if s := c.Status(); s.Rings[store.RingDue] != 1 || s.Rings[store.RingSent] != 0 {
		t.Fatalf("status %v", s.Rings)
	}
	_ = routing.Phone
}

// ------------------------------------------------------------- review follow-up

// A declaration whose host is no longer among the ring hosts is not rung,
// and every report says so: the phone declares again and learns bad_url.
func TestRingHostNoLongerAllowed(t *testing.T) {
	c, _, wl, clock := ringCore(t)
	tag := contract.RingTag(ringSecret(1), ringURL)
	phoneRing := func() string {
		list, err := c.DevicesWithRing()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list {
			if d.AID == phone13AID {
				return d.Ring
			}
		}
		return "?"
	}
	notRung := func(what string) {
		t.Helper()
		tk := agentTask(t, c, what)
		c.Finish(tk.ID, "done", "Done.", "")
		m := lastMsg(t, c, phone13AID)
		if _, ok := ringOf(t, c, phone13AID, m.ID); ok || wl.for_(phone13AID, m.ID) != 1 {
			t.Fatalf("%s: rang, or no wake: %v", what, wl.list)
		}
	}
	// The owner's ring_hosts no longer name the relay's host.
	patch(t, c, `{"ring_hosts": ["other.example.org"]}`)
	if r := syncReport(t, c, phone13AID); r == nil || r.State != contract.RingNone || r.Tag != "" {
		t.Fatalf("after ring_hosts changed %+v", r)
	}
	if st := phoneRing(); st != contract.RingNone {
		t.Fatalf("devices: %s", st)
	}
	notRung("Policy")
	*clock += 10
	if r := ringHello(t, c, phone13AID, ringSecret(1), ringURL, 2000); r.State != contract.RingBadURL || r.Tag != "" {
		t.Fatalf("declared again %+v", r)
	}
	// The default hosts again, and a new declaration.
	patch(t, c, `{"ring_hosts": []}`)
	*clock += 10
	if r := ringHello(t, c, phone13AID, ringSecret(1), ringURL, 3000); r.State != contract.RingArmed || r.Tag != tag {
		t.Fatalf("armed again %+v", r)
	}
	// The node reports another hub (ring_hosts empty, the default).
	c.rg.hubURL = func() (string, error) { return "https://hub2.example.org", nil }
	*clock += hubHostTTL
	if r := syncReport(t, c, phone13AID); r.State != contract.RingNone || r.Tag != "" {
		t.Fatalf("after the hub changed %+v", r)
	}
	if st := phoneRing(); st != contract.RingNone {
		t.Fatalf("devices: %s", st)
	}
	notRung("Hub")
	// Back to the hub declared: the declaration held is armed again.
	c.rg.hubURL = func() (string, error) { return "https://hub.example.org", nil }
	*clock += hubHostTTL
	if r := syncReport(t, c, phone13AID); r.State != contract.RingArmed || r.Tag != tag {
		t.Fatalf("hub back %+v", r)
	}
	if st := phoneRing(); st != contract.RingArmed {
		t.Fatalf("devices: %s", st)
	}
}

// An entry that ended on another goroutine (the request closed) stays
// ended, and its wake goes once, whichever comes first.
func TestRingEndedDuringCheckOrAttempt(t *testing.T) {
	c, relay, wl, clock := ringCore(t)
	c.SetLocation(zoneFor(*clock, 23))
	patch(t, c, `{"quiet":{"phone":{"on":true,"from":"22:00","to":"23:59","asks":"hold"}}}`)
	held := func(text string) store.RingEntry {
		t.Helper()
		a, err := c.CreateAsk(AskRequest{Text: text, Risk: 1, Thread: "claude:proj", Source: "hook:claude", TTL: 86400})
		if err != nil {
			t.Fatal(err)
		}
		e, ok := ringOf(t, c, phone13AID, a.Msg.ID)
		if !ok || e.State != store.RingCheck || !e.Wake {
			t.Fatalf("held %+v", e)
		}
		return e
	}
	d := device(t, c, phone13AID)
	e1, e2 := held("Bash: make"), held("Bash: make docs")
	*clock = e1.DueAt
	c.ReportPresence(true, 600)
	// Ended first, then the check (with what it read before) goes on.
	c.endRing(e1, store.RingSkipped, "the request closed")
	c.ringCheck(d, e1)
	if e, _ := ringOf(t, c, phone13AID, e1.Msg); e.State != store.RingSkipped || wl.for_(phone13AID, e1.Msg) != 1 {
		t.Fatalf("ended, then checked: %+v, wakes %v", e, wl.list)
	}
	// The check first (it sends the wake it held), then the end.
	c.ringCheck(d, e2)
	c.endRing(e2, store.RingSkipped, "the request closed")
	if e, _ := ringOf(t, c, phone13AID, e2.Msg); e.State != store.RingSkipped || wl.for_(phone13AID, e2.Msg) != 1 {
		t.Fatalf("checked, then ended: %+v, wakes %v", e, wl.list)
	}
	c.ReportPresence(false, 0)
	// An attempt that fails while the entry ends does not bring it back.
	patch(t, c, `{"quiet":{"phone":{"on":false}}}`)
	a3, _ := c.CreateAsk(AskRequest{Text: "Bash: ls", Risk: 1, Thread: "claude:proj", Source: "hook:claude"})
	e3, ok := ringOf(t, c, phone13AID, a3.Msg.ID)
	if !ok || e3.State != store.RingDue || !e3.Wake {
		t.Fatalf("due %+v", e3)
	}
	relay.reply = func(n int, call contract.RingCall) ring.Result {
		c.endRing(e3, store.RingSkipped, "the request closed")
		return ring.Result{Kind: ring.Retry}
	}
	if c.ringAttempt(t.Context(), d, e3) {
		t.Fatal("the next entry followed a retry")
	}
	if e, _ := ringOf(t, c, phone13AID, e3.Msg); e.State != store.RingSkipped || e.Tries != 0 || wl.for_(phone13AID, e3.Msg) != 1 {
		t.Fatalf("after the retry: %+v, wakes %v", e, wl.list)
	}
}

// The attention ring of a task shown follows presence like every notice:
// nothing rings while a device shows the task, and only the device active
// most recently may ring.
func TestRingAttentionPresence(t *testing.T) {
	c, _, _, clock := ringCore(t)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", phone13...)
	c.st.Declare(phoneAID, "1.3", phone13, contract.DefaultLimits(contract.DevicePhone), 2, "")
	tr, _ := c.Turn(Turn{Event: "start", Source: "hook:claude", SourceRef: "sess-p", Thread: "claude:shown", Agent: "Claude Code", Title: "Refactor the parser"})
	c.promote(tr.Task)
	sa := Turn{Event: "attention", Source: "hook:claude", SourceRef: "sess-p", Thread: "claude:shown", Agent: "Claude Code", Text: "Approve the edit at the terminal"}
	attention := func() int {
		n := 0
		for _, e := range rings(t, c, phone13AID) {
			if e.Kind == "attention" && e.Ref == tr.Task.ID {
				n++
			}
		}
		return n
	}
	// The phone shows the task.
	c.Presence(device(t, c, phone13AID), contract.Query{Op: "presence", Focus: tr.Task.ID})
	c.Turn(sa)
	if n := attention(); n != 0 {
		t.Fatal("rang a phone that shows the task")
	}
	// Another device is active more recently.
	c.Presence(device(t, c, phone13AID), contract.Query{Op: "presence"})
	*clock += 10
	c.Presence(device(t, c, phoneAID), contract.Query{Op: "presence"})
	c.Turn(sa)
	if n := attention(); n != 0 {
		t.Fatal("rang a phone that is not the device active most recently")
	}
	// No device active: it rings.
	*clock += contract.PresenceActiveS + 1
	c.Turn(sa)
	if n := attention(); n != 1 {
		t.Fatalf("attention rings %d", n)
	}
}

// The hub's host: read again after ten minutes, after 30 s when a read
// failed or gave no host; a host once read stays until another is read.
func TestRingHubHost(t *testing.T) {
	c := newCore(t)
	clock := goldenT0
	at(t, &clock)
	calls := 0
	raw, fail := "https://Hub.example.org/", error(nil)
	c.rg.hubURL = func() (string, error) { calls++; return raw, fail }
	check := func(want string, n int) {
		t.Helper()
		if h := c.hubHost(); h != want || calls != n {
			t.Fatalf("host %q after %d reads, want %q after %d", h, calls, want, n)
		}
	}
	check("hub.example.org", 1)
	clock += hubHostTTL - 1
	check("hub.example.org", 1)
	clock++
	fail = fmt.Errorf("node down")
	check("hub.example.org", 2) // failed: the host stays
	clock += hubHostRetry - 1
	check("hub.example.org", 2)
	clock++
	check("hub.example.org", 3)
	fail, raw = nil, ""
	clock += hubHostRetry
	check("hub.example.org", 4) // a status without a hub URL: the host stays
	raw = "https://hub2.example.org"
	clock += hubHostRetry
	check("hub2.example.org", 5)
	clock += hubHostRetry
	check("hub2.example.org", 5) // known again: ten minutes
	// Never known: "" and read again after 30 s.
	c2 := newCore(t)
	n2 := 0
	c2.rg.hubURL = func() (string, error) { n2++; return "", nil }
	if c2.hubHost() != "" || n2 != 1 {
		t.Fatal("unknown hub")
	}
	clock += hubHostRetry
	if c2.hubHost() != "" || n2 != 2 {
		t.Fatalf("reads %d", n2)
	}
}

// goldenArmed checks, at the end of the golden script with phone 13
// armed, that the phone was rung.
func goldenArmed(t *testing.T) func(*Core) {
	return func(c *Core) {
		kinds := map[string]int{}
		for _, e := range rings(t, c, phone13AID) {
			kinds[e.Kind]++
		}
		if kinds["ask"] != 2 || kinds["done"] != 1 || kinds["failed"] != 1 || kinds["attention"] != 1 {
			t.Fatalf("rings of the golden script %v", kinds)
		}
	}
}
