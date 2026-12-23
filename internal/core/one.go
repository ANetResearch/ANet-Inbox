package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/redact"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file serves ANet One on this computer through the local interface
// (contract 1.3, see docs/reference/local-api.rst): ANet One registers
// itself, publishes compact copies of its sessions while a device may read
// transcripts, publishes the projects a device may start work in, takes
// the tasks devices start and the subtasks other computers delegate, and
// reports which session works on them.

const (
	oneSource      = contract.AppANetOne // the source of the sessions ANet One publishes
	routeOne       = contract.AppANetOne // the route of tasks ANet One takes
	oneKey         = "one:hello"
	oneProjectsKey = "one:projects"
	oneRolesKey    = "one:roles"
	oneThread      = "anet-one"
)

// Limits of what ANet One publishes.
const (
	MaxPublishEntries = 200 // entries and removals in one call
	MaxProjects       = 200
	MaxRoles          = 50
	maxProjectName    = 64
)

// OneHello is ANet One's registration.
type OneHello struct {
	Version string `json:"version,omitempty"`
}

// OneStatus is what ANet One needs to know of the Inbox: whether it is
// registered, whether its copies of sessions are wanted (a device may read
// transcripts) and may hold a tool's output.
type OneStatus struct {
	Inbox       InboxInfo `json:"inbox"`
	Registered  bool      `json:"registered"`
	Transcripts bool      `json:"transcripts"`
	ToolOutput  bool      `json:"tool_output"`
}

// OneRegister records that ANet One runs on this computer: from now on
// the tasks devices start and the subtasks other computers delegate are
// routed to it.
func (c *Core) OneRegister(h OneHello) OneStatus {
	b, _ := json.Marshal(map[string]any{"version": contract.Clip(h.Version, 32), "at": now()})
	first := !c.oneRegistered()
	c.st.Set(oneKey, string(b))
	if first {
		c.st.Audit("anet-one", "anet_one_registered", map[string]any{"version": h.Version})
		c.logf("ANet One registered on this computer")
	}
	return c.OneStatus()
}

// OneUnregister records that ANet One no longer takes tasks here (it was
// removed, or the owner turned the connection off): the tasks still
// waiting for it go to the Inbox's other agents.
func (c *Core) OneUnregister() (int64, error) {
	c.st.Delete(oneKey)
	n, err := c.st.RouteOpen(routeOne, "")
	if n > 0 {
		c.signalTasks()
	}
	c.st.Audit("anet-one", "anet_one_unregistered", map[string]any{"tasks": n})
	return n, err
}

func (c *Core) oneRegistered() bool { return c.st.Get(oneKey) != "" }

// OneStatus describes the Inbox to ANet One.
func (c *Core) OneStatus() OneStatus {
	return OneStatus{Inbox: c.inboxInfo(), Registered: c.oneRegistered(), Transcripts: c.transcriptsWanted(), ToolOutput: c.toolOutputWanted()}
}

func (c *Core) inboxInfo() InboxInfo {
	return InboxInfo{AID: c.self, Name: c.cfg.Name, Version: c.Version, Contract: contract.Version, Features: contract.InboxFeatures}
}

// ------------------------------------------------------------- projects

// OneProject is a project ANet One reports: its key, its name, when it
// was last opened, and whether it is the folder ANet Tasks. The folder's
// path stays with ANet One.
type OneProject struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Opened int64  `json:"opened,omitempty"`
	Tasks  bool   `json:"tasks,omitempty"`
}

// OneProjects is what ANet One publishes for the query projects.
type OneProjects struct {
	Projects []OneProject    `json:"projects"`
	Roles    []contract.Role `json:"roles,omitempty"`
}

// SetOneProjects records the projects and roles ANet One reports.
func (c *Core) SetOneProjects(p OneProjects) error {
	if len(p.Projects) > MaxProjects || len(p.Roles) > MaxRoles {
		return fail("too_many", "at most %d projects and %d roles", MaxProjects, MaxRoles)
	}
	seen := map[string]bool{}
	tasks := 0
	for i, x := range p.Projects {
		if !contract.ValidToken(x.ID, contract.MaxTokenBytes) || seen[x.ID] {
			return fail("bad_project", "a project id is a distinct token of at most %d characters", contract.MaxTokenBytes)
		}
		seen[x.ID] = true
		name := contract.Clip(strings.Join(strings.Fields(x.Name), " "), maxProjectName)
		if name == "" || !utf8.ValidString(name) {
			return fail("bad_project", "project %s has no name", x.ID)
		}
		p.Projects[i].Name = name
		if x.Tasks {
			tasks++
		}
	}
	if tasks > 1 {
		return fail("bad_project", "one project is the folder ANet Tasks")
	}
	roles := map[string]bool{}
	for i, r := range p.Roles {
		if !contract.ValidToken(r.ID, contract.MaxTokenBytes) || roles[r.ID] {
			return fail("bad_role", "a role id is a distinct token of at most %d characters", contract.MaxTokenBytes)
		}
		roles[r.ID] = true
		p.Roles[i].Name = contract.Clip(strings.TrimSpace(r.Name), maxProjectName)
		if p.Roles[i].Name == "" {
			p.Roles[i].Name = r.ID
		}
	}
	b, _ := json.Marshal(p.Projects)
	c.st.Set(oneProjectsKey, string(b))
	b, _ = json.Marshal(p.Roles)
	c.st.Set(oneRolesKey, string(b))
	return nil
}

// oneProjects returns what ANet One last reported.
func (c *Core) oneProjects() ([]OneProject, []contract.Role) {
	var ps []OneProject
	var rs []contract.Role
	json.Unmarshal([]byte(c.st.Get(oneProjectsKey)), &ps)
	json.Unmarshal([]byte(c.st.Get(oneRolesKey)), &rs)
	return ps, rs
}

// Projects answers the query projects: the projects a device may start
// work in (decision D8: those opened in ANet One within 30 days, and the
// folder ANet Tasks), the roles a task may name, and the application that
// runs new tasks. Without ANet One the Inbox's agents take new tasks in
// their own directory, and no project is listed.
func (c *Core) Projects(d store.Device) (contract.ProjectsReply, error) {
	if d.Kind == contract.DeviceRegistrar || d.Kind == contract.DeviceCard {
		return contract.ProjectsReply{}, fail(contract.ReasonNotOwner, "cards and registrars do not start work in projects")
	}
	out := contract.ProjectsReply{Projects: []contract.Project{}, Roles: []contract.Role{}}
	if !c.oneRegistered() {
		return out, nil
	}
	out.App = contract.AppANetOne
	ps, rs := c.oneProjects()
	since := now() - contract.ProjectDays*86400
	for _, p := range ps {
		if p.Tasks || p.Opened >= since {
			out.Projects = append(out.Projects, contract.Project{ID: p.ID, Name: p.Name, Opened: p.Opened, Tasks: p.Tasks})
		}
	}
	slices.SortStableFunc(out.Projects, func(a, b contract.Project) int {
		switch {
		case a.Tasks != b.Tasks:
			if a.Tasks {
				return -1
			}
			return 1
		case a.Opened != b.Opened:
			if a.Opened > b.Opened {
				return -1
			}
			return 1
		}
		return 0
	})
	out.Roles = append(out.Roles, rs...)
	return out, nil
}

// checkWork decides whether new work may name a project and a role: a
// project the query projects lists ("" is the folder ANet Tasks), and a
// role ANet One lists. It returns a refusal reason, or "".
func (c *Core) checkWork(project, role string) string {
	if !c.oneRegistered() {
		if project != "" {
			return contract.ReasonUnknownProject
		}
		if role != "" {
			return contract.ReasonUnknownRole
		}
		return ""
	}
	ps, rs := c.oneProjects()
	if project != "" {
		since := now() - contract.ProjectDays*86400
		if !slices.ContainsFunc(ps, func(p OneProject) bool { return p.ID == project && (p.Tasks || p.Opened >= since) }) {
			return contract.ReasonUnknownProject
		}
	}
	if role != "" && !slices.ContainsFunc(rs, func(r contract.Role) bool { return r.ID == role }) {
		return contract.ReasonUnknownRole
	}
	return ""
}

// ------------------------------------------------------------- work

// Work is a task ANet One takes: started from a device (kind new) or
// delegated by an agent on another of the owner's computers (kind
// delegate).
type Work struct {
	ID          string `json:"id"`   // the task's id: report on it with the agent interface (status, say, finish)
	Kind        string `json:"kind"` // new or delegate
	Title       string `json:"title"`
	Text        string `json:"text"` // the owner's text, or the delegation's brief
	Project     string `json:"project,omitempty"`
	Role        string `json:"role,omitempty"`
	From        string `json:"from"` // the name of the device, or of the computer that delegated
	ParentTitle string `json:"parent_title,omitempty"`
	Notify      bool   `json:"notify"` // delegate: the other computer's agent wants the result
	Thread      string `json:"thread"`
	Created     int64  `json:"created"`
}

func workOf(t store.Task) Work {
	w := Work{ID: t.ID, Kind: contract.OpNew, Title: t.Title, Text: t.Text, Project: t.Project, Role: t.Role, From: t.Origin,
		ParentTitle: t.ParentTitle, Notify: !t.NoNotify, Thread: t.Thread, Created: t.Created}
	if t.Source == sourceDelegate {
		w.Kind = contract.OpDelegate
	}
	if w.Title == "" {
		w.Title = contract.Clip(firstLine(t.Text), contract.MaxTitleBytes)
	}
	return w
}

// NextWork claims the oldest task routed to ANet One, waiting up to wait
// for one to arrive.
func (c *Core) NextWork(ctx context.Context, wait time.Duration) (Work, bool, error) {
	deadline := time.Now().Add(wait)
	for {
		c.mu.Lock()
		sig := c.taskSig
		c.mu.Unlock()
		t, ok, err := c.st.ClaimRouted(routeOne)
		if err != nil {
			return Work{}, false, err
		}
		if ok {
			c.announce(t, "status")
			return workOf(t), true, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return Work{}, false, nil
		}
		select {
		case <-sig:
		case <-time.After(left):
		case <-ctx.Done():
			return Work{}, false, nil
		}
	}
}

// OneRef names a session of ANet One: its workspace key and session id.
type OneRef struct {
	Workspace string `json:"workspace"`
	Session   string `json:"session"`
}

func (r OneRef) valid() bool {
	return contract.ValidToken(r.Workspace, 128) && contract.ValidToken(r.Session, 128)
}

// oneKeyOf is the session key of an ANet One session.
func (c *Core) oneKeyOf(r OneRef) string { return c.SessionKey(oneSource, r.Workspace+":"+r.Session) }

// LinkWork records the ANet One session that works on a task it took
// (NextWork), so that the queries show the task as the session's turn. A
// session that works on a delegated task does not delegate again.
func (c *Core) LinkWork(id string, r OneRef) (OneSessionReply, error) {
	t, ok, err := c.st.Task(id)
	if err != nil || !ok || t.Route != routeOne {
		return OneSessionReply{}, fail("unknown_task", "no task %s for ANet One", id)
	}
	if !r.valid() {
		return OneSessionReply{}, fail("bad_session", "workspace and session are tokens of at most 128 characters")
	}
	key := c.oneKeyOf(r)
	if _, known, _ := c.st.Session(key); !known {
		x := store.Session{ID: key, Source: oneSource, SourceRef: hashRef(oneSource, r.Workspace+":"+r.Session), App: contract.AppANetOne,
			Thread: t.Thread, Agent: contract.Clip(c.agent(""), contract.MaxNameBytes), Title: t.Title, State: contract.SessionWorking,
			LastTask: id, Delegated: t.Source == sourceDelegate}
		if err := c.st.PutPubSession(x); err != nil {
			return OneSessionReply{}, err
		}
	}
	if t.Source == sourceDelegate {
		c.st.SetSessionDelegated(key)
	}
	turn := t.Turn
	if turn == 0 {
		turn = 1
	}
	if err := c.st.SetTaskLink(id, key, c.ref(key), turn); err != nil {
		return OneSessionReply{}, err
	}
	c.st.SetSessionTurn(key, id, "")
	c.sessionChanged(key)
	return c.oneSessionReply(key)
}

// ------------------------------------------------------------- sessions

// OneSession is a session ANet One publishes.
type OneSession struct {
	OneRef
	Title  string  `json:"title,omitempty"`
	Label  string  `json:"label,omitempty"` // the project's name, shown instead of a directory
	State  string  `json:"state"`           // working, waiting, idle, ended
	Agent  string  `json:"agent,omitempty"`
	Parent *OneRef `json:"parent,omitempty"` // the session this one is a subtask of
	Task   string  `json:"task,omitempty"`   // the Inbox task of its latest turn (from /v1/agent/tasks or NextWork)
	// Outcome of an idle or ended session: done, failed or cancelled. A
	// parent's children count it; without it, the outcome of the linked
	// task counts, else done.
	Outcome string `json:"outcome,omitempty"`
}

// OneSessionReply is the Inbox's answer to a publication: the session's
// key and global reference, its cursor, whether a copy of its transcript
// is wanted and may hold a tool's output, and full when the Inbox holds no
// copy that the next entries could continue (send them all, with full).
type OneSessionReply struct {
	Session     string `json:"session"`
	Ref         string `json:"ref"`
	Epoch       string `json:"epoch"`
	Rev         int64  `json:"rev"`
	Transcripts bool   `json:"transcripts"`
	ToolOutput  bool   `json:"tool_output"`
	Full        bool   `json:"full"`
	Stored      int    `json:"stored,omitempty"` // entries: the changes stored
}

func (c *Core) oneSessionReply(key string) (OneSessionReply, error) {
	s, ok, err := c.st.Session(key)
	if err != nil || !ok {
		return OneSessionReply{}, fail(contract.ReasonUnknownSession, "no session %s", key)
	}
	epoch, rev, _, _ := c.st.SessionCursor(key)
	wanted := c.transcriptsWanted()
	return OneSessionReply{Session: key, Ref: c.ref(key), Epoch: epoch, Rev: rev, Transcripts: wanted, ToolOutput: wanted && c.toolOutputWanted(),
		Full: wanted && s.PubEpoch == ""}, nil
}

// PublishSession creates or updates a session of ANet One: its title,
// project label, state, parent and the task of its latest turn.
func (c *Core) PublishSession(p OneSession) (OneSessionReply, error) {
	if !p.valid() {
		return OneSessionReply{}, fail("bad_session", "workspace and session are tokens of at most 128 characters")
	}
	switch p.State {
	case contract.SessionWorking, contract.SessionWaiting, contract.SessionIdle, contract.SessionEnded:
	default:
		return OneSessionReply{}, fail("bad_state", "state is working, waiting, idle or ended")
	}
	switch p.Outcome {
	case "":
	case "done", "failed", "cancelled":
		if p.State != contract.SessionIdle && p.State != contract.SessionEnded {
			return OneSessionReply{}, fail("bad_state", "an outcome is given with the state idle or ended")
		}
	default:
		return OneSessionReply{}, fail("bad_state", "outcome is done, failed or cancelled")
	}
	key := c.oneKeyOf(p.OneRef)
	x := store.Session{ID: key, Source: oneSource, SourceRef: hashRef(oneSource, p.Workspace+":"+p.Session), App: contract.AppANetOne,
		Thread: oneThread, Agent: contract.Clip(c.agent(p.Agent), contract.MaxNameBytes),
		Title: contract.Clip(firstLine(c.mask(p.Title)), contract.MaxTitleBytes), Label: contract.Clip(firstLine(p.Label), maxProjectName),
		State: p.State, Outcome: p.Outcome}
	if p.State == contract.SessionEnded {
		x.Ended = now()
	}
	if p.Parent != nil {
		if !p.Parent.valid() {
			return OneSessionReply{}, fail("bad_session", "parent names a session of ANet One")
		}
		if x.Parent = c.oneKeyOf(*p.Parent); x.Parent == key {
			return OneSessionReply{}, fail("bad_session", "a session is not its own parent")
		}
	}
	var task store.Task
	if p.Task != "" {
		t, ok, _ := c.st.Task(p.Task)
		if !ok {
			return OneSessionReply{}, fail("unknown_task", "no task %s", p.Task)
		}
		task, x.LastTask = t, t.ID
		x.Thread = t.Thread
		x.Delegated = t.Source == sourceDelegate
	}
	if err := c.st.PutPubSession(x); err != nil {
		return OneSessionReply{}, err
	}
	if task.ID != "" {
		turn := task.Turn
		if task.Session != key {
			n, _ := c.st.NextTurn(key)
			turn = n
		}
		c.st.SetTaskLink(task.ID, key, c.ref(key), turn)
		c.st.SetSessionTurn(key, task.ID, "")
		if x.Parent != "" && task.Parent == "" {
			if ps, ok, _ := c.st.Session(x.Parent); ok && ps.LastTask != "" && ps.LastTask != task.ID {
				c.st.SetTaskParent(task.ID, ps.LastTask, "")
			}
		}
	}
	c.sessionChanged(key)
	return c.oneSessionReply(key)
}

// OneEntry is an entry ANet One publishes: a compact entry of contract
// 1.2 with ANet One's revision of it, and its detail.
type OneEntry struct {
	contract.Entry
	Rev       int64  `json:"rev,omitempty"`
	Input     string `json:"input,omitempty"`
	InputCut  bool   `json:"input_cut,omitempty"`
	Diff      string `json:"diff,omitempty"`
	DiffCut   bool   `json:"diff_cut,omitempty"`
	Output    string `json:"output,omitempty"`
	OutputCut bool   `json:"output_cut,omitempty"`
}

// OneEntries is a publication of entries: added or changed entries and
// the seqs removed, of ANet One's numbering epoch. Full starts the copy
// again from these entries.
type OneEntries struct {
	Epoch   string     `json:"epoch"`
	Full    bool       `json:"full,omitempty"`
	Entries []OneEntry `json:"entries"`
	Removed []int64    `json:"removed,omitempty"`
}

// detail is the stored detail of a published entry.
type detail struct {
	Input     string `json:"input,omitempty"`
	InputCut  bool   `json:"input_cut,omitempty"`
	Diff      string `json:"diff,omitempty"`
	DiffCut   bool   `json:"diff_cut,omitempty"`
	Output    string `json:"output,omitempty"`
	OutputCut bool   `json:"output_cut,omitempty"`
}

// PublishEntries stores entries of an ANet One session, under the limits
// of a transcript: 4,000 characters per entry, 16 KiB per detail, a tool's
// output only when a device may read it, every text masked. A copy is
// kept only while a device may read transcripts; without one, what is kept
// is deleted and nothing is stored.
func (c *Core) PublishEntries(key string, p OneEntries) (OneSessionReply, error) {
	s, ok, err := c.st.Session(key)
	if err != nil {
		return OneSessionReply{}, err
	}
	if !ok || !published(s) {
		return OneSessionReply{}, fail(contract.ReasonUnknownSession, "no session %s of ANet One", key)
	}
	if !contract.ValidToken(p.Epoch, 32) {
		return OneSessionReply{}, fail("bad_epoch", "epoch is a token of at most 32 characters")
	}
	if len(p.Entries)+len(p.Removed) > MaxPublishEntries {
		return OneSessionReply{}, fail("too_many", "at most %d entries and removals in one call", MaxPublishEntries)
	}
	if !c.transcriptsWanted() {
		if s.PubEpoch != "" || c.st.HasEntries(key) {
			c.st.ResetPublished(key, "")
			c.sessionSignal(key)
		}
		return c.oneSessionReply(key)
	}
	if !p.Full && s.PubEpoch != p.Epoch {
		r, err := c.oneSessionReply(key)
		r.Full = true
		return r, err
	}
	output := c.toolOutputWanted()
	var put []store.PubEntry
	for _, e := range p.Entries {
		pe, err := c.pubEntry(e, output)
		if err != nil {
			return OneSessionReply{}, err
		}
		put = append(put, pe)
	}
	for _, seq := range p.Removed {
		if seq <= 0 {
			return OneSessionReply{}, fail("bad_entry", "a removed seq is positive")
		}
	}
	if p.Full {
		if err := c.st.ResetPublished(key, p.Epoch); err != nil {
			return OneSessionReply{}, err
		}
	}
	_, n, err := c.st.PublishEntries(key, put, p.Removed)
	if err != nil {
		return OneSessionReply{}, err
	}
	if n > 0 || p.Full {
		c.sessionSignal(key)
	}
	r, err := c.oneSessionReply(key)
	r.Stored = n
	return r, err
}

var entryRoles = []string{contract.RoleUser, contract.RoleAgent, contract.RoleTool, contract.RoleEvent}

var toolStates = []string{contract.ToolRunning, contract.ToolDone, contract.ToolError, contract.ToolDenied}

// pubEntry checks, masks and clips an entry ANet One publishes.
func (c *Core) pubEntry(e OneEntry, output bool) (store.PubEntry, error) {
	if e.Seq <= 0 || !slices.Contains(entryRoles, e.Role) || e.Turn < 0 || e.At < 0 {
		return store.PubEntry{}, fail("bad_entry", "an entry has a positive seq, a known role and a turn of 0 or more")
	}
	ce := contract.Entry{Seq: e.Seq, At: e.At, Turn: e.Turn, Role: e.Role, Sub: e.Sub, Cut: e.Cut}
	if !utf8.ValidString(e.Text) {
		return store.PubEntry{}, fail("bad_entry", "entry %d: text is not UTF-8", e.Seq)
	}
	text, cut := clipRunes(c.mask(e.Text), contract.MaxEntryRunes)
	ce.Text, ce.Cut = text, ce.Cut || cut
	state := ""
	if e.Role == contract.RoleTool {
		if e.Tool == nil || !slices.Contains(toolStates, e.Tool.State) || e.Tool.Name == "" {
			return store.PubEntry{}, fail("bad_entry", "entry %d: a tool entry names the tool and its state", e.Seq)
		}
		ce.Tool = &contract.ToolRef{ID: contract.Clip(e.Tool.ID, 128), Name: contract.Clip(e.Tool.Name, contract.MaxNameBytes*2),
			Label: contract.Clip(strings.Join(strings.Fields(c.mask(e.Tool.Label)), " "), contract.MaxActivityBytes), State: e.Tool.State}
		state = e.Tool.State
	}
	d := detail{Input: e.Input, InputCut: e.InputCut, Diff: e.Diff, DiffCut: e.DiffCut}
	if output {
		d.Output, d.OutputCut = e.Output, e.OutputCut
	}
	d = c.maskDetail(d)
	d.Input, cut = clipBytes(d.Input, contract.MaxDetailBytes)
	d.InputCut = d.InputCut || cut
	d.Diff, cut = clipBytes(d.Diff, contract.MaxDetailBytes)
	d.DiffCut = d.DiffCut || cut
	d.Output, cut = clipBytes(d.Output, contract.MaxDetailBytes)
	d.OutputCut = d.OutputCut || cut
	body, _ := json.Marshal(ce)
	det := ""
	if d != (detail{}) {
		b, _ := json.Marshal(d)
		det = string(b)
	}
	return store.PubEntry{Seq: e.Seq, Role: e.Role, Turn: e.Turn, Sub: e.Sub, State: state, Body: string(body), Detail: det, SrcRev: e.Rev}, nil
}

// maskDetail applies the rules of a Claude Code transcript's detail (see
// transcript.Detail) to the detail of a published entry: the input masked,
// and, when the input writes to a file that holds credentials (a path that
// risk.SecretPath names), what it writes withheld, the diff dropped and
// the output replaced by the mask; otherwise the diff and the output
// masked. Nothing changes while the switch redact is off. It is applied
// when an entry is stored and again when it is read, so that switching
// redact on also covers the copies stored before.
func (c *Core) maskDetail(d detail) detail {
	if !c.Policy().Redact {
		return d
	}
	in, _, secret := redact.Detail(d.Input)
	d.Input = in
	if secret {
		d.Diff, d.DiffCut = "", false
		if d.Output != "" {
			d.Output, d.OutputCut = redact.Mask, false
		}
		return d
	}
	d.Diff = c.mask(d.Diff)
	d.Output = c.mask(d.Output)
	return d
}

// maskEntry masks the texts of a published compact entry as they are read.
func (c *Core) maskEntry(e *contract.Entry) {
	e.Text = c.mask(e.Text)
	if e.Tool != nil {
		e.Tool.Label = c.mask(e.Tool.Label)
	}
}

// publishedDetail answers the query entry for a published entry: the
// compact entry with its detail, masked by the rules in force now, and the
// output only when allowed.
func (c *Core) publishedDetail(e store.IndexEntry, output bool) (contract.EntryDetail, error) {
	var out contract.EntryDetail
	if json.Unmarshal([]byte(e.Body), &out.Entry) != nil {
		return out, fail(contract.ReasonUnknown, "entry %d cannot be read", e.Seq)
	}
	out.Seq = e.Seq
	c.maskEntry(&out.Entry)
	var d detail
	if e.Detail != "" {
		json.Unmarshal([]byte(e.Detail), &d)
	}
	d = c.maskDetail(d)
	out.Input, out.InputCut, out.Diff, out.DiffCut = d.Input, d.InputCut, d.Diff, d.DiffCut
	if output {
		out.Output, out.OutputCut = d.Output, d.OutputCut
	}
	return out, nil
}

// DeleteOneSession deletes a session of ANet One with its copy.
func (c *Core) DeleteOneSession(key string) error {
	s, ok, err := c.st.Session(key)
	if err != nil {
		return err
	}
	if !ok || !published(s) {
		return fail(contract.ReasonUnknownSession, "no session %s of ANet One", key)
	}
	if err := c.st.DeleteSession(key); err != nil {
		return err
	}
	c.st.Audit(key, "session_deleted", map[string]any{"app": contract.AppANetOne})
	c.sessionSignal(key)
	return nil
}

// dropUnwanted deletes the copies ANet One published when no device may
// read transcripts any longer.
func (c *Core) dropUnwanted() {
	if c.transcriptsWanted() {
		return
	}
	n, err := c.st.DropPublished(oneSource)
	if err != nil {
		c.logf("copies of ANet One sessions: %v", err)
		return
	}
	if n > 0 {
		c.logf("removed the copies of %d ANet One sessions: no device may read transcripts", n)
		c.sessionSignal(listKey)
	}
}

// clipRunes keeps at most n characters of s.
func clipRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n]), true
}

// clipBytes keeps at most n bytes of s, at a character boundary.
func clipBytes(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return contract.Clip(s, n), true
}
