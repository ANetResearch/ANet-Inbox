// Package contract defines ANet Inbox contract 1.0.
//
// The contract is the set of capability calls that ANet Card, ANetHi, the
// desktop applications and every ANet Inbox node exchange through the anet
// daemon. Every piece of content between devices is one call of
// message.send/1; a request and its answer are two separate calls, because
// the daemon does not hand follow-up messages inside a task to the provider
// of a capability. The arguments are a JSON object (Message); the provider
// answers with a JSON object (Ack) that the daemon returns as the observed
// state of the call.
//
// Receivers ignore fields they do not know. A device declares the kinds it
// understands beyond text and notice (Features) when it is paired, and a
// sender never sends a device a kind it did not declare.
package contract

// Capabilities.
const (
	CapMessage = "message.send/1" // every message kind, provided by cards, phones and Inbox nodes
	CapPair    = "inbox.pair/1"   // joining the owner's device group of an Inbox, only while a pairing window is open
	CapQuery   = "inbox.query/1"  // pulling agents, threads, messages and pending requests (owner devices only)
)

// Message kinds.
const (
	KindText   = "text"
	KindVoice  = "voice"
	KindQuick  = "quick"
	KindNotice = "notice"
	KindTask   = "task"
	KindAnswer = "answer"
	KindAsk    = "ask"
	KindStatus = "status"
	KindResult = "result"
	KindClose  = "close"
	KindRead   = "read"
)

var kinds = map[string]bool{
	KindText: true, KindVoice: true, KindQuick: true, KindNotice: true, KindTask: true, KindAnswer: true,
	KindAsk: true, KindStatus: true, KindResult: true, KindClose: true, KindRead: true,
}

// KnownKind reports whether k is a kind of contract 1.0. A receiver treats an
// unknown kind as text.
func KnownKind(k string) bool { return kinds[k] }

// Features a device may declare. Text and notice are always understood and
// are not declared.
const (
	FeatAsk     = "ask"     // shows ask, answers it, and handles close
	FeatResult  = "result"  // shows task results
	FeatStatus  = "status"  // shows task progress
	FeatRead    = "read"    // exchanges read marks
	FeatContext = "context" // answers context requests (phones)
	FeatVoice   = "voice"   // accepts a voice attachment
)

// Device kinds.
const (
	DeviceCard    = "card"
	DevicePhone   = "phone"
	DeviceDesktop = "desktop"
	// A registrar joins the group only to register other devices (a Mac
	// that pairs its cards). It receives no messages and answers nothing.
	DeviceRegistrar = "registrar"
)

// Ask types, categories, scopes and close reasons.
const (
	AskApproval = "approval"
	AskChoice   = "choice"
	AskContext  = "context"

	ScopeOnce  = "once"
	ScopeTask  = "task"
	ScopeTimed = "timed"

	CloseAnswered   = "answered"
	CloseExpired    = "expired"
	CloseCancelled  = "cancelled"
	CloseSuperseded = "superseded"
)

// Categories of the action an approval is about.
var Categories = []string{"read", "exec", "write", "delete", "send", "calendar", "files", "pay", "other"}

// Priority of a message: 0 silent (stored only), 1 normal, 2 urgent.
const (
	PriSilent = 0
	PriNormal = 1
	PriUrgent = 2
)

// Voice describes the attachment of a voice message. The audio travels as
// the file "<id>.ul" of the call (µ-law, 16 kHz, mono).
type Voice struct {
	Fmt  string `json:"fmt"`
	Rate int    `json:"rate"`
	MS   int    `json:"ms"`
}

// Task carries the parameters of a task submitted to an agent, or an
// operation on an existing one ("op":"cancel" with reply_to).
type Task struct {
	Trust *int     `json:"trust,omitempty"` // 0–3, the ANetHi trust levels T0–T3
	Due   int64    `json:"due,omitempty"`   // Unix seconds, 0 for none
	Op    string   `json:"op,omitempty"`    // "cancel"
	Ctx   []string `json:"ctx,omitempty"`   // context references (ANetHi)
}

// Status reports the progress of a task.
type Status struct {
	State string `json:"state"` // queued, running, waiting, done, failed, cancelled
	Step  string `json:"step,omitempty"`
	N     int    `json:"n,omitempty"`
	Of    int    `json:"of,omitempty"`
}

// Result ends a task. More is true when the full result exceeds what the
// receiving device can store; owner devices with a larger limit can fetch it.
type Result struct {
	State string `json:"state"` // done, failed, cancelled
	More  bool   `json:"more,omitempty"`
}

// Ask is a request that the owner must decide: an approval, a choice, or a
// request to see context.
type Ask struct {
	Type     string   `json:"type"`
	Risk     int      `json:"risk"`           // 0 low, 1 medium, 2 high
	Kind     string   `json:"kind,omitempty"` // "p0raw": raw private content leaves the owner; treated as high risk
	Category string   `json:"category,omitempty"`
	Expires  int64    `json:"expires"` // Unix seconds; an ask that expires is denied
	Options  []string `json:"options"` // for an approval, option 0 allows
	Deny     int      `json:"deny"`    // the option that denies
	Scopes   []string `json:"scopes,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Detail   string   `json:"detail,omitempty"`
	Preview  string   `json:"preview,omitempty"`
}

// Answer decides an ask (reply_to names it).
type Answer struct {
	Choice *int   `json:"choice"`
	Scope  string `json:"scope,omitempty"`
	Until  int64  `json:"until,omitempty"` // for scope "timed"
	Hold   bool   `json:"hold,omitempty"`  // the device confirmed a press-and-hold
	Auth   string `json:"auth,omitempty"`  // "none" or "device" (Face ID, Touch ID, Windows Hello)
	Text   string `json:"text,omitempty"`
}

// Close tells a device that an ask it holds is no longer open.
type Close struct {
	Reason string `json:"reason"`
	By     string `json:"by,omitempty"`
	Choice *int   `json:"choice,omitempty"`
}

// Read marks the messages of a thread as read up to and including Upto.
type Read struct {
	Upto string `json:"upto"`
}

// Message is the argument object of message.send/1.
type Message struct {
	ID      string  `json:"id"`
	Kind    string  `json:"kind"`
	At      int64   `json:"at"`
	Text    string  `json:"text,omitempty"`
	ReplyTo string  `json:"reply_to,omitempty"`
	Thread  string  `json:"thread,omitempty"`
	Agent   string  `json:"agent,omitempty"`
	Pri     *int    `json:"pri,omitempty"`
	Title   string  `json:"title,omitempty"`
	Voice   *Voice  `json:"voice,omitempty"`
	Task    *Task   `json:"task,omitempty"`
	Status  *Status `json:"status,omitempty"`
	Result  *Result `json:"result,omitempty"`
	Ask     *Ask    `json:"ask,omitempty"`
	Answer  *Answer `json:"answer,omitempty"`
	Close   *Close  `json:"close,omitempty"`
	Read    *Read   `json:"read,omitempty"`
}

// Priority returns the priority of m, normal when unset.
func (m *Message) Priority() int {
	if m.Pri == nil {
		return PriNormal
	}
	return *m.Pri
}

// Ack is the answer of a provider of message.send/1, returned to the caller
// as the observed state of the call.
type Ack struct {
	ID       string `json:"id"`
	State    string `json:"state"`              // "delivered" or "read"
	Task     string `json:"task,omitempty"`     // for kind task: accepted, queued, refused
	Accepted *bool  `json:"accepted,omitempty"` // for kind answer: the result of arbitration
	Reason   string `json:"reason,omitempty"`
	By       string `json:"by,omitempty"`
	Choice   *int   `json:"choice,omitempty"`
}

// Reasons an answer or a task is refused.
const (
	ReasonClosed          = "closed"
	ReasonExpired         = "expired"
	ReasonNotOwner        = "not_owner"
	ReasonNeedsHold       = "needs_hold"
	ReasonScopeNotAllowed = "scope_not_allowed"
	ReasonBadChoice       = "bad_choice"
	ReasonUnknown         = "unknown_request"
	ReasonNoAgent         = "no_agent"
	ReasonNoTranscript    = "no_transcript" // a voice message without text: the Inbox cannot hand it to an agent"
)

// PairDevice is one device that joins the owner's device group.
type PairDevice struct {
	AID      string   `json:"aid"`
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Features []string `json:"features,omitempty"`
	Limits   *Limits  `json:"limits,omitempty"`
}

// PairArgs is the argument object of inbox.pair/1. Devices[0] is the caller;
// further entries are devices the caller registers on the owner's behalf
// (for example the cards paired with a Mac).
type PairArgs struct {
	Proof   string       `json:"proof"`
	Devices []PairDevice `json:"devices"`
}

// PairReply is the answer of inbox.pair/1.
type PairReply struct {
	OK    bool      `json:"ok"`
	Inbox PairInbox `json:"inbox"`
}

// PairInbox describes the Inbox a device has joined.
type PairInbox struct {
	AID      string   `json:"aid"`
	Name     string   `json:"name"`
	Features []string `json:"features"`
}

// InboxFeatures are the features an Inbox node implements.
var InboxFeatures = []string{FeatAsk, FeatResult, FeatStatus, FeatRead, FeatVoice}
