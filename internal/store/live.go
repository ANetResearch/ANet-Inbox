package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base32"
	"errors"
	"strconv"
	"strings"
)

// This file keeps what contract 1.3 adds to sessions: the cursor of each
// session (its epoch and revision) and of the list of sessions, the
// tombstones of removed entries, the transcripts a publisher (ANet One)
// stores here, subtasks, tasks routed to an application, and the subtasks
// this Inbox delegated to the owner's other computers.

var epochEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// NewEpoch returns a new epoch: "e" and 8 random base32 characters.
func NewEpoch() string {
	b := make([]byte, 5)
	rand.Read(b)
	return "e" + epochEncoding.EncodeToString(b)
}

const (
	listRevKey   = "sessions:rev"
	listEpochKey = "sessions:epoch"
	delegRevKey  = "delegations:rev"
)

// bumpList raises the revision of the list of sessions.
func bumpList(x execer) error {
	_, err := x.Exec(`INSERT INTO kv (k, v) VALUES (?, '1') ON CONFLICT(k) DO UPDATE SET v=CAST(CAST(v AS INTEGER)+1 AS TEXT)`, listRevKey)
	return err
}

// ListCursor returns the cursor of the list of sessions: the Inbox's
// epoch (made at first use) and the revision of the latest change of any
// session.
func (s *Store) ListCursor() (string, int64) {
	epoch := s.Get(listEpochKey)
	if epoch == "" {
		epoch = NewEpoch()
		s.db.Exec(`INSERT OR IGNORE INTO kv (k, v) VALUES (?, ?)`, listEpochKey, epoch)
		epoch = s.Get(listEpochKey)
	}
	rev, _ := strconv.ParseInt(s.Get(listRevKey), 10, 64)
	return epoch, rev
}

// BumpSession records a change of a session that is not an entry of its
// transcript (a turn, a request, the latest tool, the state a publisher
// reports) and returns the session's new revision; 0 when there is no
// such session.
func (s *Store) BumpSession(id string) int64 {
	var rev int64
	err := s.db.QueryRow(`UPDATE session SET rev=rev+1, epoch=CASE WHEN epoch='' THEN ? ELSE epoch END WHERE id=? RETURNING rev`, NewEpoch(), id).Scan(&rev)
	if err != nil {
		return 0
	}
	bumpList(s.db)
	return rev
}

// ResetCursors gives every session a new epoch and raises its floor to its
// new revision, so that every device's cursor is answered with reset and
// the newest page: for a change that alters how every entry reads (the
// switch redact). It returns the number of sessions.
func (s *Store) ResetCursors() (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id FROM session`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE session SET epoch=?, rev=rev+1, rev_floor=rev+1 WHERE id=?`, NewEpoch(), id); err != nil {
			return 0, err
		}
	}
	if err := bumpList(tx); err != nil {
		return 0, err
	}
	return len(ids), tx.Commit()
}

// SessionCursor returns the cursor of a session: its epoch (made at first
// use), its revision and the oldest revision after which removals are
// still known.
func (s *Store) SessionCursor(id string) (epoch string, rev, floor int64, ok bool) {
	s.db.Exec(`UPDATE session SET epoch=? WHERE id=? AND epoch=''`, NewEpoch(), id)
	err := s.db.QueryRow(`SELECT epoch, rev, rev_floor FROM session WHERE id=?`, id).Scan(&epoch, &rev, &floor)
	return epoch, rev, floor, err == nil
}

// Change is an entry of a transcript that changed after a revision: added
// or changed in place, or removed.
type Change struct {
	Seq     int64
	Rev     int64
	Removed bool
}

// Changes returns the changes of a session's transcript after since, in
// the order of their revisions, at most limit, and whether more follow.
func (s *Store) Changes(session string, since int64, limit int) ([]Change, bool, error) {
	rows, err := s.db.Query(`SELECT seq, rev, 0 FROM tx_entry WHERE session=? AND rev>?
		UNION ALL SELECT seq, rev, 1 FROM tx_removed WHERE session=? AND rev>?
		ORDER BY 2 LIMIT ?`, session, since, session, since, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []Change
	for rows.Next() {
		var c Change
		var removed int
		if err := rows.Scan(&c.Seq, &c.Rev, &removed); err != nil {
			return nil, false, err
		}
		c.Removed = removed != 0
		out = append(out, c)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, rows.Err()
}

// EntriesBySeq returns the entries of a session's index with the given
// numbers, in order of seq, with their parts.
func (s *Store) EntriesBySeq(session string, seqs []int64) ([]IndexEntry, error) {
	if len(seqs) == 0 {
		return nil, nil
	}
	args := []any{session}
	for _, q := range seqs {
		args = append(args, q)
	}
	out, err := s.scanEntries(`SELECT `+entryCols+` FROM tx_entry WHERE session=? AND seq IN (?`+strings.Repeat(",?", len(seqs)-1)+`) ORDER BY seq`, args...)
	if err != nil {
		return nil, err
	}
	return s.withParts(session, out)
}

// PruneRemoved forgets the tombstones of entries removed before a time,
// and raises each session's floor to the newest revision forgotten, so
// that an older cursor is answered with reset.
func (s *Store) PruneRemoved(before int64) (int64, error) {
	if _, err := s.db.Exec(`UPDATE session SET rev_floor=MAX(rev_floor, (SELECT MAX(r.rev) FROM tx_removed r WHERE r.session=session.id AND r.at < ?))
		WHERE id IN (SELECT session FROM tx_removed WHERE at < ?)`, before, before); err != nil {
		return 0, err
	}
	res, err := s.db.Exec(`DELETE FROM tx_removed WHERE at < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ------------------------------------------------------------- published transcripts

// PubEntry is an entry a publisher stores: the compact entry and its
// detail as JSON, and the publisher's own revision of it (0: none), so
// that a repeated publication changes nothing.
type PubEntry struct {
	Seq    int64
	Role   string
	Turn   int
	Sub    bool
	State  string
	Body   string
	Detail string
	SrcRev int64
}

// PutPubSession creates or updates a published session: everything but
// the transcript and the cursor.
func (s *Store) PutPubSession(x Session) error {
	t := Now()
	if x.Started == 0 {
		x.Started = t
	}
	_, err := s.db.Exec(`INSERT INTO session (id, source, source_ref, app, thread, agent, title, label, parent, state, outcome, started, updated, seen, ended, last_task, delegated, epoch)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET thread=excluded.thread, agent=excluded.agent, outcome=excluded.outcome,
		  title=CASE WHEN excluded.title<>'' THEN excluded.title ELSE session.title END,
		  label=CASE WHEN excluded.label<>'' THEN excluded.label ELSE session.label END,
		  parent=excluded.parent, state=excluded.state, updated=excluded.updated, seen=excluded.seen, ended=excluded.ended,
		  last_task=CASE WHEN excluded.last_task<>'' THEN excluded.last_task ELSE session.last_task END,
		  delegated=MAX(session.delegated, excluded.delegated)`,
		x.ID, x.Source, x.SourceRef, x.App, x.Thread, x.Agent, x.Title, x.Label, x.Parent, x.State, x.Outcome, x.Started, t, t, x.Ended, x.LastTask, b2i(x.Delegated), NewEpoch())
	return err
}

// SetSessionDelegated marks a session as running a task delegated from
// another computer.
func (s *Store) SetSessionDelegated(id string) error {
	_, err := s.db.Exec(`UPDATE session SET delegated=1 WHERE id=?`, id)
	return err
}

// ResetPublished starts the published transcript of a session again with
// the publisher's epoch pub: its entries and tombstones are dropped, the
// session gets a new epoch, and older cursors are answered with reset.
func (s *Store) ResetPublished(id, pub string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := resetPublished(tx, id, pub); err != nil {
		return err
	}
	return tx.Commit()
}

func resetPublished(tx *sql.Tx, id, pub string) error {
	for _, t := range []string{"tx_entry", "tx_removed", "tx_part", "tx_key"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE session=?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE session SET epoch=?, rev=rev+1, rev_floor=rev+1, pub_epoch=? WHERE id=?`, NewEpoch(), pub, id); err != nil {
		return err
	}
	return bumpList(tx)
}

// PublishEntries stores the entries a publisher sent for a session and
// the numbers it removed, each change with the session's next revision.
// An entry whose publisher revision is not newer than the one stored, or
// whose content is the same, changes nothing. It returns the session's
// revision and the number of changes.
func (s *Store) PublishEntries(id string, put []PubEntry, removed []int64) (int64, int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	var rev int64
	if err := tx.QueryRow(`SELECT rev FROM session WHERE id=?`, id).Scan(&rev); err != nil {
		return 0, 0, err
	}
	start := rev
	for _, e := range put {
		var srcRev int64
		var body, detail string
		err := tx.QueryRow(`SELECT src_rev, body, detail FROM tx_entry WHERE session=? AND seq=?`, id, e.Seq).Scan(&srcRev, &body, &detail)
		switch {
		case err == nil:
			if (e.SrcRev > 0 && srcRev >= e.SrcRev) || (body == e.Body && detail == e.Detail) {
				continue
			}
		case errors.Is(err, sql.ErrNoRows):
		default:
			return 0, 0, err
		}
		rev++
		if _, err := tx.Exec(`INSERT INTO tx_entry (session, seq, role, turn, sub, state, rev, body, detail, src_rev) VALUES (?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(session, seq) DO UPDATE SET role=excluded.role, turn=excluded.turn, sub=excluded.sub, state=excluded.state,
			  rev=excluded.rev, body=excluded.body, detail=excluded.detail, src_rev=excluded.src_rev`,
			id, e.Seq, e.Role, e.Turn, b2i(e.Sub), e.State, rev, e.Body, e.Detail, e.SrcRev); err != nil {
			return 0, 0, err
		}
		if _, err := tx.Exec(`DELETE FROM tx_removed WHERE session=? AND seq=?`, id, e.Seq); err != nil {
			return 0, 0, err
		}
	}
	for _, seq := range removed {
		res, err := tx.Exec(`DELETE FROM tx_entry WHERE session=? AND seq=?`, id, seq)
		if err != nil {
			return 0, 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		rev++
		if _, err := tx.Exec(`INSERT INTO tx_removed (session, seq, rev, at) VALUES (?,?,?,?) ON CONFLICT(session, seq) DO UPDATE SET rev=excluded.rev, at=excluded.at`,
			id, seq, rev, Now()); err != nil {
			return 0, 0, err
		}
	}
	if rev == start {
		return rev, 0, tx.Commit()
	}
	if _, err := tx.Exec(`UPDATE session SET rev=?, updated=? WHERE id=?`, rev, Now(), id); err != nil {
		return 0, 0, err
	}
	if err := bumpList(tx); err != nil {
		return 0, 0, err
	}
	return rev, int(rev - start), tx.Commit()
}

// HasEntries reports whether a session's transcript holds any entry.
func (s *Store) HasEntries(id string) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM tx_entry WHERE session=? LIMIT 1)`, id).Scan(&n)
	return n > 0
}

// DropPublished removes every transcript a publisher (source) stored
// here, and returns the number of sessions whose copy it removed. Their
// publisher must send them in full again.
func (s *Store) DropPublished(source string) (int, error) {
	rows, err := s.db.Query(`SELECT id FROM session WHERE source=? AND (pub_epoch<>'' OR id IN (SELECT session FROM tx_entry))`, source)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := s.ResetPublished(id, ""); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// DeleteSession removes a session with its transcript; its turns stay as
// tasks without a session.
func (s *Store) DeleteSession(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, t := range []string{"tx_entry", "tx_removed", "tx_part", "tx_key"} {
		if _, err := tx.Exec(`DELETE FROM `+t+` WHERE session=?`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE task SET session='', turn=0 WHERE session=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE session SET parent='' WHERE parent=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM session WHERE id=?`, id); err != nil {
		return err
	}
	if err := bumpList(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ------------------------------------------------------------- subtasks

// SessionChildren returns the sessions whose parent is a session.
func (s *Store) SessionChildren(parent string) ([]Session, error) {
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM session WHERE parent=? ORDER BY started, rowid LIMIT 200`, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SetTaskLink records the session a task is a turn of, and its global
// reference.
func (s *Store) SetTaskLink(id, session, ref string, turn int) error {
	_, err := s.db.Exec(`UPDATE task SET session=?, ref=?, turn=CASE WHEN ?>0 THEN ? ELSE turn END, updated=? WHERE id=?`, session, ref, turn, turn, Now(), id)
	return err
}

// SetTaskParent records the task a task is a subtask of.
func (s *Store) SetTaskParent(id, parent, ref string) error {
	_, err := s.db.Exec(`UPDATE task SET parent=?, ref=CASE WHEN ?<>'' THEN ? ELSE ref END WHERE id=?`, parent, ref, ref, id)
	return err
}

// ClaimRouted marks the oldest open task routed to an application as
// claimed and returns it.
func (s *Store) ClaimRouted(route string) (Task, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Task{}, false, err
	}
	defer tx.Rollback()
	t, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM task WHERE state='open' AND route=? ORDER BY created ASC, rowid ASC LIMIT 1`, route))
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

// RouteOpen gives the tasks still open for a route to another one ("" for
// the Inbox's agents) and returns how many.
func (s *Store) RouteOpen(from, to string) (int64, error) {
	res, err := s.db.Exec(`UPDATE task SET route=? WHERE state='open' AND route=?`, to, from)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// OpenFrom counts the tasks of a source from a caller that have not ended.
func (s *Store) OpenFrom(source, from string) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM task WHERE source=? AND from_aid=? AND state IN ('open','claimed')`, source, from).Scan(&n)
	return n
}

// ------------------------------------------------------------- delegations

// Delegation is a subtask this Inbox gave another of the owner's
// computers (task.op "delegate"). States: sent (not yet accepted),
// accepted, refused, done, failed, cancelled, unstarted (not accepted
// within a day).
type Delegation struct {
	ID            string `json:"id"`     // the id of the message, which the other computer's task takes
	Target        string `json:"target"` // the AID of the other computer's Inbox
	Title         string `json:"title"`
	BriefHash     string `json:"brief_hash"`
	Project       string `json:"project,omitempty"`
	Role          string `json:"role,omitempty"`
	Notify        bool   `json:"notify"`
	ParentTask    string `json:"parent_task,omitempty"`
	ParentSession string `json:"parent_session,omitempty"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	RemoteTask    string `json:"remote_task,omitempty"`
	Step          string `json:"step,omitempty"`
	Result        string `json:"result,omitempty"`
	Body          string `json:"-"` // the message, to send it again
	Created       int64  `json:"created"`
	Updated       int64  `json:"updated"`
	Rev           int64  `json:"rev"`
}

// Ended reports whether a delegation has an outcome.
func (d Delegation) Ended() bool {
	switch d.State {
	case "sent", "accepted":
		return false
	}
	return true
}

const delegCols = `id, target, title, brief_hash, project, role, notify, parent_task, parent_session, state, reason, remote_task, step, result, body, created, updated, rev`

func scanDelegation(r scanner) (Delegation, error) {
	var d Delegation
	var notify int
	err := r.Scan(&d.ID, &d.Target, &d.Title, &d.BriefHash, &d.Project, &d.Role, &notify, &d.ParentTask, &d.ParentSession,
		&d.State, &d.Reason, &d.RemoteTask, &d.Step, &d.Result, &d.Body, &d.Created, &d.Updated, &d.Rev)
	d.Notify = notify != 0
	return d, err
}

func nextDelegRev(x interface {
	QueryRow(string, ...any) *sql.Row
}) (int64, error) {
	var v string
	err := x.QueryRow(`INSERT INTO kv (k, v) VALUES (?, '1') ON CONFLICT(k) DO UPDATE SET v=CAST(CAST(v AS INTEGER)+1 AS TEXT) RETURNING v`, delegRevKey).Scan(&v)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

// PutDelegation records a new delegation; false when its id is known.
func (s *Store) PutDelegation(d Delegation) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rev, err := nextDelegRev(tx)
	if err != nil {
		return false, err
	}
	t := Now()
	res, err := tx.Exec(`INSERT OR IGNORE INTO delegation (`+delegCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.Target, d.Title, d.BriefHash, d.Project, d.Role, b2i(d.Notify), d.ParentTask, d.ParentSession,
		d.State, d.Reason, d.RemoteTask, d.Step, d.Result, d.Body, t, t, rev)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	return true, tx.Commit()
}

// Delegation returns a delegation.
func (s *Store) Delegation(id string) (Delegation, bool, error) {
	d, err := scanDelegation(s.db.QueryRow(`SELECT `+delegCols+` FROM delegation WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, false, nil
	}
	return d, err == nil, err
}

// UpdateDelegation changes a delegation with fn in one transaction and
// gives it the next revision, unless fn reports no change. It returns the
// delegation as stored.
func (s *Store) UpdateDelegation(id string, fn func(d *Delegation) bool) (Delegation, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return Delegation{}, false, err
	}
	defer tx.Rollback()
	d, err := scanDelegation(tx.QueryRow(`SELECT `+delegCols+` FROM delegation WHERE id=?`, id))
	if err != nil {
		return d, false, err
	}
	if !fn(&d) {
		return d, false, nil
	}
	rev, err := nextDelegRev(tx)
	if err != nil {
		return d, false, err
	}
	d.Rev, d.Updated = rev, Now()
	// The message, with the brief, is kept only to be sent again while the
	// delegation waits to be accepted: once it leaves sent, it is dropped,
	// with the body of the settled queue entry that carried it.
	if _, err := tx.Exec(`UPDATE delegation SET state=?, reason=?, remote_task=?, step=?, result=?, updated=?, rev=?,
		body=CASE WHEN ?='sent' THEN body ELSE '' END WHERE id=?`,
		d.State, d.Reason, d.RemoteTask, d.Step, d.Result, d.Updated, d.Rev, d.State, id); err != nil {
		return d, false, err
	}
	if d.State != "sent" {
		d.Body = ""
		if _, err := tx.Exec(`UPDATE outbox SET body='' WHERE msg_id=? AND device=? AND kind='task' AND state IN ('done','failed','cancelled')`, id, d.Target); err != nil {
			return d, false, err
		}
	}
	return d, true, tx.Commit()
}

// Delegations returns the delegations changed after the revision since, in
// order of revision, at most limit, and whether more follow.
func (s *Store) Delegations(since int64, limit int) ([]Delegation, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return s.delegations(`rev>? ORDER BY rev LIMIT ?`, limit, since, limit+1)
}

// DelegationsOf returns the delegations of a parent session.
func (s *Store) DelegationsOf(parentSession string) ([]Delegation, error) {
	out, _, err := s.delegations(`parent_session=? ORDER BY created LIMIT 200`, 200, parentSession)
	return out, err
}

// StaleDelegations returns the delegations sent before a time that the
// other computer has not accepted.
func (s *Store) StaleDelegations(before int64) ([]Delegation, error) {
	out, _, err := s.delegations(`state='sent' AND created < ? ORDER BY created LIMIT 100`, 100, before)
	return out, err
}

// DelegationRev is the revision of the latest change of any delegation.
func (s *Store) DelegationRev() int64 {
	rev, _ := strconv.ParseInt(s.Get(delegRevKey), 10, 64)
	return rev
}

func (s *Store) delegations(where string, limit int, args ...any) ([]Delegation, bool, error) {
	rows, err := s.db.Query(`SELECT `+delegCols+` FROM delegation WHERE `+where, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Delegation{}
	for rows.Next() {
		d, err := scanDelegation(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, d)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, rows.Err()
}

// CancelDelivery withdraws a message to a device that has not been handed
// over yet.
func (s *Store) CancelDelivery(msgID, device string) error {
	_, err := s.db.Exec(`UPDATE outbox SET state='cancelled' WHERE msg_id=? AND device=? AND state='pending'`, msgID, device)
	return err
}
