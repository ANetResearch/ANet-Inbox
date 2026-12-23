package contract

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// This file is the part of contract 1.3 that devices read: the cursor of
// a transcript, waiting reads, presence, subtasks, projects, and the
// limits of starting and delegating tasks.
//
// A transcript has an epoch and a revision. The epoch names one numbering
// of its entries: it changes only when the Inbox can no longer keep the
// numbers (the agent's file was replaced, the publisher started over).
// The revision counts every change of the session: an entry added, an
// entry changed in place (a tool call that ended, a text masked later),
// an entry removed, a turn that started or ended, a request. A device
// keeps the epoch and revision of its last answer and asks for what
// changed after them; with wait_s the Inbox holds the query until
// something changes or the time ends.

// Limits of contract 1.3.
const (
	MaxWaitS        = 15       // wait_s: a waiting read fits a phone's 20-second call and the daemon's 60-second capability call
	MaxWaitsDevice  = 4        // waiting reads one device may hold at once (one per session)
	MaxBriefBytes   = 12 << 10 // task.brief of a delegation, inside the 16 KiB arguments of message.send/1
	MaxTokenBytes   = 64       // task.project, task.role
	MaxRefBytes     = 96       // task.ref
	TombstoneDays   = 7        // removed entries are reported for this long; an older cursor is answered with reset
	PresenceActiveS = 180      // a device that reported within this many seconds counts as active
	ProjectDays     = 30       // the query projects lists projects opened within this many days
)

// Cursor is a position in a transcript (or in a session, or in the list
// of sessions): the epoch and the revision of the last answer.
type Cursor struct {
	Epoch string `json:"epoch"`
	Rev   int64  `json:"rev"`
}

// UnmarshalJSON reads a query; since is a number (Unix seconds or the sync
// cursor) or, in 1.3, a Cursor object.
func (q *Query) UnmarshalJSON(b []byte) error {
	type plain Query
	var aux struct {
		plain
		Since json.RawMessage `json:"since,omitempty"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*q = Query(aux.plain)
	raw := bytes.TrimSpace(aux.Since)
	switch {
	case len(raw) == 0 || string(raw) == "null":
	case raw[0] == '{':
		var c Cursor
		if err := json.Unmarshal(raw, &c); err != nil {
			return err
		}
		q.Cursor = &c
	default:
		if err := json.Unmarshal(raw, &q.Since); err != nil {
			return err
		}
	}
	return nil
}

// MarshalJSON writes since as the cursor object when the query has one.
func (q Query) MarshalJSON() ([]byte, error) {
	type plain Query
	if q.Cursor == nil {
		return json.Marshal(plain(q))
	}
	aux := struct {
		plain
		Since *Cursor `json:"since"`
	}{plain(q), q.Cursor}
	aux.plain.Since = 0
	return json.Marshal(aux)
}

// Children summarises the subtasks of a session (1.3, feature subtasks):
// how many are in each of the four states shown to the owner, and their
// open requests.
type Children struct {
	Working int      `json:"working"`
	Waiting int      `json:"waiting"`
	Done    int      `json:"done"`
	Failed  int      `json:"failed"`
	Asks    []string `json:"asks"`
}

// Total is the number of subtasks.
func (c Children) Total() int { return c.Working + c.Waiting + c.Done + c.Failed }

// Project is a project a device may start work in (the query projects).
type Project struct {
	ID     string `json:"id"`               // the project's key, for task.project
	Name   string `json:"name"`             // the name shown
	Opened int64  `json:"opened,omitempty"` // when it was last opened on this computer
	Tasks  bool   `json:"tasks,omitempty"`  // the folder ANet Tasks, for work without a project
}

// Role is an agent role a task may name (task.role).
type Role struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ProjectsReply answers the query projects.
type ProjectsReply struct {
	Projects []Project `json:"projects"`
	Roles    []Role    `json:"roles"`
	App      string    `json:"app"` // the application that runs new tasks: anet-one, or "" for the Inbox's agents
}

// PresenceReply answers the query presence.
type PresenceReply struct {
	OK   bool  `json:"ok"`
	Time int64 `json:"time"`
}

// ValidRef reports whether s has the form of a global session reference:
// an AID, a slash and a session key.
func ValidRef(s string) bool {
	aid, key, ok := strings.Cut(s, "/")
	return ok && len(s) <= MaxRefBytes && ValidAID(aid) && ValidSession(key)
}

// validTask13 checks the fields of 1.3 in a task object.
func validTask13(t *Task) error {
	if t.Project != "" && !ValidToken(t.Project, MaxTokenBytes) {
		return bad("bad_task", "project must be 1–%d characters of [A-Za-z0-9._:-]", MaxTokenBytes)
	}
	if t.Role != "" && !ValidToken(t.Role, MaxTokenBytes) {
		return bad("bad_task", "role must be 1–%d characters of [A-Za-z0-9._:-]", MaxTokenBytes)
	}
	if t.Parent != "" && !ValidToken(t.Parent, MaxIDLen) {
		return bad("bad_task", "parent is not a task id")
	}
	if t.Ref != "" && !ValidRef(t.Ref) {
		return bad("bad_task", "ref is <computer AID>/<session key>")
	}
	if len(t.ParentTitle) > MaxTitleBytes || !utf8.ValidString(t.ParentTitle) {
		return bad("bad_task", "parent_title is UTF-8 of at most %d bytes", MaxTitleBytes)
	}
	if len(t.Brief) > MaxBriefBytes || !utf8.ValidString(t.Brief) {
		return bad("bad_task", "brief is UTF-8 of at most %d bytes", MaxBriefBytes)
	}
	return nil
}

// features13 are the device features of 1.3.
var features13 = []string{FeatLive, FeatPresence, FeatSubtasks, FeatStart, FeatDelegate}

// subtasks reports whether a receiver reads the subtask fields of 1.3.
func subtasks(r Receiver) bool { return r.Has(FeatSubtasks) && Honoured(r.Contract, FeatSubtasks) }
