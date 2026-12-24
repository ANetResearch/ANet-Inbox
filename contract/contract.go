// Package contract defines ANet Inbox contract 1.3.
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
//
// Version 1.1 adds only optional fields: the task object on messages about
// a task, lifecycle events in status, request forms (confirmation, plan,
// multi-select, questions with free text), and answer fields (choices,
// values, the surface that answered). No enumerated field of 1.0 gains a
// value, so a 1.0 receiver never meets a value it would refuse. An Inbox
// shapes every message for its receiver (Shape): a receiver gets a 1.1 form
// only when it declared the feature for it, and otherwise the 1.0 form it
// has always received.
//
// Version 1.2 extends 1.1 in the same way: agent sessions (the session
// key, the turn number, the turn's prompt and its origin in the task
// object), the queries sessions, session, transcript and entry, the answer
// scope session, and the resumption of an ended session with a text
// (Message.Resume). A receiver gets them only when it declared contract
// 1.2 and the features session, transcript and resume (see Shape); what a
// receiver of 1.0 or 1.1 gets is unchanged.
//
// Version 1.3 adds, again only as optional fields and operations, live
// transcripts (a cursor of epoch and revision, and waiting reads), the
// presence of a device, subtasks (the task object's parent and ref, the
// children of a session), starting a task in a project from a device
// (task.op "new", the query projects), and delegation between the owner's
// own computers (task.op "delegate"). The features live, presence,
// subtasks, start and delegate declare them (see live.go); a receiver of
// 1.0 to 1.2 gets what it got before.
//
// ANet Inbox 0.4.1 adds the feature ring to contract 1.3, again only for
// the devices that declare it: a phone that fetches its messages gives the
// Inbox a ring secret of its own with hello (Query.Ring), and the Inbox
// announces each result, request, close and attention notice the owner
// should hear while away from the computer with a sealed ring through the
// phone's push relay (see ring.go). The answers to hello and sync report
// the phone's ring state. The contract version stays 1.3.
package contract

import "fmt"

// Version is the version of the contract this package implements.
const Version = "1.3"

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

	// Contract 1.1.
	FeatTask     = "task"     // reads the task object and receives the owner's texts sent from other devices
	FeatQuestion = "question" // answers the forms question and questions (free text, several questions)
	FeatMulti    = "multi"    // answers the form multi (several options)
	FeatPull     = "pull"     // fetches its messages with inbox.query/1 "sync"; the Inbox does not call it

	// ANet Inbox 0.4.1, at every contract version from 1.1: a phone with
	// pull accepts rings through its push relay (hello's member ring, see
	// ring.go).
	FeatRing = "ring"

	// Cards (firmware 0.6.0), declared by the program that registers them.
	FeatQuiet         = "quiet"          // shows a request marked quiet without an alert
	FeatQuestionVoice = "question.voice" // answers the form question with free text spoken on the device

	// Contract 1.2.
	FeatSession    = "session"    // reads the session fields of the task object; may call sessions and session
	FeatTranscript = "transcript" // may call transcript and entry
	FeatResume     = "resume"     // may send a text that resumes an ended session

	// Contract 1.3.
	FeatLive     = "live"     // reads transcripts and sessions with a cursor (since) and waiting reads (wait_s)
	FeatPresence = "presence" // reports with the query presence whether it is visible and what it shows
	FeatSubtasks = "subtasks" // reads parent and ref of the task object and the children of a session
	FeatStart    = "start"    // starts tasks in a project (task.op "new") and reads the query projects
	FeatDelegate = "delegate" // an Inbox that delegates subtasks to, and accepts them from, the owner's other computers
)

// DeviceFeatures are the features a device may declare.
var DeviceFeatures = []string{FeatAsk, FeatResult, FeatStatus, FeatRead, FeatContext, FeatVoice, FeatTask, FeatQuestion, FeatMulti, FeatPull,
	FeatQuiet, FeatQuestionVoice, FeatSession, FeatTranscript, FeatResume, FeatLive, FeatPresence, FeatSubtasks, FeatStart, FeatDelegate, FeatRing}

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

	ScopeOnce    = "once"
	ScopeTask    = "task"
	ScopeTimed   = "timed"
	ScopeSession = "session" // 1.2: the rest of an agent session, for the same tool (Bash: the same command)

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
// operation on an existing one ("op":"cancel" with reply_to). In 1.1 the
// same object, with title, app, from, host, started and after, describes
// the task that a status, result, ask or text is about. In 1.2 a task that
// is a turn of an agent session also carries session, turn, prompt and
// origin, for receivers with the feature session.
type Task struct {
	Trust *int     `json:"trust,omitempty"` // 0–3, the ANetHi trust levels T0–T3
	Due   int64    `json:"due,omitempty"`   // Unix seconds, 0 for none
	Op    string   `json:"op,omitempty"`    // "cancel"; 1.3: "new", "delegate"
	Ctx   []string `json:"ctx,omitempty"`   // context references (ANetHi)

	Title   string `json:"title,omitempty"`   // at most MaxTitleBytes
	App     string `json:"app,omitempty"`     // claude-code, anet-one, mcp, cli, scheduler
	From    string `json:"from,omitempty"`    // the name of the device that submitted the task
	Host    string `json:"host,omitempty"`    // the name of the Inbox that owns the task
	Started int64  `json:"started,omitempty"` // Unix seconds
	After   string `json:"after,omitempty"`   // the ended task this one follows up

	// Contract 1.2: the turn of an agent session.
	Session string `json:"session,omitempty"` // the opaque session key (SessionPrefix and 16 base32 characters)
	Turn    int    `json:"turn,omitempty"`    // the turn's ordinal in its session, from 1
	Prompt  string `json:"prompt,omitempty"`  // the turn's prompt, masked, at most MaxPromptBytes
	Origin  string `json:"origin,omitempty"`  // owner or system

	// Contract 1.3: subtasks, for receivers with the feature subtasks.
	Parent      string `json:"parent,omitempty"`       // the task this one is a subtask of
	Ref         string `json:"ref,omitempty"`          // the global reference of the task's session: "<computer AID>/<session key>"
	ParentTitle string `json:"parent_title,omitempty"` // the parent task's title (also of a task delegated from another computer)

	// Contract 1.3: the parameters of task.op "new" and "delegate".
	Project string `json:"project,omitempty"` // a project the query projects lists; "" for the folder ANet Tasks
	Role    string `json:"role,omitempty"`    // the agent role, as ANet One names it
	Brief   string `json:"brief,omitempty"`   // delegate: the hand-over briefing, at most MaxBriefBytes
	Notify  *bool  `json:"notify,omitempty"`  // delegate: the delegating agent wants the result (default true)
}

// Task operations (task.op).
const (
	OpCancel   = "cancel"
	OpNew      = "new"      // 1.3: start a task in a project
	OpDelegate = "delegate" // 1.3: a subtask from an agent on another of the owner's computers
)

// Origins of a turn (task.origin).
const (
	OriginOwner  = "owner"  // a prompt typed by a person
	OriginSystem = "system" // text the agent's harness injected as a prompt (a background-task notification)
)

// SessionPrefix starts every session key.
const SessionPrefix = "s-"

// Apps that own agent tasks (task.app).
const (
	AppClaudeCode = "claude-code"
	AppANetOne    = "anet-one"
	AppMCP        = "mcp"
	AppCLI        = "cli"
	AppScheduler  = "scheduler"
)

// Status reports the progress of a task. Ev, Pct and Ask are 1.1; the
// six states are those of 1.0.
type Status struct {
	State string `json:"state"` // queued, running, waiting, done, failed, cancelled
	Step  string `json:"step,omitempty"`
	N     int    `json:"n,omitempty"`
	Of    int    `json:"of,omitempty"`
	Ev    string `json:"ev,omitempty"`  // started, step, milestone, waiting, resumed
	Pct   *int   `json:"pct,omitempty"` // 0–100
	Ask   string `json:"ask,omitempty"` // with ev "waiting": the request the task waits for
}

// Lifecycle events of a task (status.ev).
const (
	EvStarted   = "started"
	EvStep      = "step"
	EvMilestone = "milestone"
	EvWaiting   = "waiting"
	EvResumed   = "resumed"
)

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

	// Contract 1.1.
	Form      string     `json:"form,omitempty"`      // confirm, plan, question, multi, questions, elicitation
	Free      int        `json:"free,omitempty"`      // the longest free-text answer, bytes (0: none)
	Multi     *Range     `json:"multi,omitempty"`     // form multi: how many options may be chosen
	Questions []Question `json:"questions,omitempty"` // form questions
	Default   *int       `json:"default,omitempty"`   // the option the agent applies when it ends the request itself
	Src       string     `json:"src,omitempty"`       // hook:claude, anet-one, mcp, cli, peer:<label>
	Quiet     bool       `json:"quiet,omitempty"`     // deliver without an alert (quiet hours)
}

// Forms of a request (ask.form). The type stays a 1.0 type: confirm and
// plan are approvals; question, multi, questions and elicitation are
// choices.
const (
	FormConfirm     = "confirm"
	FormPlan        = "plan"
	FormQuestion    = "question"
	FormMulti       = "multi"
	FormQuestions   = "questions"
	FormElicitation = "elicitation"
)

// Forms are the forms of contract 1.1.
var Forms = []string{FormConfirm, FormPlan, FormQuestion, FormMulti, FormQuestions, FormElicitation}

// Range bounds the number of options of a multi-select answer.
type Range struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Question is one question of the form questions.
type Question struct {
	Text    string    `json:"text"`
	Header  string    `json:"header,omitempty"` // at most MaxHeaderRunes characters
	Options []QOption `json:"options,omitempty"`
	Multi   bool      `json:"multi,omitempty"`
	Free    int       `json:"free,omitempty"`
}

// QOption is a suggested answer of a question.
type QOption struct {
	Label string `json:"label"`
	Desc  string `json:"desc,omitempty"`
}

// Answer decides an ask (reply_to names it). Choices, Values and Via are
// 1.1; in 1.1 Choice may be left out by an answer that carries free text,
// choices or values instead.
type Answer struct {
	Choice  *int       `json:"choice,omitempty"`
	Scope   string     `json:"scope,omitempty"`
	Until   int64      `json:"until,omitempty"` // for scope "timed"
	Hold    bool       `json:"hold,omitempty"`  // the device confirmed a press-and-hold
	Auth    string     `json:"auth,omitempty"`  // "none" or "device" (Face ID, Touch ID, Windows Hello)
	Text    string     `json:"text,omitempty"`
	Choices []int      `json:"choices,omitempty"` // form multi: the options chosen
	Values  [][]string `json:"values,omitempty"`  // form questions: per question, the labels chosen or the free text
	Via     string     `json:"via,omitempty"`     // the surface that answered
}

// Surfaces an answer comes from (answer.via).
const (
	ViaApp           = "app"
	ViaNotification  = "notification"
	ViaWidget        = "widget"
	ViaWatch         = "watch"
	ViaLiveActivity  = "live-activity"
	ViaCard          = "card"
	ViaPanel         = "panel"
	ViaRemoteControl = "remote-control"
)

// RemoteSurface reports whether an answer from via was given away from the
// application itself (a lock screen, a notification, a widget, a watch, a
// Live Activity, ANet One's mobile remote control). Such an answer may
// allow at most medium risk, for this once. A surface this contract does
// not name counts as remote.
func RemoteSurface(via string) bool {
	switch via {
	case "", ViaApp, ViaCard, ViaPanel:
		return false
	}
	return true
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

	// Contract 1.2: a text (reply_to: a turn of an agent session) that
	// resumes the session when it is no longer running.
	Resume bool `json:"resume,omitempty"`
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
	Task     string `json:"task,omitempty"`     // for kind task, text, voice, quick: accepted, input, cancelled, refused
	Accepted *bool  `json:"accepted,omitempty"` // for kind answer: the result of arbitration
	Reason   string `json:"reason,omitempty"`
	By       string `json:"by,omitempty"`
	Choice   *int   `json:"choice,omitempty"`

	// Contract 1.2: a text that resumed an agent session, and the turn it
	// started once the agent reported it (within 10 seconds).
	Resumed bool   `json:"resumed,omitempty"`
	TaskID  string `json:"task_id,omitempty"`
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
	ReasonNoTranscript    = "no_transcript" // a voice message without text: the Inbox cannot hand it to an agent

	// Contract 1.1.
	ReasonRemoteSurface = "remote_surface" // allowing high risk from a surface away from the application
	ReasonTextRequired  = "text_required"  // the request asks for free text and the answer has none
	ReasonBadValues     = "bad_values"     // choices or values that the request does not offer
	ReasonTextTooLong   = "text_too_long"  // free text longer than the request allows
	ReasonTaskEnded     = "task_ended"     // a message to a task that has ended, with follow-ups switched off

	// Contract 1.2.
	ReasonResumeOff      = "resume_off"      // the switch resume is off for the sender
	ReasonSessionBusy    = "session_busy"    // a process still holds the session
	ReasonUnknownSession = "unknown_session" // no such session, or nothing to resume it with
	ReasonTranscriptOff  = "transcript_off"  // the switch transcripts is off for the caller
	ReasonTranscriptGone = "transcript_gone" // the agent's transcript file no longer exists
	ReasonSessionsOff    = "sessions_off"    // the switch sessions is off for the caller

	// Contract 1.3.
	ReasonUnknownProject = "unknown_project" // task.op "new" or "delegate" names a project this computer does not list
	ReasonUnknownRole    = "unknown_role"    // the role is not one ANet One lists
	ReasonDelegationOff  = "delegation_off"  // the switch "accept work from agents on" is off for the delegating computer
	ReasonOneHop         = "one_hop"         // a delegated task cannot delegate again
	ReasonTooMany        = "too_many"        // the delegating computer has too many open subtasks here
	ReasonWaitLimit      = "wait_limit"      // the device already holds four waiting reads
)

// PairDevice is one device that joins the owner's device group.
type PairDevice struct {
	AID      string   `json:"aid"`
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Features []string `json:"features,omitempty"`
	Limits   *Limits  `json:"limits,omitempty"`
	Contract string   `json:"contract,omitempty"` // the contract version the device implements; "" is 1.0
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
	Contract string   `json:"contract,omitempty"`
}

// InboxFeatures are the features an Inbox node implements.
var InboxFeatures = []string{FeatAsk, FeatResult, FeatStatus, FeatRead, FeatVoice, FeatTask, FeatQuestion, FeatMulti, FeatPull,
	FeatSession, FeatTranscript, FeatResume, FeatLive, FeatPresence, FeatSubtasks, FeatStart, FeatDelegate, FeatRing}

// Query is the argument object of inbox.query/1. Op selects the operation;
// the other fields belong to the operations that name them.
type Query struct {
	Op     string `json:"op"`               // agents, pending, messages, get, devices; 1.1: tasks, task, sync, hello; 1.2: sessions, session, transcript, entry; 1.3: presence, projects
	Thread string `json:"thread,omitempty"` // messages
	Before int64  `json:"before,omitempty"` // messages: received before this time (0: the newest); session: turns below this number; transcript: entries below this seq
	Limit  int    `json:"limit,omitempty"`  // messages, tasks, sessions, session: at most 50; transcript: at most 100
	ID     string `json:"id,omitempty"`     // get, task, session

	State string `json:"state,omitempty"` // tasks: open (default), ended, all; sessions: open, recent (default), all
	Since int64  `json:"since,omitempty"` // tasks, sessions: updated at or after (Unix seconds); sync: the cursor of the previous answer
	// Cursor is the 1.3 form of since, an object: transcript, session and
	// sessions answer what changed after it (see live.go). On the wire
	// both are the field since.
	Cursor *Cursor `json:"-"`

	// Contract 1.2.
	Session string `json:"session,omitempty"` // transcript, entry: the session key
	After   int64  `json:"after,omitempty"`   // transcript: entries above this seq (exclusive; not with before)
	Seq     int64  `json:"seq,omitempty"`     // entry: the entry

	// Contract 1.3.
	WaitS   int    `json:"wait_s,omitempty"`  // transcript, session, sessions with a cursor: wait up to this many seconds (at most MaxWaitS) for a change
	Roots   bool   `json:"roots,omitempty"`   // sessions: only sessions that are not subtasks
	Visible *bool  `json:"visible,omitempty"` // presence: the application is on screen
	Focus   string `json:"focus,omitempty"`   // presence: the task or session it shows ("" for a list)
	At      int64  `json:"at,omitempty"`      // presence: the device's time of the report

	// hello: what the caller (or, for a registrar, a device it registered)
	// declares. Features replace the declared set; the highest risk can
	// only be lowered.
	AID      string   `json:"aid,omitempty"`
	Contract string   `json:"contract,omitempty"`
	Features []string `json:"features,omitempty"`
	Limits   *Limits  `json:"limits,omitempty"`
	Name     string   `json:"name,omitempty"`
	// Feature ring: the phone's ring declaration, from the device itself
	// only. With ring among the features it arms the device; without
	// ring, the Inbox deletes the declaration it holds.
	Ring *RingDecl `json:"ring,omitempty"`
}

// AtLeast reports whether the contract version v ("1.1", "" for 1.0) is
// at least want.
func AtLeast(v, want string) bool {
	if v == "" {
		v = "1.0"
	}
	var a, b, c, d int
	fmt.Sscanf(v, "%d.%d", &a, &b)
	fmt.Sscanf(want, "%d.%d", &c, &d)
	return a > c || a == c && b >= d
}
