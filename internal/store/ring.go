package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// This file keeps the feature ring (ANet Inbox 0.4.1): a phone's ring
// declaration and the queue of rings to post to its push relay.

// Ring is a phone's ring declaration. The secret never leaves the store
// except to derive the keys of a ring; it is not part of any record a
// device, a reply, the audit trail or a log shows.
type Ring struct {
	Device     string
	Secret     [32]byte
	URL        string
	Seq        int64
	Tag        string
	State      string // armed, unknown_ring, unsupported, error: what the relay last reported
	StateAt    int64
	DeclaredAt int64 // valid only while at least the device's hello_at
}

// RingEntry is one ring queued for a phone. Body is the unsealed ring body;
// each attempt seals it anew. State is due (to be posted when DueAt comes,
// in order per device), check (presence is evaluated when DueAt comes: a
// request made while the owner was present, or held by quiet hours), sent,
// dropped or skipped. Wake: the ring replaced the content-free wake of its
// copy, which is sent when the ring ends without being accepted.
type RingEntry struct {
	ID        int64
	Device    string
	Msg       string // the message the ring announces (with Device unique)
	Kind      string // done, failed, ask, attention, close
	Group     string // the group of the collapse value
	Ref       string // ask, close: the request; attention: what the per-task limit counts; otherwise the task
	Body      []byte
	LastInput int64 // the owner's last input at the terminal (Unix seconds); 0 unknown; -1 a headless run
	State     string
	DueAt     int64
	Deadline  int64
	Tries     int
	Wake      bool
	Created   int64
}

// Final reports whether an entry has ended.
func (e RingEntry) Final() bool {
	return e.State == RingSent || e.State == RingDropped || e.State == RingSkipped
}

// States of a ring entry.
const (
	RingDue     = "due"
	RingCheck   = "check"
	RingSent    = "sent"
	RingDropped = "dropped"
	RingSkipped = "skipped"
)

func ringSeqKey(aid string) string { return "ring-seq:" + aid }

// PutRing stores a phone's declaration (replacing the one before) as
// armed, declared now; the highest seq the device ever declared is kept
// even after the declaration is deleted.
func (s *Store) PutRing(r Ring) error {
	t := Now()
	if _, err := s.db.Exec(`INSERT INTO ring (device, secret, url, seq, tag, state, state_at, declared_at) VALUES (?,?,?,?,?,'armed',?,?)
		ON CONFLICT(device) DO UPDATE SET secret=excluded.secret, url=excluded.url, seq=excluded.seq, tag=excluded.tag,
		  state='armed', state_at=excluded.state_at, declared_at=excluded.declared_at`,
		r.Device, r.Secret[:], r.URL, r.Seq, r.Tag, t, t); err != nil {
		return err
	}
	if r.Seq > s.highSeq(r.Device) {
		s.Set(ringSeqKey(r.Device), strconv.FormatInt(r.Seq, 10))
	}
	return nil
}

func (s *Store) highSeq(aid string) int64 {
	n, _ := strconv.ParseInt(s.Get(ringSeqKey(aid)), 10, 64)
	return n
}

// RingSeq is the highest seq the device declared (0 for none): a new
// declaration must exceed it.
func (s *Store) RingSeq(aid string) int64 {
	n := s.highSeq(aid)
	if r, ok, _ := s.Ring(aid); ok && r.Seq > n {
		n = r.Seq
	}
	return n
}

const ringCols = `device, secret, url, seq, tag, state, state_at, declared_at`

func scanRing(r scanner) (Ring, error) {
	var x Ring
	var secret []byte
	if err := r.Scan(&x.Device, &secret, &x.URL, &x.Seq, &x.Tag, &x.State, &x.StateAt, &x.DeclaredAt); err != nil {
		return x, err
	}
	copy(x.Secret[:], secret)
	return x, nil
}

// Ring returns a device's declaration, valid or not.
func (s *Store) Ring(aid string) (Ring, bool, error) {
	r, err := scanRing(s.db.QueryRow(`SELECT `+ringCols+` FROM ring WHERE device=?`, aid))
	if errors.Is(err, sql.ErrNoRows) {
		return Ring{}, false, nil
	}
	return r, err == nil, err
}

// Rings returns every declaration by device.
func (s *Store) Rings() (map[string]Ring, error) {
	rows, err := s.db.Query(`SELECT ` + ringCols + ` FROM ring`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Ring{}
	for rows.Next() {
		r, err := scanRing(rows)
		if err != nil {
			return nil, err
		}
		out[r.Device] = r
	}
	return out, rows.Err()
}

// DeleteRing deletes a device's declaration.
func (s *Store) DeleteRing(aid string) error {
	_, err := s.db.Exec(`DELETE FROM ring WHERE device=?`, aid)
	return err
}

// TouchRing keeps a declaration valid across a hello that leaves it in
// place (a stale seq, or a registrar's hello for the device).
func (s *Store) TouchRing(aid string) error {
	_, err := s.db.Exec(`UPDATE ring SET declared_at=MAX(declared_at, ?) WHERE device=?`, Now(), aid)
	return err
}

// SetRingState records what the relay reported for a device's rings.
func (s *Store) SetRingState(aid, state string) error {
	_, err := s.db.Exec(`UPDATE ring SET state=?, state_at=? WHERE device=?`, state, Now(), aid)
	return err
}

// forgetRings deletes what the store keeps of a device's rings (it left
// the group).
func (s *Store) forgetRings(aid string) error {
	if _, err := s.db.Exec(`DELETE FROM ringq WHERE device=?`, aid); err != nil {
		return err
	}
	s.Delete(ringSeqKey(aid))
	return s.DeleteRing(aid)
}

// QueueRing queues a ring; it returns false when one for the same device
// and message is already queued.
func (s *Store) QueueRing(e RingEntry) (bool, error) {
	if e.Created == 0 {
		e.Created = Now()
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO ringq (device, msg, kind, grp, ref, body, last_input, state, due_at, deadline, tries, wake, created)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.Device, e.Msg, e.Kind, e.Group, e.Ref, e.Body, e.LastInput, e.State, e.DueAt, e.Deadline, e.Tries, b2i(e.Wake), e.Created)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

const ringqCols = `id, device, msg, kind, grp, ref, body, last_input, state, due_at, deadline, tries, wake, created`

func scanRingEntry(r scanner) (RingEntry, error) {
	var e RingEntry
	var wake int
	err := r.Scan(&e.ID, &e.Device, &e.Msg, &e.Kind, &e.Group, &e.Ref, &e.Body, &e.LastInput, &e.State, &e.DueAt, &e.Deadline, &e.Tries, &wake, &e.Created)
	e.Wake = wake != 0
	return e, err
}

func (s *Store) ringEntries(q string, args ...any) ([]RingEntry, error) {
	rows, err := s.db.Query(`SELECT `+ringqCols+` FROM ringq WHERE `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RingEntry
	for rows.Next() {
		e, err := scanRingEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RingEntry returns one entry.
func (s *Store) RingEntry(id int64) (RingEntry, bool, error) {
	es, err := s.ringEntries(`id=?`, id)
	if err != nil || len(es) == 0 {
		return RingEntry{}, false, err
	}
	return es[0], true, nil
}

// RingDevices returns the devices with a ring to handle at now, oldest
// work first: the oldest entry due of a device whose time has come, or an
// entry to check.
func (s *Store) RingDevices(now int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT device, MIN(id) FROM (
		  SELECT device, id FROM ringq q WHERE state='due' AND due_at<=?
		    AND id=(SELECT MIN(id) FROM ringq WHERE device=q.device AND state='due')
		  UNION ALL SELECT device, id FROM ringq WHERE state='check' AND due_at<=?)
		GROUP BY device ORDER BY MIN(id)`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		var id int64
		if err := rows.Scan(&d, &id); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DueRings returns, for each device, its oldest entry due at now (entries
// of one device are posted in order, so a later one waits for it); oldest
// first.
func (s *Store) DueRings(now int64) ([]RingEntry, error) {
	return s.ringEntries(`state='due' AND due_at<=? AND id=(SELECT MIN(id) FROM ringq r WHERE r.device=ringq.device AND r.state='due') ORDER BY id`, now)
}

// CheckRings returns a device's entries to check at now, oldest first.
func (s *Store) CheckRings(device string, now int64) ([]RingEntry, error) {
	return s.ringEntries(`device=? AND state='check' AND due_at<=? ORDER BY id`, device, now)
}

// HeadRing returns a device's oldest entry in state due, whatever its time.
func (s *Store) HeadRing(device string) (RingEntry, bool, error) {
	es, err := s.ringEntries(`device=? AND state='due' ORDER BY id LIMIT 1`, device)
	if err != nil || len(es) == 0 {
		return RingEntry{}, false, err
	}
	return es[0], true, nil
}

// OpenRings returns a device's entries that have not ended (all devices
// when device is ""), oldest first.
func (s *Store) OpenRings(device string) ([]RingEntry, error) {
	if device == "" {
		return s.ringEntries(`state IN ('due','check') ORDER BY id`)
	}
	return s.ringEntries(`device=? AND state IN ('due','check') ORDER BY id`, device)
}

// RingsOf returns the entries of a kind about ref in the given states.
func (s *Store) RingsOf(kind, ref string, states ...string) ([]RingEntry, error) {
	q := `kind=? AND ref=?`
	args := []any{kind, ref}
	if len(states) > 0 {
		q += ` AND state IN (?` + strings.Repeat(",?", len(states)-1) + `)`
		for _, st := range states {
			args = append(args, st)
		}
	}
	return s.ringEntries(q+` ORDER BY id`, args...)
}

// DeviceRings returns a device's entries of a kind in the given states.
func (s *Store) DeviceRings(device, kind string, states ...string) ([]RingEntry, error) {
	q := `device=? AND kind=?`
	args := []any{device, kind}
	if len(states) > 0 {
		q += ` AND state IN (?` + strings.Repeat(",?", len(states)-1) + `)`
		for _, st := range states {
			args = append(args, st)
		}
	}
	return s.ringEntries(q+` ORDER BY id`, args...)
}

// RingsSent returns the devices whose ring of the request ref was
// accepted by their relay.
func (s *Store) RingsSent(ref string) ([]string, error) {
	es, err := s.RingsOf("ask", ref, RingSent)
	var out []string
	for _, e := range es {
		out = append(out, e.Device)
	}
	return out, err
}

// UpdateRing writes the state (due or check), time, attempts and wake mark
// of an entry still open; it reports false when the entry had already
// ended, which it leaves as it is.
func (s *Store) UpdateRing(e RingEntry) (bool, error) {
	res, err := s.db.Exec(`UPDATE ringq SET state=?, due_at=?, tries=?, wake=? WHERE id=? AND state IN ('due','check')`, e.State, e.DueAt, e.Tries, b2i(e.Wake), e.ID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// EndRing ends an open entry like FinishRing and returns its wake mark as
// stored when it ended.
func (s *Store) EndRing(id int64, state string) (ended, wake bool, err error) {
	var w int
	err = s.db.QueryRow(`UPDATE ringq SET state=? WHERE id=? AND state IN ('due','check') RETURNING wake`, state, id).Scan(&w)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, w != 0, nil
}

// FinishRing ends an entry (sent, dropped, skipped); it reports false when
// the entry had already ended.
func (s *Store) FinishRing(id int64, state string) (bool, error) {
	res, err := s.db.Exec(`UPDATE ringq SET state=? WHERE id=? AND state IN ('due','check')`, state, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetRingEntryState sets an entry's state whatever it was.
func (s *Store) SetRingEntryState(id int64, state string) error {
	_, err := s.db.Exec(`UPDATE ringq SET state=? WHERE id=?`, state, id)
	return err
}

// CountRings counts a device's rings queued at or after since, of any kind
// but except.
func (s *Store) CountRings(device string, since int64, except string) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM ringq WHERE device=? AND created>=? AND kind<>?`, device, since, except).Scan(&n)
	return n
}

// CountRingsRef counts a device's rings of a kind about ref queued at or
// after since.
func (s *Store) CountRingsRef(device, kind, ref string, since int64) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM ringq WHERE device=? AND kind=? AND ref=? AND created>=?`, device, kind, ref, since).Scan(&n)
	return n
}

// RingCounts counts the entries kept by state.
func (s *Store) RingCounts() map[string]int {
	out := map[string]int{}
	rows, err := s.db.Query(`SELECT state, COUNT(*) FROM ringq GROUP BY state`)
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

// PruneRings deletes the entries that ended and were queued before before.
func (s *Store) PruneRings(before int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM ringq WHERE state IN ('sent','dropped','skipped') AND created<?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
