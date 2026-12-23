package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// This file keeps agent sessions (contract 1.2): one row per session of an
// agent whose hooks report to the Inbox, with what the queries sessions
// and session show, and the index of the session's transcript. The index
// says where each compact entry is in the agent's own transcript file
// (byte offsets, the agent's record ids); the content stays in that file
// and is read only when a device asks for it.

// Session is an agent session.
type Session struct {
	ID         string `json:"id"`        // the session key (contract.SessionPrefix ...)
	Source     string `json:"source"`    // hook:claude
	SourceRef  string `json:"-"`         // the hash of the agent's session id that the session's tasks carry
	AgentRef   string `json:"-"`         // the agent's own session id: to resume the session; never sent
	App        string `json:"app"`       // claude-code
	Thread     string `json:"thread"`    // claude:<directory>
	Agent      string `json:"agent"`     // the agent's name
	Cwd        string `json:"-"`         // the working directory; never sent (its base name is)
	Title      string `json:"title"`     // the first line of the first owner prompt, masked
	Summary    string `json:"summary"`   // the agent's own title of the session, masked
	Transcript string `json:"-"`         // the path of the agent's transcript; never sent
	Started    int64  `json:"started"`   // the first event
	Updated    int64  `json:"updated"`   // the latest change
	Seen       int64  `json:"seen"`      // the latest hook event
	Ended      int64  `json:"ended"`     // the agent ended the session (0: it has not)
	Turns      int    `json:"turns"`     // turns recorded
	LastTask   string `json:"last_task"` // the latest turn
	Activity   string `json:"activity"`  // the latest tool the agent ran, "Name: label", masked
	ActivityAt int64  `json:"activity_at"`
	Headless   bool   `json:"headless"`

	// The transcript index: the next byte to read, the next entry number,
	// the turn of the latest prompt read, and the identity of the file read.
	TxOff  int64  `json:"-"`
	TxSeq  int64  `json:"-"`
	TxTurn int    `json:"-"`
	TxFile string `json:"-"`

	// Contract 1.3: the cursor, the parent session, the label shown
	// instead of the working directory's name, whether the session runs a
	// task delegated from another computer, the publisher's epoch of a
	// published transcript (ANet One), and the state the publisher reports.
	Epoch     string `json:"-"`
	Rev       int64  `json:"-"`
	RevFloor  int64  `json:"-"` // removals at or below this revision are no longer known
	Parent    string `json:"-"`
	Label     string `json:"-"`
	Delegated bool   `json:"-"`
	PubEpoch  string `json:"-"`
	State     string `json:"-"`
	Outcome   string `json:"-"` // of an idle or ended published session: done, failed or cancelled ("": unknown)
}

const sessionCols = `id, source, source_ref, agent_ref, app, thread, agent, cwd, title, summary, transcript,
	started, updated, seen, ended, turns, last_task, activity, activity_at, headless, tx_off, tx_seq, tx_turn, tx_file,
	epoch, rev, rev_floor, parent, label, delegated, pub_epoch, state, outcome`

func scanSession(r scanner) (Session, error) {
	var x Session
	var headless, delegated int
	err := r.Scan(&x.ID, &x.Source, &x.SourceRef, &x.AgentRef, &x.App, &x.Thread, &x.Agent, &x.Cwd, &x.Title, &x.Summary, &x.Transcript,
		&x.Started, &x.Updated, &x.Seen, &x.Ended, &x.Turns, &x.LastTask, &x.Activity, &x.ActivityAt, &headless, &x.TxOff, &x.TxSeq, &x.TxTurn, &x.TxFile,
		&x.Epoch, &x.Rev, &x.RevFloor, &x.Parent, &x.Label, &delegated, &x.PubEpoch, &x.State, &x.Outcome)
	x.Headless, x.Delegated = headless != 0, delegated != 0
	return x, err
}

// TouchSession records a hook event of a session: it creates the session,
// or updates what the event names (fields left empty stay as they are),
// and the time of the latest event.
func (s *Store) TouchSession(x Session) error {
	t := Now()
	_, err := s.db.Exec(`INSERT INTO session (id, source, source_ref, agent_ref, app, thread, agent, cwd, transcript, started, updated, seen, headless)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		  agent_ref=CASE WHEN excluded.agent_ref<>'' THEN excluded.agent_ref ELSE session.agent_ref END,
		  thread=CASE WHEN excluded.thread<>'' THEN excluded.thread ELSE session.thread END,
		  agent=CASE WHEN excluded.agent<>'' THEN excluded.agent ELSE session.agent END,
		  cwd=CASE WHEN excluded.cwd<>'' THEN excluded.cwd ELSE session.cwd END,
		  transcript=CASE WHEN excluded.transcript<>'' THEN excluded.transcript ELSE session.transcript END,
		  headless=excluded.headless, updated=excluded.updated, seen=excluded.seen`,
		x.ID, x.Source, x.SourceRef, x.AgentRef, x.App, x.Thread, x.Agent, x.Cwd, x.Transcript, t, t, t, b2i(x.Headless))
	return err
}

// Session returns a session.
func (s *Store) Session(id string) (Session, bool, error) {
	x, err := scanSession(s.db.QueryRow(`SELECT `+sessionCols+` FROM session WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return x, false, nil
	}
	return x, err == nil, err
}

// NextTurn counts a new turn of a session and returns its number.
func (s *Store) NextTurn(id string) (int, error) {
	var n int
	err := s.db.QueryRow(`UPDATE session SET turns=turns+1, updated=?, ended=0 WHERE id=? RETURNING turns`, Now(), id).Scan(&n)
	return n, err
}

// SetSessionTurn records the latest turn of a session, and its title when
// the session has none.
func (s *Store) SetSessionTurn(id, task, title string) error {
	_, err := s.db.Exec(`UPDATE session SET last_task=?, title=CASE WHEN title='' THEN ? ELSE title END, updated=? WHERE id=?`, task, title, Now(), id)
	return err
}

// SetSessionSummary records the agent's own title of a session.
func (s *Store) SetSessionSummary(id, summary string) error {
	_, err := s.db.Exec(`UPDATE session SET summary=? WHERE id=?`, summary, id)
	return err
}

// EndSession records that the agent ended a session.
func (s *Store) EndSession(id string) error {
	_, err := s.db.Exec(`UPDATE session SET ended=?, updated=? WHERE id=?`, Now(), Now(), id)
	return err
}

// SetActivity records the latest tool the agent of a session ran.
func (s *Store) SetActivity(id, activity string) error {
	_, err := s.db.Exec(`UPDATE session SET activity=?, activity_at=?, updated=? WHERE id=?`, activity, Now(), Now(), id)
	return err
}

// SessionFilter selects sessions for Sessions.
type SessionFilter struct {
	State string // open (a turn or a request is open), recent (updated at or after Recent), all
	Since int64  // updated at or after
	// Recent is the start of "recent".
	Recent int64
	Limit  int
	Roots  bool // only sessions without a parent (1.3)
}

// Sessions returns sessions, the most recently updated first, and whether
// more match.
func (s *Store) Sessions(f SessionFilter) ([]Session, bool, error) {
	where := `updated >= ?`
	args := []any{f.Since}
	if f.Roots {
		where += ` AND parent=''`
	}
	switch f.State {
	case "open":
		where += ` AND (id IN (SELECT session FROM task WHERE session<>'' AND state IN ('open','claimed'))
			OR id IN (SELECT t.session FROM ask a JOIN task t ON a.task_id=t.id WHERE a.state='waiting' AND t.session<>''))`
	case "all":
	default:
		where += ` AND updated >= ?`
		args = append(args, f.Recent)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+sessionCols+` FROM session WHERE `+where+` ORDER BY updated DESC, rowid DESC LIMIT ?`, append(args, limit+1)...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, x)
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, rows.Err()
}

// SessionTurns returns the turns of a session numbered below before (0:
// from the newest), newest first, and whether older ones exist.
func (s *Store) SessionTurns(id string, before, limit int) ([]Task, bool, error) {
	if before <= 0 {
		before = 1 << 30
	}
	ts, err := s.tasks(`session=? AND turn<? ORDER BY turn DESC, created DESC, rowid DESC LIMIT ?`, id, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	more := len(ts) > limit
	if more {
		ts = ts[:limit]
	}
	return ts, more, nil
}

// OpenSessionAsks returns the open requests of a session's turns.
func (s *Store) OpenSessionAsks(id string) ([]string, error) {
	rows, err := s.db.Query(`SELECT a.id FROM ask a JOIN task t ON a.task_id=t.id WHERE t.session=? AND a.state='waiting' ORDER BY a.created`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AddTaskStep records a milestone of a task, unless it repeats the last
// one; a task keeps its latest max milestones.
func (s *Store) AddTaskStep(id string, st Step, max int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRow(`SELECT steps FROM task WHERE id=?`, id).Scan(&raw); err != nil {
		return err
	}
	var steps []Step
	if raw != "" {
		json.Unmarshal([]byte(raw), &steps)
	}
	if n := len(steps); n > 0 && steps[n-1].Step == st.Step && steps[n-1].N == st.N && steps[n-1].Of == st.Of {
		return nil
	}
	steps = append(steps, st)
	if len(steps) > max {
		steps = steps[len(steps)-max:]
	}
	b, _ := json.Marshal(steps)
	if _, err := tx.Exec(`UPDATE task SET steps=? WHERE id=?`, string(b), id); err != nil {
		return err
	}
	return tx.Commit()
}

// TurnOfPrompt returns the number of the turn of a session that the agent's
// prompt id started.
func (s *Store) TurnOfPrompt(session, promptID string) (int, bool) {
	if promptID == "" {
		return 0, false
	}
	var n int
	if err := s.db.QueryRow(`SELECT turn FROM task WHERE session=? AND prompt_id=? ORDER BY turn LIMIT 1`, session, promptID).Scan(&n); err != nil {
		return 0, false
	}
	return n, true
}

// TurnNear returns the first turn of a session numbered above after that
// started within slack seconds of at.
func (s *Store) TurnNear(session string, at int64, after int, slack int64) (int, bool) {
	var n int
	err := s.db.QueryRow(`SELECT turn FROM task WHERE session=? AND turn>? AND created BETWEEN ? AND ? ORDER BY turn LIMIT 1`,
		session, after, at-slack, at+slack).Scan(&n)
	return n, err == nil
}

// ------------------------------------------------------------- transcript index

// IndexEntry is an entry of a transcript index: its number, role, turn,
// whether a subagent made it, and the state of a tool call.
type IndexEntry struct {
	Seq   int64
	Role  string
	Turn  int
	Sub   bool
	State string
	Parts []IndexPart

	// Contract 1.3: the revision of the entry's latest change, and for an
	// entry a publisher stored (ANet One) its compact entry and detail as
	// JSON.
	Rev    int64
	Body   string
	Detail string
}

// IndexPart is where part of an entry is in the transcript file: the
// record at Off (Len bytes) and the block Blk of its content (-1: the
// record as a whole). Part 0 holds the entry, part 1 a tool call's result.
type IndexPart struct {
	Part int
	Off  int64
	Len  int64
	Blk  int
}

// Index is a transaction on the transcript index of one session.
type Index struct {
	tx      *sql.Tx
	session string
	rev     int64  // the session's revision, raised by every change
	epoch   string // set when the index is read again from the start
}

// touch stamps a change of an entry with the next revision.
func (ix *Index) touch(seq int64) error {
	ix.rev++
	_, err := ix.tx.Exec(`UPDATE tx_entry SET rev=? WHERE session=? AND seq=?`, ix.rev, ix.session, seq)
	return err
}

// Key returns the entry a key names (a record, a message or a tool call of
// the agent).
func (ix *Index) Key(key string) (int64, bool) {
	var seq int64
	if err := ix.tx.QueryRow(`SELECT seq FROM tx_key WHERE session=? AND key=?`, ix.session, key).Scan(&seq); err != nil {
		return 0, false
	}
	return seq, true
}

// PutKey records a key.
func (ix *Index) PutKey(key string, seq int64) error {
	_, err := ix.tx.Exec(`INSERT INTO tx_key (session, key, seq) VALUES (?,?,?) ON CONFLICT(session, key) DO UPDATE SET seq=excluded.seq`, ix.session, key, seq)
	return err
}

// AddEntry records a new entry.
func (ix *Index) AddEntry(e IndexEntry) error {
	_, err := ix.tx.Exec(`INSERT OR IGNORE INTO tx_entry (session, seq, role, turn, sub, state) VALUES (?,?,?,?,?,?)`,
		ix.session, e.Seq, e.Role, e.Turn, b2i(e.Sub), e.State)
	if err != nil {
		return err
	}
	return ix.touch(e.Seq)
}

// AddPart records where part of an entry is: a new entry's first part, or
// a change in place (more text of a reply, a tool call's result).
func (ix *Index) AddPart(seq int64, p IndexPart) error {
	_, err := ix.tx.Exec(`INSERT INTO tx_part (session, seq, part, off, len, blk) VALUES (?,?,?,?,?,?)`, ix.session, seq, p.Part, p.Off, p.Len, p.Blk)
	if err != nil {
		return err
	}
	return ix.touch(seq)
}

// SetState records the state of a tool call.
func (ix *Index) SetState(seq int64, state string) error {
	_, err := ix.tx.Exec(`UPDATE tx_entry SET state=? WHERE session=? AND seq=?`, state, ix.session, seq)
	if err != nil {
		return err
	}
	return ix.touch(seq)
}

// TurnOfPrompt returns the number of the session's turn that the agent's
// prompt id started.
func (ix *Index) TurnOfPrompt(promptID string) (int, bool) {
	var n int
	if promptID == "" || ix.tx.QueryRow(`SELECT turn FROM task WHERE session=? AND prompt_id=? ORDER BY turn LIMIT 1`, ix.session, promptID).Scan(&n) != nil {
		return 0, false
	}
	return n, true
}

// TurnNear returns the first turn of the session numbered above after that
// started within slack seconds of at.
func (ix *Index) TurnNear(at int64, after int, slack int64) (int, bool) {
	var n int
	err := ix.tx.QueryRow(`SELECT turn FROM task WHERE session=? AND turn>? AND created BETWEEN ? AND ? ORDER BY turn LIMIT 1`,
		ix.session, after, at-slack, at+slack).Scan(&n)
	return n, err == nil
}

// SetSummary records the agent's own title of the session.
func (ix *Index) SetSummary(summary string) error {
	_, err := ix.tx.Exec(`UPDATE session SET summary=? WHERE id=?`, summary, ix.session)
	return err
}

// Reset drops where the entries are, before the file is read again from
// its start; the entries and keys stay, so that a record keeps its number.
// The transcript gets a new epoch: what a device holds is replaced.
func (ix *Index) Reset() error {
	_, err := ix.tx.Exec(`DELETE FROM tx_part WHERE session=?`, ix.session)
	ix.epoch = NewEpoch()
	return err
}

// IndexState is how far a session's transcript has been read.
type IndexState struct {
	Off  int64  // the next byte to read
	Seq  int64  // the last entry number given
	Turn int    // the turn of the latest prompt read
	File string // the identity of the file read
}

// UpdateIndex runs fn on the transcript index of a session in one
// transaction, from the state recorded, and records the state fn returns.
// It reports whether the transcript changed (its revision rose).
func (s *Store) UpdateIndex(session string, fn func(ix *Index, st IndexState) (IndexState, error)) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var st IndexState
	var rev int64
	var epoch string
	if err := tx.QueryRow(`SELECT tx_off, tx_seq, tx_turn, tx_file, rev, epoch FROM session WHERE id=?`, session).Scan(&st.Off, &st.Seq, &st.Turn, &st.File, &rev, &epoch); err != nil {
		return false, err
	}
	ix := &Index{tx: tx, session: session, rev: rev}
	next, err := fn(ix, st)
	if err != nil {
		return false, err
	}
	if ix.epoch != "" {
		epoch = ix.epoch
		// What a device holds of the old numbering is replaced: an older
		// cursor is answered with reset.
		if _, err := tx.Exec(`UPDATE session SET rev_floor=? WHERE id=?`, ix.rev, session); err != nil {
			return false, err
		}
	}
	if epoch == "" {
		epoch = NewEpoch()
	}
	if _, err := tx.Exec(`UPDATE session SET tx_off=?, tx_seq=?, tx_turn=?, tx_file=?, rev=?, epoch=? WHERE id=?`,
		next.Off, next.Seq, next.Turn, next.File, ix.rev, epoch, session); err != nil {
		return false, err
	}
	if ix.rev != rev {
		if err := bumpList(tx); err != nil {
			return false, err
		}
	}
	return ix.rev != rev, tx.Commit()
}

// IndexEntries returns the entries of a session's index numbered within
// (after, before), at most limit: the newest when newest is true, else the
// oldest; in order of seq, with their parts.
func (s *Store) IndexEntries(session string, after, before int64, limit int, newest bool) ([]IndexEntry, error) {
	if before <= 0 {
		before = 1 << 62
	}
	order := "ASC"
	if newest {
		order = "DESC"
	}
	out, err := s.scanEntries(`SELECT `+entryCols+` FROM tx_entry WHERE session=? AND seq>? AND seq<? ORDER BY seq `+order+` LIMIT ?`,
		session, after, before, limit)
	if err != nil {
		return nil, err
	}
	if newest {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return s.withParts(session, out)
}

const entryCols = `seq, role, turn, sub, state, rev, body, detail`

// scanEntries reads index entries.
func (s *Store) scanEntries(q string, args ...any) ([]IndexEntry, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IndexEntry
	for rows.Next() {
		var e IndexEntry
		var sub int
		if err := rows.Scan(&e.Seq, &e.Role, &e.Turn, &sub, &e.State, &e.Rev, &e.Body, &e.Detail); err != nil {
			return nil, err
		}
		e.Sub = sub != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

// withParts adds to entries where their parts are in the transcript file.
func (s *Store) withParts(session string, out []IndexEntry) ([]IndexEntry, error) {
	if len(out) == 0 {
		return out, nil
	}
	at := map[int64]int{}
	ids := make([]any, 0, len(out)+1)
	ids = append(ids, session)
	for i, e := range out {
		at[e.Seq] = i
		ids = append(ids, e.Seq)
	}
	prow, err := s.db.Query(`SELECT seq, part, off, len, blk FROM tx_part WHERE session=? AND seq IN (?`+strings.Repeat(",?", len(out)-1)+`) ORDER BY rowid`, ids...)
	if err != nil {
		return nil, err
	}
	defer prow.Close()
	for prow.Next() {
		var seq int64
		var p IndexPart
		if err := prow.Scan(&seq, &p.Part, &p.Off, &p.Len, &p.Blk); err != nil {
			return nil, err
		}
		if i, ok := at[seq]; ok {
			out[i].Parts = append(out[i].Parts, p)
		}
	}
	return out, prow.Err()
}

// IndexBounds returns the lowest and highest entry numbers of a session's
// index (0, 0 when it is empty).
func (s *Store) IndexBounds(session string) (lo, hi int64) {
	s.db.QueryRow(`SELECT COALESCE(MIN(seq),0), COALESCE(MAX(seq),0) FROM tx_entry WHERE session=?`, session).Scan(&lo, &hi)
	return lo, hi
}
