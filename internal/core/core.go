// Package core is the Inbox: it fans messages and asks out to the owner's
// device group, arbitrates answers (the first valid answer to arrive wins),
// expires asks (an expired ask is denied), takes tasks from devices for the
// agents on this machine, and runs pairing.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// Core is one running Inbox.
type Core struct {
	st   *store.Store
	node *node.Client
	lay  paths.Layout
	cfg  paths.Config
	logf func(string, ...any)

	self     string // the node's AID
	Version  string
	Writer   bool // the Inbox is the writer of the node's service declarations
	nodeName string
	// RunOnBudget bounds a read of another computer's projects or a start
	// there (Run on), hello included; zero means 20 seconds.
	RunOnBudget time.Duration

	mu       sync.Mutex
	panelSeq int64         // bumped whenever the panel changes
	panelSig chan struct{} // closed and replaced at each bump
	askWait  map[string]chan struct{}
	taskSig  chan struct{}
	msgSig   chan struct{}
	kick     chan struct{}
	urgent   map[string][]int64 // thread → times of urgent notices

	presentUntil int64 // the owner was reported at this computer until this time

	secret   []byte                    // the key of session keys (contract 1.2)
	steps    map[string]int64          // task → when an activity was last sent as a step
	indexing map[string]*sync.Mutex    // session → the lock of its transcript index
	resumes  map[string]*pendingResume // session → a run started for a device, until its first turn

	// Contract 1.3.
	sessSig      map[string]chan struct{}        // session (listKey: any) → closed at its next change
	listAnswered map[string]time.Time            // device → its latest answer of a live read of the list
	waits        map[string]map[string]*waitSlot // device → session → its waiting read
	presence     map[string]presence             // device (this Inbox's AID: ANet One here) → its latest report
	presSeq      uint64                          // the order of presence reports
	indexQ       chan string                     // sessions to index (indexSoon)
	indexDue     map[string]bool                 // sessions in indexQ
	delegSig     chan struct{}                   // closed at the next change of a delegation

	// Resumer starts the headless runs that resume sessions (contract 1.2);
	// nil: sessions are not resumed.
	Resumer Resumer

	polMu   sync.RWMutex
	pol     routing.Policy
	budgets *routing.Budgets
	loc     *time.Location // quiet hours are in this time zone

	// Waker is called for each device that may be woken (Wakeable) when
	// the routing policy wakes it for a message (the switch phone_wake). The
	// default sends the content-free wake of wake.go, rate-limited per
	// device; tests replace it.
	Waker func(d store.Device, w Wake)
	wk    wakes

	// The feature ring (ring.go).
	rg ringer
}

// New returns an Inbox. Self is the AID of the node it serves.
func New(st *store.Store, nc *node.Client, lay paths.Layout, cfg paths.Config, self string, logf func(string, ...any)) *Core {
	c := &Core{
		st: st, node: nc, lay: lay, cfg: cfg, self: self, logf: logf,
		askWait: map[string]chan struct{}{}, taskSig: make(chan struct{}), msgSig: make(chan struct{}),
		kick: make(chan struct{}, 1), urgent: map[string][]int64{}, panelSig: make(chan struct{}),
		budgets: routing.NewBudgets(), loc: time.Local, wk: wakes{dev: map[string]*wakeState{}},
		steps: map[string]int64{}, indexing: map[string]*sync.Mutex{}, resumes: map[string]*pendingResume{},
		sessSig: map[string]chan struct{}{}, listAnswered: map[string]time.Time{}, waits: map[string]map[string]*waitSlot{}, presence: map[string]presence{},
		indexQ: make(chan string, 256), indexDue: map[string]bool{}, delegSig: make(chan struct{}),
		rg: newRinger(),
	}
	c.Waker = c.queueWake
	pol, err := routing.Parse(st.Routing())
	if err != nil {
		logf("routing policy: %v; the defaults apply", err)
		pol = routing.Default()
	}
	c.pol = pol
	return c
}

// SetLocation sets the time zone of quiet hours (this computer's by
// default).
func (c *Core) SetLocation(loc *time.Location) { c.loc = loc }

func (c *Core) Self() string         { return c.self }
func (c *Core) Config() paths.Config { return c.cfg }
func (c *Core) Store() *store.Store  { return c.st }
func (c *Core) Layout() paths.Layout { return c.lay }

// T picks the text in the Inbox's language.
func (c *Core) T(en, zh string) string { return c.t(en, zh) }

func (c *Core) t(en, zh string) string {
	if c.cfg.Lang == "zh" {
		return zh
	}
	return en
}

func now() int64 { return store.Now() }

// Error is a refusal with a contract reason code.
type Error struct {
	Code  string
	Msg   string
	cause error // the failure behind it, when there is one (a node error)
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// Unwrap gives the failure behind the refusal, if any.
func (e *Error) Unwrap() error { return e.cause }

func fail(code, format string, args ...any) error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// ------------------------------------------------------------- signals

func (c *Core) signalTasks() {
	c.mu.Lock()
	close(c.taskSig)
	c.taskSig = make(chan struct{})
	c.mu.Unlock()
}

func (c *Core) signalMessages() {
	c.mu.Lock()
	close(c.msgSig)
	c.msgSig = make(chan struct{})
	c.mu.Unlock()
}

// Changed returns a channel closed at the next incoming message.
func (c *Core) Changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.msgSig
}

func (c *Core) waiter(id string) chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.askWait[id]
	if !ok {
		ch = make(chan struct{})
		c.askWait[id] = ch
	}
	return ch
}

func (c *Core) wake(id string) {
	c.mu.Lock()
	if ch, ok := c.askWait[id]; ok {
		close(ch)
		delete(c.askWait, id)
	}
	c.mu.Unlock()
}

func (c *Core) kickOutbox() {
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// ------------------------------------------------------------- devices

func limitsOf(d store.Device) contract.Limits {
	l := d.Limits
	def := contract.DefaultLimits(d.Kind)
	if l.Text == 0 {
		l = def
	}
	l.MaxRisk = d.MaxRisk
	if l.MaxRisk > def.MaxRisk {
		l.MaxRisk = def.MaxRisk // a card never approves high risk, whatever it declares
	}
	return l
}

// AddDevice puts a device in the owner's group and on the node's allow list.
func (c *Core) AddDevice(d contract.PairDevice, via string) (store.Device, error) {
	if !strings.HasPrefix(d.AID, "b") || len(d.AID) < 40 || len(d.AID) > 72 {
		return store.Device{}, fail("bad_device", "not an AID: %q", d.AID)
	}
	if d.AID == c.self {
		return store.Device{}, fail("bad_device", "the Inbox's own node cannot be a device")
	}
	if d.Kind != contract.DeviceCard && d.Kind != contract.DevicePhone && d.Kind != contract.DeviceDesktop && d.Kind != contract.DeviceRegistrar {
		return store.Device{}, fail("bad_device", "unknown device kind %q", d.Kind)
	}
	def := contract.DefaultLimits(d.Kind)
	lim := def
	if d.Limits != nil && d.Limits.Text > 0 {
		lim = *d.Limits
		lim.Text = min(lim.Text, def.Text)
		lim.MaxRisk = min(lim.MaxRisk, def.MaxRisk)
	}
	var feats []string
	for _, f := range d.Features {
		if slices.Contains(contract.DeviceFeatures, f) && !slices.Contains(feats, f) {
			feats = append(feats, f)
		}
	}
	name := contract.Clip(strings.TrimSpace(d.Name), contract.MaxNameBytes)
	if name == "" {
		name = d.Kind + " " + d.AID[len(d.AID)-4:]
	}
	dev := store.Device{AID: d.AID, Kind: d.Kind, Name: name, Features: feats, Limits: lim, MaxRisk: lim.MaxRisk, Added: now(), Via: via}
	if contract.ValidToken(d.Contract, 8) && strings.HasPrefix(d.Contract, "1.") {
		dev.Contract = d.Contract
	}
	already, err := c.node.Allowed(d.AID)
	if err != nil {
		return dev, fail("node_unavailable", "%v", err)
	}
	if !already {
		if err := c.node.AllowPeer(d.AID); err != nil {
			return dev, fail("node_refused", "%v", err)
		}
		dev.AllowedByUs = true
	}
	if err := c.st.PutDevice(dev); err != nil {
		return dev, err
	}
	c.st.Audit(d.AID, "device_added", map[string]any{"kind": d.Kind, "name": name, "via": via, "features": feats})
	c.logf("device added: %s %s (%s)", d.Kind, name, short(d.AID))
	return dev, nil
}

func fanoutRank(kind string) int {
	switch kind {
	case contract.DeviceCard:
		return 0
	case contract.DevicePhone:
		return 1
	default:
		return 2
	}
}

// RemoveDevice takes a device out of the group, and off the allow list when
// the Inbox put it there.
func (c *Core) RemoveDevice(aid string) error {
	d, ok, err := c.st.Device(aid)
	if err != nil {
		return err
	}
	if !ok {
		return fail("unknown_device", "no device %s", aid)
	}
	if d.AllowedByUs {
		if err := c.node.RemovePeer(aid); err != nil {
			c.logf("remove %s from the allow list: %v", short(aid), err)
		}
	}
	c.st.Audit(aid, "device_removed", map[string]any{"name": d.Name})
	c.forgetWakes(aid)
	c.forgetPresence(aid)
	if err := c.st.RemoveDevice(aid); err != nil {
		return err
	}
	c.forgetAcceptWork(aid)
	c.dropUnwanted()
	return nil
}

func short(aid string) string {
	if len(aid) > 8 {
		return "…" + aid[len(aid)-8:]
	}
	return aid
}

// ------------------------------------------------------------- fan-out

// ------------------------------------------------------------- notices

// NoticeRequest is a notice from an agent to the owner.
type NoticeRequest struct {
	Text   string `json:"text"`
	Title  string `json:"title,omitempty"`
	Thread string `json:"thread,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Pri    *int   `json:"pri,omitempty"`
	Kind   string `json:"kind,omitempty"` // "notice" (default) or "text"

	attn *ringAttn // the agent needs the owner at the computer (attention): it rings armed phones
}

// Notify sends a notice (or a plain text message) to every device.
func (c *Core) Notify(r NoticeRequest) (string, int, error) {
	if strings.TrimSpace(r.Text) == "" && r.Title == "" {
		return "", 0, fail("bad_text", "empty notice")
	}
	kind := contract.KindNotice
	prefix := "n-"
	if r.Kind == contract.KindText {
		kind, prefix = contract.KindText, "m-"
	}
	m := contract.Message{ID: contract.NewID(prefix), Kind: kind, At: now(), Text: c.mask(r.Text), Title: c.mask(r.Title),
		Thread: c.thread(r.Thread), Agent: c.agent(r.Agent), Pri: r.Pri}
	if m.Priority() == contract.PriUrgent && !c.allowUrgent(m.Thread) {
		p := contract.PriNormal
		m.Pri = &p
	}
	if err := contract.Validate(&m); err != nil {
		return "", 0, err
	}
	c.st.PutMessage("", "out", m)
	ev := routing.Event{Class: routing.Notices, Thread: m.Thread, Pri: m.Priority()}
	if kind == contract.KindText {
		ev.Class, ev.Ev = routing.Conversation, routing.EvAgent
	}
	n, err := c.deliver(m, spec{ev: ev, attn: r.attn})
	return m.ID, n, err
}

// At most three urgent notices per thread in ten minutes; later ones are
// sent at normal priority.
func (c *Core) allowUrgent(thread string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := now()
	var keep []int64
	for _, at := range c.urgent[thread] {
		if t-at < 600 {
			keep = append(keep, at)
		}
	}
	if len(keep) >= 3 {
		c.urgent[thread] = keep
		return false
	}
	c.urgent[thread] = append(keep, t)
	return true
}

func (c *Core) thread(t string) string {
	if t == "" {
		return c.cfg.Thread
	}
	return t
}

func (c *Core) agent(a string) string {
	if a == "" {
		return c.cfg.Agent
	}
	return a
}

// ------------------------------------------------------------- asks

// AskRequest is a decision an agent asks the owner for.
type AskRequest struct {
	Text     string   `json:"text"`
	Thread   string   `json:"thread,omitempty"`
	Agent    string   `json:"agent,omitempty"`
	Type     string   `json:"type,omitempty"` // approval (default) or choice
	Risk     int      `json:"risk"`
	Kind     string   `json:"kind,omitempty"`
	Category string   `json:"category,omitempty"`
	Options  []string `json:"options,omitempty"`
	Deny     *int     `json:"deny,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
	TTL      int      `json:"ttl_s,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Preview  string   `json:"preview,omitempty"`
	TaskID   string   `json:"task_id,omitempty"`
	Source   string   `json:"source,omitempty"` // hook:claude, mcp, cli, anet-one
	Headless bool     `json:"headless,omitempty"`
	App      string   `json:"app,omitempty"`     // the agent's application; default from the task or the source
	Present  bool     `json:"present,omitempty"` // the caller saw the owner at this computer
	// SourceRef names the agent session (a hook's session id): the request
	// belongs to the session's open turn when TaskID is empty.
	SourceRef string `json:"source_ref,omitempty"`
	// IdleS is the time since the last input at the session's terminal, in
	// seconds, when the caller knows it (presence, see ownerAway).
	IdleS *int `json:"idle_s,omitempty"`
	// Tool names the tool the request is about, and Command the exact
	// command of Bash: an answer may allow them for the rest of the agent
	// session (scope session, 1.2).
	Tool    string `json:"tool,omitempty"`
	Command string `json:"command,omitempty"`

	// Contract 1.1 forms.
	Form      string              `json:"form,omitempty"` // confirm, plan, question, multi, questions, elicitation
	Free      int                 `json:"free,omitempty"`
	Multi     *contract.Range     `json:"multi,omitempty"`
	Questions []contract.Question `json:"questions,omitempty"`
	Default   *int                `json:"default,omitempty"`
}

// appOf names the application of a request's source.
func appOf(source string) string {
	switch {
	case strings.HasPrefix(source, "hook:claude"):
		return contract.AppClaudeCode
	case source == "anet-one", source == "mcp", source == "cli", source == "scheduler":
		if source == "anet-one" {
			return contract.AppANetOne
		}
		return source
	}
	return ""
}

// CreateAsk stores an ask and sends it to the devices the routing policy
// names. A plain approval that a grant of the owner covers is allowed at
// once, without asking. It fails with no_surface when no device in the
// group can answer it, and with owner_present when the policy sends such
// requests only while the owner is away.
func (c *Core) CreateAsk(r AskRequest) (store.Ask, error) {
	if r.TaskID == "" && r.SourceRef != "" {
		src := r.Source
		if src == "" {
			src = "local"
		}
		if t, ok, _ := c.st.AgentTask(src, hashRef(src, r.SourceRef)); ok {
			r.TaskID = t.ID
		}
	}
	c.shapeForm(&r)
	masked := c.redactAsk(&r)
	if r.Type == "" {
		r.Type = contract.AskApproval
	}
	ttl := r.TTL
	if ttl <= 0 {
		ttl = c.cfg.AskTTL
		if r.Headless {
			ttl = c.cfg.HeadlessTTL
		}
	}
	ttl = min(ttl, contract.MaxTTL)
	a := &contract.Ask{Type: r.Type, Risk: r.Risk, Kind: r.Kind, Category: r.Category, Expires: now() + int64(ttl),
		Options: r.Options, Scopes: r.Scopes, Reason: r.Reason, Detail: r.Detail, Preview: r.Preview,
		Form: r.Form, Free: r.Free, Multi: r.Multi, Questions: r.Questions, Default: r.Default}
	if contract.ValidToken(r.Source, 32) {
		a.Src = r.Source
	}
	if r.Type == contract.AskApproval && len(a.Options) == 0 {
		a.Options = []string{c.t("Allow once", "允许一次"), c.t("Deny", "拒绝")}
	}
	switch {
	case r.Deny != nil:
		a.Deny = *r.Deny
	case r.Type == contract.AskApproval:
		a.Deny = len(a.Options) - 1
	}
	if contract.HighRisk(a) {
		a.Scopes = []string{contract.ScopeOnce}
	}
	// A request about a tool of an agent session may be allowed for the
	// rest of the session (1.2), at most at medium risk.
	session, tool := "", ""
	if r.SourceRef != "" {
		app := r.App
		if app == "" {
			app = appOf(r.Source)
		}
		session, tool = c.SessionKey(app, r.SourceRef), toolKey(r.Tool, r.Command)
		if _, known, _ := c.st.Session(session); !known {
			session, tool = "", "" // a run of the scheduler: its task is the scope
		}
	}
	a.Scopes = slices.DeleteFunc(a.Scopes, func(s string) bool { return s == contract.ScopeSession })
	if session != "" && tool != "" && a.Type == contract.AskApproval && !contract.HighRisk(a) {
		if len(a.Scopes) == 0 {
			a.Scopes = []string{contract.ScopeOnce}
		}
		a.Scopes = append(a.Scopes, contract.ScopeSession)
	}
	if len(a.Scopes) == 0 {
		a.Scopes = nil
	}
	pri := contract.PriUrgent
	var task store.Task
	if r.TaskID != "" {
		task, _, _ = c.st.Task(r.TaskID)
	}
	m := contract.Message{ID: contract.NewID("a-"), Kind: contract.KindAsk, At: now(), Text: r.Text, ReplyTo: r.TaskID,
		Thread: c.thread(r.Thread), Agent: c.agent(r.Agent), Pri: &pri, Ask: a}
	if task.ID != "" {
		m.Task = c.taskObject(task)
	}
	if err := contract.CheckAsk(a); err != nil {
		return store.Ask{}, err
	}
	if err := contract.Validate(&m); err != nil {
		return store.Ask{}, err
	}
	if g, ok := c.grantFor(a, r.TaskID, m.Thread, session, tool); ok {
		return c.granted(m, r, g)
	}
	app := r.App
	if app == "" {
		app = task.App
	}
	if app == "" {
		app = appOf(r.Source)
	}
	pol := c.Policy()
	// Presence is decided for every mode: a phone that rings is rung at
	// once while the owner is away, and checked again later otherwise.
	away := c.ownerAway(r.Headless, r.Present, r.IdleS)
	switch pol.DecisionMode(m.Thread, app, a.Form) {
	case routing.Never:
		return store.Ask{}, fail("no_surface", "the routing policy sends no requests of this agent to devices")
	case routing.Away:
		if !away {
			return store.Ask{}, fail("owner_present", "the owner is at this computer; the routing policy sends this request to devices only when the owner is away")
		}
	}
	// The routing policy reads Present for results only: no copy changes.
	ev := routing.Event{Class: routing.Decisions, Thread: m.Thread, App: app, Pri: contract.PriUrgent, TaskID: r.TaskID, TaskFrom: task.From, Present: !away}
	answerable, err := c.answerable(m, ev, pol)
	if err != nil {
		return store.Ask{}, err
	}
	if answerable == 0 {
		return store.Ask{}, fail("no_surface", "no device in the owner's group can answer this request")
	}
	rec := store.Ask{Msg: withoutSession(m), TaskID: r.TaskID, State: "waiting", Source: r.Source, Session: session, ToolKey: tool}
	if err := c.st.PutAsk(rec); err != nil {
		return rec, err
	}
	c.waiter(m.ID)
	c.st.Audit(m.ID, "ask_created", map[string]any{"risk": a.Risk, "category": a.Category, "expires": a.Expires, "source": r.Source, "devices": answerable, "masked": masked})
	if r.TaskID != "" && task.ID != "" {
		if !task.Ended() {
			c.st.SetTaskState(r.TaskID, "claimed", "")
		}
		c.promote(task)
	}
	sent, err := c.deliver(m, spec{ev: ev, away: away, lastInput: lastInput(r), command: commandAsk(r)})
	if err != nil {
		return rec, err
	}
	c.sessionChanged(task.Session)
	c.logf("ask %s (risk %d) sent to %d devices", m.ID, a.Risk, sent)
	if task.ID != "" && !task.Ended() {
		c.TaskStatus(task.ID, contract.Status{State: "waiting", Ev: contract.EvWaiting, Ask: m.ID})
	}
	return rec, nil
}

// lastInput is the time of the owner's last input at the terminal of a
// request, as a ring's presence check reads it: -1 for a headless run
// (always away), now minus the reported idle time, now when the caller saw
// the owner, else 0 (unknown).
func lastInput(r AskRequest) int64 {
	switch {
	case r.Headless:
		return -1
	case r.IdleS != nil && *r.IdleS >= 0:
		return now() - int64(*r.IdleS)
	case r.Present:
		return now()
	}
	return 0
}

// commandAsk reports whether a request is a command approval whose text
// is the whole command (Bash, PowerShell): the text is the tool's name and
// the exact command, which has no white space to fold and nothing masked.
func commandAsk(r AskRequest) bool {
	if r.Tool != "Bash" && r.Tool != "PowerShell" {
		return false
	}
	cmd := strings.TrimSpace(r.Command)
	return cmd != "" && strings.Join(strings.Fields(cmd), " ") == cmd && r.Text == r.Tool+": "+cmd
}

// granted records a request that a grant of the owner allows.
func (c *Core) granted(m contract.Message, r AskRequest, g store.Grant) (store.Ask, error) {
	rec := store.Ask{Msg: withoutSession(m), TaskID: r.TaskID, State: "waiting", Source: r.Source}
	if err := c.st.PutAsk(rec); err != nil {
		return rec, err
	}
	allow := 0
	dec, _, err := c.st.DecideAsk(m.ID, store.Decision{State: "allowed", Choice: &allow, Scope: g.Scope, Until: g.Until,
		ByAID: g.ByAID, ByName: g.ByName, Grant: g.ID})
	if err != nil {
		return rec, err
	}
	c.st.Audit(m.ID, "ask_granted", map[string]any{"grant": g.ID, "risk": m.Ask.Risk, "category": m.Ask.Category, "source": r.Source})
	c.logf("ask %s allowed by grant %s", m.ID, g.ID)
	return dec, nil
}

// answerable counts the devices that receive a request as one they can
// answer before it expires: not switched off, not held by quiet hours
// beyond its expiry, and able to show it.
func (c *Core) answerable(m contract.Message, ev routing.Event, pol routing.Policy) (int, error) {
	devs, err := c.st.Devices()
	if err != nil {
		return 0, err
	}
	at := time.Unix(now(), 0).In(c.loc)
	n := 0
	for _, d := range devs {
		if d.Kind == contract.DeviceRegistrar {
			continue
		}
		r := pol.Route(ev, routeDevice(d), at)
		if !r.Send || (r.HoldUntil > 0 && r.HoldUntil >= m.Ask.Expires) {
			continue
		}
		if contract.Answerable(m, receiver(d)) {
			n++
		}
	}
	return n, nil
}

// WaitAsk blocks until the ask is decided or ctx ends, and returns it.
func (c *Core) WaitAsk(ctx context.Context, id string) (store.Ask, error) {
	for {
		ch := c.waiter(id)
		a, ok, err := c.st.Ask(id)
		if err != nil {
			return a, err
		}
		if !ok {
			return a, fail("unknown_request", "no ask %s", id)
		}
		if a.State != "waiting" {
			c.wake(id)
			return a, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return a, nil
		}
	}
}

// CancelAsk withdraws an ask (the agent no longer needs it).
func (c *Core) CancelAsk(id string) error {
	a, won, err := c.st.DecideAsk(id, store.Decision{State: "cancelled"})
	if err != nil {
		return err
	}
	if !won {
		return fail("closed", "the ask %s was already %s", id, a.State)
	}
	c.closeAsk(a, contract.CloseCancelled, "", nil)
	return nil
}

// closeAsk wakes the agent's waiters and tells the devices that hold the
// ask; the task that waited for it is running again.
func (c *Core) closeAsk(a store.Ask, reason, byName string, choice *int) {
	c.wake(a.Msg.ID)
	if a.TaskID != "" {
		if t, ok, _ := c.st.Task(a.TaskID); ok {
			defer c.sessionChanged(t.Session)
			if !t.Ended() && !t.Provisional {
				defer c.TaskStatus(t.ID, contract.Status{State: "running", Ev: contract.EvResumed})
			}
		}
	}
	// The close of a request that rang replaces its banner on the phones
	// (feature ring); the close copies are those of 0.4.0.
	id := contract.NewID("c-")
	c.ringClose(a, id, reason, byName)
	holders, err := c.st.CancelPending(a.Msg.ID)
	if err != nil {
		c.logf("close %s: %v", a.Msg.ID, err)
		return
	}
	only := map[string]bool{}
	for _, h := range holders {
		if h != a.ByAID {
			only[h] = true
		}
	}
	if len(only) == 0 {
		return
	}
	m := contract.Message{ID: id, Kind: contract.KindClose, At: now(), ReplyTo: a.Msg.ID, Thread: a.Msg.Thread,
		Close: &contract.Close{Reason: reason, By: byName, Choice: choice}}
	c.fanout(m, only)
}

func (c *Core) expireAsks() {
	ids, err := c.st.ExpiredAsks(now())
	if err != nil {
		return
	}
	for _, id := range ids {
		a, won, err := c.st.DecideAsk(id, store.Decision{State: "expired"})
		if err != nil || !won {
			continue
		}
		c.st.Audit(id, "ask_expired", nil)
		c.logf("ask %s expired (denied)", id)
		c.closeAsk(a, contract.CloseExpired, "", nil)
	}
}

func boolp(b bool) *bool { return &b }

// answer arbitrates an answer from an owner device. The first valid answer
// to reach the Inbox decides; device clocks play no part.
func (c *Core) answer(d store.Device, m contract.Message) contract.Ack {
	if d.Kind == contract.DeviceRegistrar {
		// A registrar only registers others; it never decides a request.
		return contract.Ack{ID: m.ID, State: "delivered", Accepted: boolp(false), Reason: contract.ReasonNotOwner}
	}
	lim := limitsOf(d)
	return c.arbitrate(d, contract.Surface{MaxRisk: lim.MaxRisk, Details: lim.Detail > 0}, m, "")
}

// arbitrate decides a request with an answer from d, which may allow what
// surface s allows; grant names the collaborator grant that lets d answer
// ("" for the owner's devices).
func (c *Core) arbitrate(d store.Device, s contract.Surface, m contract.Message, grant string) contract.Ack {
	ack := contract.Ack{ID: m.ID, State: "delivered", Accepted: boolp(false)}
	a, ok, err := c.st.Ask(m.ReplyTo)
	if err != nil || !ok {
		ack.Reason = contract.ReasonUnknown
		return ack
	}
	if a.State != "waiting" {
		ack.Reason = contract.ReasonClosed
		if a.State == "expired" {
			ack.Reason = contract.ReasonExpired
		}
		ack.By, ack.Choice = a.ByName, a.Choice
		return ack
	}
	ask := a.Msg.Ask
	if now() >= ask.Expires {
		c.expireAsks()
		ack.Reason = contract.ReasonExpired
		return ack
	}
	v, reason := contract.Judge(ask, m.Answer, s, now())
	if reason == "" && v.Scope == contract.ScopeSession && !has12(d, contract.FeatSession) {
		reason = contract.ReasonScopeNotAllowed // offered only to devices of 1.2 with session
	}
	if reason != "" {
		ack.Reason = reason
		if reason == contract.ReasonNeedsHold || reason == contract.ReasonRemoteSurface || grant != "" {
			c.st.Audit(a.Msg.ID, "answer_refused", map[string]any{"by": d.AID, "reason": reason, "risk": ask.Risk, "max_risk": s.MaxRisk, "via": m.Answer.Via, "grant": grant})
		}
		return ack
	}
	via := m.Answer.Via
	if via == "" && d.Kind == contract.DeviceCard {
		via = contract.ViaCard
	}
	dec, won, err := c.st.DecideAsk(a.Msg.ID, store.Decision{State: v.State, Choice: v.Choice, Scope: v.Scope, Until: v.Until,
		ByAID: d.AID, ByName: d.Name, Text: v.Text, Choices: v.Choices, Values: v.Values, Via: via, Grant: grant})
	if err != nil {
		ack.Reason = "internal"
		return ack
	}
	if !won {
		ack.Reason, ack.By, ack.Choice = contract.ReasonClosed, dec.ByName, dec.Choice
		return ack
	}
	state, choice, scope := v.State, v.Choice, v.Scope
	if a2, ok, _ := c.st.Ask(a.Msg.ID); ok {
		dec = a2
	}
	c.putGrant(dec, d)
	c.st.Audit(a.Msg.ID, "ask_decided", map[string]any{"by": d.AID, "state": state, "choice": choice, "choices": v.Choices, "scope": scope, "via": via, "grant": grant})
	c.logf("ask %s %s by %s", a.Msg.ID, state, d.Name)
	c.closeAsk(dec, contract.CloseAnswered, d.Name, choice)
	ack.Accepted = boolp(true)
	ack.Choice = choice
	ack.By = d.Name
	return ack
}

// ------------------------------------------------------------- incoming

// IncomingFile is an attachment of an incoming call.
type IncomingFile struct {
	Name string
	Mime string
	Data []byte
}

// Receive handles a message.send/1 call from caller (verified by the node).
func (c *Core) Receive(caller string, m contract.Message, files []IncomingFile) (contract.Ack, error) {
	if caller == "" {
		return contract.Ack{}, fail("no_caller", "the call has no verified caller")
	}
	if err := contract.Validate(&m); err != nil {
		return contract.Ack{}, err
	}
	if !contract.KnownKind(m.Kind) {
		m.Kind = contract.KindText
	}
	if u, ok, _ := c.st.Upstream(caller); ok && !c.asOwnerDevice(u, m) {
		return c.fromUpstream(u, m)
	}
	d, owner, err := c.st.Device(caller)
	if err != nil {
		return contract.Ack{}, err
	}
	if !owner {
		if ps := c.peers(caller); len(ps) == 1 {
			return c.fromPeer(caller, ps[0], m, files)
		}
		return c.fromFriend(caller, m)
	}
	c.st.TouchDevice(caller)
	if m.Thread == "" {
		m.Thread = c.cfg.Thread
	}
	fresh, prev, err := c.st.PutMessage(caller, "in", m)
	if err != nil {
		return contract.Ack{}, err
	}
	if !fresh && prev != "" {
		var ack contract.Ack
		if json.Unmarshal([]byte(prev), &ack) == nil {
			return ack, nil // a repeated call gets the first answer
		}
	}
	ack := contract.Ack{ID: m.ID, State: "delivered"}
	switch m.Kind {
	case contract.KindAnswer:
		ack = c.answer(d, m)
	case contract.KindTask:
		if m.Task != nil && m.Task.Op == contract.OpCancel {
			if err := c.CancelTask(m.ReplyTo, d.Name); err != nil {
				ack.Task, ack.Reason = "refused", contract.ReasonUnknown
			} else {
				ack.Task = "cancelled"
			}
			break
		}
		if m.Task != nil && m.Task.Op == contract.OpNew {
			ack = c.startTask(d, m)
			break
		}
		if m.Task != nil && m.Task.Op == contract.OpDelegate {
			if name, ok := c.delegateFrom(caller); ok {
				ack = c.acceptDelegate(caller, name, m)
			} else {
				ack.Task, ack.Reason = "refused", contract.ReasonNotOwner
			}
			break
		}
		ack.Task = c.newTask(caller, d.Name, "device", m, files)
	case contract.KindStatus, contract.KindResult:
		// Another of the owner's computers reports on a task this Inbox
		// delegated to it.
		c.delegationProgress(caller, m)
	case contract.KindRead:
		// Read marks go to the owner's other devices that keep them.
		only := map[string]bool{}
		if devs, err := c.st.Devices(); err == nil {
			for _, o := range devs {
				if o.AID != caller && o.Has(contract.FeatRead) {
					only[o.AID] = true
				}
			}
		}
		if len(only) > 0 {
			c.fanout(m, only)
		}
	case contract.KindText, contract.KindVoice, contract.KindQuick:
		if m.Kind == contract.KindVoice && strings.TrimSpace(m.Text) == "" {
			// Devices send voice to an Inbox as its transcript; without one
			// there is nothing an agent can act on.
			ack.Task, ack.Reason = "refused", contract.ReasonNoTranscript
			c.tell(caller, m.Thread, c.t("This voice message could not be understood: it has no transcript. Record it again where the card reaches ANet Local, or send text.",
				"未能识别这条语音（没有转写）。请在卡片能连接 ANet Local 的网络中重新录音，或改发文字。"))
			break
		}
		if t, ok := c.taskOf(m.ReplyTo); ok {
			if m.Resume && m.Kind == contract.KindText && has12(d, contract.FeatResume) && t.Session != "" {
				if a, handled := c.resume(d, t, m); handled {
					ack = a
					break
				}
			}
			ack.Task, ack.Reason = c.toTask(t, d, m, files)
		} else if t, ok, _ := c.st.OpenTask(m.Thread); ok && t.State == "claimed" {
			ack.Task, ack.Reason = c.toTask(t, d, m, files)
		} else {
			ack.Task = c.newTask(caller, d.Name, "device", m, files)
		}
	}
	b, _ := json.Marshal(ack)
	c.st.SetAck(caller, m.ID, string(b))
	c.signalMessages()
	return ack, nil
}

// taskOf resolves the task a reply refers to: the task itself, or a
// message about it.
func (c *Core) taskOf(ref string) (store.Task, bool) {
	if ref == "" {
		return store.Task{}, false
	}
	if t, ok, _ := c.st.Task(ref); ok {
		return t, true
	}
	if m, ok, _ := c.st.MessageByID(ref); ok && m.Msg.ReplyTo != "" && m.Msg.ReplyTo != ref {
		if t, ok, _ := c.st.Task(m.Msg.ReplyTo); ok {
			return t, true
		}
	}
	return store.Task{}, false
}

// toTask gives the owner's text to a task: input to the agent while the
// task is open, with a copy for the owner's other devices that read
// tasks; a follow-up task when the task has ended (the switch followups),
// or a refusal.
func (c *Core) toTask(t store.Task, d store.Device, m contract.Message, files []IncomingFile) (string, string) {
	if t.Ended() && c.heldForSession(t) {
		// The turn of an interactive session has ended: the text waits for
		// the session's next turn, or for the owner to start it as a task.
		c.st.Audit(t.ID, "input_held", map[string]any{"msg": m.ID})
	} else if t.Ended() {
		if !c.Policy().Followups {
			return "refused", contract.ReasonTaskEnded
		}
		m.Thread = t.Thread
		id := c.newTaskAfter(d.AID, d.Name, m, files, t.ID)
		return id, ""
	}
	if t.State == "open" {
		// Not taken yet: the text adds to what the agent will read.
		c.st.AddInput(store.Input{TaskID: t.ID, MsgID: m.ID, Text: m.Text, FromAID: d.AID, FromName: d.Name})
		return "input", ""
	}
	c.st.AddInput(store.Input{TaskID: t.ID, MsgID: m.ID, Text: m.Text, FromAID: d.AID, FromName: d.Name})
	if !t.Provisional && strings.TrimSpace(m.Text) != "" {
		// A copy of the owner's own text carries no agent.
		cp := contract.Message{ID: m.ID, Kind: contract.KindText, At: m.At, ReplyTo: t.ID, Thread: t.Thread, Text: m.Text, Task: c.taskObject(t)}
		if contract.Validate(&cp) == nil {
			ev := c.taskEvent(t, routing.Conversation, routing.EvOwner)
			ev.Pri = contract.PriSilent
			c.deliver(cp, spec{ev: ev, filter: func(o store.Device) bool { return o.AID != d.AID && o.Has(contract.FeatTask) }})
		}
	}
	return "input", ""
}

func (c *Core) newTask(caller, origin, source string, m contract.Message, files []IncomingFile) string {
	return c.newTaskWith(store.Task{ID: m.ID, Thread: m.Thread, From: caller, Text: m.Text, State: "open", Origin: origin, Source: source}, m, files)
}

// newTaskAfter submits a follow-up of an ended task.
func (c *Core) newTaskAfter(caller, origin string, m contract.Message, files []IncomingFile, after string) string {
	return c.newTaskWith(store.Task{ID: m.ID, Thread: m.Thread, From: caller, Text: m.Text, State: "open", Origin: origin, Source: "device", After: after}, m, files)
}

func (c *Core) newTaskWith(t store.Task, m contract.Message, files []IncomingFile) string {
	for _, f := range files {
		if len(f.Data) == 0 || len(f.Data) > 2<<20 {
			continue
		}
		p := filepath.Join(c.lay.Files(), safeName(m.ID)+".ul")
		if os.WriteFile(p, f.Data, 0o600) == nil {
			t.Voice = p
		}
		break
	}
	if t.Text == "" && t.Voice != "" {
		t.Text = c.t("(voice message without a transcript)", "（语音消息，没有转写）")
	}
	fresh, err := c.st.PutTask(t)
	if err != nil {
		return "refused"
	}
	if fresh {
		c.logf("task %s from %s: %s", t.ID, short(t.From), contract.Clip(t.Text, 80))
		c.signalTasks()
	}
	return "accepted"
}

// tell sends a notice to one device.
func (c *Core) tell(aid, thread, text string) { c.tellPri(aid, thread, text, contract.PriNormal) }

func (c *Core) tellPri(aid, thread, text string, pri int) {
	m := contract.Message{ID: contract.NewID("n-"), Kind: contract.KindNotice, At: now(), Thread: thread, Agent: c.agent(""), Pri: &pri, Text: text}
	if contract.Validate(&m) != nil {
		return
	}
	c.st.PutMessage("", "out", m)
	c.fanout(m, map[string]bool{aid: true})
}

// safeName turns a message id (already limited to [A-Za-z0-9._:-]) into a
// file name.
func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ':' || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, strings.TrimLeft(s, "."))
}

// A friend (on the node's allow list, not in the device group) may send a
// person-to-person message; it is kept and the owner is told.
func (c *Core) fromFriend(caller string, m contract.Message) (contract.Ack, error) {
	switch m.Kind {
	case contract.KindText, contract.KindVoice, contract.KindQuick, contract.KindNotice:
	default:
		return contract.Ack{}, fail(contract.ReasonNotOwner, "only the owner's devices may send %s", m.Kind)
	}
	m.Thread = "friend:" + caller[len(caller)-8:]
	fresh, _, err := c.st.PutMessage(caller, "in", m)
	if err != nil {
		return contract.Ack{}, err
	}
	if fresh {
		c.Notify(NoticeRequest{Text: c.t("Message from ", "来自 ") + short(caller) + c.t(": ", "：") + m.Text, Thread: m.Thread})
		c.signalMessages()
	}
	return contract.Ack{ID: m.ID, State: "delivered"}, nil
}

// ------------------------------------------------------------- tasks

// NextTask claims the oldest open task of a thread (any thread when empty),
// waiting up to wait for one to arrive.
func (c *Core) NextTask(ctx context.Context, thread string, wait time.Duration) (store.Task, bool, error) {
	deadline := time.Now().Add(wait)
	for {
		c.mu.Lock()
		sig := c.taskSig
		c.mu.Unlock()
		t, ok, err := c.st.ClaimTask(thread)
		if err != nil || ok {
			if ok {
				c.announce(t, "status")
			}
			return t, ok, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return t, false, nil
		}
		select {
		case <-sig:
		case <-time.After(left):
		case <-ctx.Done():
			return t, false, nil
		}
	}
}

// Started tells the owner's devices that an agent took a task. Devices that
// show progress had a status from NextTask; the others get a quiet notice
// (kept, without an alert) as the routing policy allows: by default only
// the card that submitted the task, so that it shows the task was taken.
func (c *Core) Started(t store.Task, agent string) {
	if t.Agent == "" && agent != "" {
		t.Agent = contract.Clip(agent, contract.MaxNameBytes)
		c.st.SetTaskAgent(t.ID, t.Agent)
	}
	c.announce(t, "others")
}

// TaskInput returns follow-up messages the owner (or a collaborator, so
// marked) sent to a running task.
func (c *Core) TaskInput(id string) ([]string, error) {
	ins, err := c.st.TakeInputs(id)
	var texts []string
	for _, in := range ins {
		texts = append(texts, InputText(in))
	}
	return texts, err
}

// Progress reports the state of a task (contract 1.0): a milestone while
// running, waiting when the state is waiting.
func (c *Core) Progress(id, state, step string) error {
	return c.TaskStatus(id, contract.Status{State: state, Step: step})
}

// Finish ends a task and sends its result as the routing policy allows. A
// provisional task that never became visible ends without a message. The
// task's grants end with it, and its progress still waiting to be sent is
// withdrawn. The result alerts phones only while the owner is away from
// this computer.
func (c *Core) Finish(id, state, text, agent string) error {
	return c.finish(id, state, text, agent, nil)
}

// FinishIdle is Finish with the idle time of the agent's terminal in
// seconds, when the caller knows it (nil: unknown): a result reaches
// phones without an alert while the owner is at the computer.
func (c *Core) FinishIdle(id, state, text, agent string, idle *int) error {
	if idle != nil && *idle < 0 {
		idle = nil
	}
	return c.finish(id, state, text, agent, idle)
}

// finish is Finish with the idle time of the session's terminal, when
// known (presence).
func (c *Core) finish(id, state, text, agent string, idle *int) error {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok {
		return fail("unknown_task", "no task %s", id)
	}
	if state == "" {
		state = "done"
	}
	if state != "done" && state != "failed" && state != "cancelled" {
		return fail("bad_result", "a task ends done, failed or cancelled")
	}
	if err := c.st.SetTaskState(id, state, text); err != nil {
		return err
	}
	c.st.RevokeTaskGrants(id)
	c.st.CancelKey("progress:" + id)
	c.st.Delete(planKey(id))
	c.signalMessages() // an agent waiting for the task's input learns that it ended
	if t.Provisional {
		return nil
	}
	if agent == "" {
		agent = t.Agent
	}
	m := contract.Message{ID: contract.NewID("r-"), Kind: contract.KindResult, At: now(), ReplyTo: t.ID, Thread: t.Thread,
		Agent: c.agent(agent), Text: c.mask(text), Result: &contract.Result{State: state}, Task: c.taskObject(t)}
	if err := contract.Validate(&m); err != nil {
		return err
	}
	c.st.PutMessage("", "out", withoutSession(m))
	ev := c.taskEvent(t, routing.Lifecycle, map[string]string{"done": routing.EvDone, "failed": routing.EvFailed, "cancelled": routing.EvCancelled}[state])
	ev.Present = !c.ownerAway(t.Headless, false, idle)
	_, err = c.deliver(m, spec{ev: ev})
	c.returnDelegated(t, m)
	c.sessionChanged(t.Session)
	return err
}

// ------------------------------------------------------------- pairing

// OpenPair opens a pairing window and returns the pairing text.
func (c *Core) OpenPair(minutes int) (contract.PairText, error) {
	if minutes <= 0 || minutes > 10 {
		minutes = 3
	}
	if !c.Writer {
		return contract.PairText{}, fail("not_writer", "another program owns this node's service declarations; pair through it")
	}
	code := contract.NewPairCode()
	exp := now() + int64(minutes*60)
	if err := c.st.OpenPair(code, exp); err != nil {
		return contract.PairText{}, err
	}
	if err := c.node.Publish([]map[string]any{{"id": contract.CapPair, "per_caller_per_min": json.Number("5"), "per_caller_inflight": json.Number("1"), "max_args_bytes": json.Number("8192")}}, nil); err != nil {
		return contract.PairText{}, fail("node_refused", "publish %s: %v", contract.CapPair, err)
	}
	go func() {
		time.Sleep(time.Duration(minutes)*time.Minute + 2*time.Second)
		if code2, _, _, ok := c.st.PairWindow(); ok && code2 == code {
			c.st.ClosePair()
		}
		c.unpublishPair()
	}()
	c.logf("pairing window open for %d minutes", minutes)
	return contract.PairText{AID: c.self, Code: code, Name: c.cfg.Name, Exp: exp}, nil
}

func (c *Core) unpublishPair() {
	if _, _, _, open := c.st.PairWindow(); open {
		return
	}
	if err := c.node.Publish(nil, []string{contract.CapPair}); err != nil {
		c.logf("withdraw %s: %v", contract.CapPair, err)
	}
}

// Pair handles inbox.pair/1.
func (c *Core) Pair(caller string, args contract.PairArgs) (contract.PairReply, error) {
	code, exp, tries, ok := c.st.PairWindow()
	if !ok || now() > exp {
		return contract.PairReply{}, fail("no_window", "no pairing window is open")
	}
	if tries >= 5 {
		c.st.ClosePair()
		c.unpublishPair()
		return contract.PairReply{}, fail("no_window", "too many attempts")
	}
	c.st.PairTry()
	if caller == "" || len(args.Devices) == 0 || args.Devices[0].AID != caller {
		return contract.PairReply{}, fail("bad_pair", "the first device must be the caller")
	}
	if !contract.CheckPairProof(args.Proof, code, caller, c.self) {
		c.st.Audit(caller, "pair_refused", map[string]any{"tries": tries + 1})
		return contract.PairReply{}, fail("bad_proof", "the pairing proof does not match")
	}
	if len(args.Devices) > 8 {
		return contract.PairReply{}, fail("bad_pair", "at most 8 devices at once")
	}
	var added []string
	for _, d := range args.Devices {
		if _, err := c.AddDevice(d, caller); err != nil {
			return contract.PairReply{}, err
		}
		added = append(added, d.Name)
	}
	c.st.ClosePair()
	c.unpublishPair()
	c.logf("paired: %s", strings.Join(added, ", "))
	return contract.PairReply{OK: true, Inbox: contract.PairInbox{AID: c.self, Name: c.cfg.Name, Features: contract.InboxFeatures, Contract: contract.Version}}, nil
}

// ------------------------------------------------------------- delivery

// Run starts the delivery and expiry loops and blocks until ctx ends.
func (c *Core) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	poll := time.NewTicker(2 * time.Second)
	defer poll.Stop()
	prune := time.NewTimer(time.Minute)
	defer prune.Stop()
	release := time.NewTicker(time.Minute)
	defer release.Stop()
	go c.runIndexer(ctx)
	go c.RedeclareUpstreams(ctx)
	rings := make(chan struct{})
	go func() { c.runRinger(ctx); close(rings) }()
	c.kickRinger() // rings left due by the last run
	for {
		select {
		case <-ctx.Done():
			<-rings
			return
		case <-c.kick:
			c.sendDue(ctx)
		case <-tick.C:
			c.expireAsks()
			c.promoteDue()
			c.sendDigests()
			c.sendWakes()
			c.sendDueRings()
			c.sendDue(ctx)
		case <-poll.C:
			c.pollSent(ctx)
		case <-prune.C:
			c.Prune()
			go c.RedeclareUpstreams(ctx)
			prune.Reset(time.Hour)
		case <-release.C:
			c.releasePeers()
			c.expireDelegations()
		}
	}
}

// Retention: content (messages, decided requests, ended tasks, the
// upstreams' messages) and the audit trail with ended grants are kept as
// long as the routing policy says (30 and 90 days by default; 0 keeps
// them); delivered entries of the queue two days, entries a device never
// fetched 30 days.
const (
	settledDays = 2
	pullDays    = 30
)

// Prune removes what the retention no longer keeps, with the voice files
// of the tasks it removes.
func (c *Core) Prune() {
	day := int64(86400)
	t := now()
	ret := c.Policy().Retention
	r := store.Retention{SettledBefore: t - settledDays*day, PullBefore: t - pullDays*day}
	if ret.ContentDays > 0 {
		r.ContentBefore = t - int64(ret.ContentDays)*day
	}
	if ret.AuditDays > 0 {
		r.AuditBefore = t - int64(ret.AuditDays)*day
	}
	p, err := c.st.Prune(r)
	if err != nil {
		c.logf("retention: %v", err)
		return
	}
	if n, err := c.st.PruneRemoved(t - contract.TombstoneDays*day); err != nil {
		c.logf("retention: %v", err)
	} else if n > 0 {
		c.logf("retention: forgot %d removed transcript entries", n)
	}
	if n, err := c.st.PruneRings(t - settledDays*day); err != nil {
		c.logf("retention: %v", err)
	} else if n > 0 {
		c.logf("retention: forgot %d rings", n)
	}
	c.dropUnwanted()
	for _, f := range p.Files {
		// Only files the Inbox wrote, in its own directory.
		if filepath.Dir(filepath.Clean(f)) == filepath.Clean(c.lay.Files()) {
			os.Remove(f)
		}
	}
	if n := p.Messages + p.Asks + p.Tasks + p.Remote + p.Audit + p.Grants; n > 0 {
		c.logf("retention: removed %d messages, %d requests, %d tasks, %d upstream messages, %d audit entries, %d grants",
			p.Messages, p.Asks, p.Tasks, p.Remote, p.Audit, p.Grants)
	}
}

// Retry delays after a failed hand-over or an unanswered call: the node
// itself keeps an envelope for 14 days, so these cover the node being down
// or a call that failed for want of an answer.
var backoff = []int64{5, 15, 60, 300, 900, 1800, 3600, 3600}

// sendDue sends the deliveries that are due: to each device in order, to
// different devices at once. Cards and phones come first and desktops second
// (a desktop that receives a request wakes the cards on its network, which
// must then find their copies at the hub); the second wave waits for the
// first at most waveWait, so that an unreachable card does not hold it back.
func (c *Core) sendDue(ctx context.Context) {
	due, err := c.st.DueDeliveries(now(), 16)
	if err != nil {
		c.logf("outbox: %v", err)
		return
	}
	if len(due) == 0 {
		return
	}
	rank := map[string]int{}
	if devs, err := c.st.Devices(); err == nil {
		for _, d := range devs {
			rank[d.AID] = fanoutRank(d.Kind)
		}
	}
	var waves [3][][]store.Delivery // by rank: per device, in order
	at := map[string]int{}
	for _, d := range due {
		r, ok := rank[d.Device]
		if !ok {
			r = 2 // an upstream Inbox
		}
		i, seen := at[d.Device]
		if !seen {
			i = len(waves[r])
			at[d.Device] = i
			waves[r] = append(waves[r], nil)
		}
		waves[r][i] = append(waves[r][i], d)
	}
	var all sync.WaitGroup
	for _, wave := range waves {
		var this sync.WaitGroup
		for _, list := range wave {
			this.Add(1)
			all.Add(1)
			go func(list []store.Delivery) {
				defer all.Done()
				defer this.Done()
				for _, d := range list {
					c.sendOne(ctx, d)
				}
			}(list)
		}
		done := make(chan struct{})
		go func() { this.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(waveWait):
		case <-ctx.Done():
		}
	}
	all.Wait() // nothing is picked up twice by the next round
}

// closeGrace: a close is retried for this long after its request expired.
const closeGrace = 600

// waveWait bounds how long desktops wait for the cards' copies to be sent.
const waveWait = 3 * time.Second

func (c *Core) sendOne(ctx context.Context, d store.Delivery) {
	if !c.receiver(d.Device) {
		c.st.Retry(d.Seq, 0, "no longer a device, upstream or collaborator", true)
		return
	}
	if d.Kind == contract.KindAsk || d.Kind == contract.KindClose {
		a, ok, _ := c.st.Ask(d.Ref)
		if ok && d.Kind == contract.KindAsk && a.State != "waiting" {
			c.st.Retry(d.Seq, 0, "the ask was closed before delivery", true)
			return
		}
		// A device treats a request as closed once it has expired; a close
		// that has not got through by then is only load on a device that is
		// not collecting its messages.
		if ok && d.Kind == contract.KindClose && d.Attempts > 0 && a.Msg.Ask != nil && now() > a.Msg.Ask.Expires+closeGrace {
			c.st.Retry(d.Seq, 0, "the ask has expired on every device", true)
			return
		}
	}
	var args json.RawMessage = d.Body
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	task, err := c.node.Invoke(cctx, d.Device, contract.CapMessage, args, nil, fmt.Sprintf("inbox-%s-%d-%d", d.MsgID, d.Seq, d.Attempts))
	cancel()
	if err != nil {
		var rpc *node.RPCError
		final := errors.As(err, &rpc) && rpc.Permanent() || d.Attempts+1 >= len(backoff)
		c.st.Retry(d.Seq, backoff[min(d.Attempts, len(backoff)-1)], err.Error(), final)
		c.st.BumpAttempt(d.Seq)
		c.logf("send %s to %s: %v", d.MsgID, short(d.Device), err)
		if final {
			c.settleUpstream(d, nil, err.Error())
			c.settleDelegation(d, nil, err.Error())
		}
		return
	}
	if ok, err := c.st.MarkSent(d.Seq, d.MsgID, task.ID); err != nil || !ok {
		return // rewritten meanwhile with a newer message, which follows
	}
	if task.Terminal() {
		c.settle(d, task)
	}
}

// receiver reports whether the Inbox still sends to an AID: a device of
// the group, an upstream, or a collaborator with a grant in force.
func (c *Core) receiver(aid string) bool {
	return c.needsPeer(aid)
}

func (c *Core) pollSent(ctx context.Context) {
	sent, err := c.st.InFlight()
	if err != nil {
		return
	}
	for _, d := range sent {
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		task, err := c.node.Get(cctx, d.Device, d.A2ATask)
		cancel()
		if err != nil {
			var rpc *node.RPCError
			if errors.As(err, &rpc) && rpc.Permanent() {
				c.st.Retry(d.Seq, backoff[min(d.Attempts, len(backoff)-1)], err.Error(), d.Attempts >= len(backoff))
			}
			continue
		}
		if task.Terminal() {
			c.settle(d, task)
		}
	}
}

// Reasons after which repeating a call cannot help.
var permanentReasons = []string{"denied", "not_allowed", "capability_not_public", "no_such_capability", "files_count", "too_large", "bad_", "invalid", "not_owner"}

func (c *Core) settle(d store.Delivery, task node.Task) {
	if task.State == "completed" {
		c.st.MarkDone(d.Seq, string(task.Observed))
		c.st.TouchDevice(d.Device)
		c.settleUpstream(d, task.Observed, "")
		c.settleDelegation(d, task.Observed, "")
		return
	}
	reason := task.Reason
	if reason == "" {
		reason = task.State
	}
	final := d.Attempts >= len(backoff)
	for _, p := range permanentReasons {
		if strings.Contains(reason, p) {
			final = true
		}
	}
	if d.Kind == contract.KindAsk {
		if a, ok, _ := c.st.Ask(d.Ref); !ok || a.State != "waiting" {
			final = true
		}
	}
	c.st.Retry(d.Seq, backoff[min(d.Attempts, len(backoff)-1)], reason, final)
	if final {
		c.settleUpstream(d, nil, reason)
		c.settleDelegation(d, nil, reason)
	}
	c.logf("delivery of %s to %s ended %s (%s)%s", d.MsgID, short(d.Device), task.State, reason, map[bool]string{true: "; given up", false: "; will retry"}[final])
}

// ------------------------------------------------------------- status

// Status summarises the Inbox.
type Status struct {
	AID      string         `json:"aid"`
	Name     string         `json:"name"`
	Version  string         `json:"version"`
	Contract string         `json:"contract"`
	Features []string       `json:"features"`
	Writer   bool           `json:"config_writer"`
	Devices  []store.Device `json:"devices"`
	Pending  []store.Ask    `json:"pending"`
	Outbox   map[string]int `json:"outbox"`
	NodeUp   bool           `json:"node_up"`
	NodeName string         `json:"node_version,omitempty"`
	// Rings counts the rings of the last 48 hours by state (feature ring).
	Rings map[string]int `json:"rings"`
}

func (c *Core) Status() Status {
	devs, _ := c.st.Devices()
	pend, _ := c.st.PendingAsks()
	s := Status{AID: c.self, Name: c.cfg.Name, Version: c.Version, Contract: contract.Version, Features: contract.InboxFeatures,
		Writer: c.Writer, Devices: devs, Pending: pend, Outbox: c.st.OutboxCounts(), Rings: c.RingCounts()}
	if ns, err := c.node.Status(); err == nil {
		s.NodeUp, s.NodeName = true, ns.Version
	}
	return s
}
