// Package store keeps the Inbox's state in one SQLite database: the owner's
// device group, messages, asks, tasks, the delivery queue per device, the
// pairing window and an audit trail of every arbitration.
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
	return &Store{db: db}, nil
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
	_, err := s.db.Exec(`INSERT INTO device (aid, kind, name, features, limits, max_risk, added, via, allowed_by_us)
		VALUES (?,?,?,?,?,?,?,?,?)
		ON CONFLICT(aid) DO UPDATE SET kind=excluded.kind, name=excluded.name, features=excluded.features,
		  limits=excluded.limits, max_risk=excluded.max_risk, via=excluded.via,
		  allowed_by_us=MAX(device.allowed_by_us, excluded.allowed_by_us)`,
		d.AID, d.Kind, d.Name, string(f), string(l), d.MaxRisk, d.Added, d.Via, b2i(d.AllowedByUs))
	return err
}

func (s *Store) Devices() ([]Device, error) {
	rows, err := s.db.Query(`SELECT aid, kind, name, features, limits, max_risk, added, via, allowed_by_us, last_seen FROM device ORDER BY added`)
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
	row := s.db.QueryRow(`SELECT aid, kind, name, features, limits, max_risk, added, via, allowed_by_us, last_seen FROM device WHERE aid=?`, aid)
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
	return err
}

func (s *Store) TouchDevice(aid string) {
	s.db.Exec(`UPDATE device SET last_seen=? WHERE aid=?`, Now(), aid)
}

type scanner interface{ Scan(...any) error }

func scanDevice(r scanner) (Device, error) {
	var d Device
	var f, l string
	var allowed int
	if err := r.Scan(&d.AID, &d.Kind, &d.Name, &f, &l, &d.MaxRisk, &d.Added, &d.Via, &allowed, &d.LastSeen); err != nil {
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
}

func (s *Store) PutAsk(a Ask) error {
	body, _ := json.Marshal(a.Msg)
	_, err := s.db.Exec(`INSERT INTO ask (id, thread, task_id, agent, body, risk, expires, created, state, source) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		a.Msg.ID, a.Msg.Thread, a.TaskID, a.Msg.Agent, string(body), a.Msg.Ask.Risk, a.Msg.Ask.Expires, Now(), a.State, a.Source)
	return err
}

const askCols = `body, task_id, state, choice, scope, until, by_aid, by_name, decided, source, answer_text`

func scanAsk(r scanner) (Ask, error) {
	var a Ask
	var body string
	var choice sql.NullInt64
	if err := r.Scan(&body, &a.TaskID, &a.State, &choice, &a.Scope, &a.Until, &a.ByAID, &a.ByName, &a.Decided, &a.Source, &a.AnswerText); err != nil {
		return a, err
	}
	json.Unmarshal([]byte(body), &a.Msg)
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
	State  string
	Choice *int
	Scope  string
	Until  int64
	ByAID  string
	ByName string
	Text   string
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
	if _, err := tx.Exec(`UPDATE ask SET state=?, choice=?, scope=?, until=?, by_aid=?, by_name=?, decided=?, answer_text=? WHERE id=? AND state='waiting'`,
		d.State, choice, d.Scope, d.Until, d.ByAID, d.ByName, Now(), d.Text, id); err != nil {
		return a, false, err
	}
	if err := tx.Commit(); err != nil {
		return a, false, err
	}
	a.State, a.Choice, a.Scope, a.Until, a.ByAID, a.ByName, a.Decided, a.AnswerText = d.State, d.Choice, d.Scope, d.Until, d.ByAID, d.ByName, Now(), d.Text
	return a, true, nil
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

// Task is work an owner device gave to an agent on this machine.
type Task struct {
	ID      string `json:"id"`
	Thread  string `json:"thread"`
	From    string `json:"from"`
	Text    string `json:"text"`
	Voice   string `json:"voice,omitempty"` // file of the voice attachment
	State   string `json:"state"`           // open, claimed, done, failed, cancelled
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	Result  string `json:"result,omitempty"`
}

func (s *Store) PutTask(t Task) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO task (id, thread, from_aid, text, voice, state, created, updated) VALUES (?,?,?,?,?,?,?,?)`,
		t.ID, t.Thread, t.From, t.Text, t.Voice, t.State, Now(), Now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

const taskCols = `id, thread, from_aid, text, voice, state, created, updated, result`

func scanTask(r scanner) (Task, error) {
	var t Task
	err := r.Scan(&t.ID, &t.Thread, &t.From, &t.Text, &t.Voice, &t.State, &t.Created, &t.Updated, &t.Result)
	return t, err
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
// as claimed and returns it.
func (s *Store) ClaimTask(thread string) (Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Task{}, false, err
	}
	defer tx.Rollback()
	q := `SELECT ` + taskCols + ` FROM task WHERE state='open'`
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
	_, err := s.db.Exec(`INSERT OR IGNORE INTO task_input (task_id, msg_id, text, at) VALUES (?,?,?,?)`, taskID, msgID, text, Now())
	return err
}

// TakeTaskInput returns the follow-ups of a task not yet taken, oldest first.
func (s *Store) TakeTaskInput(taskID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT msg_id, text FROM task_input WHERE task_id=? AND taken=0 ORDER BY at`, taskID)
	if err != nil {
		return nil, err
	}
	var ids, texts []string
	for rows.Next() {
		var id, text string
		rows.Scan(&id, &text)
		ids, texts = append(ids, id), append(texts, text)
	}
	rows.Close()
	for _, id := range ids {
		s.db.Exec(`UPDATE task_input SET taken=1 WHERE task_id=? AND msg_id=?`, taskID, id)
	}
	return texts, nil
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
	NextAt   int64
	State    string // pending, sent, done, failed, cancelled
	A2ATask  string
	SentAt   int64
	Ack      string
	Error    string
}

func (s *Store) Enqueue(d Delivery) error {
	_, err := s.db.Exec(`INSERT INTO outbox (device, msg_id, kind, ref, body, file, next_at, state, created) VALUES (?,?,?,?,?,?,?,?,?)`,
		d.Device, d.MsgID, d.Kind, d.Ref, string(d.Body), d.File, Now(), "pending", Now())
	return err
}

const deliveryCols = `seq, device, msg_id, kind, ref, body, file, attempts, next_at, state, a2a_task, sent_at, ack, error`

func scanDelivery(r scanner) (Delivery, error) {
	var d Delivery
	var body string
	err := r.Scan(&d.Seq, &d.Device, &d.MsgID, &d.Kind, &d.Ref, &body, &d.File, &d.Attempts, &d.NextAt, &d.State, &d.A2ATask, &d.SentAt, &d.Ack, &d.Error)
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

// DeliveriesFor returns the deliveries of a message id.
func (s *Store) DeliveriesFor(msgID string) ([]Delivery, error) {
	return s.deliveries(`msg_id=? ORDER BY seq`, msgID)
}

func (s *Store) MarkSent(seq int64, a2aTask string) error {
	_, err := s.db.Exec(`UPDATE outbox SET state='sent', a2a_task=?, sent_at=?, attempts=attempts+1 WHERE seq=?`, a2aTask, Now(), seq)
	return err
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
// to the node yet, and returns the devices that already have it.
func (s *Store) CancelPending(ref string) ([]string, error) {
	if _, err := s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE ref=? AND kind=? AND state='pending'`, ref, contract.KindAsk); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT DISTINCT device FROM outbox WHERE ref=? AND kind=? AND state IN ('sent','done')`, ref, contract.KindAsk)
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

func (s *Store) Get(k string) string {
	var v string
	s.db.QueryRow(`SELECT v FROM kv WHERE k=?`, k).Scan(&v)
	return v
}

func (s *Store) Set(k, v string) {
	s.db.Exec(`INSERT INTO kv (k, v) VALUES (?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
}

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
// desktop): its asks, notices and results arrive here for the panel.
type Upstream struct {
	AID   string `json:"aid"`
	Name  string `json:"name"`
	Added int64  `json:"added"`
}

func (s *Store) PutUpstream(u Upstream) error {
	_, err := s.db.Exec(`INSERT INTO upstream (aid, name, added) VALUES (?,?,?) ON CONFLICT(aid) DO UPDATE SET name=excluded.name`, u.AID, u.Name, Now())
	return err
}

func (s *Store) RemoveUpstream(aid string) error {
	_, err := s.db.Exec(`DELETE FROM upstream WHERE aid=?`, aid)
	return err
}

func (s *Store) Upstream(aid string) (Upstream, bool, error) {
	var u Upstream
	err := s.db.QueryRow(`SELECT aid, name, added FROM upstream WHERE aid=?`, aid).Scan(&u.AID, &u.Name, &u.Added)
	if errors.Is(err, sql.ErrNoRows) {
		return u, false, nil
	}
	return u, err == nil, err
}

func (s *Store) Upstreams() ([]Upstream, error) {
	rows, err := s.db.Query(`SELECT aid, name, added FROM upstream ORDER BY added`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Upstream{}
	for rows.Next() {
		var u Upstream
		if err := rows.Scan(&u.AID, &u.Name, &u.Added); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Remote is a message from an upstream Inbox: an ask (state waiting,
// answering, answered, closed) or a notice, result or status (state new).
type Remote struct {
	ID       string           `json:"id"`
	Inbox    string           `json:"inbox"`
	Kind     string           `json:"kind"`
	Msg      contract.Message `json:"message"`
	State    string           `json:"state"`
	Received int64            `json:"received"`
	Updated  int64            `json:"updated"`
	Verdict  string           `json:"verdict,omitempty"` // JSON: the Inbox's acknowledgement of our answer, or the close
}

// PutRemote stores a message from an upstream; a repeated one is ignored.
func (s *Store) PutRemote(inbox string, m contract.Message, state string) (bool, error) {
	body, _ := json.Marshal(m)
	res, err := s.db.Exec(`INSERT OR IGNORE INTO remote (id, inbox, kind, body, state, received, updated) VALUES (?,?,?,?,?,?,?)`,
		m.ID, inbox, m.Kind, string(body), state, Now(), Now())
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

const remoteCols = `id, inbox, kind, body, state, received, updated, verdict`

func scanRemote(r scanner) (Remote, error) {
	var x Remote
	var body string
	if err := r.Scan(&x.ID, &x.Inbox, &x.Kind, &body, &x.State, &x.Received, &x.Updated, &x.Verdict); err != nil {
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
	_, err := s.db.Exec(`INSERT INTO remote (id, inbox, kind, body, state, received, updated) VALUES (?,?,?,?,'new',?,?)
		ON CONFLICT(id, inbox) DO UPDATE SET body=excluded.body, received=excluded.received, updated=excluded.updated`, m.ID, inbox, m.Kind, string(body), Now(), Now())
	return err
}
