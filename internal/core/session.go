package core

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/routing"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
	"github.com/ANetResearch/ANet-Inbox/internal/transcript"
)

// This file is the session part of contract 1.2: the sessions of agents
// whose hooks report to the Inbox, their turns with the masked prompt and
// its origin, the latest tool the agent ran, the queries sessions,
// session, transcript and entry, and the resumption of an ended session
// from a device.

// secretKey names the Inbox's secret for session keys in the store.
const secretKey = "secret:session"

// sessionSecret returns the Inbox's secret, made at first use: 32 random
// bytes kept in the database, never sent.
func (c *Core) sessionSecret() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.secret != nil {
		return c.secret
	}
	if b, err := hex.DecodeString(c.st.Get(secretKey)); err == nil && len(b) == 32 {
		c.secret = b
		return b
	}
	b := make([]byte, 32)
	rand.Read(b)
	c.st.Set(secretKey, hex.EncodeToString(b))
	c.secret = b
	return b
}

var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// SessionKey is the opaque key of an agent session: "s-" and 16 base32
// characters of HMAC-SHA256(the Inbox's secret, app ":" session id).
// Stable for one session, not reversible.
func (c *Core) SessionKey(app, ref string) string {
	if ref == "" {
		return ""
	}
	if app == "" {
		app = "agent"
	}
	m := hmac.New(sha256.New, c.sessionSecret())
	m.Write([]byte(app + ":" + ref))
	return contract.SessionPrefix + lowerBase32.EncodeToString(m.Sum(nil)[:10])
}

// transcriptPath keeps a transcript path the hooks report when it looks
// like an agent's transcript: an absolute path of a .jsonl file.
func transcriptPath(p string) string {
	if p == "" || !filepath.IsAbs(p) || filepath.Ext(p) != ".jsonl" {
		return ""
	}
	return filepath.Clean(p)
}

// touchSession records a hook event of a session and returns its key.
func (c *Core) touchSession(tr Turn, ref string) string {
	key := c.SessionKey(tr.App, tr.SourceRef)
	cwd := ""
	if filepath.IsAbs(tr.Cwd) {
		cwd = filepath.Clean(tr.Cwd)
	}
	err := c.st.TouchSession(store.Session{ID: key, Source: tr.Source, SourceRef: ref, AgentRef: tr.SourceRef, App: tr.App,
		Thread: c.thread(tr.Thread), Agent: contract.Clip(c.agent(tr.Agent), contract.MaxNameBytes), Cwd: cwd,
		Transcript: transcriptPath(tr.Transcript), Headless: tr.Headless})
	if err != nil {
		c.logf("session: %v", err)
	}
	return key
}

// promptOf classifies a turn's prompt: text the agent's harness injected
// (a background task's notification) is a system turn titled with its
// summary, and its prompt is not kept; a person's prompt keeps its first
// line as the title and the masked prompt, at most 1000 bytes.
func (c *Core) promptOf(prompt string) (origin, title, kept string) {
	if transcript.Injected(prompt) {
		return contract.OriginSystem, transcript.EventLabel(prompt), ""
	}
	title = promptTitle(prompt)
	if title == "" && strings.TrimSpace(prompt) != "" {
		title = transcript.EventLabel(prompt) // a command typed at the terminal
	}
	return contract.OriginOwner, title, contract.Clip(strings.TrimSpace(c.mask(prompt)), contract.MaxPromptBytes)
}

// sessionTurn prepares the task of a new turn of a session: its number,
// origin, title and prompt, and the device that resumed the session.
func (c *Core) sessionTurn(key string, tr Turn, req *TaskRequest) {
	origin, title, prompt := c.promptOf(tr.Title)
	n, err := c.st.NextTurn(key)
	if err != nil {
		c.logf("session %s: %v", key, err)
	}
	req.Title, req.session, req.turn, req.prompt, req.origin, req.promptID = title, key, n, prompt, origin, tr.PromptID
	if p := c.takeResume(key); p != nil {
		req.from, req.fromName, req.Provisional, req.resumed = p.from, p.name, false, p
	}
}

// startedTurn records the new turn of a session.
func (c *Core) startedTurn(key string, t store.Task) {
	title := ""
	if t.PromptOrigin == contract.OriginOwner {
		title = t.Title
	}
	if err := c.st.SetSessionTurn(key, t.ID, title); err != nil {
		c.logf("session %s: %v", key, err)
	}
}

// ------------------------------------------------------------- activity

// activityStepEvery bounds the steps an activity sends for one turn.
const activityStepEvery = 10

// recordActivity records the tool the agent of a session ran last: in the
// session (the queries show it while a turn is open) and, for a turn shown
// on the devices, as a step of its progress, which the routing policy
// delivers where the agent rule asks for every step (coalesced like any
// progress).
func (c *Core) recordActivity(key string, t store.Task, open bool, activity string) {
	act := contract.Clip(strings.Join(strings.Fields(c.mask(activity)), " "), contract.MaxActivityBytes)
	if act == "" {
		return
	}
	if err := c.st.SetActivity(key, act); err != nil {
		c.logf("session %s: %v", key, err)
	}
	if !open || t.Provisional || t.Ended() || c.Policy().Agent(t.Thread).Progress != routing.All {
		return
	}
	c.mu.Lock()
	last := c.steps[t.ID]
	due := now()-last >= activityStepEvery
	if due {
		c.steps[t.ID] = now()
	}
	c.mu.Unlock()
	if !due {
		return
	}
	st := contract.Status{State: "running", Ev: contract.EvStep, Step: contract.Clip(act, contract.MaxStepBytes)}
	if p := t.Progress; p != nil && p.Ev == contract.EvMilestone {
		st.N, st.Of = p.N, p.Of
	}
	m := contract.Message{ID: contract.NewID("m-"), Kind: contract.KindStatus, At: now(), ReplyTo: t.ID, Thread: t.Thread, Agent: c.agentOf(t),
		Status: &st, Task: c.taskObject(t)}
	if contract.Validate(&m) == nil {
		c.deliver(m, spec{ev: c.taskEvent(t, routing.Progress, routing.EvStep), notice: c.statusNotice(t)})
	}
}

// withoutSession is a message as the Inbox stores it: without the session
// fields of 1.2, so that the queries that return stored messages (task,
// pending, messages, get) answer as before 1.2. Devices of 1.2 read the
// session fields as delivered and with the queries session and sessions.
func withoutSession(m contract.Message) contract.Message {
	if m.Task != nil && (m.Task.Session != "" || m.Task.Prompt != "" || m.Task.Parent != "" || m.Task.Ref != "" || m.Task.ParentTitle != "") {
		t := *m.Task
		t.Session, t.Turn, t.Prompt, t.Origin = "", 0, "", ""
		t.Parent, t.Ref, t.ParentTitle = "", "", "" // 1.3
		m.Task = &t
	}
	return m
}

// ------------------------------------------------------------- queries

// has12 reports whether a device declared a feature of 1.2 and the version
// that holds it.
func has12(d store.Device, feature string) bool {
	return d.Has(feature) && contract.Honoured(d.Contract, feature)
}

// access is what the session switches allow a device.
func (c *Core) access(d store.Device) routing.Access { return c.Policy().Access(routeDevice(d)) }

// sessionInfo describes a session to a device.
func (c *Core) sessionInfo(s store.Session, d store.Device, acc routing.Access) contract.SessionInfo {
	waiting, _ := c.st.OpenSessionAsks(s.ID)
	if waiting == nil {
		waiting = []string{}
	}
	last, ok, _ := c.st.Task(s.LastTask)
	label := filepath.Base(s.Cwd)
	if s.Cwd == "" {
		_, label, _ = strings.Cut(s.Thread, ":")
	}
	if s.Label != "" {
		label = s.Label
	}
	info := contract.SessionInfo{ID: s.ID, Thread: s.Thread, App: s.App, Agent: s.Agent, Host: contract.Clip(c.cfg.Name, contract.MaxNameBytes),
		Label: label, Title: s.Title, Started: s.Started, Updated: s.Updated, Turns: s.Turns, Task: s.LastTask, Waiting: waiting}
	if info.Title == "" {
		info.Title = contract.Clip(c.mask(s.Summary), contract.MaxTitleBytes)
	}
	if info.Title == "" && ok {
		info.Title = last.Title
	}
	info.State = sessionState(s, waiting, last, ok)
	info.Last.At = s.Updated
	if ok {
		if acc.Prompts && last.PromptOrigin == contract.OriginOwner {
			info.Last.Prompt = contract.Clip(last.Prompt, contract.MaxPreviewBytes)
		}
		if last.Ended() {
			info.Last.Reply = contract.Clip(strings.Join(strings.Fields(c.mask(last.Result)), " "), contract.MaxPreviewBytes)
		}
		if p := last.Progress; p != nil && p.Ev == contract.EvMilestone && p.Step != "" {
			info.Last.Step = p.Step
			if p.Of > 0 {
				info.Last.Step = fmt.Sprintf("%d/%d %s", p.N, p.Of, p.Step)
			}
		}
	}
	if info.State == contract.SessionWorking || info.State == contract.SessionWaiting {
		info.Last.Tool = s.Activity
	}
	info.Transcript = acc.Transcripts == routing.TranscriptsCompact && has12(d, contract.FeatTranscript) && transcriptExists(s)
	info.Resumable = c.resumable(s, d, acc, info.State)
	if has13(d, contract.FeatSubtasks) {
		info.Parent, info.Ref = s.Parent, c.self+"/"+s.ID
		info.Children = c.children(s)
	}
	if has13(d, contract.FeatLive) {
		info.Rev = s.Rev
	}
	return info
}

// sessionState is the state of a session: waiting while a request is
// open, working while a turn is, else ended or idle. A session a
// publisher reports (ANet One) has the state the publisher gives.
func sessionState(s store.Session, waiting []string, last store.Task, ok bool) string {
	switch {
	case len(waiting) > 0:
		return contract.SessionWaiting
	case published(s) && s.State != "":
		return s.State
	case ok && !last.Ended():
		return contract.SessionWorking
	case s.Ended > 0:
		return contract.SessionEnded
	}
	return contract.SessionIdle
}

// published reports whether a session's transcript is a copy its
// application publishes (ANet One) rather than an agent's file the Inbox
// indexes.
func published(s store.Session) bool { return s.Source == oneSource }

// transcriptExists reports whether a session has a transcript to read: a
// copy published here, or the agent's file.
func transcriptExists(s store.Session) bool {
	if published(s) {
		return s.PubEpoch != ""
	}
	return readable(s.Transcript)
}

// readable reports whether a transcript file exists as a regular file.
func readable(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
}

// sessionsOf refuses a device that may not read sessions.
func (c *Core) sessionsOf(d store.Device) (routing.Access, error) {
	if !has12(d, contract.FeatSession) {
		return routing.Access{}, fail("bad_op", "declare the feature session with hello to read sessions")
	}
	acc := c.access(d)
	if !acc.Sessions {
		return acc, fail(contract.ReasonSessionsOff, "the owner's routing policy does not list sessions on this device")
	}
	return acc, nil
}

// Sessions answers the query sessions for a device; roots leaves out
// sessions that are subtasks (1.3).
func (c *Core) Sessions(d store.Device, state string, since int64, limit int, roots bool) (contract.SessionsReply, error) {
	acc, err := c.sessionsOf(d)
	if err != nil {
		return contract.SessionsReply{}, err
	}
	switch state {
	case "":
		state = "recent"
	case "open", "recent", "all":
	default:
		return contract.SessionsReply{}, fail("bad_state", "state is open, recent or all")
	}
	if limit <= 0 || limit > contract.MaxSessions {
		limit = contract.MaxSessions
	}
	ss, more, err := c.st.Sessions(store.SessionFilter{State: state, Since: since, Recent: now() - 7*86400, Limit: limit, Roots: roots})
	if err != nil {
		return contract.SessionsReply{}, err
	}
	out := contract.SessionsReply{Sessions: []contract.SessionInfo{}, More: more}
	size := 64
	for _, s := range ss {
		info := c.sessionInfo(s, d, acc)
		b, _ := json.Marshal(info)
		if size += len(b) + 1; size > contract.MaxAnswerBytes {
			out.More = true
			break
		}
		out.Sessions = append(out.Sessions, info)
	}
	return out, nil
}

// Session answers the query session: a session and its turns, newest
// first, numbered below before.
func (c *Core) Session(d store.Device, id string, before, limit int) (contract.SessionReply, error) {
	acc, err := c.sessionsOf(d)
	if err != nil {
		return contract.SessionReply{}, err
	}
	s, ok, err := c.st.Session(id)
	if err != nil {
		return contract.SessionReply{}, err
	}
	if !ok {
		return contract.SessionReply{}, fail(contract.ReasonUnknownSession, "no session %s", id)
	}
	if limit <= 0 || limit > contract.MaxTurns {
		limit = 20
	}
	ts, more, err := c.st.SessionTurns(id, before, limit)
	if err != nil {
		return contract.SessionReply{}, err
	}
	out := contract.SessionReply{Session: c.sessionInfo(s, d, acc), Turns: []contract.TurnInfo{}, More: more}
	b, _ := json.Marshal(out)
	size := len(b)
	for _, t := range ts {
		ti := c.turnInfo(t, acc)
		b, _ := json.Marshal(ti)
		if size += len(b) + 1; size > contract.MaxAnswerBytes {
			out.More = true
			break
		}
		out.Turns = append(out.Turns, ti)
	}
	return out, nil
}

// turnInfo describes a turn.
func (c *Core) turnInfo(t store.Task, acc routing.Access) contract.TurnInfo {
	waiting := []string{}
	if asks, err := c.st.TaskAsks(t.ID); err == nil {
		for _, a := range asks {
			if a.State == "waiting" {
				waiting = append(waiting, a.Msg.ID)
			}
		}
	}
	origin := t.PromptOrigin
	if origin == "" {
		origin = contract.OriginOwner
	}
	ti := contract.TurnInfo{Task: t.ID, N: t.Turn, Title: c.titleOf(t), Origin: origin, Started: t.Created, Steps: []contract.StepInfo{}, Waiting: waiting}
	if acc.Prompts && origin == contract.OriginOwner {
		ti.Prompt = t.Prompt
	}
	switch {
	case t.Ended():
		ti.State, ti.Ended = t.State, t.Updated
		ti.Result = contract.Clip(c.mask(t.Result), contract.MaxResultBytes)
	case len(waiting) > 0:
		ti.State = contract.SessionWaiting
	default:
		ti.State = contract.SessionWorking
	}
	for _, s := range t.Steps {
		ti.Steps = append(ti.Steps, contract.StepInfo{Step: s.Step, N: s.N, Of: s.Of, At: s.At})
	}
	return ti
}

// transcriptOf checks that a device may read a session's transcript, and
// brings the session's index up to date.
func (c *Core) transcriptOf(d store.Device, id string) (store.Session, routing.Access, error) {
	if !has12(d, contract.FeatTranscript) {
		return store.Session{}, routing.Access{}, fail("bad_op", "declare the feature transcript with hello to read transcripts")
	}
	acc := c.access(d)
	if acc.Transcripts != routing.TranscriptsCompact {
		return store.Session{}, acc, fail(contract.ReasonTranscriptOff, "the owner's routing policy does not give transcripts to this device")
	}
	s, ok, err := c.st.Session(id)
	if err != nil {
		return s, acc, err
	}
	if !ok {
		return s, acc, fail(contract.ReasonUnknownSession, "no session %s", id)
	}
	if published(s) {
		if s.PubEpoch == "" {
			return s, acc, fail(contract.ReasonTranscriptGone, "no copy of the transcript of session %s is kept", id)
		}
		return s, acc, nil
	}
	if !readable(s.Transcript) {
		return s, acc, fail(contract.ReasonTranscriptGone, "the transcript of session %s no longer exists", id)
	}
	if err := c.indexTranscript(s); err != nil {
		if errors.Is(err, transcript.ErrGone) {
			return s, acc, fail(contract.ReasonTranscriptGone, "the transcript of session %s no longer exists", id)
		}
		return s, acc, err
	}
	return s, acc, nil
}

// indexBudget bounds the bytes of a transcript read in one transaction, so
// that a long first read does not hold the database.
const indexBudget = 4 << 20

// indexTranscript reads what is new in a session's transcript into its
// index.
func (c *Core) indexTranscript(s store.Session) error {
	mu := c.indexLock(s.ID)
	mu.Lock()
	defer mu.Unlock()
	changed := false
	defer func() {
		if changed {
			c.sessionSignal(s.ID)
		}
	}()
	for {
		more := false
		ch, err := c.st.UpdateIndex(s.ID, func(ix *store.Index, st store.IndexState) (store.IndexState, error) {
			next, m, err := transcript.Index(s.Transcript, st, ix, indexBudget)
			more = m
			return next, err
		})
		changed = changed || ch
		if err != nil || !more {
			return err
		}
	}
}

func (c *Core) indexLock(id string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	mu, ok := c.indexing[id]
	if !ok {
		mu = &sync.Mutex{}
		c.indexing[id] = mu
	}
	return mu
}

func (c *Core) options(s store.Session) transcript.Options {
	return transcript.Options{Redact: c.Policy().Redact, Cwd: s.Cwd}
}

// Transcript answers the query transcript: a page of compact entries,
// oldest first; the newest page, or the entries below before, or above
// after. The answer stays within 256 KiB: a page read backwards gives way
// at its oldest end, a page read forwards at its newest end, so that the
// next page continues where this one stops.
func (c *Core) Transcript(d store.Device, id string, before, after int64, limit int) (contract.TranscriptReply, error) {
	if before > 0 && after > 0 {
		return contract.TranscriptReply{}, fail("bad_query", "before and after exclude each other")
	}
	s, _, err := c.transcriptOf(d, id)
	if err != nil {
		return contract.TranscriptReply{}, err
	}
	if limit <= 0 || limit > contract.MaxEntries {
		limit = contract.MaxEntries
	}
	forward := after > 0
	es, err := c.st.IndexEntries(s.ID, after, before, limit+1, !forward)
	if err != nil {
		return contract.TranscriptReply{}, err
	}
	more := len(es) > limit
	if more {
		if forward {
			es = es[:limit]
		} else {
			es = es[1:]
		}
	}
	entries, err := c.renderEntries(s, es)
	if err != nil {
		return contract.TranscriptReply{}, err
	}
	sizes := make([]int, len(entries))
	total := 128
	for i, e := range entries {
		b, _ := json.Marshal(e)
		sizes[i] = len(b) + 1
		total += sizes[i]
	}
	for total > contract.MaxAnswerBytes && len(entries) > 0 {
		more = true
		if forward {
			total -= sizes[len(sizes)-1]
			entries, sizes = entries[:len(entries)-1], sizes[:len(sizes)-1]
		} else {
			total -= sizes[0]
			entries, sizes = entries[1:], sizes[1:]
		}
	}
	out := contract.TranscriptReply{Entries: entries, More: more}
	if len(entries) > 0 {
		out.First, out.Last = entries[0].Seq, entries[len(entries)-1].Seq
	}
	return out, nil
}

// renderEntries maps index entries to compact entries: from the agent's
// file, or from the copy a publisher stored.
func (c *Core) renderEntries(s store.Session, es []store.IndexEntry) ([]contract.Entry, error) {
	if published(s) {
		out := make([]contract.Entry, 0, len(es))
		for _, e := range es {
			var ce contract.Entry
			if json.Unmarshal([]byte(e.Body), &ce) == nil {
				ce.Seq = e.Seq
				c.maskEntry(&ce)
				out = append(out, ce)
			}
		}
		return out, nil
	}
	f, err := os.Open(s.Transcript)
	if err != nil {
		return nil, fail(contract.ReasonTranscriptGone, "the transcript of session %s no longer exists", s.ID)
	}
	defer f.Close()
	return transcript.Render(f, es, c.options(s)), nil
}

// Entry answers the query entry: one entry in full.
func (c *Core) Entry(d store.Device, id string, seq int64) (contract.EntryDetail, error) {
	s, acc, err := c.transcriptOf(d, id)
	if err != nil {
		return contract.EntryDetail{}, err
	}
	es, err := c.st.IndexEntries(s.ID, seq-1, seq+1, 1, false)
	if err != nil {
		return contract.EntryDetail{}, err
	}
	if len(es) == 0 || seq <= 0 {
		return contract.EntryDetail{}, fail(contract.ReasonUnknown, "no entry %d", seq)
	}
	if published(s) {
		return c.publishedDetail(es[0], acc.ToolOutput)
	}
	f, err := os.Open(s.Transcript)
	if err != nil {
		return contract.EntryDetail{}, fail(contract.ReasonTranscriptGone, "the transcript of session %s no longer exists", id)
	}
	defer f.Close()
	e, ok := transcript.Detail(f, es[0], c.options(s), acc.ToolOutput)
	if !ok {
		return contract.EntryDetail{}, fail(contract.ReasonUnknown, "entry %d cannot be read", seq)
	}
	return e, nil
}

// ------------------------------------------------------------- resume

// ResumeRun is a headless run that continues an agent session with the
// owner's text.
type ResumeRun struct {
	Session  string // the session key
	AgentRef string // the agent's own session id
	Cwd      string // the session's working directory
	Thread   string
	Agent    string
	Prompt   string
}

// Resumer starts the runs that resume sessions (the scheduler's).
type Resumer interface {
	// Resume starts a run, or fails when one runs for the session or the
	// agent cannot be started.
	Resume(r ResumeRun) error
	// Running reports whether a run for the session is going on.
	Running(session string) bool
}

// pendingResume is a run started for a device, until its first turn.
type pendingResume struct {
	from, name, thread string
	turn               chan string
}

// busyAfter is how long after its last hook event a session that has not
// ended counts as held by its interactive process.
const busyAfter = 600

// resumeWait is how long the answer to a resuming text waits for the new
// turn's id.
var resumeWait = 10 * time.Second

// resumable reports whether a device may resume a session now.
func (c *Core) resumable(s store.Session, d store.Device, acc routing.Access, state string) bool {
	if !acc.Resume || !has12(d, contract.FeatResume) || c.Resumer == nil || s.AgentRef == "" || s.Cwd == "" {
		return false
	}
	if state != contract.SessionIdle && state != contract.SessionEnded {
		return false
	}
	return !c.sessionBusy(s)
}

// sessionBusy reports whether a process holds a session: a run the Inbox
// started, or an interactive process that reported within busyAfter.
func (c *Core) sessionBusy(s store.Session) bool {
	if c.Resumer != nil && c.Resumer.Running(s.ID) {
		return true
	}
	return s.Ended == 0 && now()-s.Seen < busyAfter
}

// resume handles a text with resume to a turn of a session. It reports
// false when the text goes to a turn as any text does (a turn of the
// session is open).
func (c *Core) resume(d store.Device, t store.Task, m contract.Message) (contract.Ack, bool) {
	ack := contract.Ack{ID: m.ID, State: "delivered", Task: "refused"}
	s, ok, _ := c.st.Session(t.Session)
	if !ok || s.AgentRef == "" || s.Cwd == "" {
		ack.Reason = contract.ReasonUnknownSession
		return ack, true
	}
	if _, open, _ := c.st.AgentTask(s.Source, s.SourceRef); open {
		return ack, false
	}
	if !c.access(d).Resume {
		ack.Reason = contract.ReasonResumeOff
		return ack, true
	}
	if c.Resumer == nil {
		ack.Reason = contract.ReasonNoAgent
		return ack, true
	}
	if c.sessionBusy(s) {
		ack.Reason = contract.ReasonSessionBusy
		return ack, true
	}
	p := &pendingResume{from: d.AID, name: d.Name, thread: s.Thread, turn: make(chan string, 1)}
	c.mu.Lock()
	if _, ok := c.resumes[s.ID]; ok {
		c.mu.Unlock()
		ack.Reason = contract.ReasonSessionBusy
		return ack, true
	}
	c.resumes[s.ID] = p
	c.mu.Unlock()
	err := c.Resumer.Resume(ResumeRun{Session: s.ID, AgentRef: s.AgentRef, Cwd: s.Cwd, Thread: s.Thread, Agent: s.Agent, Prompt: m.Text})
	if err != nil {
		c.takeResume(s.ID)
		c.logf("resume %s: %v", s.ID, err)
		ack.Reason = contract.ReasonSessionBusy
		if !c.Resumer.Running(s.ID) {
			ack.Reason = contract.ReasonNoAgent
		}
		return ack, true
	}
	c.st.Audit(s.ID, "session_resumed", map[string]any{"by": d.AID, "after": t.ID})
	c.logf("session %s resumed by %s", s.ID, d.Name)
	ack.Task, ack.Resumed = "accepted", true
	select {
	case id := <-p.turn:
		ack.TaskID = id
	case <-time.After(resumeWait):
	}
	return ack, true
}

// takeResume returns and forgets the run started for a session that waits
// for its first turn.
func (c *Core) takeResume(key string) *pendingResume {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.resumes[key]
	delete(c.resumes, key)
	return p
}

// ResumeEnded is called when a run that resumed a session ends. A run
// that ended before its first turn is reported to the device that asked
// for it.
func (c *Core) ResumeEnded(key string, err error) {
	p := c.takeResume(key)
	if p == nil {
		return
	}
	why := c.t("the agent ended before it started a turn", "Agent 未开始就已结束")
	if err != nil {
		why = err.Error()
	}
	c.logf("resume %s: %s", key, why)
	if p.from != c.self { // the owner's application here reads it in the log and the session's state
		c.tell(p.from, p.thread, c.t("The session could not be continued: ", "未能继续该会话：")+contract.Clip(why, 300))
	}
}

// toolKey keys a grant for the rest of a session: the tool, and for Bash a
// hash of the exact command.
func toolKey(tool, command string) string {
	if tool == "" {
		return ""
	}
	if tool == "Bash" {
		h := sha256.Sum256([]byte(command))
		return tool + ":" + hex.EncodeToString(h[:16])
	}
	return tool
}
