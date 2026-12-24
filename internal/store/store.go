// Package store keeps the Inbox's state in one SQLite database: the owner's
// device group, messages, asks, tasks, the delivery queue per device, the
// pairing window, the routing policy, scope grants and an audit trail of
// every arbitration.
//
// The schema has a version (PRAGMA user_version). A database written by an
// earlier version is migrated in place when it is opened; the migrations
// only add tables, columns and indexes, so an earlier version can still
// read a migrated database.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

// schema is the schema of version 0 (ANet Inbox 0.1). Every later change
// is a migration, so a new database and a migrated one are the same.
const schema = `
CREATE TABLE IF NOT EXISTS device (
  aid TEXT PRIMARY KEY, kind TEXT NOT NULL, name TEXT NOT NULL,
  features TEXT NOT NULL DEFAULT '[]', limits TEXT NOT NULL DEFAULT '{}',
  max_risk INTEGER NOT NULL, added INTEGER NOT NULL, via TEXT NOT NULL DEFAULT '',
  allowed_by_us INTEGER NOT NULL DEFAULT 0, last_seen INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS message (
  id TEXT NOT NULL, peer TEXT NOT NULL, dir TEXT NOT NULL, thread TEXT NOT NULL, kind TEXT NOT NULL,
  at INTEGER NOT NULL, body TEXT NOT NULL, ack TEXT NOT NULL DEFAULT '', received INTEGER NOT NULL,
  PRIMARY KEY (id, peer, dir));
CREATE INDEX IF NOT EXISTS message_thread ON message(thread, received);
CREATE TABLE IF NOT EXISTS ask (
  id TEXT PRIMARY KEY, thread TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL, risk INTEGER NOT NULL, expires INTEGER NOT NULL, created INTEGER NOT NULL,
  state TEXT NOT NULL, choice INTEGER, scope TEXT NOT NULL DEFAULT '', until INTEGER NOT NULL DEFAULT 0,
  by_aid TEXT NOT NULL DEFAULT '', by_name TEXT NOT NULL DEFAULT '', decided INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL DEFAULT '', answer_text TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS ask_state ON ask(state, expires);
CREATE TABLE IF NOT EXISTS task (
  id TEXT PRIMARY KEY, thread TEXT NOT NULL, from_aid TEXT NOT NULL, text TEXT NOT NULL,
  voice TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL,
  result TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS task_state ON task(state, created);
CREATE TABLE IF NOT EXISTS task_input (
  task_id TEXT NOT NULL, msg_id TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL, taken INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (task_id, msg_id));
CREATE TABLE IF NOT EXISTS outbox (
  seq INTEGER PRIMARY KEY AUTOINCREMENT, device TEXT NOT NULL, msg_id TEXT NOT NULL, kind TEXT NOT NULL,
  ref TEXT NOT NULL DEFAULT '', body TEXT NOT NULL, file TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL, state TEXT NOT NULL,
  a2a_task TEXT NOT NULL DEFAULT '', sent_at INTEGER NOT NULL DEFAULT 0, ack TEXT NOT NULL DEFAULT '',
  error TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS outbox_state ON outbox(state, next_at);
CREATE TABLE IF NOT EXISTS pair (
  code TEXT PRIMARY KEY, expires INTEGER NOT NULL, tries INTEGER NOT NULL DEFAULT 0, used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS audit (
  seq INTEGER PRIMARY KEY AUTOINCREMENT, at INTEGER NOT NULL, ref TEXT NOT NULL, event TEXT NOT NULL, detail TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS kv (k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS upstream (aid TEXT PRIMARY KEY, name TEXT NOT NULL, added INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS remote (
  id TEXT NOT NULL, inbox TEXT NOT NULL, kind TEXT NOT NULL, body TEXT NOT NULL, state TEXT NOT NULL,
  received INTEGER NOT NULL, updated INTEGER NOT NULL, verdict TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (id, inbox));
CREATE INDEX IF NOT EXISTS remote_state ON remote(kind, state, received);
`

// migrations[i] brings the schema from version i to i+1.
var migrations = []string{
	// 1: contract 1.1. Agent tasks, the device's contract version, the
	// coalescing key of a delivery, the routing policy, scope grants, the
	// answer fields of 1.1, and indexes for retention.
	`
ALTER TABLE device ADD COLUMN contract TEXT NOT NULL DEFAULT '';
ALTER TABLE device ADD COLUMN hello_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task ADD COLUMN source TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN source_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN title TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN origin TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN app TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN agent TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN visible INTEGER NOT NULL DEFAULT 1;
ALTER TABLE task ADD COLUMN promote_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task ADD COLUMN after TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN headless INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task ADD COLUMN progress TEXT NOT NULL DEFAULT '';
CREATE INDEX task_source ON task(source, source_ref, state);
CREATE INDEX task_thread ON task(thread, state, created);
CREATE INDEX task_updated ON task(updated);
ALTER TABLE task_input ADD COLUMN from_aid TEXT NOT NULL DEFAULT '';
ALTER TABLE task_input ADD COLUMN from_name TEXT NOT NULL DEFAULT '';
ALTER TABLE ask ADD COLUMN answer TEXT NOT NULL DEFAULT '';
ALTER TABLE ask ADD COLUMN grant_id TEXT NOT NULL DEFAULT '';
CREATE INDEX ask_task ON ask(task_id, state);
CREATE INDEX ask_created ON ask(created);
ALTER TABLE outbox ADD COLUMN ckey TEXT NOT NULL DEFAULT '';
CREATE INDEX outbox_ckey ON outbox(device, ckey, state);
CREATE INDEX outbox_device ON outbox(device, seq);
CREATE INDEX outbox_created ON outbox(state, created);
CREATE INDEX message_received ON message(received);
CREATE INDEX audit_at ON audit(at);
CREATE INDEX remote_updated ON remote(updated);
CREATE TABLE routing (k TEXT PRIMARY KEY, v TEXT NOT NULL, updated INTEGER NOT NULL);
CREATE TABLE grants (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, scope TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL DEFAULT '', thread TEXT NOT NULL DEFAULT '', category TEXT NOT NULL DEFAULT '',
  max_risk INTEGER NOT NULL DEFAULT 0, until INTEGER NOT NULL DEFAULT 0, ask_id TEXT NOT NULL DEFAULT '',
  by_aid TEXT NOT NULL DEFAULT '', by_name TEXT NOT NULL DEFAULT '',
  aid TEXT NOT NULL DEFAULT '', label TEXT NOT NULL DEFAULT '', threads TEXT NOT NULL DEFAULT '[]', may TEXT NOT NULL DEFAULT '[]',
  created INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0);
CREATE INDEX grants_match ON grants(kind, revoked, category);
`,
	// 2: the mirror of upstream Inboxes. Their tasks (remote_task), the task
	// each of their messages belongs to, and whether an upstream belongs to
	// another person (peer) and was put on the node's allow list by the
	// Inbox.
	`
ALTER TABLE upstream ADD COLUMN peer INTEGER NOT NULL DEFAULT 0;
ALTER TABLE upstream ADD COLUMN allowed_by_us INTEGER NOT NULL DEFAULT 0;
ALTER TABLE remote ADD COLUMN task_id TEXT NOT NULL DEFAULT '';
CREATE INDEX remote_by_task ON remote(inbox, task_id, received);
CREATE TABLE remote_task (
  inbox TEXT NOT NULL, id TEXT NOT NULL, thread TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
  app TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '', origin TEXT NOT NULL DEFAULT '', host TEXT NOT NULL DEFAULT '',
  after TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, progress TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '',
  started INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL, updated INTEGER NOT NULL,
  PRIMARY KEY (inbox, id));
CREATE INDEX remote_task_updated ON remote_task(updated);
`,
	// 3: collaborator grants. Whether the Inbox put a collaborator on the
	// node's allow list, an index to find a caller's grants, and the mark of
	// a message to a task that came from a collaborator.
	`
ALTER TABLE grants ADD COLUMN allowed_by_us INTEGER NOT NULL DEFAULT 0;
CREATE INDEX grants_peer ON grants(kind, aid, revoked, until);
ALTER TABLE task_input ADD COLUMN peer INTEGER NOT NULL DEFAULT 0;
`,
	// 4: contract 1.2, agent sessions. The turn of a session that a task is
	// (session key, number, the masked prompt, its origin, the agent's id of
	// the prompt, the milestones), the session and tool of a request and of
	// a grant for the rest of a session, the sessions, and the index of
	// each session's transcript: where its entries are in the agent's own
	// file, never their content.
	`
ALTER TABLE task ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN turn INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task ADD COLUMN prompt TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN prompt_origin TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN prompt_id TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN steps TEXT NOT NULL DEFAULT '';
CREATE INDEX task_session ON task(session, turn);
ALTER TABLE ask ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE ask ADD COLUMN tool_key TEXT NOT NULL DEFAULT '';
ALTER TABLE grants ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE grants ADD COLUMN tool_key TEXT NOT NULL DEFAULT '';
CREATE INDEX grants_session ON grants(kind, scope, session, tool_key, revoked);
CREATE TABLE session (
  id TEXT PRIMARY KEY, source TEXT NOT NULL, source_ref TEXT NOT NULL, agent_ref TEXT NOT NULL DEFAULT '',
  app TEXT NOT NULL DEFAULT '', thread TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '', cwd TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '', transcript TEXT NOT NULL DEFAULT '',
  started INTEGER NOT NULL, updated INTEGER NOT NULL, seen INTEGER NOT NULL DEFAULT 0, ended INTEGER NOT NULL DEFAULT 0,
  turns INTEGER NOT NULL DEFAULT 0, last_task TEXT NOT NULL DEFAULT '',
  activity TEXT NOT NULL DEFAULT '', activity_at INTEGER NOT NULL DEFAULT 0, headless INTEGER NOT NULL DEFAULT 0,
  tx_off INTEGER NOT NULL DEFAULT 0, tx_seq INTEGER NOT NULL DEFAULT 0, tx_turn INTEGER NOT NULL DEFAULT 0, tx_file TEXT NOT NULL DEFAULT '');
CREATE INDEX session_ref ON session(source, source_ref);
CREATE INDEX session_updated ON session(updated);
CREATE TABLE tx_entry (
  session TEXT NOT NULL, seq INTEGER NOT NULL, role TEXT NOT NULL, turn INTEGER NOT NULL DEFAULT 0,
  sub INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT '', PRIMARY KEY (session, seq));
CREATE TABLE tx_part (
  session TEXT NOT NULL, seq INTEGER NOT NULL, part INTEGER NOT NULL, off INTEGER NOT NULL, len INTEGER NOT NULL, blk INTEGER NOT NULL);
CREATE INDEX tx_part_seq ON tx_part(session, seq);
CREATE TABLE tx_key (session TEXT NOT NULL, key TEXT NOT NULL, seq INTEGER NOT NULL, PRIMARY KEY (session, key));
`,
	// 5: contract 1.3. A session's cursor (the epoch of its numbering, the
	// revision of its latest change, the oldest revision whose removals are
	// still known), its parent session, project label and whether it runs a
	// task delegated from another computer, and what ANet One published of
	// it; the revision of each transcript entry, and the content of an
	// entry ANet One published (the compact entry and its detail); the
	// tombstones of removed entries; a task's parent, global reference,
	// parent title, project, role, the application it is routed to and
	// whether its delegator wants the result; and the subtasks this Inbox
	// delegated to the owner's other computers.
	`
ALTER TABLE session ADD COLUMN epoch TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN rev INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session ADD COLUMN rev_floor INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session ADD COLUMN parent TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN label TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN delegated INTEGER NOT NULL DEFAULT 0;
ALTER TABLE session ADD COLUMN pub_epoch TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN state TEXT NOT NULL DEFAULT '';
ALTER TABLE session ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
CREATE INDEX session_parent ON session(parent);
ALTER TABLE tx_entry ADD COLUMN rev INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tx_entry ADD COLUMN body TEXT NOT NULL DEFAULT '';
ALTER TABLE tx_entry ADD COLUMN detail TEXT NOT NULL DEFAULT '';
ALTER TABLE tx_entry ADD COLUMN src_rev INTEGER NOT NULL DEFAULT 0;
CREATE INDEX tx_entry_rev ON tx_entry(session, rev);
CREATE TABLE tx_removed (session TEXT NOT NULL, seq INTEGER NOT NULL, rev INTEGER NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (session, seq));
CREATE INDEX tx_removed_rev ON tx_removed(session, rev);
ALTER TABLE task ADD COLUMN parent TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN ref TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN parent_title TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN role TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN route TEXT NOT NULL DEFAULT '';
ALTER TABLE task ADD COLUMN notify INTEGER NOT NULL DEFAULT 1;
CREATE INDEX task_parent ON task(parent);
CREATE TABLE delegation (
  id TEXT PRIMARY KEY, target TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', brief_hash TEXT NOT NULL DEFAULT '',
  project TEXT NOT NULL DEFAULT '', role TEXT NOT NULL DEFAULT '', notify INTEGER NOT NULL DEFAULT 1,
  parent_task TEXT NOT NULL DEFAULT '', parent_session TEXT NOT NULL DEFAULT '',
  state TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', remote_task TEXT NOT NULL DEFAULT '', step TEXT NOT NULL DEFAULT '',
  result TEXT NOT NULL DEFAULT '', body TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL, updated INTEGER NOT NULL, rev INTEGER NOT NULL DEFAULT 0);
CREATE INDEX delegation_rev ON delegation(rev);
CREATE INDEX delegation_parent ON delegation(parent_session);
`,
	// 6: the feature ring (ANet Inbox 0.4.1). A phone's ring declaration
	// (its ring secret, the address of its push relay, the declaration's
	// seq and tag, the state the relay last reported and when the phone
	// declared it), and the queue of rings: per phone and message the
	// unsealed ring body, which holds only masked text the store keeps for
	// the message anyway, its state (due, check, sent, dropped, skipped),
	// when it is due, its deadline, its attempts and whether it replaced
	// the content-free wake of its copy.
	`
CREATE TABLE ring (device TEXT PRIMARY KEY, secret BLOB NOT NULL, url TEXT NOT NULL, seq INTEGER NOT NULL,
  tag TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'armed', state_at INTEGER NOT NULL DEFAULT 0, declared_at INTEGER NOT NULL);
CREATE TABLE ringq (id INTEGER PRIMARY KEY, device TEXT NOT NULL, msg TEXT NOT NULL, kind TEXT NOT NULL,
  grp TEXT NOT NULL, ref TEXT NOT NULL, body BLOB NOT NULL, last_input INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL, due_at INTEGER NOT NULL, deadline INTEGER NOT NULL, tries INTEGER NOT NULL DEFAULT 0,
  wake INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL);
CREATE UNIQUE INDEX ringq_msg ON ringq(device, msg);
CREATE INDEX ringq_due ON ringq(state, due_at);
`,
}

// SchemaVersion is the schema version this package writes.
var SchemaVersion = len(migrations)

// Store is the database. All methods are safe for concurrent use; the
// writes that must be atomic (arbitration) run in one transaction.
type Store struct {
	db *sql.DB
}

// Open opens or creates the database.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(on)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // one writer; the load is a few messages a second
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// migrate brings the schema to SchemaVersion, one migration per
// transaction. A database newer than this program is left as it is: the
// migrations only add, so this program can still use it.
func migrate(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return err
	}
	for ; v < len(migrations); v++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migrate the database to version %d: %w", v+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Version returns the schema version of the open database.
func (s *Store) Version() int {
	var v int
	s.db.QueryRow(`PRAGMA user_version`).Scan(&v)
	return v
}

func (s *Store) Close() error { return s.db.Close() }

// Now is the clock of the store, replaceable in tests.
var Now = func() int64 { return time.Now().Unix() }

// ------------------------------------------------------------- devices

// Device is a member of the owner's device group.
type Device struct {
	AID         string          `json:"aid"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	Features    []string        `json:"features"`
	Limits      contract.Limits `json:"limits"`
	MaxRisk     int             `json:"max_risk"`
	Added       int64           `json:"added"`
	Via         string          `json:"via,omitempty"`
	AllowedByUs bool            `json:"allowed_by_us"`
	LastSeen    int64           `json:"last_seen,omitempty"`
	Contract    string          `json:"contract,omitempty"` // the contract version it declared; "" is 1.0
	HelloAt     int64           `json:"hello_at,omitempty"` // when it last declared itself with hello
}

// Has reports whether the device declared a feature.
func (d *Device) Has(feature string) bool {
	for _, f := range d.Features {
		if f == feature {
			return true
		}
	}
	return false
}

func (s *Store) PutDevice(d Device) error {
	f, _ := json.Marshal(d.Features)
	l, _ := json.Marshal(d.Limits)
	_, err := s.db.Exec(`INSERT INTO device (aid, kind, name, features, limits, max_risk, added, via, allowed_by_us, contract)
		VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(aid) DO UPDATE SET kind=excluded.kind, name=excluded.name, features=excluded.features,
		  limits=excluded.limits, max_risk=excluded.max_risk, via=excluded.via,
		  allowed_by_us=MAX(device.allowed_by_us, excluded.allowed_by_us), contract=excluded.contract`,
		d.AID, d.Kind, d.Name, string(f), string(l), d.MaxRisk, d.Added, d.Via, b2i(d.AllowedByUs), d.Contract)
	return err
}

// Declare records what a device declared with hello: its contract
// version, features, limits, highest risk and, when not empty, its name.
func (s *Store) Declare(aid, version string, features []string, limits contract.Limits, maxRisk int, name string) error {
	f, _ := json.Marshal(features)
	l, _ := json.Marshal(limits)
	res, err := s.db.Exec(`UPDATE device SET contract=?, features=?, limits=?, max_risk=?, name=CASE WHEN ?='' THEN name ELSE ? END, hello_at=? WHERE aid=?`,
		version, string(f), string(l), maxRisk, name, name, Now(), aid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no device %s", aid)
	}
	return nil
}

func (s *Store) Devices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT ` + deviceCols + ` FROM device ORDER BY added`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) Device(aid string) (Device, bool, error) {
	row := s.db.QueryRow(`SELECT `+deviceCols+` FROM device WHERE aid=?`, aid)
	d, err := scanDevice(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, false, nil
	}
	return d, err == nil, err
}

func (s *Store) RemoveDevice(aid string) error {
	_, err := s.db.Exec(`DELETE FROM device WHERE aid=?`, aid)
	if err == nil {
		_, err = s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE device=? AND state IN ('pending','sent')`, aid)
	}
	if err == nil {
		err = s.forgetRings(aid)
	}
	return err
}

func (s *Store) TouchDevice(aid string) {
	s.db.Exec(`UPDATE device SET last_seen=? WHERE aid=?`, Now(), aid)
}

type scanner interface{ Scan(...any) error }

const deviceCols = `aid, kind, name, features, limits, max_risk, added, via, allowed_by_us, last_seen, contract, hello_at`

func scanDevice(r scanner) (Device, error) {
	var d Device
	var f, l string
	var allowed int
	if err := r.Scan(&d.AID, &d.Kind, &d.Name, &f, &l, &d.MaxRisk, &d.Added, &d.Via, &allowed, &d.LastSeen, &d.Contract, &d.HelloAt); err != nil {
		return d, err
	}
	json.Unmarshal([]byte(f), &d.Features)
	json.Unmarshal([]byte(l), &d.Limits)
	d.AllowedByUs = allowed != 0
	return d, nil
}

// ------------------------------------------------------------- messages

// Message is one stored message. Dir is "in" (from a device or friend) or
// "out" (to the device group); Peer is the sender of an incoming message.
type Message struct {
	Peer     string           `json:"peer,omitempty"`
	Dir      string           `json:"dir"`
	Received int64            `json:"received"`
	Msg      contract.Message `json:"message"`
	Ack      string           `json:"ack,omitempty"`
}

// PutMessage stores a message. It returns false when the same id from the
// same peer in the same direction is already stored (a duplicate), with the
// ack given the first time.
func (s *Store) PutMessage(peer, dir string, m contract.Message) (bool, string, error) {
	body, _ := json.Marshal(m)
	thread := m.Thread
	res, err := s.db.Exec(`INSERT OR IGNORE INTO message (id, peer, dir, thread, kind, at, body, received) VALUES (?,?,?,?,?,?,?,?)`,
		m.ID, peer, dir, thread, m.Kind, m.At, string(body), Now())
	if err != nil {
		return false, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var ack string
		s.db.QueryRow(`SELECT ack FROM message WHERE id=? AND peer=? AND dir=?`, m.ID, peer, dir).Scan(&ack)
		return false, ack, nil
	}
	return true, "", nil
}

// SetAck records the answer given for an incoming message, for duplicates.
func (s *Store) SetAck(peer, id, ack string) {
	s.db.Exec(`UPDATE message SET ack=? WHERE id=? AND peer=? AND dir='in'`, ack, id, peer)
}

// Messages returns the newest messages of a thread (all threads when empty),
// oldest first, received after `after` (a received time, 0 for all).
func (s *Store) Messages(thread string, after int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT peer, dir, received, body, ack FROM message WHERE received > ?`
	args := []any{after}
	if thread != "" {
		q += ` AND thread = ?`
		args = append(args, thread)
	}
	q += ` ORDER BY received DESC, rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var body string
		if err := rows.Scan(&m.Peer, &m.Dir, &m.Received, &body, &m.Ack); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(body), &m.Msg)
		out = append(out, m)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

// ------------------------------------------------------------- asks

// Ask is a request waiting for, or decided by, the owner.
type Ask struct {
	Msg        contract.Message `json:"message"` // the ask as created (kind ask), before fitting to devices
	TaskID     string           `json:"task_id,omitempty"`
	State      string           `json:"state"` // waiting, allowed, denied, expired, cancelled, chosen
	Choice     *int             `json:"choice,omitempty"`
	Scope      string           `json:"scope,omitempty"`
	Until      int64            `json:"until,omitempty"`
	ByAID      string           `json:"by_aid,omitempty"`
	ByName     string           `json:"by_name,omitempty"`
	Decided    int64            `json:"decided,omitempty"`
	Source     string           `json:"source,omitempty"`
	AnswerText string           `json:"answer_text,omitempty"`
	Choices    []int            `json:"choices,omitempty"` // 1.1: form multi
	Values     [][]string       `json:"values,omitempty"`  // 1.1: form questions
	Via        string           `json:"via,omitempty"`     // 1.1: the surface that answered
	Grant      string           `json:"grant,omitempty"`   // the scope grant that decided it, without asking
	// The agent session and the tool the request is about (1.2): a grant
	// for the rest of the session is kept under them.
	Session string `json:"-"`
	ToolKey string `json:"-"`
}

// answerFields are the 1.1 parts of a decision, kept as JSON.
type answerFields struct {
	Choices []int      `json:"choices,omitempty"`
	Values  [][]string `json:"values,omitempty"`
	Via     string     `json:"via,omitempty"`
}

func (s *Store) PutAsk(a Ask) error {
	body, _ := json.Marshal(a.Msg)
	_, err := s.db.Exec(`INSERT INTO ask (id, thread, task_id, agent, body, risk, expires, created, state, source, session, tool_key) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		a.Msg.ID, a.Msg.Thread, a.TaskID, a.Msg.Agent, string(body), a.Msg.Ask.Risk, a.Msg.Ask.Expires, Now(), a.State, a.Source, a.Session, a.ToolKey)
	return err
}

const askCols = `body, task_id, state, choice, scope, until, by_aid, by_name, decided, source, answer_text, answer, grant_id, session, tool_key`

func scanAsk(r scanner) (Ask, error) {
	var a Ask
	var body, answer string
	var choice sql.NullInt64
	if err := r.Scan(&body, &a.TaskID, &a.State, &choice, &a.Scope, &a.Until, &a.ByAID, &a.ByName, &a.Decided, &a.Source, &a.AnswerText, &answer, &a.Grant,
		&a.Session, &a.ToolKey); err != nil {
		return a, err
	}
	json.Unmarshal([]byte(body), &a.Msg)
	if answer != "" {
		var f answerFields
		json.Unmarshal([]byte(answer), &f)
		a.Choices, a.Values, a.Via = f.Choices, f.Values, f.Via
	}
	if choice.Valid {
		c := int(choice.Int64)
		a.Choice = &c
	}
	return a, nil
}

func (s *Store) Ask(id string) (Ask, bool, error) {
	a, err := scanAsk(s.db.QueryRow(`SELECT `+askCols+` FROM ask WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

// PendingAsks returns the asks still waiting, highest risk first, then the
// earliest expiry.
func (s *Store) PendingAsks() ([]Ask, error) {
	rows, err := s.db.Query(`SELECT ` + askCols + ` FROM ask WHERE state='waiting' ORDER BY risk DESC, expires ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Decision is the outcome of an answer for DecideAsk.
type Decision struct {
	State   string
	Choice  *int
	Scope   string
	Until   int64
	ByAID   string
	ByName  string
	Text    string
	Choices []int
	Values  [][]string
	Via     string
	Grant   string
}

// DecideAsk moves a waiting ask to a final state in one transaction. It
// returns the ask as it was before when it was no longer waiting (and false):
// the first decision wins.
func (s *Store) DecideAsk(id string, d Decision) (Ask, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Ask{}, false, err
	}
	defer tx.Rollback()
	a, err := scanAsk(tx.QueryRow(`SELECT `+askCols+` FROM ask WHERE id=?`, id))
	if err != nil {
		return a, false, err
	}
	if a.State != "waiting" {
		return a, false, nil
	}
	var choice any
	if d.Choice != nil {
		choice = *d.Choice
	}
	answer := ""
	if len(d.Choices) > 0 || len(d.Values) > 0 || d.Via != "" {
		b, _ := json.Marshal(answerFields{Choices: d.Choices, Values: d.Values, Via: d.Via})
		answer = string(b)
	}
	if _, err := tx.Exec(`UPDATE ask SET state=?, choice=?, scope=?, until=?, by_aid=?, by_name=?, decided=?, answer_text=?, answer=?, grant_id=? WHERE id=? AND state='waiting'`,
		d.State, choice, d.Scope, d.Until, d.ByAID, d.ByName, Now(), d.Text, answer, d.Grant, id); err != nil {
		return a, false, err
	}
	if err := tx.Commit(); err != nil {
		return a, false, err
	}
	a.State, a.Choice, a.Scope, a.Until, a.ByAID, a.ByName, a.Decided, a.AnswerText = d.State, d.Choice, d.Scope, d.Until, d.ByAID, d.ByName, Now(), d.Text
	a.Choices, a.Values, a.Via, a.Grant = d.Choices, d.Values, d.Via, d.Grant
	return a, true, nil
}

// TaskAsks returns the asks of a task, oldest first.
func (s *Store) TaskAsks(taskID string) ([]Ask, error) {
	rows, err := s.db.Query(`SELECT `+askCols+` FROM ask WHERE task_id=? ORDER BY created, rowid`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ExpiredAsks returns the ids of waiting asks whose time has passed.
func (s *Store) ExpiredAsks(now int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM ask WHERE state='waiting' AND expires <= ?`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ------------------------------------------------------------- tasks

// Task is work for an agent on this machine: given by an owner device, or
// (1.1) declared by an agent itself (an agent task).
type Task struct {
	ID      string `json:"id"`
	Thread  string `json:"thread"`
	From    string `json:"from"` // the AID of the device that submitted it; "" for an agent task
	Text    string `json:"text"`
	Voice   string `json:"voice,omitempty"` // file of the voice attachment
	State   string `json:"state"`           // open, claimed, done, failed, cancelled
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	Result  string `json:"result,omitempty"`

	Source      string           `json:"source,omitempty"` // device, panel; for agent tasks hook:claude, mcp, cli, anet-one, turn, ...
	SourceRef   string           `json:"-"`                // a hash of the source's own reference (a session id); never sent
	Title       string           `json:"title,omitempty"`
	Origin      string           `json:"origin,omitempty"` // the name of the device that submitted it
	App         string           `json:"app,omitempty"`
	Agent       string           `json:"agent,omitempty"`
	Provisional bool             `json:"provisional,omitempty"` // not yet shown to devices
	PromoteAt   int64            `json:"promote_at,omitempty"`  // when a provisional task is shown
	After       string           `json:"after,omitempty"`       // the ended task this one follows up
	Headless    bool             `json:"headless,omitempty"`
	Progress    *contract.Status `json:"progress,omitempty"` // the last status

	// A turn of an agent session (contract 1.2). These are sent only as the
	// queries and the task object of 1.2 allow, never with the task itself.
	Session      string `json:"-"` // the session key
	Turn         int    `json:"-"` // the turn's number in the session
	Prompt       string `json:"-"` // the prompt, masked, at most contract.MaxPromptBytes; "" for a system turn
	PromptOrigin string `json:"-"` // owner or system
	PromptID     string `json:"-"` // the agent's own id of the prompt, to find it in the transcript
	Steps        []Step `json:"-"` // the milestones

	// Contract 1.3. Sent only as the task object of 1.3 allows.
	Parent      string `json:"-"` // the task this one is a subtask of
	Ref         string `json:"-"` // the global reference of its session, <computer AID>/<session key>
	ParentTitle string `json:"-"` // the parent's title (a task delegated from another computer)
	Project     string `json:"-"` // the project it was started in
	Role        string `json:"-"` // the agent role it names
	Route       string `json:"-"` // the application that takes it: "" for the Inbox's agents, anet-one
	NoNotify    bool   `json:"-"` // a delegated task whose delegator does not want the result
}

// Step is a milestone of a task.
type Step struct {
	Step string `json:"step"`
	N    int    `json:"n,omitempty"`
	Of   int    `json:"of,omitempty"`
	At   int64  `json:"at"`
}

// Ended reports whether the task has ended.
func (t Task) Ended() bool { return t.State == "done" || t.State == "failed" || t.State == "cancelled" }

func (s *Store) PutTask(t Task) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO task (id, thread, from_aid, text, voice, state, created, updated,
		source, source_ref, title, origin, app, agent, visible, promote_at, after, headless,
		session, turn, prompt, prompt_origin, prompt_id, parent, ref, parent_title, project, role, route, notify)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Thread, t.From, t.Text, t.Voice, t.State, Now(), Now(),
		t.Source, t.SourceRef, t.Title, t.Origin, t.App, t.Agent, b2i(!t.Provisional), t.PromoteAt, t.After, b2i(t.Headless),
		t.Session, t.Turn, t.Prompt, t.PromptOrigin, t.PromptID, t.Parent, t.Ref, t.ParentTitle, t.Project, t.Role, t.Route, b2i(!t.NoNotify))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

const taskCols = `id, thread, from_aid, text, voice, state, created, updated, result,
	source, source_ref, title, origin, app, agent, visible, promote_at, after, headless, progress,
	session, turn, prompt, prompt_origin, prompt_id, steps, parent, ref, parent_title, project, role, route, notify`

func scanTask(r scanner) (Task, error) {
	var t Task
	var visible, headless, notify int
	var progress, steps string
	err := r.Scan(&t.ID, &t.Thread, &t.From, &t.Text, &t.Voice, &t.State, &t.Created, &t.Updated, &t.Result,
		&t.Source, &t.SourceRef, &t.Title, &t.Origin, &t.App, &t.Agent, &visible, &t.PromoteAt, &t.After, &headless, &progress,
		&t.Session, &t.Turn, &t.Prompt, &t.PromptOrigin, &t.PromptID, &steps, &t.Parent, &t.Ref, &t.ParentTitle, &t.Project, &t.Role, &t.Route, &notify)
	t.Provisional, t.Headless, t.NoNotify = visible == 0, headless != 0, notify == 0
	if progress != "" {
		var st contract.Status
		if json.Unmarshal([]byte(progress), &st) == nil {
			t.Progress = &st
		}
	}
	if steps != "" {
		json.Unmarshal([]byte(steps), &t.Steps)
	}
	return t, err
}

// AgentTask returns the task of a source with the reference ref that has
// not ended, the newest first.
func (s *Store) AgentTask(source, ref string) (Task, bool, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM task WHERE source=? AND source_ref=? AND state IN ('open','claimed') ORDER BY created DESC, rowid DESC LIMIT 1`, source, ref))
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// ShowTask makes a provisional task visible. It reports whether it was
// provisional.
func (s *Store) ShowTask(id string) (bool, error) {
	res, err := s.db.Exec(`UPDATE task SET visible=1, updated=? WHERE id=? AND visible=0`, Now(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// DueProvisional returns the provisional tasks that are running and due to
// be shown.
func (s *Store) DueProvisional(now int64) ([]Task, error) {
	return s.tasks(`visible=0 AND state IN ('open','claimed') AND promote_at > 0 AND promote_at <= ? ORDER BY promote_at LIMIT 50`, now)
}

// SetTaskAgent records the agent that took a task.
func (s *Store) SetTaskAgent(id, agent string) error {
	_, err := s.db.Exec(`UPDATE task SET agent=? WHERE id=?`, agent, id)
	return err
}

// SetTaskProgress records the last status of a task.
func (s *Store) SetTaskProgress(id string, st contract.Status) error {
	b, _ := json.Marshal(st)
	_, err := s.db.Exec(`UPDATE task SET progress=?, updated=? WHERE id=?`, string(b), Now(), id)
	return err
}

// TaskFilter selects tasks for Tasks.
type TaskFilter struct {
	State       string // open, ended, all
	Since       int64  // updated at or after
	Limit       int
	Provisional bool     // include provisional tasks
	Threads     []string // only these threads (nil: every thread)
}

// Tasks returns tasks, the most recently updated first.
func (s *Store) Tasks(f TaskFilter) ([]Task, error) {
	where := `updated >= ?`
	args := []any{f.Since}
	switch f.State {
	case "ended":
		where += ` AND state IN ('done','failed','cancelled')`
	case "all":
	default:
		where += ` AND state IN ('open','claimed')`
	}
	if !f.Provisional {
		where += ` AND visible=1`
	}
	if f.Threads != nil {
		if len(f.Threads) == 0 {
			return nil, nil
		}
		where += ` AND thread IN (?` + strings.Repeat(",?", len(f.Threads)-1) + `)`
		for _, t := range f.Threads {
			args = append(args, t)
		}
	}
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.tasks(where+` ORDER BY updated DESC, rowid DESC LIMIT ?`, append(args, limit)...)
}

func (s *Store) tasks(where string, args ...any) ([]Task, error) {
	rows, err := s.db.Query(`SELECT `+taskCols+` FROM task WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) Task(id string) (Task, bool, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM task WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// OpenTask returns the newest task of a thread that has not ended.
func (s *Store) OpenTask(thread string) (Task, bool, error) {
	t, err := scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM task WHERE thread=? AND state IN ('open','claimed') ORDER BY created DESC LIMIT 1`, thread))
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// ClaimTask marks the oldest open task of a thread (any thread when empty)
// as claimed and returns it. Tasks routed to an application (ANet One)
// are left for it (ClaimRouted).
func (s *Store) ClaimTask(thread string) (Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Task{}, false, err
	}
	defer tx.Rollback()
	q := `SELECT ` + taskCols + ` FROM task WHERE state='open' AND route=''`
	args := []any{}
	if thread != "" {
		q += ` AND thread=?`
		args = append(args, thread)
	}
	t, err := scanTask(tx.QueryRow(q+` ORDER BY created ASC LIMIT 1`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	if err != nil {
		return t, false, err
	}
	if _, err := tx.Exec(`UPDATE task SET state='claimed', updated=? WHERE id=?`, Now(), t.ID); err != nil {
		return t, false, err
	}
	t.State = "claimed"
	return t, true, tx.Commit()
}

func (s *Store) SetTaskState(id, state, result string) error {
	res, err := s.db.Exec(`UPDATE task SET state=?, result=?, updated=? WHERE id=?`, state, result, Now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("no task %s", id)
	}
	return nil
}

// AddTaskInput records a follow-up message for a running task.
func (s *Store) AddTaskInput(taskID, msgID, text string) error {
	return s.AddInput(Input{TaskID: taskID, MsgID: msgID, Text: text})
}

// Input is a message the owner sent to a task, or (Peer) a collaborator
// whose grant lets them write to the task's thread.
type Input struct {
	TaskID   string `json:"task_id"`
	MsgID    string `json:"id"`
	Text     string `json:"text"`
	At       int64  `json:"at"`
	FromAID  string `json:"from_aid,omitempty"`
	FromName string `json:"from,omitempty"`
	Taken    bool   `json:"taken"`
	Peer     bool   `json:"peer,omitempty"` // from a collaborator, not from the owner
}

// AddInput records a message for a task; a repeated one is ignored.
func (s *Store) AddInput(in Input) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO task_input (task_id, msg_id, text, at, from_aid, from_name, peer) VALUES (?,?,?,?,?,?,?)`,
		in.TaskID, in.MsgID, in.Text, Now(), in.FromAID, in.FromName, b2i(in.Peer))
	return err
}

// TakeTaskInput returns the follow-ups of a task not yet taken, oldest first.
func (s *Store) TakeTaskInput(taskID string) ([]string, error) {
	ins, err := s.TakeInputs(taskID)
	var texts []string
	for _, in := range ins {
		texts = append(texts, in.Text)
	}
	return texts, err
}

// TakeInputs returns the messages for a task not yet taken, oldest first,
// and marks them taken.
func (s *Store) TakeInputs(taskID string) ([]Input, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT task_id, msg_id, text, at, from_aid, from_name, taken, peer FROM task_input WHERE task_id=? AND taken=0 ORDER BY at, rowid`, taskID)
	if err != nil {
		return nil, err
	}
	ins, err := scanInputs(rows)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE task_input SET taken=1 WHERE task_id=? AND taken=0`, taskID); err != nil {
		return nil, err
	}
	return ins, tx.Commit()
}

// TakeSessionInputs returns the messages not yet taken for every task of
// one agent session (a source and its hashed reference), oldest first, and
// marks them taken: those of the open turn and those held after earlier
// turns ended.
func (s *Store) TakeSessionInputs(source, ref string) ([]Input, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	const of = `task_id IN (SELECT id FROM task WHERE source=? AND source_ref=? AND source_ref<>'') AND taken=0`
	rows, err := tx.Query(`SELECT task_id, msg_id, text, at, from_aid, from_name, taken, peer FROM task_input WHERE `+of+` ORDER BY at, rowid`, source, ref)
	if err != nil {
		return nil, err
	}
	ins, err := scanInputs(rows)
	if err != nil {
		return nil, err
	}
	if len(ins) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(`UPDATE task_input SET taken=1 WHERE `+of, source, ref); err != nil {
		return nil, err
	}
	return ins, tx.Commit()
}

// UntakenInputs counts the messages for a task that its agent has not
// taken.
func (s *Store) UntakenInputs(taskID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM task_input WHERE task_id=? AND taken=0`, taskID).Scan(&n)
	return n, err
}

// Inputs returns every message for a task, oldest first.
func (s *Store) Inputs(taskID string) ([]Input, error) {
	rows, err := s.db.Query(`SELECT task_id, msg_id, text, at, from_aid, from_name, taken, peer FROM task_input WHERE task_id=? ORDER BY at, rowid`, taskID)
	if err != nil {
		return nil, err
	}
	return scanInputs(rows)
}

// PendingInputs reports whether a task has messages not yet taken.
func (s *Store) PendingInputs(taskID string) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM task_input WHERE task_id=? AND taken=0`, taskID).Scan(&n)
	return n > 0
}

func scanInputs(rows *sql.Rows) ([]Input, error) {
	defer rows.Close()
	var out []Input
	for rows.Next() {
		var in Input
		var taken, peer int
		if err := rows.Scan(&in.TaskID, &in.MsgID, &in.Text, &in.At, &in.FromAID, &in.FromName, &taken, &peer); err != nil {
			return nil, err
		}
		in.Taken, in.Peer = taken != 0, peer != 0
		out = append(out, in)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------- outbox

// Delivery is one message queued for one device.
type Delivery struct {
	Seq      int64
	Device   string
	MsgID    string
	Kind     string
	Ref      string // the ask a delivery belongs to (ask, close), for cancellation
	Body     []byte
	File     string
	Attempts int
	NextAt   int64  // not before this time; Enqueue: 0 for now
	State    string // pending, sent, done, failed, cancelled; for a device that fetches its messages: pull, pulled
	A2ATask  string
	SentAt   int64
	Ack      string
	Error    string
	CKey     string // coalescing key: a newer delivery with the same key replaces one still waiting
}

// Enqueue queues a delivery: pending (sent by the Inbox), or pull (fetched
// by the device with inbox.query/1 sync).
func (s *Store) Enqueue(d Delivery) error {
	_, err := s.enqueue(s.db, d, Now())
	return err
}

type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

func (s *Store) enqueue(x execer, d Delivery, next int64) (int64, error) {
	if d.NextAt > next {
		next = d.NextAt
	}
	state := d.State
	if state == "" {
		state = "pending"
	}
	res, err := x.Exec(`INSERT INTO outbox (device, msg_id, kind, ref, body, file, next_at, state, created, ckey) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		d.Device, d.MsgID, d.Kind, d.Ref, string(d.Body), d.File, next, state, Now(), d.CKey)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// EnqueueCoalesced queues a delivery with a coalescing key. A delivery of
// the same device and key that is still waiting is rewritten with the new
// message instead (replaced is true); otherwise the new one is sent no
// sooner than every seconds after the last one with that key. A delivery
// rewritten while the earlier message was being sent stays waiting
// (MarkSent), so that the newer message follows.
func (s *Store) EnqueueCoalesced(d Delivery, every int64) (replaced bool, err error) {
	if d.CKey == "" {
		return false, s.Enqueue(d)
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var seq int64
	err = tx.QueryRow(`SELECT seq FROM outbox WHERE device=? AND ckey=? AND state IN ('pending','pull') ORDER BY seq DESC LIMIT 1`, d.Device, d.CKey).Scan(&seq)
	switch {
	case err == nil:
		if _, err := tx.Exec(`UPDATE outbox SET msg_id=?, kind=?, ref=?, body=? WHERE seq=?`, d.MsgID, d.Kind, d.Ref, string(d.Body), seq); err != nil {
			return false, err
		}
		return true, tx.Commit()
	case !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	next := Now()
	var last sql.NullInt64
	tx.QueryRow(`SELECT MAX(next_at) FROM outbox WHERE device=? AND ckey=?`, d.Device, d.CKey).Scan(&last)
	if last.Valid && every > 0 && last.Int64+every > next {
		next = last.Int64 + every
	}
	if _, err := s.enqueue(tx, d, next); err != nil {
		return false, err
	}
	return false, tx.Commit()
}

// CancelKey withdraws the deliveries with a coalescing key that are still
// waiting, for every device (a result removes its task's pending
// progress).
func (s *Store) CancelKey(ckey string) error {
	_, err := s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE ckey=? AND state IN ('pending','pull')`, ckey)
	return err
}

const deliveryCols = `seq, device, msg_id, kind, ref, body, file, attempts, next_at, state, a2a_task, sent_at, ack, error, ckey`

func scanDelivery(r scanner) (Delivery, error) {
	var d Delivery
	var body string
	err := r.Scan(&d.Seq, &d.Device, &d.MsgID, &d.Kind, &d.Ref, &body, &d.File, &d.Attempts, &d.NextAt, &d.State, &d.A2ATask, &d.SentAt, &d.Ack, &d.Error, &d.CKey)
	d.Body = []byte(body)
	return d, err
}

func (s *Store) deliveries(where string, args ...any) ([]Delivery, error) {
	rows, err := s.db.Query(`SELECT `+deliveryCols+` FROM outbox WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DueDeliveries returns pending deliveries whose time has come.
func (s *Store) DueDeliveries(now int64, limit int) ([]Delivery, error) {
	return s.deliveries(`state='pending' AND next_at <= ? ORDER BY seq LIMIT ?`, now, limit)
}

// InFlight returns deliveries handed to the node and not yet answered.
func (s *Store) InFlight() ([]Delivery, error) {
	return s.deliveries(`state='sent' ORDER BY seq`)
}

// DeliveriesTo returns the deliveries queued for a device, oldest first.
func (s *Store) DeliveriesTo(device string) ([]Delivery, error) {
	return s.deliveries(`device=? ORDER BY seq`, device)
}

// DeliveriesFor returns the deliveries of a message id.
func (s *Store) DeliveriesFor(msgID string) ([]Delivery, error) {
	return s.deliveries(`msg_id=? ORDER BY seq`, msgID)
}

// MarkSent records that the message msgID of a delivery was handed to the
// node. It reports false when the delivery holds another message by now
// (a coalesced delivery rewritten meanwhile): it then stays waiting, and
// the newer message is sent in its turn.
func (s *Store) MarkSent(seq int64, msgID, a2aTask string) (bool, error) {
	res, err := s.db.Exec(`UPDATE outbox SET state='sent', a2a_task=?, sent_at=?, attempts=attempts+1 WHERE seq=? AND msg_id=? AND state='pending'`,
		a2aTask, Now(), seq, msgID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) MarkDone(seq int64, ack string) error {
	_, err := s.db.Exec(`UPDATE outbox SET state='done', ack=? WHERE seq=?`, ack, seq)
	return err
}

// Retry puts a delivery back in the queue after delay seconds, or fails it
// for good when final is true.
func (s *Store) Retry(seq int64, delay int64, errText string, final bool) error {
	state := "pending"
	if final {
		state = "failed"
	}
	_, err := s.db.Exec(`UPDATE outbox SET state=?, next_at=?, error=?, a2a_task='' WHERE seq=?`, state, Now()+delay, errText, seq)
	return err
}

func (s *Store) BumpAttempt(seq int64) {
	s.db.Exec(`UPDATE outbox SET attempts=attempts+1 WHERE seq=?`, seq)
}

// CancelPending cancels the deliveries of an ask that have not been handed
// to the node, or fetched by the device, yet, and returns the devices that
// already have it.
func (s *Store) CancelPending(ref string) ([]string, error) {
	if _, err := s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE ref=? AND kind=? AND state IN ('pending','pull')`, ref, contract.KindAsk); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT DISTINCT device FROM outbox WHERE ref=? AND kind=? AND state IN ('sent','done','pulled')`, ref, contract.KindAsk)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		rows.Scan(&d)
		out = append(out, d)
	}
	return out, rows.Err()
}

// Sync returns the deliveries for a device after the cursor since, in
// order, at most maxBytes of bodies (at least one), and the next cursor.
//
// For a device that fetches its messages (pull), since acknowledges every
// delivery returned before up to and including since; deliveries returned
// and not acknowledged are returned again. A delivery held until later
// (quiet hours) is returned once it is due, whatever the cursor. For a
// device that the Inbox calls, Sync is a read of what was queued for it.
func (s *Store) Sync(device string, pull bool, since int64, maxBytes int) ([]Delivery, int64, bool, error) {
	now := Now()
	// One transaction: a coalesced delivery is not rewritten between being
	// read here and being marked as fetched.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, since, false, err
	}
	defer tx.Rollback()
	var where string
	args := []any{device}
	if pull {
		if _, err := tx.Exec(`UPDATE outbox SET state='done' WHERE device=? AND state='pulled' AND seq<=?`, device, since); err != nil {
			return nil, since, false, err
		}
		where = `device=? AND state IN ('pull','pulled') AND next_at<=? ORDER BY seq LIMIT 201`
		args = append(args, now)
	} else {
		where = `device=? AND seq>? AND state IN ('pending','sent','done') AND next_at<=? ORDER BY seq LIMIT 201`
		args = append(args, since, now)
	}
	rows, err := tx.Query(`SELECT `+deliveryCols+` FROM outbox WHERE `+where, args...)
	if err != nil {
		return nil, since, false, err
	}
	var ds []Delivery
	for rows.Next() {
		d, err := scanDelivery(rows)
		if err != nil {
			rows.Close()
			return nil, since, false, err
		}
		ds = append(ds, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, since, false, err
	}
	var out []Delivery
	size, cursor, more := 0, since, false
	for i, d := range ds {
		if i == 200 || (len(out) > 0 && size+len(d.Body) > maxBytes) {
			more = true
			break
		}
		out = append(out, d)
		size += len(d.Body)
		cursor = max(cursor, d.Seq)
	}
	if pull {
		for _, d := range out {
			if _, err := tx.Exec(`UPDATE outbox SET state='pulled', attempts=attempts+1, sent_at=? WHERE seq=? AND state='pull'`, now, d.Seq); err != nil {
				return nil, since, false, err
			}
		}
	}
	return out, cursor, more, tx.Commit()
}

// PullWaiting reports whether a device that fetches its messages has
// deliveries it has not fetched yet and may fetch now.
func (s *Store) PullWaiting(device string, now int64) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE device=? AND state='pull' AND next_at<=?`, device, now).Scan(&n)
	return n > 0
}

// OutboxCounts reports deliveries by state.
func (s *Store) OutboxCounts() map[string]int {
	out := map[string]int{}
	rows, err := s.db.Query(`SELECT state, COUNT(*) FROM outbox GROUP BY state`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		rows.Scan(&st, &n)
		out[st] = n
	}
	return out
}

// ------------------------------------------------------------- grants

// Grant lets the Inbox decide requests without asking. A scope grant comes
// from an allowing answer with the scope task (the same task and category)
// or timed (the same thread and category, until a time). A peer grant
// (reserved; created only on a local surface) names a person other than
// the owner and what they may do.
type Grant struct {
	ID       string   `json:"id"`
	Kind     string   `json:"kind"`            // scope, peer
	Scope    string   `json:"scope,omitempty"` // task, timed
	TaskID   string   `json:"task_id,omitempty"`
	Thread   string   `json:"thread,omitempty"`
	Category string   `json:"category,omitempty"`
	MaxRisk  int      `json:"max_risk"`
	Until    int64    `json:"until,omitempty"`
	AskID    string   `json:"ask_id,omitempty"` // the request whose answer created it
	ByAID    string   `json:"by_aid,omitempty"`
	ByName   string   `json:"by_name,omitempty"`
	AID      string   `json:"aid,omitempty"`   // peer
	Label    string   `json:"label,omitempty"` // peer
	Threads  []string `json:"threads,omitempty"`
	May      []string `json:"may,omitempty"`
	Created  int64    `json:"created"`
	Revoked  int64    `json:"revoked,omitempty"`
	// AllowedByUs: the Inbox put the peer on the node's allow list for this
	// grant, and takes it off when no grant needs it any more.
	AllowedByUs bool `json:"allowed_by_us,omitempty"`
	// Scope session (1.2): the agent session, and the tool (Bash: with a
	// hash of the exact command) the grant allows.
	Session string `json:"session,omitempty"`
	ToolKey string `json:"tool,omitempty"`
}

// InForce reports whether a grant is in force at now.
func (g Grant) InForce(now int64) bool { return g.Revoked == 0 && (g.Until == 0 || g.Until > now) }

const grantCols = `id, kind, scope, task_id, thread, category, max_risk, until, ask_id, by_aid, by_name, aid, label, threads, may, created, revoked, allowed_by_us, session, tool_key`

func scanGrant(r scanner) (Grant, error) {
	var g Grant
	var threads, may string
	var allowed int
	err := r.Scan(&g.ID, &g.Kind, &g.Scope, &g.TaskID, &g.Thread, &g.Category, &g.MaxRisk, &g.Until, &g.AskID, &g.ByAID, &g.ByName,
		&g.AID, &g.Label, &threads, &may, &g.Created, &g.Revoked, &allowed, &g.Session, &g.ToolKey)
	json.Unmarshal([]byte(threads), &g.Threads)
	json.Unmarshal([]byte(may), &g.May)
	g.AllowedByUs = allowed != 0
	return g, err
}

func (s *Store) PutGrant(g Grant) error {
	threads, _ := json.Marshal(g.Threads)
	may, _ := json.Marshal(g.May)
	if g.Threads == nil {
		threads = []byte("[]")
	}
	if g.May == nil {
		may = []byte("[]")
	}
	if g.Created == 0 {
		g.Created = Now()
	}
	_, err := s.db.Exec(`INSERT INTO grants (`+grantCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, g.Kind, g.Scope, g.TaskID, g.Thread, g.Category, g.MaxRisk, g.Until, g.AskID, g.ByAID, g.ByName,
		g.AID, g.Label, string(threads), string(may), g.Created, g.Revoked, b2i(g.AllowedByUs), g.Session, g.ToolKey)
	return err
}

func (s *Store) grants(q string, args ...any) ([]Grant, error) {
	rows, err := s.db.Query(`SELECT `+grantCols+` FROM grants WHERE `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// PeerGrants returns the collaborator grants in force at now: of one AID,
// or of every AID when aid is empty.
func (s *Store) PeerGrants(aid string, now int64) ([]Grant, error) {
	if aid == "" {
		return s.grants(`kind='peer' AND revoked=0 AND until>? ORDER BY created, rowid`, now)
	}
	return s.grants(`kind='peer' AND aid=? AND revoked=0 AND until>? ORDER BY created, rowid`, aid, now)
}

// Grant returns a grant.
func (s *Store) Grant(id string) (Grant, bool, error) {
	gs, err := s.grants(`id=?`, id)
	if err != nil || len(gs) == 0 {
		return Grant{}, false, err
	}
	return gs[0], true, nil
}

// EndedPeerGrants returns the collaborator grants that are no longer in
// force and whose peer the Inbox put on the node's allow list.
func (s *Store) EndedPeerGrants(now int64) ([]Grant, error) {
	return s.grants(`kind='peer' AND allowed_by_us=1 AND (revoked>0 OR until<=?)`, now)
}

// ReleasePeer records that the Inbox took an AID off the node's allow list
// (or no longer needs to).
func (s *Store) ReleasePeer(aid string) error {
	_, err := s.db.Exec(`UPDATE grants SET allowed_by_us=0 WHERE kind='peer' AND aid=?`, aid)
	return err
}

// CancelDeliveriesTo withdraws what waits to be sent to an AID.
func (s *Store) CancelDeliveriesTo(aid string) error {
	_, err := s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE device=? AND state IN ('pending','sent')`, aid)
	return err
}

// MatchGrant returns the newest scope grant that decides a request of a
// task (scope task) or a thread (scope timed, not yet over) in a category,
// or (scope session) of an agent session for a tool, at a risk no higher
// than the grant's.
func (s *Store) MatchGrant(taskID, thread, category string, risk int, now int64, session, toolKey string) (Grant, bool, error) {
	g, err := scanGrant(s.db.QueryRow(`SELECT `+grantCols+` FROM grants WHERE kind='scope' AND revoked=0 AND max_risk>=?
		AND ((category=? AND ((scope='task' AND task_id<>'' AND task_id=?) OR (scope='timed' AND thread=? AND until>?)))
		  OR (scope='session' AND session<>'' AND session=? AND tool_key<>'' AND tool_key=?))
		ORDER BY created DESC, rowid DESC LIMIT 1`, risk, category, taskID, thread, now, session, toolKey))
	if errors.Is(err, sql.ErrNoRows) {
		return g, false, nil
	}
	return g, err == nil, err
}

// Grants returns the grants that are in force (all when active is false),
// newest first.
func (s *Store) Grants(active bool, now int64) ([]Grant, error) {
	q := `SELECT ` + grantCols + ` FROM grants`
	var args []any
	if active {
		q += ` WHERE revoked=0 AND (until=0 OR until>?)`
		args = append(args, now)
	}
	rows, err := s.db.Query(q+` ORDER BY created DESC, rowid DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// RevokeGrant ends a grant. It reports whether the grant was in force.
func (s *Store) RevokeGrant(id string) (bool, error) {
	res, err := s.db.Exec(`UPDATE grants SET revoked=? WHERE id=? AND revoked=0`, Now(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RevokeSessionGrants ends the grants for the rest of a session (when the
// session ends).
func (s *Store) RevokeSessionGrants(session string) error {
	if session == "" {
		return nil
	}
	_, err := s.db.Exec(`UPDATE grants SET revoked=? WHERE kind='scope' AND scope='session' AND session=? AND revoked=0`, Now(), session)
	return err
}

// RevokeTaskGrants ends the grants of a task (when it ends).
func (s *Store) RevokeTaskGrants(taskID string) error {
	_, err := s.db.Exec(`UPDATE grants SET revoked=? WHERE task_id=? AND revoked=0`, Now(), taskID)
	return err
}

// ------------------------------------------------------------- routing

// Routing returns the stored routing policy (JSON), or "" when none is
// stored.
func (s *Store) Routing() string {
	var v string
	s.db.QueryRow(`SELECT v FROM routing WHERE k='policy'`).Scan(&v)
	return v
}

// SetRouting stores the routing policy (JSON).
func (s *Store) SetRouting(v string) error {
	_, err := s.db.Exec(`INSERT INTO routing (k, v, updated) VALUES ('policy',?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v, updated=excluded.updated`, v, Now())
	return err
}

// ------------------------------------------------------------- retention

// Retention names what Prune removes: content (messages, decided
// requests, ended tasks with their messages, the upstreams' messages)
// older than ContentBefore, the audit trail and grants that ended before
// AuditBefore, settled deliveries created before SettledBefore and
// deliveries a device never fetched created before PullBefore. A zero
// time removes nothing of its kind.
type Retention struct {
	ContentBefore int64
	AuditBefore   int64
	SettledBefore int64
	PullBefore    int64
}

// Pruned counts what Prune removed. Files are voice files of removed
// tasks, for the caller to delete.
type Pruned struct {
	Messages, Asks, Tasks, Remote, Deliveries, Audit, Grants, Sessions int64
	Files                                                              []string
}

// Prune removes what is older than the retention allows.
func (s *Store) Prune(r Retention) (Pruned, error) {
	var p Pruned
	exec := func(n *int64, q string, args ...any) error {
		res, err := s.db.Exec(q, args...)
		if err != nil {
			return err
		}
		k, _ := res.RowsAffected()
		*n += k
		return nil
	}
	if r.ContentBefore > 0 {
		ended := `state IN ('done','failed','cancelled') AND updated < ?`
		rows, err := s.db.Query(`SELECT voice FROM task WHERE voice<>'' AND `+ended, r.ContentBefore)
		if err != nil {
			return p, err
		}
		for rows.Next() {
			var f string
			rows.Scan(&f)
			p.Files = append(p.Files, f)
		}
		rows.Close()
		var inputs int64
		for _, step := range []struct {
			n *int64
			q string
		}{
			{&p.Messages, `DELETE FROM message WHERE received < ?`},
			{&p.Asks, `DELETE FROM ask WHERE state<>'waiting' AND created < ?`},
			{&inputs, `DELETE FROM task_input WHERE task_id IN (SELECT id FROM task WHERE ` + ended + `)`},
			{&p.Remote, `DELETE FROM remote WHERE updated < ?`},
			{&p.Remote, `DELETE FROM remote_task WHERE updated < ?`},
		} {
			if err := exec(step.n, step.q, r.ContentBefore); err != nil {
				return p, err
			}
		}
		if err := exec(&p.Tasks, `DELETE FROM task WHERE `+ended, r.ContentBefore); err != nil {
			return p, err
		}
		// The plans of tasks that are gone, and the marks of agent sessions
		// that ended before the retention.
		var kv int64
		if err := exec(&kv, `DELETE FROM kv WHERE k LIKE 'plan:%' AND substr(k, 6) NOT IN (SELECT id FROM task)`); err != nil {
			return p, err
		}
		if err := exec(&kv, `DELETE FROM kv WHERE k LIKE 'session-ended:%' AND CAST(v AS INTEGER) < ?`, r.ContentBefore); err != nil {
			return p, err
		}
		// Sessions not updated within the retention, with their transcript
		// index, unless a turn of theirs is still open.
		old := `SELECT id FROM session WHERE updated < ? AND id NOT IN (SELECT session FROM task WHERE session<>'' AND state IN ('open','claimed'))`
		for _, t := range []string{"tx_part", "tx_entry", "tx_key", "tx_removed"} {
			if err := exec(&kv, `DELETE FROM `+t+` WHERE session IN (`+old+`)`, r.ContentBefore); err != nil {
				return p, err
			}
		}
		if err := exec(&p.Sessions, `DELETE FROM session WHERE id IN (`+old+`)`, r.ContentBefore); err != nil {
			return p, err
		}
		// Delegations that ended before the retention.
		if err := exec(&kv, `DELETE FROM delegation WHERE state NOT IN ('sent','accepted') AND updated < ?`, r.ContentBefore); err != nil {
			return p, err
		}
	}
	if r.AuditBefore > 0 {
		if err := exec(&p.Audit, `DELETE FROM audit WHERE at < ?`, r.AuditBefore); err != nil {
			return p, err
		}
		if err := exec(&p.Grants, `DELETE FROM grants WHERE (revoked>0 AND revoked < ?) OR (revoked=0 AND until>0 AND until < ?)`, r.AuditBefore, r.AuditBefore); err != nil {
			return p, err
		}
	}
	if r.SettledBefore > 0 {
		if err := exec(&p.Deliveries, `DELETE FROM outbox WHERE state IN ('done','failed','cancelled') AND created < ?`, r.SettledBefore); err != nil {
			return p, err
		}
		s.db.Exec(`DELETE FROM pair WHERE used=1 AND expires < ?`, r.SettledBefore)
	}
	if r.PullBefore > 0 {
		if err := exec(&p.Deliveries, `DELETE FROM outbox WHERE state IN ('pull','pulled') AND created < ?`, r.PullBefore); err != nil {
			return p, err
		}
	}
	return p, nil
}

// TaskMessages returns the stored messages about a task: those that name
// it in reply_to and the message that submitted it, oldest first.
func (s *Store) TaskMessages(taskID string, limit int) ([]Message, error) {
	rows, err := s.db.Query(`SELECT peer, dir, received, body, ack FROM message WHERE id=? OR json_extract(body, '$.reply_to')=?
		ORDER BY received DESC, rowid DESC LIMIT ?`, taskID, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var body string
		if err := rows.Scan(&m.Peer, &m.Dir, &m.Received, &body, &m.Ack); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(body), &m.Msg)
		out = append(out, m)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// ------------------------------------------------------------- pairing

// OpenPair stores a pairing window, replacing any earlier one.
func (s *Store) OpenPair(code string, expires int64) error {
	if _, err := s.db.Exec(`DELETE FROM pair`); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO pair (code, expires) VALUES (?,?)`, code, expires)
	return err
}

// PairWindow returns the open window: its code, expiry and tries.
func (s *Store) PairWindow() (code string, expires int64, tries int, ok bool) {
	err := s.db.QueryRow(`SELECT code, expires, tries FROM pair WHERE used=0`).Scan(&code, &expires, &tries)
	return code, expires, tries, err == nil
}

func (s *Store) PairTry() { s.db.Exec(`UPDATE pair SET tries=tries+1`) }

func (s *Store) ClosePair() { s.db.Exec(`UPDATE pair SET used=1`) }

// ------------------------------------------------------------- audit, kv

func (s *Store) Audit(ref, event string, detail any) {
	b, _ := json.Marshal(detail)
	s.db.Exec(`INSERT INTO audit (at, ref, event, detail) VALUES (?,?,?,?)`, Now(), ref, event, string(b))
}

// AuditTrail returns the latest entries of the audit trail, newest first,
// each as "event ref detail".
func (s *Store) AuditTrail(limit int) ([]string, error) {
	rows, err := s.db.Query(`SELECT event, ref, detail FROM audit ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e, r, d string
		if err := rows.Scan(&e, &r, &d); err != nil {
			return nil, err
		}
		out = append(out, e+" "+r+" "+d)
	}
	return out, rows.Err()
}

func (s *Store) Get(k string) string {
	var v string
	s.db.QueryRow(`SELECT v FROM kv WHERE k=?`, k).Scan(&v)
	return v
}

func (s *Store) Set(k, v string) {
	s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
}

// Delete removes a key.
func (s *Store) Delete(k string) { s.db.Exec(`DELETE FROM kv WHERE k=?`, k) }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ------------------------------------------------------------- queries

// MessagesBefore returns up to limit messages of a thread (all threads when
// empty) received before `before` (0: the newest), oldest first.
func (s *Store) MessagesBefore(thread string, before int64, limit int) ([]Message, error) {
	if before <= 0 {
		before = 1 << 62
	}
	q := `SELECT peer, dir, received, body, ack FROM message WHERE received < ?`
	args := []any{before}
	if thread != "" {
		q += ` AND thread = ?`
		args = append(args, thread)
	}
	q += ` ORDER BY received DESC, rowid DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var body string
		if err := rows.Scan(&m.Peer, &m.Dir, &m.Received, &body, &m.Ack); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(body), &m.Msg)
		out = append(out, m)
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// MessageByID returns the first stored message with an id (in either
// direction, from any peer).
func (s *Store) MessageByID(id string) (Message, bool, error) {
	var m Message
	var body string
	err := s.db.QueryRow(`SELECT peer, dir, received, body, ack FROM message WHERE id=? ORDER BY received LIMIT 1`, id).
		Scan(&m.Peer, &m.Dir, &m.Received, &body, &m.Ack)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	if err != nil {
		return m, false, err
	}
	json.Unmarshal([]byte(body), &m.Msg)
	return m, true, nil
}

// ThreadInfo summarises one thread.
type ThreadInfo struct {
	Thread string `json:"thread"`
	LastAt int64  `json:"last_at"`
}

// Threads returns the threads with messages, the most recent first.
func (s *Store) Threads(limit int) ([]ThreadInfo, error) {
	rows, err := s.db.Query(`SELECT thread, MAX(received) AS last FROM message GROUP BY thread ORDER BY last DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ThreadInfo
	for rows.Next() {
		var t ThreadInfo
		if err := rows.Scan(&t.Thread, &t.LastAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// OpenTasks returns the tasks that have not ended, oldest first.
func (s *Store) OpenTasks() ([]Task, error) {
	rows, err := s.db.Query(`SELECT ` + taskCols + ` FROM task WHERE state IN ('open','claimed') ORDER BY created ASC LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------- upstream Inboxes

// Upstream is an Inbox whose device group this machine belongs to (as a
// desktop): its asks, notices and results arrive here for the panel, and
// its tasks are mirrored. Peer marks an Inbox of another person, whose
// owner gave this machine a collaborator grant; AllowedByUs records that
// this Inbox put it on the node's allow list (and removes it with it).
type Upstream struct {
	AID         string `json:"aid"`
	Name        string `json:"name"`
	Added       int64  `json:"added"`
	Peer        bool   `json:"peer,omitempty"`
	AllowedByUs bool   `json:"allowed_by_us,omitempty"`
}

const upstreamCols = `aid, name, added, peer, allowed_by_us`

func scanUpstream(r scanner) (Upstream, error) {
	var u Upstream
	var peer, allowed int
	err := r.Scan(&u.AID, &u.Name, &u.Added, &peer, &allowed)
	u.Peer, u.AllowedByUs = peer != 0, allowed != 0
	return u, err
}

// PutUpstream records an upstream, or renames it and updates its kind. The
// mark that the Inbox allowed it is kept once set.
func (s *Store) PutUpstream(u Upstream) error {
	_, err := s.db.Exec(`INSERT INTO upstream (aid, name, added, peer, allowed_by_us) VALUES (?,?,?,?,?)
		ON CONFLICT(aid) DO UPDATE SET name=excluded.name, peer=excluded.peer, allowed_by_us=MAX(upstream.allowed_by_us, excluded.allowed_by_us)`,
		u.AID, u.Name, Now(), b2i(u.Peer), b2i(u.AllowedByUs))
	return err
}

// RemoveUpstream forgets an upstream with its mirror: its requests,
// messages and tasks, and what waits to be sent to it.
func (s *Store) RemoveUpstream(aid string) error {
	for _, q := range []string{`DELETE FROM upstream WHERE aid=?`, `DELETE FROM remote WHERE inbox=?`, `DELETE FROM remote_task WHERE inbox=?`,
		`UPDATE outbox SET state='cancelled' WHERE device=? AND state IN ('pending','sent')`} {
		if _, err := s.db.Exec(q, aid); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Upstream(aid string) (Upstream, bool, error) {
	u, err := scanUpstream(s.db.QueryRow(`SELECT `+upstreamCols+` FROM upstream WHERE aid=?`, aid))
	if errors.Is(err, sql.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

func (s *Store) Upstreams() ([]Upstream, error) {
	rows, err := s.db.Query(`SELECT ` + upstreamCols + ` FROM upstream ORDER BY added`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Upstream{}
	for rows.Next() {
		u, err := scanUpstream(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Remote is a message from an upstream Inbox: an ask (state waiting,
// answering, answered, closed, expired), a notice, text, result or status
// (state new), or a message this machine sent it (state sent, then
// delivered, refused or failed). TaskID is the upstream's task the message
// belongs to.
type Remote struct {
	ID       string           `json:"id"`
	Inbox    string           `json:"inbox"`
	Kind     string           `json:"kind"`
	Msg      contract.Message `json:"message"`
	State    string           `json:"state"`
	Received int64            `json:"received"`
	Updated  int64            `json:"updated"`
	Verdict  string           `json:"verdict,omitempty"` // JSON: the Inbox's acknowledgement of our answer, or the close
	TaskID   string           `json:"task_id,omitempty"`
}

// remoteTask is the task of the upstream a message belongs to: the one it
// replies to, except for a close or an answer, which reply to a request.
func remoteTask(m contract.Message) string {
	if m.Kind == contract.KindClose || m.Kind == contract.KindAnswer {
		return ""
	}
	return m.ReplyTo
}

// PutRemote stores a message from an upstream; a repeated one is ignored.
func (s *Store) PutRemote(inbox string, m contract.Message, state string) (bool, error) {
	body, _ := json.Marshal(m)
	res, err := s.db.Exec(`INSERT OR IGNORE INTO remote (id, inbox, kind, body, state, received, updated, task_id) VALUES (?,?,?,?,?,?,?,?)`,
		m.ID, inbox, m.Kind, string(body), state, Now(), Now(), remoteTask(m))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) SetRemote(inbox, id, state, verdict string) error {
	_, err := s.db.Exec(`UPDATE remote SET state=?, verdict=?, updated=? WHERE id=? AND inbox=?`, state, verdict, Now(), id, inbox)
	return err
}

const remoteCols = `id, inbox, kind, body, state, received, updated, verdict, task_id`

func scanRemote(r scanner) (Remote, error) {
	var x Remote
	var body string
	if err := r.Scan(&x.ID, &x.Inbox, &x.Kind, &body, &x.State, &x.Received, &x.Updated, &x.Verdict, &x.TaskID); err != nil {
		return x, err
	}
	json.Unmarshal([]byte(body), &x.Msg)
	return x, nil
}

func (s *Store) Remote(inbox, id string) (Remote, bool, error) {
	x, err := scanRemote(s.db.QueryRow(`SELECT `+remoteCols+` FROM remote WHERE id=? AND inbox=?`, id, inbox))
	if errors.Is(err, sql.ErrNoRows) {
		return x, false, nil
	}
	return x, err == nil, err
}

// Remotes returns messages from upstreams: asks in the given states, or
// (kind "") the other kinds, newest first.
func (s *Store) Remotes(ask bool, states []string, limit int) ([]Remote, error) {
	q := `SELECT ` + remoteCols + ` FROM remote WHERE `
	args := []any{}
	if ask {
		q += `kind='ask'`
		if len(states) > 0 {
			q += ` AND state IN (?` + strings.Repeat(",?", len(states)-1) + `)`
			for _, st := range states {
				args = append(args, st)
			}
		}
	} else {
		q += `kind<>'ask' AND kind<>'close'`
	}
	q += ` ORDER BY received DESC LIMIT ?`
	args = append(args, limit)
	return s.remotes(q, args...)
}

func (s *Store) remotes(q string, args ...any) ([]Remote, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Remote
	for rows.Next() {
		x, err := scanRemote(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// RemoteTaskMessages returns the messages of an upstream's task, oldest
// first: its requests, texts in both directions, result and latest status.
func (s *Store) RemoteTaskMessages(inbox, taskID string, limit int) ([]Remote, error) {
	out, err := s.remotes(`SELECT `+remoteCols+` FROM remote WHERE inbox=? AND task_id=? ORDER BY received DESC, rowid DESC LIMIT ?`, inbox, taskID, limit)
	slices.Reverse(out)
	return out, err
}

// ------------------------------------------------------------- mirrored tasks

// RemoteTask is a task of an upstream Inbox as this machine knows it from
// the messages the upstream sent and from its answers to queries.
type RemoteTask struct {
	Inbox    string           `json:"inbox"`
	ID       string           `json:"id"`
	Thread   string           `json:"thread,omitempty"`
	Title    string           `json:"title,omitempty"`
	App      string           `json:"app,omitempty"`
	Agent    string           `json:"agent,omitempty"`
	From     string           `json:"from,omitempty"` // the device that submitted it
	Host     string           `json:"host,omitempty"` // the upstream's name, as the task object gives it
	After    string           `json:"after,omitempty"`
	State    string           `json:"state"` // queued, running, waiting, done, failed, cancelled
	Progress *contract.Status `json:"progress,omitempty"`
	Result   string           `json:"result,omitempty"`
	Started  int64            `json:"started,omitempty"`
	Created  int64            `json:"created"` // when this machine first heard of it
	Updated  int64            `json:"updated"`
}

// Ended reports whether the task has ended.
func (t RemoteTask) Ended() bool {
	return t.State == "done" || t.State == "failed" || t.State == "cancelled"
}

// PutRemoteTask records what a message or a query told about a task of an
// upstream. Empty fields keep what is known; an ended task stays ended.
func (s *Store) PutRemoteTask(t RemoteTask) error {
	var progress string
	if t.Progress != nil {
		b, _ := json.Marshal(t.Progress)
		progress = string(b)
	}
	state := t.State
	if state == "" {
		state = "running"
	}
	keep := func(col string) string {
		return col + `=CASE WHEN excluded.` + col + `<>'' THEN excluded.` + col + ` ELSE remote_task.` + col + ` END`
	}
	_, err := s.db.Exec(`INSERT INTO remote_task (inbox, id, thread, title, app, agent, origin, host, after, state, progress, result, started, created, updated)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(inbox, id) DO UPDATE SET `+strings.Join([]string{keep("thread"), keep("title"), keep("app"), keep("agent"), keep("origin"),
		keep("host"), keep("after"), keep("progress"), keep("result")}, ", ")+`,
		  state=CASE WHEN remote_task.state IN ('done','failed','cancelled') OR ?='' THEN remote_task.state ELSE excluded.state END,
		  started=CASE WHEN excluded.started>0 THEN excluded.started ELSE remote_task.started END,
		  updated=excluded.updated`,
		t.Inbox, t.ID, t.Thread, t.Title, t.App, t.Agent, t.From, t.Host, t.After, state, progress, t.Result, t.Started, Now(), Now(), t.State)
	return err
}

const remoteTaskCols = `inbox, id, thread, title, app, agent, origin, host, after, state, progress, result, started, created, updated`

func scanRemoteTask(r scanner) (RemoteTask, error) {
	var t RemoteTask
	var progress string
	err := r.Scan(&t.Inbox, &t.ID, &t.Thread, &t.Title, &t.App, &t.Agent, &t.From, &t.Host, &t.After, &t.State, &progress, &t.Result,
		&t.Started, &t.Created, &t.Updated)
	if progress != "" {
		var st contract.Status
		if json.Unmarshal([]byte(progress), &st) == nil {
			t.Progress = &st
		}
	}
	return t, err
}

// RemoteTask returns a mirrored task.
func (s *Store) RemoteTask(inbox, id string) (RemoteTask, bool, error) {
	t, err := scanRemoteTask(s.db.QueryRow(`SELECT `+remoteTaskCols+` FROM remote_task WHERE inbox=? AND id=?`, inbox, id))
	if errors.Is(err, sql.ErrNoRows) {
		return t, false, nil
	}
	return t, err == nil, err
}

// RemoteTasks returns mirrored tasks of one upstream (all when inbox is
// empty) in a state (open, ended, all) updated at or after since, the most
// recently updated first.
func (s *Store) RemoteTasks(inbox, state string, since int64, limit int) ([]RemoteTask, error) {
	q := `SELECT ` + remoteTaskCols + ` FROM remote_task WHERE updated >= ?`
	args := []any{since}
	if inbox != "" {
		q += ` AND inbox=?`
		args = append(args, inbox)
	}
	switch state {
	case "ended":
		q += ` AND state IN ('done','failed','cancelled')`
	case "all":
	default:
		q += ` AND state NOT IN ('done','failed','cancelled')`
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(q+` ORDER BY updated DESC, rowid DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteTask{}
	for rows.Next() {
		t, err := scanRemoteTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// OpenRemoteAsks returns the ids of an upstream's requests about a task
// that wait for an answer here.
func (s *Store) OpenRemoteAsks(inbox, taskID string) []string {
	rows, err := s.db.Query(`SELECT id FROM remote WHERE inbox=? AND task_id=? AND kind='ask' AND state IN ('waiting','answering') ORDER BY received`, inbox, taskID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		out = append(out, id)
	}
	return out
}

// RecentOut returns this Inbox's latest outgoing messages of some kinds,
// newest first.
func (s *Store) RecentOut(kinds []string, limit int) ([]Message, error) {
	q := `SELECT peer, dir, received, body, ack FROM message WHERE dir='out' AND kind IN (?` + strings.Repeat(",?", len(kinds)-1) + `) ORDER BY received DESC LIMIT ?`
	args := []any{}
	for _, k := range kinds {
		args = append(args, k)
	}
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var body string
		if err := rows.Scan(&m.Peer, &m.Dir, &m.Received, &body, &m.Ack); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(body), &m.Msg)
		out = append(out, m)
	}
	return out, rows.Err()
}

// ReplaceRemote stores a message from an upstream in place of an earlier
// one with the same id (a task's latest status).
func (s *Store) ReplaceRemote(inbox string, m contract.Message) error {
	body, _ := json.Marshal(m)
	_, err := s.db.Exec(`INSERT INTO remote (id, inbox, kind, body, state, received, updated, task_id) VALUES (?,?,?,?,'new',?,?,?)
		ON CONFLICT(id, inbox) DO UPDATE SET body=excluded.body, received=excluded.received, updated=excluded.updated`, m.ID, inbox, m.Kind, string(body), Now(), Now(), remoteTask(m))
	return err
}
