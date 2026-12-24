package core

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file is the live part of contract 1.3: the cursor of a transcript,
// of a session and of the list of sessions, waiting reads, and the
// indexing of a session's transcript as the agent works rather than only
// when a device asks.
//
// Every change of a session raises its revision: an entry added or
// changed in place (stamped by the index, see store.Index), an entry a
// publisher removed (a tombstone), and the changes that are not entries
// (a turn, a request, the latest tool, the state a publisher reports,
// sessionChanged). A device of 1.3 with the feature live keeps the epoch
// and the revision of its last answer and asks for what changed after
// them; with wait_s the Inbox holds the query until something changes,
// at most 15 seconds, which fits a phone's 20-second call and stays well
// below the daemon's 60-second limit for a capability call.

// has13 reports whether a device declared a feature of 1.3 and the
// version that holds it.
func has13(d store.Device, feature string) bool {
	return d.Has(feature) && contract.Honoured(d.Contract, feature)
}

// listKey names the list of sessions among the waiting reads.
const listKey = "*"

// waitTick is how often a waiting read looks at an agent's transcript
// file for what the agent wrote since.
var waitTick = time.Second

// sessionWaiter returns a channel closed at the next change of a session
// (listKey: of any session).
func (c *Core) sessionWaiter(key string) <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.sessSig[key]
	if !ok {
		ch = make(chan struct{})
		c.sessSig[key] = ch
	}
	return ch
}

// sessionSignal wakes the waiting reads of a session and of the list.
func (c *Core) sessionSignal(key string) {
	c.mu.Lock()
	for _, k := range []string{key, listKey} {
		if ch, ok := c.sessSig[k]; ok {
			close(ch)
			delete(c.sessSig, k)
		}
	}
	c.mu.Unlock()
}

// wakeAllSessions wakes every waiting read (every session's cursor
// changed).
func (c *Core) wakeAllSessions() {
	c.mu.Lock()
	for k, ch := range c.sessSig {
		close(ch)
		delete(c.sessSig, k)
	}
	c.mu.Unlock()
}

// sessionChanged records a change of a session that is not an entry of
// its transcript and wakes its waiting reads.
func (c *Core) sessionChanged(key string) {
	if key == "" {
		return
	}
	if c.st.BumpSession(key) > 0 {
		c.sessionSignal(key)
	}
}

// waitSlot is one waiting read of a device.
type waitSlot struct {
	stop chan struct{}
}

// acquireWait admits a waiting read of a device in a slot: the query and
// what it reads (waitSlotKey), one per device and slot, a newer read
// replacing an older one, and at most contract.MaxWaitsDevice per device
// over all slots. The queries session and transcript of one session hold
// separate slots, so that a device may wait on both.
func (c *Core) acquireWait(aid, key string) (<-chan struct{}, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slots := c.waits[aid]
	if slots == nil {
		slots = map[string]*waitSlot{}
		c.waits[aid] = slots
	}
	if old, ok := slots[key]; ok {
		close(old.stop) // the device asks again: the older read answers now
		delete(slots, key)
	} else if len(slots) >= contract.MaxWaitsDevice {
		return nil, nil, fail(contract.ReasonWaitLimit, "a device holds at most %d waiting reads", contract.MaxWaitsDevice)
	}
	w := &waitSlot{stop: make(chan struct{})}
	slots[key] = w
	release := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur, ok := c.waits[aid][key]; ok && cur == w {
			delete(c.waits[aid], key)
			if len(c.waits[aid]) == 0 {
				delete(c.waits, aid)
			}
		}
	}
	return w.stop, release, nil
}

// waitS bounds a query's wait_s.
func waitS(n int) time.Duration {
	return time.Duration(min(max(n, 0), contract.MaxWaitS)) * time.Second
}

// waitSlotKey names the slot of a waiting read: its query and the session
// (listKey for the list).
func waitSlotKey(op, key string) string { return op + " " + key }

// waitChange runs check until it reports a change, the wait ends, the
// device asks again or ctx ends; op is the query, key the session it waits
// on (listKey: the list). tick, when not nil, runs every waitTick (to read
// what an agent wrote to its transcript file). It reports whether a change
// came while it waited (not one there at once).
func (c *Core) waitChange(ctx context.Context, d store.Device, op, key, focus string, wait time.Duration, tick func(), check func() (bool, error)) (bool, error) {
	changed, err := check()
	if err != nil || changed || wait <= 0 {
		return false, err
	}
	stop, release, err := c.acquireWait(d.AID, waitSlotKey(op, key))
	if err != nil {
		return false, err
	}
	defer release()
	start := c.notePresence(d.AID, true, focus, true, nowSeq)
	defer c.notePresence(d.AID, true, focus, true, start)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	ticker := time.NewTicker(waitTick)
	defer ticker.Stop()
	for {
		sig := c.sessionWaiter(key)
		if changed, err := check(); err != nil || changed {
			return true, err
		}
		select {
		case <-sig:
		case <-ticker.C:
			if tick != nil {
				tick()
			}
		case <-deadline.C:
			return false, nil
		case <-stop:
			return false, nil
		case <-ctx.Done():
			return false, nil
		}
	}
}

// ------------------------------------------------------------- transcript

// firstPageHook, when set by a test, runs between the cursor and the page
// of a first read.
var firstPageHook func()

// TranscriptLive answers the query transcript for a device of 1.3: the
// answer of 1.2 with the transcript's cursor, or, with since, what changed
// after the cursor, waiting up to wait_s for a change.
func (c *Core) TranscriptLive(ctx context.Context, d store.Device, q contract.Query) (contract.TranscriptReply, error) {
	live := has13(d, contract.FeatLive)
	if !live || q.Cursor == nil {
		// The cursor is read before the page (after what is new has been
		// indexed): what changes in between is sent again with the next
		// read, rather than lost.
		var epoch string
		var rev int64
		if live {
			s, _, err := c.transcriptOf(d, q.Session)
			if err != nil {
				return contract.TranscriptReply{}, err
			}
			epoch, rev, _, _ = c.st.SessionCursor(s.ID)
			if firstPageHook != nil {
				firstPageHook()
			}
		}
		out, err := c.Transcript(d, q.Session, q.Before, q.After, q.Limit)
		if err == nil && live {
			out.Epoch, out.Rev = epoch, rev
		}
		return out, err
	}
	if q.Before > 0 || q.After > 0 {
		return contract.TranscriptReply{}, fail("bad_query", "since excludes before and after")
	}
	s, acc, err := c.transcriptOf(d, q.Session)
	if err != nil {
		return contract.TranscriptReply{}, err
	}
	limit := q.Limit
	if limit <= 0 || limit > contract.MaxEntries {
		limit = contract.MaxEntries
	}
	var out contract.TranscriptReply
	check := func() (bool, error) {
		r, changed, err := c.changesSince(d, s, acc, *q.Cursor, limit)
		out = r
		return changed, err
	}
	var tick func()
	if !published(s) {
		tick = func() {
			if err := c.indexTranscript(s); err != nil {
				c.logf("session %s: %v", s.ID, err)
			}
		}
	}
	_, err = c.waitChange(ctx, d, "transcript", s.ID, c.focusOf(s), waitS(q.WaitS), tick, check)
	return out, err
}

// changesSince answers what changed in a transcript after a cursor, and
// whether anything did. A cursor of another epoch, older than the
// tombstones kept, or newer than the transcript is answered with reset
// and the newest page.
func (c *Core) changesSince(d store.Device, s store.Session, acc routing.Access, cur contract.Cursor, limit int) (contract.TranscriptReply, bool, error) {
	epoch, rev, floor, ok := c.st.SessionCursor(s.ID)
	if !ok {
		return contract.TranscriptReply{}, false, fail(contract.ReasonUnknownSession, "no session %s", s.ID)
	}
	if cur.Epoch != epoch || cur.Rev < floor || cur.Rev > rev {
		out, err := c.Transcript(d, s.ID, 0, 0, limit)
		if err != nil {
			return out, false, err
		}
		out.Epoch, out.Rev, out.Reset = epoch, rev, true
		return out, true, nil
	}
	out := contract.TranscriptReply{Entries: []contract.Entry{}, Epoch: epoch, Rev: rev}
	if cur.Rev == rev {
		return out, false, nil
	}
	changes, more, err := c.st.Changes(s.ID, cur.Rev, limit)
	if err != nil {
		return out, false, err
	}
	var seqs []int64
	for _, ch := range changes {
		if !ch.Removed {
			seqs = append(seqs, ch.Seq)
		}
	}
	es, err := c.st.EntriesBySeq(s.ID, seqs)
	if err != nil {
		return out, false, err
	}
	rendered, err := c.renderEntries(s, es)
	if err != nil {
		return out, false, err
	}
	bySeq := map[int64]contract.Entry{}
	for _, e := range rendered {
		bySeq[e.Seq] = e
	}
	// In the order of the revisions: an answer that would pass 256 KiB
	// stops at a change, and the next query continues after it.
	size := 256
	var kept []contract.Entry
	var removed []int64
	last := cur.Rev
	cut := false
	for _, ch := range changes {
		n := 12
		var e contract.Entry
		var has bool
		if !ch.Removed {
			if e, has = bySeq[ch.Seq]; has {
				b, _ := json.Marshal(e)
				n = len(b) + 1
			}
		}
		if size+n > contract.MaxAnswerBytes && last > cur.Rev {
			cut = true
			break
		}
		size += n
		last = ch.Rev
		switch {
		case ch.Removed:
			removed = append(removed, ch.Seq)
		case has:
			kept = append(kept, e)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Seq < kept[j].Seq })
	slices.Sort(removed)
	out.Entries, out.Removed, out.More = kept, removed, more || cut
	if out.Entries == nil {
		out.Entries = []contract.Entry{}
	}
	if out.More {
		out.Rev = last
	}
	if len(kept) > 0 {
		out.First, out.Last = kept[0].Seq, kept[len(kept)-1].Seq
	}
	return out, true, nil
}

// focusOf is what a device that reads a session shows: the session's
// latest turn.
func (c *Core) focusOf(s store.Session) string {
	if s.LastTask != "" {
		return s.LastTask
	}
	return s.ID
}

// ------------------------------------------------------------- sessions

// SessionsLive answers the query sessions for a device of 1.3: with the
// cursor of the list and, with since as a cursor and wait_s, after the
// next change of any session.
func (c *Core) SessionsLive(ctx context.Context, d store.Device, q contract.Query) (contract.SessionsReply, error) {
	if _, err := c.sessionsOf(d); err != nil {
		return contract.SessionsReply{}, err
	}
	live := has13(d, contract.FeatLive)
	if live && q.Cursor != nil {
		cur := *q.Cursor
		start := time.Now()
		wait := waitS(q.WaitS)
		changed, err := c.waitChange(ctx, d, "sessions", listKey, "", wait, nil, func() (bool, error) {
			epoch, rev := c.st.ListCursor()
			return cur.Epoch != epoch || rev != cur.Rev, nil
		})
		if err != nil {
			return contract.SessionsReply{}, err
		}
		if changed {
			c.settleList(ctx, d.AID, start.Add(wait))
		}
		c.mu.Lock()
		c.listAnswered[d.AID] = time.Now()
		c.mu.Unlock()
	}
	epoch, rev := c.st.ListCursor()
	out, err := c.Sessions(d, q.State, q.Since, q.Limit, q.Roots && has13(d, contract.FeatSubtasks))
	if err == nil && live {
		out.Epoch, out.Rev = epoch, rev
	}
	return out, err
}

// The list of sessions changes with every tool an agent runs (its latest
// tool is part of the list). A waiting read of the list that saw a change
// answers listSettle after it, so that the changes of that time come in
// one answer, and at most once per listInterval per device; never after
// its wait_s.
var (
	listSettle   = 2 * time.Second
	listInterval = 5 * time.Second
)

// settleList holds the answer of a waiting read of the list that saw a
// change, until listSettle has passed and listInterval since the device's
// previous answer, at most until deadline.
func (c *Core) settleList(ctx context.Context, aid string, deadline time.Time) {
	at := time.Now().Add(listSettle)
	c.mu.Lock()
	if last, ok := c.listAnswered[aid]; ok && last.Add(listInterval).After(at) {
		at = last.Add(listInterval)
	}
	c.mu.Unlock()
	if at.After(deadline) {
		at = deadline
	}
	d := time.Until(at)
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// SessionLive answers the query session for a device of 1.3: with the
// session's cursor and, with since as a cursor and wait_s, after the
// session's next change.
func (c *Core) SessionLive(ctx context.Context, d store.Device, q contract.Query) (contract.SessionReply, error) {
	if _, err := c.sessionsOf(d); err != nil {
		return contract.SessionReply{}, err
	}
	live := has13(d, contract.FeatLive)
	if live && q.Cursor != nil {
		s, ok, err := c.st.Session(q.ID)
		if err != nil {
			return contract.SessionReply{}, err
		}
		if !ok {
			return contract.SessionReply{}, fail(contract.ReasonUnknownSession, "no session %s", q.ID)
		}
		cur := *q.Cursor
		_, err = c.waitChange(ctx, d, "session", q.ID, c.focusOf(s), waitS(q.WaitS), nil, func() (bool, error) {
			epoch, rev, _, _ := c.st.SessionCursor(q.ID)
			return cur.Epoch != epoch || rev != cur.Rev, nil
		})
		if err != nil {
			return contract.SessionReply{}, err
		}
	}
	epoch, rev, _, _ := c.st.SessionCursor(q.ID)
	out, err := c.Session(d, q.ID, int(q.Before), q.Limit)
	if err == nil && live {
		out.Epoch, out.Rev = epoch, rev
	}
	return out, err
}

// ------------------------------------------------------------- eager indexing

// indexSoon asks the indexer (Run) to read what is new in a session's
// transcript, so that a device's next read finds it indexed and a waiting
// read learns of it. Only while a device may read transcripts.
func (c *Core) indexSoon(key string) {
	if key == "" || !c.transcriptsWanted() {
		return
	}
	c.mu.Lock()
	if c.indexDue[key] {
		c.mu.Unlock()
		return
	}
	c.indexDue[key] = true
	c.mu.Unlock()
	select {
	case c.indexQ <- key:
	default:
		c.mu.Lock()
		delete(c.indexDue, key)
		c.mu.Unlock()
	}
}

// runIndexer indexes the sessions indexSoon names, until ctx ends.
func (c *Core) runIndexer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case key := <-c.indexQ:
			c.mu.Lock()
			delete(c.indexDue, key)
			c.mu.Unlock()
			s, ok, err := c.st.Session(key)
			if err != nil || !ok || published(s) || !readable(s.Transcript) {
				continue
			}
			if err := c.indexTranscript(s); err != nil {
				c.logf("session %s: %v", key, err)
			}
		}
	}
}

// transcriptsWanted reports whether any device of the group may read
// transcripts now: the condition for indexing eagerly, and for keeping
// the copies ANet One publishes.
func (c *Core) transcriptsWanted() bool {
	devs, err := c.st.Devices()
	if err != nil {
		return false
	}
	for _, d := range devs {
		if d.Kind == contract.DeviceRegistrar {
			continue
		}
		if c.access(d).Transcripts == routing.TranscriptsCompact && has12(d, contract.FeatTranscript) {
			return true
		}
	}
	return false
}

// toolOutputWanted reports whether any device that may read transcripts
// may also read a tool's output.
func (c *Core) toolOutputWanted() bool {
	devs, err := c.st.Devices()
	if err != nil {
		return false
	}
	for _, d := range devs {
		if d.Kind == contract.DeviceRegistrar {
			continue
		}
		a := c.access(d)
		if a.Transcripts == routing.TranscriptsCompact && a.ToolOutput && has12(d, contract.FeatTranscript) {
			return true
		}
	}
	return false
}
