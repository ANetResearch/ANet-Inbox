package contract

// This file is the session part of contract 1.2: what the queries
// sessions, session, transcript and entry answer. The Inbox fills these
// objects; a device of 1.2 with the features session and transcript reads
// them.

// Limits of contract 1.2.
const (
	MaxPromptBytes   = 1000     // task.prompt
	MaxPreviewBytes  = 300      // last.prompt and last.reply of a session
	MaxActivityBytes = 120      // last.tool, a tool entry's label
	MaxResultBytes   = 1500     // a turn's result
	MaxEntryRunes    = 4000     // the text of a transcript entry
	MaxDetailBytes   = 16 << 10 // entry: the input, the diff and the output of a tool call
	MaxSessions      = 50       // sessions: entries per answer
	MaxTurns         = 50       // session: turns per answer
	MaxEntries       = 100      // transcript: entries per answer
	MaxAnswerBytes   = 256 << 10
	MaxNoteBytes     = 500 // the owner's note on a denial, passed to the agent
)

// Session states (SessionInfo.State).
const (
	SessionWorking = "working" // a turn is open
	SessionWaiting = "waiting" // a request of the session is open
	SessionIdle    = "idle"    // the last turn ended and the session has not
	SessionEnded   = "ended"   // the agent ended the session
)

// Roles of a transcript entry.
const (
	RoleUser  = "user"  // the owner's prompt
	RoleAgent = "agent" // the agent's text
	RoleTool  = "tool"  // a tool call
	RoleEvent = "event" // text the harness injected, as a short label
)

// States of a tool call in a transcript.
const (
	ToolRunning = "running"
	ToolDone    = "done"
	ToolError   = "error"
	ToolDenied  = "denied"
)

// SessionInfo is a session as the queries sessions and session describe it.
type SessionInfo struct {
	ID         string   `json:"id"`
	Thread     string   `json:"thread"`
	App        string   `json:"app"`
	Agent      string   `json:"agent"`
	Host       string   `json:"host"`
	Label      string   `json:"label"` // the base name of the working directory
	Title      string   `json:"title"`
	State      string   `json:"state"` // working, waiting, idle, ended
	Started    int64    `json:"started"`
	Updated    int64    `json:"updated"`
	Turns      int      `json:"turns"`
	Task       string   `json:"task,omitempty"` // the latest turn
	Waiting    []string `json:"waiting"`        // the session's open requests
	Last       LastInfo `json:"last"`
	Transcript bool     `json:"transcript"` // the caller may call transcript for it now
	Resumable  bool     `json:"resumable"`  // the caller may resume it now

	// Contract 1.3, for receivers with the feature subtasks.
	Parent   string    `json:"parent,omitempty"`   // the session this one is a subtask of
	Ref      string    `json:"ref,omitempty"`      // the global reference "<computer AID>/<session key>"
	Children *Children `json:"children,omitempty"` // its subtasks, when it has any
	// Contract 1.3, for receivers with the feature live.
	Rev int64 `json:"rev,omitempty"` // the session's revision
}

// LastInfo is the latest of a session: the prompt and the reply of its
// latest turn, the milestone and the tool the agent runs, and when.
type LastInfo struct {
	Prompt string `json:"prompt,omitempty"` // at most MaxPreviewBytes
	Reply  string `json:"reply,omitempty"`  // at most MaxPreviewBytes
	Step   string `json:"step,omitempty"`   // "n/of text"
	Tool   string `json:"tool,omitempty"`   // "Name: label", while a turn is open
	At     int64  `json:"at"`
}

// SessionsReply answers the query sessions.
type SessionsReply struct {
	Sessions []SessionInfo `json:"sessions"`
	More     bool          `json:"more"`

	// Contract 1.3 (feature live): the cursor of the list of sessions.
	Epoch string `json:"epoch,omitempty"`
	Rev   int64  `json:"rev,omitempty"`
}

// TurnInfo is a turn of a session.
type TurnInfo struct {
	Task    string     `json:"task"`
	N       int        `json:"n"`
	Title   string     `json:"title"`
	Prompt  string     `json:"prompt,omitempty"`
	Origin  string     `json:"origin"`
	State   string     `json:"state"` // working, waiting, done, failed, cancelled
	Started int64      `json:"started"`
	Ended   int64      `json:"ended,omitempty"`
	Result  string     `json:"result,omitempty"`
	Steps   []StepInfo `json:"steps"`
	Waiting []string   `json:"waiting"`
}

// StepInfo is a milestone of a turn.
type StepInfo struct {
	Step string `json:"step"`
	N    int    `json:"n,omitempty"`
	Of   int    `json:"of,omitempty"`
	At   int64  `json:"at"`
}

// SessionReply answers the query session: the session and its turns,
// newest first.
type SessionReply struct {
	Session SessionInfo `json:"session"`
	Turns   []TurnInfo  `json:"turns"`
	More    bool        `json:"more"`

	// Contract 1.3 (feature live): the session's cursor.
	Epoch string `json:"epoch,omitempty"`
	Rev   int64  `json:"rev,omitempty"`
}

// Entry is one entry of a compact transcript.
type Entry struct {
	Seq  int64    `json:"seq"`
	At   int64    `json:"at"`
	Turn int      `json:"turn,omitempty"` // 0: before the Inbox recorded the session's turns
	Role string   `json:"role"`
	Text string   `json:"text,omitempty"`
	Cut  bool     `json:"cut,omitempty"`
	Tool *ToolRef `json:"tool,omitempty"`
	Sub  bool     `json:"sub,omitempty"` // the work of a subagent
}

// ToolRef is the tool call of a tool entry.
type ToolRef struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
	State string `json:"state"` // running, done, error, denied
}

// TranscriptReply answers the query transcript: entries oldest first, the
// seq bounds of the page, and whether entries exist beyond it (older ones
// for a page read backwards, newer ones for a page read with after).
//
// In 1.3 (feature live) the answer also carries the transcript's cursor
// (epoch, rev). A query with since answers the entries added or changed
// after the cursor, ordered by seq, and the seqs of entries removed since
// (removed); more says that further changes follow (ask again with the
// answer's cursor). Reset says that the cursor could not be followed (a
// different epoch, or a revision older than the Inbox keeps): the entries
// are the newest page, and the device replaces what it holds.
type TranscriptReply struct {
	Entries []Entry `json:"entries"`
	First   int64   `json:"first"`
	Last    int64   `json:"last"`
	More    bool    `json:"more"`

	// Contract 1.3 (feature live).
	Epoch   string  `json:"epoch,omitempty"`
	Rev     int64   `json:"rev,omitempty"`
	Removed []int64 `json:"removed,omitempty"`
	Reset   bool    `json:"reset,omitempty"`
}

// EntryDetail answers the query entry: the entry with the full input of a
// tool call, a diff built from the arguments of a file edit, and the
// output when the owner allows it.
type EntryDetail struct {
	Entry
	Input     string `json:"input,omitempty"`
	InputCut  bool   `json:"input_cut,omitempty"`
	Diff      string `json:"diff,omitempty"`
	DiffCut   bool   `json:"diff_cut,omitempty"`
	Output    string `json:"output,omitempty"`
	OutputCut bool   `json:"output_cut,omitempty"`
}

// ValidSession reports whether s has the form of a session key.
func ValidSession(s string) bool {
	if len(s) != len(SessionPrefix)+16 || s[:len(SessionPrefix)] != SessionPrefix {
		return false
	}
	for i := len(SessionPrefix); i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// Agreed is the contract version a device and an Inbox use: the lower of
// the version the device declared with hello ("" counts as 1.0) and the
// version of the Inbox (the hello answer's inbox.contract).
func Agreed(device, inbox string) string {
	if device == "" {
		device = "1.0"
	}
	if inbox == "" {
		inbox = "1.0"
	}
	if AtLeast(device, inbox) {
		return inbox
	}
	return device
}

// Honoured reports whether a feature a device declared counts at the
// device's contract version: the features of 1.2 (session, transcript,
// resume) count only for a device of 1.2 or later, those of 1.3 (live,
// presence, subtasks, start, delegate) only for a device of 1.3 or later.
func Honoured(version, feature string) bool {
	switch feature {
	case FeatSession, FeatTranscript, FeatResume:
		return AtLeast(version, "1.2")
	case FeatLive, FeatPresence, FeatSubtasks, FeatStart, FeatDelegate:
		return AtLeast(version, "1.3")
	}
	return true
}
