// Package routing is the owner's routing policy: which of the owner's
// devices receive which messages from which agents, with what priority,
// when (quiet hours), how often (coalescing and the card budget), whether
// the Inbox masks secrets in requests, and how long it keeps content.
//
// Every behaviour is a switch with a default; the policy is stored in the
// Inbox and applies to every agent alike. Route evaluates one message for
// one receiver in a fixed order:
//
//  1. the receiver is a device of the owner (the caller's to check);
//  2. switches: the device's own, else those of its class; the agent's
//     (by thread); the application's;
//  3. form and size: the caller shapes the message (contract.Shape), and
//     refuses a request that no receiver can answer (no_surface);
//  4. quiet hours: priority 0, or a request held until they end;
//  5. rate: a coalescing key with an interval, and the card budget;
//  6. the caller shapes, masks secrets and queues the message.
package routing

import (
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

// Classes of messages.
const (
	Decisions    = "decisions"    // approvals, confirmations, plan approvals, choices, questions
	Lifecycle    = "lifecycle"    // started, waiting, resumed, finished, failed, cancelled
	Progress     = "progress"     // steps and milestones
	Conversation = "conversation" // agent to owner, and the owner's texts copied to the owner's other devices
	Notices      = "notices"      // information without a task
)

// Lifecycle, progress and conversation events (Event.Ev).
const (
	EvStarted   = "started"
	EvWaiting   = "waiting"
	EvResumed   = "resumed"
	EvDone      = "done"
	EvFailed    = "failed"
	EvCancelled = "cancelled"
	EvStep      = "step"
	EvMilestone = "milestone"
	EvAgent     = "agent" // a text from the agent
	EvOwner     = "owner" // a text from the owner, copied to the owner's other devices
)

// Device classes.
const (
	Card    = "card"
	Phone   = "phone"
	Desktop = "desktop"
)

// Modes of the agent rules.
const (
	Always     = "always"
	Away       = "away"
	Never      = "never"
	Milestones = "milestones"
	All        = "all"
	Off        = "off"
	Hold       = "hold"
	Quietly    = "quiet"
	Deliver    = "deliver"
)

// Switches are the class switches of one device class, and the class's
// settings of the session switches (Content; left out: those of the
// Inbox).
type Switches struct {
	Decisions    bool `json:"decisions"`
	Lifecycle    bool `json:"lifecycle"`
	Progress     bool `json:"progress"`
	Conversation bool `json:"conversation"`
	Content
}

// Override is the switches of one device over those of its class; a switch
// left out follows the class.
type Override struct {
	Decisions    *bool `json:"decisions,omitempty"`
	Lifecycle    *bool `json:"lifecycle,omitempty"`
	Progress     *bool `json:"progress,omitempty"`
	Conversation *bool `json:"conversation,omitempty"`
	Content
}

// Transcript modes (the switch transcripts).
const (
	TranscriptsOff     = "off"
	TranscriptsCompact = "compact"
)

// Mode is the value of the switch transcripts: off or compact. In JSON it
// is one of these words; false reads as off and true as compact.
type Mode string

// UnmarshalJSON reads a mode, or a boolean.
func (m *Mode) UnmarshalJSON(b []byte) error {
	var on bool
	if json.Unmarshal(b, &on) == nil {
		*m = TranscriptsOff
		if on {
			*m = TranscriptsCompact
		}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("transcripts: off or compact")
	}
	*m = Mode(s)
	return nil
}

func (m Mode) valid() bool { return m == TranscriptsOff || m == TranscriptsCompact }

// Content is what the owner's devices may read of agent sessions (contract
// 1.2), for a device class or one device; a switch left out follows the
// class, then the Inbox.
type Content struct {
	Sessions    *bool `json:"sessions,omitempty"`                // list sessions and turns
	Prompts     *bool `json:"prompts,omitempty"`                 // the masked prompt in the task object
	Transcripts *Mode `json:"transcripts,omitempty"`             // off or compact: the queries transcript and entry
	ToolOutput  *bool `json:"transcripts_tool_output,omitempty"` // a tool's output in entry
	Resume      *bool `json:"resume,omitempty"`                  // a text may resume an ended session
}

// Access is the session switches as they apply to one device.
type Access struct {
	Sessions    bool   `json:"sessions"`
	Prompts     bool   `json:"prompts"`
	Transcripts string `json:"transcripts"`
	ToolOutput  bool   `json:"transcripts_tool_output"`
	Resume      bool   `json:"resume"`
}

// Access resolves the session switches for a device: its own, else its
// class's, else the Inbox's. A card never receives prompts or
// transcripts and never resumes a session.
func (p Policy) Access(d Device) Access {
	a := Access{Sessions: p.Sessions, Prompts: p.Prompts, Transcripts: string(p.Transcripts), ToolOutput: p.TranscriptsToolOutput, Resume: p.Resume}
	apply := func(c Content) {
		if c.Sessions != nil {
			a.Sessions = *c.Sessions
		}
		if c.Prompts != nil {
			a.Prompts = *c.Prompts
		}
		if c.Transcripts != nil {
			a.Transcripts = string(*c.Transcripts)
		}
		if c.ToolOutput != nil {
			a.ToolOutput = *c.ToolOutput
		}
		if c.Resume != nil {
			a.Resume = *c.Resume
		}
	}
	apply(p.Classes[d.Kind].Content)
	if o, ok := p.Devices[d.AID]; ok {
		apply(o.Content)
	}
	if a.Transcripts != TranscriptsCompact {
		a.Transcripts, a.ToolOutput = TranscriptsOff, false
	}
	if d.Kind == Card {
		a.Prompts, a.Transcripts, a.ToolOutput, a.Resume = false, TranscriptsOff, false, false
	}
	return a
}

// Agent is the rule for the agents whose thread matches Thread. The first
// rule that matches applies; a field left out takes its default.
type Agent struct {
	Thread     string `json:"thread"`                // a thread, or a pattern with * (claude:*)
	Routing    *bool  `json:"routing,omitempty"`     // default true; false: nothing of these agents reaches a device
	Approvals  string `json:"approvals,omitempty"`   // always (default), away, never: approvals, confirmations and choices
	Questions  string `json:"questions,omitempty"`   // away (default), always, never: questions, multi-selects and plan approvals
	Progress   string `json:"progress,omitempty"`    // milestones (default), all, off
	CardTitles *bool  `json:"card_titles,omitempty"` // default true; false: cards show the agent's name instead of task titles
}

// Quiet is the quiet hours of a device class.
type Quiet struct {
	On   bool   `json:"on"`
	From string `json:"from"` // HH:MM in this computer's time zone
	To   string `json:"to"`
	Asks string `json:"asks"` // hold (default), quiet, deliver
}

// Budget limits the messages a card receives in an hour, requests and
// closes aside.
type Budget struct {
	Alerting int `json:"alerting"` // of priority 1 or 2; further ones are sent silently
	Silent   int `json:"silent"`   // of priority 0; further ones are not sent to the card
}

// Retention is how long the Inbox keeps content and the audit trail, in
// days; 0 keeps it.
type Retention struct {
	ContentDays int `json:"content_days"`
	AuditDays   int `json:"audit_days"`
}

// Policy is the owner's routing policy.
type Policy struct {
	Classes       map[string]Switches `json:"classes"`          // card, phone, desktop
	Devices       map[string]Override `json:"devices"`          // by AID
	Agents        []Agent             `json:"agents"`           // first match wins
	Apps          map[string]bool     `json:"apps"`             // claude-code, anet-one, mcp, cli, scheduler; absent: on
	Quiet         map[string]Quiet    `json:"quiet"`            // by device class
	CardBudget    Budget              `json:"card_budget"`      // per card and hour
	ProgressEvery map[string]int      `json:"progress_every_s"` // by device class: least seconds between two progress messages of a task
	Redact        bool                `json:"redact"`           // mask secrets in requests before they leave this computer
	Retention     Retention           `json:"retention"`
	PhoneWake     bool                `json:"phone_wake"`         // a content-free wake for phones that fetch their messages
	WakeEvery     int                 `json:"phone_wake_every_s"` // least seconds between two wakes of one phone; wakes in between are coalesced
	Followups     bool                `json:"followups"`          // a message to an ended task starts a follow-up task
	VisibleAfter  int                 `json:"visible_after_s"`    // a provisional task is shown after this long
	LongTask      int                 `json:"long_task_s"`        // a finished task that ran this long alerts a card
	AwayAfter     int                 `json:"away_after_s"`       // the owner counts as away from a terminal without input for this long; 0: the terminal does not count
	PhoneRing     bool                `json:"phone_ring"`         // phones that declared the feature ring receive audible rings through their push relay
	RingHosts     []string            `json:"ring_hosts"`         // the host names a ring may be posted to; empty: the host of the hub the node uses

	// The session switches (contract 1.2) for the whole Inbox; classes and
	// devices may set their own (Content).
	Sessions              bool `json:"sessions"`                // devices with the feature session may list sessions and turns
	Prompts               bool `json:"prompts"`                 // the masked prompt travels in the task object (never to cards)
	Transcripts           Mode `json:"transcripts"`             // off (default) or compact: the queries transcript and entry are answered
	TranscriptsToolOutput bool `json:"transcripts_tool_output"` // entry includes a tool's output
	Resume                bool `json:"resume"`                  // a text with resume starts a headless run of an ended session
}

func on() *bool  { b := true; return &b }
func off() *bool { b := false; return &b }

// Default returns the default policy.
func Default() Policy {
	return Policy{
		Classes: map[string]Switches{
			Card:    {Decisions: true, Lifecycle: true, Progress: false, Conversation: true},
			Phone:   {Decisions: true, Lifecycle: true, Progress: true, Conversation: true},
			Desktop: {Decisions: true, Lifecycle: true, Progress: true, Conversation: true},
		},
		Devices: map[string]Override{},
		Agents:  []Agent{{Thread: "*", Routing: on(), Approvals: Always, Questions: Away, Progress: Milestones, CardTitles: on()}},
		Apps:    map[string]bool{"claude-code": true, "anet-one": true, "mcp": true, "cli": true, "scheduler": true},
		Quiet: map[string]Quiet{
			Card:    {On: true, From: "22:00", To: "07:30", Asks: Hold},
			Phone:   {On: false, From: "22:00", To: "07:30", Asks: Hold},
			Desktop: {On: false, From: "22:00", To: "07:30", Asks: Hold},
		},
		CardBudget:    Budget{Alerting: 6, Silent: 30},
		ProgressEvery: map[string]int{Card: 600, Phone: 60, Desktop: 10},
		Redact:        true,
		Retention:     Retention{ContentDays: 30, AuditDays: 90},
		PhoneWake:     true,
		WakeEvery:     120,
		Followups:     true,
		VisibleAfter:  120,
		LongTask:      120,
		AwayAfter:     120,
		PhoneRing:     true,
		RingHosts:     []string{},
		Sessions:      true,
		Prompts:       true,
		Transcripts:   TranscriptsOff,
	}
}

// Parse reads a stored policy; an empty one is the default. Fields left
// out of the stored policy take their defaults.
func Parse(raw string) (Policy, error) {
	p := Default()
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	return Patch(p, []byte(raw))
}

// Patch applies a JSON merge patch (RFC 7396) to p: objects merge, null
// removes a field (which then takes its default), anything else replaces.
// The result is checked.
func Patch(p Policy, patch []byte) (Policy, error) {
	cur, err := json.Marshal(p)
	if err != nil {
		return p, err
	}
	var doc, ptch any
	json.Unmarshal(cur, &doc)
	if err := json.Unmarshal(patch, &ptch); err != nil {
		return p, fmt.Errorf("the routing policy is not JSON: %w", err)
	}
	if _, ok := ptch.(map[string]any); !ok {
		return p, fmt.Errorf("the routing policy is a JSON object")
	}
	merged, _ := json.Marshal(mergePatch(doc, ptch))
	out := Default()
	// Maps and lists start empty so that removed entries stay removed.
	out.Classes, out.Devices, out.Agents, out.Apps, out.Quiet, out.ProgressEvery = nil, nil, nil, nil, nil, nil
	if err := json.Unmarshal(merged, &out); err != nil {
		return p, fmt.Errorf("the routing policy: %w", err)
	}
	out.fill()
	return out, out.Check()
}

func mergePatch(target, patch any) any {
	pm, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	tm, ok := target.(map[string]any)
	if !ok {
		tm = map[string]any{}
	}
	for k, v := range pm {
		if v == nil {
			delete(tm, k)
			continue
		}
		tm[k] = mergePatch(tm[k], v)
	}
	return tm
}

// fill gives the entries a patch removed their defaults.
func (p *Policy) fill() {
	d := Default()
	if p.Classes == nil {
		p.Classes = map[string]Switches{}
	}
	if p.Quiet == nil {
		p.Quiet = map[string]Quiet{}
	}
	if p.ProgressEvery == nil {
		p.ProgressEvery = map[string]int{}
	}
	for _, k := range []string{Card, Phone, Desktop} {
		if _, ok := p.Classes[k]; !ok {
			p.Classes[k] = d.Classes[k]
		}
		if _, ok := p.Quiet[k]; !ok {
			p.Quiet[k] = d.Quiet[k]
		}
		if _, ok := p.ProgressEvery[k]; !ok {
			p.ProgressEvery[k] = d.ProgressEvery[k]
		}
	}
	if p.Devices == nil {
		p.Devices = map[string]Override{}
	}
	if p.Apps == nil {
		p.Apps = map[string]bool{}
	}
	if len(p.Agents) == 0 {
		p.Agents = d.Agents
	}
	if p.RingHosts == nil {
		p.RingHosts = []string{}
	}
}

// Check reports the first value of the policy that is not allowed.
func (p Policy) Check() error {
	for k := range p.Classes {
		if k != Card && k != Phone && k != Desktop {
			return fmt.Errorf("classes: unknown device class %q", k)
		}
	}
	for k, q := range p.Quiet {
		if k != Card && k != Phone && k != Desktop {
			return fmt.Errorf("quiet: unknown device class %q", k)
		}
		if _, err := minutes(q.From); err != nil {
			return fmt.Errorf("quiet.%s.from: %w", k, err)
		}
		if _, err := minutes(q.To); err != nil {
			return fmt.Errorf("quiet.%s.to: %w", k, err)
		}
		if q.Asks != "" && q.Asks != Hold && q.Asks != Quietly && q.Asks != Deliver {
			return fmt.Errorf("quiet.%s.asks: hold, quiet or deliver", k)
		}
	}
	for k, v := range p.ProgressEvery {
		if k != Card && k != Phone && k != Desktop {
			return fmt.Errorf("progress_every_s: unknown device class %q", k)
		}
		if v < 0 || v > 86400 {
			return fmt.Errorf("progress_every_s.%s: 0–86400", k)
		}
	}
	if len(p.Agents) > 64 {
		return fmt.Errorf("agents: at most 64 rules")
	}
	for i, a := range p.Agents {
		if !validPattern(a.Thread) {
			return fmt.Errorf("agents[%d].thread: a thread or a pattern with *", i)
		}
		if a.Approvals != "" && a.Approvals != Always && a.Approvals != Away && a.Approvals != Never {
			return fmt.Errorf("agents[%d].approvals: always, away or never", i)
		}
		if a.Questions != "" && a.Questions != Always && a.Questions != Away && a.Questions != Never {
			return fmt.Errorf("agents[%d].questions: always, away or never", i)
		}
		if a.Progress != "" && a.Progress != Milestones && a.Progress != All && a.Progress != Off {
			return fmt.Errorf("agents[%d].progress: milestones, all or off", i)
		}
	}
	if b := p.CardBudget; b.Alerting < 0 || b.Silent < 0 || b.Alerting > 1000 || b.Silent > 1000 {
		return fmt.Errorf("card_budget: 0–1000 messages an hour")
	}
	if r := p.Retention; r.ContentDays < 0 || r.AuditDays < 0 || r.ContentDays > 3650 || r.AuditDays > 3650 {
		return fmt.Errorf("retention: 0–3650 days")
	}
	if p.WakeEvery < 30 || p.WakeEvery > 3600 {
		return fmt.Errorf("phone_wake_every_s: 30–3600")
	}
	if p.VisibleAfter < 0 || p.VisibleAfter > 86400 || p.LongTask < 0 || p.LongTask > 86400 || p.AwayAfter < 0 || p.AwayAfter > 86400 {
		return fmt.Errorf("visible_after_s, long_task_s and away_after_s: 0–86400")
	}
	if len(p.RingHosts) > MaxRingHosts {
		return fmt.Errorf("ring_hosts: at most %d host names", MaxRingHosts)
	}
	for i, h := range p.RingHosts {
		if !RingHostName(h) {
			return fmt.Errorf("ring_hosts[%d]: a host name in lower case, not an IP address", i)
		}
	}
	if !p.Transcripts.valid() {
		return fmt.Errorf("transcripts: off or compact")
	}
	for k, c := range p.Classes {
		if c.Transcripts != nil && !c.Transcripts.valid() {
			return fmt.Errorf("classes.%s.transcripts: off or compact", k)
		}
	}
	for k, o := range p.Devices {
		if o.Transcripts != nil && !o.Transcripts.valid() {
			return fmt.Errorf("devices.%s.transcripts: off or compact", k)
		}
	}
	return nil
}

// MaxRingHosts bounds the policy's ring_hosts.
const MaxRingHosts = 16

// RingHostName reports whether h is a DNS host name in lower case whose
// last label is not all digits (an IP address in any notation is not one).
func RingHostName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

func validPattern(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._:-*", c) >= 0) {
			return false
		}
	}
	return true
}

// minutes reads HH:MM as minutes after midnight.
func minutes(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 || len(m) != 2 {
		return 0, fmt.Errorf("%q is not HH:MM", s)
	}
	return hh*60 + mm, nil
}

// Agent returns the rule for a thread, with its defaults filled in.
func (p Policy) Agent(thread string) Agent {
	out := Agent{Thread: thread}
	for _, a := range p.Agents {
		if ok, _ := path.Match(a.Thread, thread); ok || a.Thread == thread {
			out = a
			break
		}
	}
	if out.Routing == nil {
		out.Routing = on()
	}
	if out.Approvals == "" {
		out.Approvals = Always
	}
	if out.Questions == "" {
		out.Questions = Away
	}
	if out.Progress == "" {
		out.Progress = Milestones
	}
	if out.CardTitles == nil {
		out.CardTitles = on()
	}
	return out
}

// AppOn reports whether an application's agents are routed at all.
func (p Policy) AppOn(app string) bool {
	v, ok := p.Apps[app]
	return !ok || v
}

// QuestionForm reports whether a request form follows the agent rule for
// questions (rather than the one for approvals).
func QuestionForm(form string) bool {
	switch form {
	case "plan", "question", "questions", "multi", "elicitation":
		return true
	}
	return false
}

// DecisionMode returns how requests of a form from an agent reach the
// devices: always, away (only while the owner is away from this
// computer) or never.
func (p Policy) DecisionMode(thread, app, form string) string {
	a := p.Agent(thread)
	if !*a.Routing || !p.AppOn(app) {
		return Never
	}
	if QuestionForm(form) {
		return a.Questions
	}
	return a.Approvals
}

// CardTitles reports whether cards show the task titles of an agent.
func (p Policy) CardTitles(thread string) bool { return *p.Agent(thread).CardTitles }

// QuietUntil returns the end of the quiet hours of a device class that
// hold t, and false outside them.
func (p Policy) QuietUntil(class string, t time.Time) (time.Time, bool) {
	q, ok := p.Quiet[class]
	if !ok || !q.On {
		return time.Time{}, false
	}
	from, err1 := minutes(q.From)
	to, err2 := minutes(q.To)
	if err1 != nil || err2 != nil || from == to {
		return time.Time{}, false
	}
	m := t.Hour()*60 + t.Minute()
	at := func(days int) time.Time {
		y, mo, d := t.Date()
		return time.Date(y, mo, d+days, to/60, to%60, 0, 0, t.Location())
	}
	if from < to {
		if m >= from && m < to {
			return at(0), true
		}
		return time.Time{}, false
	}
	switch {
	case m >= from:
		return at(1), true
	case m < to:
		return at(0), true
	}
	return time.Time{}, false
}
