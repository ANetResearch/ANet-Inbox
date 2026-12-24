// Package localapi is the Inbox's interface for programs of the same user
// on this machine: the command line, the MCP server, the agent hooks and the
// desktop applications. It is HTTP with JSON over a Unix socket that only
// the user can open (mode 0600 in a 0700 directory).
package localapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// Handler serves the local interface.
func Handler(c *core.Core) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) { reply(w, c.Status()) })

	mux.HandleFunc("POST /v1/notify", func(w http.ResponseWriter, r *http.Request) {
		var req core.NoticeRequest
		if !decode(w, r, &req) {
			return
		}
		id, n, err := c.Notify(req)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id, "devices": n})
	})

	mux.HandleFunc("POST /v1/ask", func(w http.ResponseWriter, r *http.Request) {
		var req core.AskRequest
		if !decode(w, r, &req) {
			return
		}
		a, err := c.CreateAsk(req)
		if err != nil {
			fail(w, err)
			return
		}
		if wait := waitParam(r); wait > 0 {
			ctx, cancel := context.WithTimeout(r.Context(), wait)
			defer cancel()
			a, _ = c.WaitAsk(ctx, a.Msg.ID)
		}
		reply(w, AskView(a))
	})

	mux.HandleFunc("GET /v1/ask", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		ctx, cancel := context.WithTimeout(r.Context(), waitParam(r))
		defer cancel()
		a, err := c.WaitAsk(ctx, id)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, AskView(a))
	})

	mux.HandleFunc("POST /v1/ask/cancel", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.CancelAsk(req.ID); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /v1/tasks/next", func(w http.ResponseWriter, r *http.Request) {
		t, ok, err := c.NextTask(r.Context(), r.URL.Query().Get("thread"), waitParam(r))
		if err != nil {
			fail(w, err)
			return
		}
		if !ok {
			reply(w, map[string]any{"task": nil})
			return
		}
		reply(w, map[string]any{"task": t})
	})

	mux.HandleFunc("GET /v1/tasks/input", func(w http.ResponseWriter, r *http.Request) {
		in, err := c.TaskInput(r.URL.Query().Get("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"input": in})
	})

	mux.HandleFunc("POST /v1/tasks/progress", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID, State, Step string }
		if !decode(w, r, &req) {
			return
		}
		if err := c.Progress(req.ID, req.State, req.Step); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /v1/tasks/finish", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID, State, Text, Agent string
			IdleS                  *int `json:"idle_s"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.FinishIdle(req.ID, req.State, req.Text, req.Agent, req.IdleS); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		after, _ := strconv.ParseInt(q.Get("after"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		if wait := waitParam(r); wait > 0 {
			// Long poll: return as soon as something newer than `after` arrives.
			ch := c.Changed()
			if ms, _ := c.Store().Messages(q.Get("thread"), after, 1); len(ms) == 0 {
				select {
				case <-ch:
				case <-time.After(wait):
				case <-r.Context().Done():
				}
			}
		}
		ms, err := c.Store().Messages(q.Get("thread"), after, limit)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"messages": ms})
	})

	mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		ds, err := c.DevicesWithRing()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"devices": ds})
	})

	mux.HandleFunc("POST /v1/devices", func(w http.ResponseWriter, r *http.Request) {
		var d contract.PairDevice
		if !decode(w, r, &d) {
			return
		}
		dev, err := c.AddDevice(d, "local")
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, dev)
	})

	mux.HandleFunc("POST /v1/devices/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AID string `json:"aid"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.RemoveDevice(req.AID); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /v1/pair", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Minutes int `json:"minutes"`
		}
		if !decode(w, r, &req) {
			return
		}
		p, err := c.OpenPair(req.Minutes)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"text": p.String(), "code": p.Code, "expires": p.Exp, "aid": p.AID})
	})

	// The panel (ANet Local's menu bar, ANet One): this Inbox's requests and
	// those of the Inboxes this machine belongs to. ?since=<seq>&wait=<s>
	// waits until the panel changes.
	mux.HandleFunc("GET /v1/panel", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		p, err := c.WaitPanel(r.Context(), since, min(waitParam(r), 60*time.Second))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, p)
	})

	mux.HandleFunc("POST /v1/panel/answer", func(w http.ResponseWriter, r *http.Request) {
		var a core.PanelAnswer
		if !decode(w, r, &a) {
			return
		}
		ack, err := c.AnswerFromPanel(a)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, ack)
	})

	mux.HandleFunc("POST /v1/panel/send", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Inbox string `json:"inbox"`
			Text  string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		id, err := c.SendFromPanel(req.Inbox, req.Text)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id})
	})

	// Inboxes whose device group this machine belongs to.
	mux.HandleFunc("GET /v1/upstreams", func(w http.ResponseWriter, r *http.Request) {
		us, err := c.Upstreams()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"inboxes": us})
	})

	mux.HandleFunc("POST /v1/upstreams", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AID  string `json:"aid"`
			Name string `json:"name"`
			Peer bool   `json:"peer"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.AddUpstream(req.AID, req.Name, req.Peer); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	// Join another Inbox of the owner's as a desktop of contract 1.1, with
	// the pairing text it shows ("Add a computer").
	mux.HandleFunc("POST /v1/upstreams/join", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		u, err := c.JoinUpstream(r.Context(), req.Text)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, u)
	})

	mux.HandleFunc("POST /v1/upstreams/remove", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AID string `json:"aid"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.RemoveUpstream(req.AID); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	// This Inbox's inbox.query/1 for the owner's application on this
	// computer: the same operations and answers as through the node
	// (sessions, session, transcript and entry of 1.2 among them).
	mux.HandleFunc("POST /v1/query", func(w http.ResponseWriter, r *http.Request) {
		var q contract.Query
		if !decode(w, r, &q) {
			return
		}
		out, err := c.LocalQueryCtx(r.Context(), q)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	// An upstream's inbox.query/1, for a desktop application that shows
	// that Inbox's tasks.
	mux.HandleFunc("POST /v1/upstreams/{aid}/query", func(w http.ResponseWriter, r *http.Request) {
		var q contract.Query
		if !decode(w, r, &q) {
			return
		}
		out, err := c.QueryUpstream(r.Context(), r.PathValue("aid"), q)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	})

	upstreamRoutes(mux, c)
	agentRoutes(mux, c)
	ownerRoutes(mux, c)
	oneRoutes(mux, c)
	computerRoutes(mux, c)
	return mux
}

// upstreamRoutes serve the mirror of the upstream Inboxes: their tasks and
// each task's conversation, and the owner's actions on them.
func upstreamRoutes(mux *http.ServeMux, c *core.Core) {
	// Declare this Inbox to an upstream as a member. The body may name
	// the features of contract 1.2 the owner's application reads through
	// the query proxy: {"contract": "1.2", "features": ["session",
	// "transcript", "resume"]}; without a body, those named before.
	mux.HandleFunc("POST /v1/upstreams/{aid}/hello", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Contract string   `json:"contract"`
			Features []string `json:"features"`
		}
		if !decode(w, r, &req) {
			return
		}
		out, err := c.HelloUpstream(r.Context(), r.PathValue("aid"), req.Features)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	})

	tasks := func(w http.ResponseWriter, r *http.Request, inbox string) {
		q := r.URL.Query()
		since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		ts, err := c.UpstreamTasks(inbox, q.Get("state"), since, limit)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"tasks": ts})
	}
	// The mirrored tasks of every upstream, or of one.
	mux.HandleFunc("GET /v1/upstreams/tasks", func(w http.ResponseWriter, r *http.Request) { tasks(w, r, "") })
	mux.HandleFunc("GET /v1/upstreams/{aid}/tasks", func(w http.ResponseWriter, r *http.Request) { tasks(w, r, r.PathValue("aid")) })

	// Read the upstream's task list through the query proxy into the mirror.
	mux.HandleFunc("POST /v1/upstreams/{aid}/tasks/refresh", func(w http.ResponseWriter, r *http.Request) {
		n, err := c.RefreshUpstreamTasks(r.Context(), r.PathValue("aid"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"tasks": n})
	})

	// A mirrored task with its conversation; ?refresh=1 reads it from the
	// upstream first.
	mux.HandleFunc("GET /v1/upstreams/{aid}/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		var td core.MirrorDetail
		var err error
		if r.URL.Query().Get("refresh") == "1" {
			td, err = c.RefreshUpstreamTask(r.Context(), r.PathValue("aid"), r.PathValue("id"))
		} else {
			td, err = c.UpstreamTask(r.PathValue("aid"), r.PathValue("id"))
		}
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, td)
	})

	// The owner's text to a task of an upstream; with resume (1.2), sent
	// at once and answered with the upstream's decision (resumed, turn).
	mux.HandleFunc("POST /v1/upstreams/{aid}/tasks/{id}/message", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text   string `json:"text"`
			Resume bool   `json:"resume"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Resume {
			out, err := c.ResumeUpstreamTask(r.Context(), r.PathValue("aid"), r.PathValue("id"), req.Text)
			if err != nil {
				fail(w, err)
				return
			}
			reply(w, out)
			return
		}
		id, err := c.SendToUpstreamTask(r.PathValue("aid"), r.PathValue("id"), req.Text)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id, "state": "sent"})
	})

	mux.HandleFunc("POST /v1/upstreams/{aid}/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, err := c.CancelUpstreamTask(r.PathValue("aid"), r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id, "state": "sent"})
	})

	// A new task for the agents of a thread of the upstream.
	mux.HandleFunc("POST /v1/upstreams/{aid}/tasks", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Thread string `json:"thread"`
			Text   string `json:"text"`
		}
		if !decode(w, r, &req) {
			return
		}
		id, err := c.SubmitUpstreamTask(r.PathValue("aid"), req.Thread, req.Text)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id, "state": "sent"})
	})
}

// agentRoutes are the agent side of contract 1.1: tasks an agent declares,
// their status and texts, and what the owner sends them.
func agentRoutes(mux *http.ServeMux, c *core.Core) {
	mux.HandleFunc("POST /v1/agent/tasks", func(w http.ResponseWriter, r *http.Request) {
		var req core.TaskRequest
		if !decode(w, r, &req) {
			return
		}
		t, fresh, err := c.StartTask(req)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": t.ID, "fresh": fresh, "state": t.State, "provisional": t.Provisional})
	})

	mux.HandleFunc("POST /v1/agent/tasks/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		var st contract.Status
		if !decode(w, r, &st) {
			return
		}
		if err := c.TaskStatus(r.PathValue("id"), st); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /v1/agent/tasks/{id}/say", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
			Pri  *int   `json:"pri,omitempty"`
		}
		if !decode(w, r, &req) {
			return
		}
		id, err := c.Say(r.PathValue("id"), req.Text, req.Pri)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id})
	})

	mux.HandleFunc("POST /v1/agent/tasks/{id}/finish", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			State, Text, Agent string
			IdleS              *int `json:"idle_s"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.FinishIdle(r.PathValue("id"), req.State, req.Text, req.Agent, req.IdleS); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	// ?wait=<s>: wait for the owner's text or the end of the task.
	mux.HandleFunc("GET /v1/agent/tasks/{id}/inbound", func(w http.ResponseWriter, r *http.Request) {
		in, err := c.WaitInbound(r.Context(), r.PathValue("id"), min(waitParam(r), 600*time.Second))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, in)
	})

	// A hook's report of an interactive session; inbound is the owner's
	// messages taken for the session (events deliver, and start or stop
	// with deliver).
	mux.HandleFunc("POST /v1/turns", func(w http.ResponseWriter, r *http.Request) {
		var tr core.Turn
		if !decode(w, r, &tr) {
			return
		}
		res, err := c.Turn(tr)
		if err != nil {
			fail(w, err)
			return
		}
		in := res.Inbound
		if in == nil {
			in = []store.Input{}
		}
		t := res.Task
		reply(w, map[string]any{"task": t.ID, "state": t.State, "provisional": t.Provisional, "inbound": in})
	})

	// The task an agent of a thread works on (MCP tools attach to it).
	mux.HandleFunc("GET /v1/agent/tasks/open", func(w http.ResponseWriter, r *http.Request) {
		t, ok, err := c.OpenAgentTask(r.URL.Query().Get("thread"))
		if err != nil {
			fail(w, err)
			return
		}
		if !ok {
			reply(w, map[string]any{"task": nil})
			return
		}
		reply(w, map[string]any{"task": map[string]any{"id": t.ID, "thread": t.Thread, "title": t.Title, "provisional": t.Provisional}})
	})

	mux.HandleFunc("POST /v1/presence", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Present bool `json:"present"`
			TTL     int  `json:"ttl_s"`
		}
		if !decode(w, r, &req) {
			return
		}
		c.ReportPresence(req.Present, req.TTL)
		reply(w, map[string]any{"present": c.Present()})
	})
}

// ownerRoutes serve the owner's applications on this machine: the tasks,
// the routing policy and the grants.
func ownerRoutes(mux *http.ServeMux, c *core.Core) {
	mux.HandleFunc("GET /v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		ts, err := c.Tasks(q.Get("state"), since, limit)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"tasks": ts})
	})

	mux.HandleFunc("GET /v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		td, err := c.Task(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, td)
	})

	// The owner's text to a task; with resume (1.2), a text to a turn of
	// an ended session resumes the session (resumed, turn).
	mux.HandleFunc("POST /v1/tasks/{id}/message", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text   string `json:"text"`
			Resume bool   `json:"resume"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Resume {
			out, err := c.ResumeTask(r.PathValue("id"), req.Text)
			if err != nil {
				fail(w, err)
				return
			}
			reply(w, out)
			return
		}
		id, state, err := c.SendToTask(r.PathValue("id"), req.Text)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id, "task": state})
	})

	// Start the owner's messages held for an ended turn as a new task.
	mux.HandleFunc("POST /v1/tasks/{id}/followup", func(w http.ResponseWriter, r *http.Request) {
		id, err := c.StartHeld(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"id": id})
	})

	mux.HandleFunc("POST /v1/tasks/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		if err := c.CancelTask(r.PathValue("id"), ""); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	mux.HandleFunc("GET /v1/routing", func(w http.ResponseWriter, r *http.Request) { reply(w, c.Policy()) })

	// The body is a JSON merge patch of the policy: objects merge, null
	// restores a default.
	mux.HandleFunc("POST /v1/routing", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			fail(w, err)
			return
		}
		p, err := c.PatchPolicy(body)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, p)
	})

	mux.HandleFunc("POST /v1/routing/reset", func(w http.ResponseWriter, r *http.Request) {
		p, err := c.ResetPolicy()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, p)
	})

	mux.HandleFunc("GET /v1/grants", func(w http.ResponseWriter, r *http.Request) {
		gs, err := c.Grants(r.URL.Query().Get("all") == "1")
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"grants": gs})
	})

	// A collaborator grant: made only here, on this computer.
	mux.HandleFunc("POST /v1/grants", func(w http.ResponseWriter, r *http.Request) {
		var req core.PeerGrantRequest
		if !decode(w, r, &req) {
			return
		}
		g, err := c.GrantPeer(req)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, g)
	})

	mux.HandleFunc("POST /v1/grants/revoke", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.RevokeGrant(req.ID); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})
}

// AskResult is how the local interface reports an ask. Choices, Values,
// Via and Grant are those of contract 1.1: Values gives the answer to a
// question-like request as one list per question (the labels chosen, or
// the free text).
type AskResult struct {
	ID      string     `json:"id"`
	State   string     `json:"state"` // waiting, allowed, denied, chosen, expired, cancelled
	Choice  *int       `json:"choice,omitempty"`
	Option  string     `json:"option,omitempty"`
	Scope   string     `json:"scope,omitempty"`
	By      string     `json:"by,omitempty"`
	Text    string     `json:"text,omitempty"`
	Expires int64      `json:"expires"`
	Choices []int      `json:"choices,omitempty"`
	Values  [][]string `json:"values,omitempty"`
	Via     string     `json:"via,omitempty"`
	Grant   string     `json:"grant,omitempty"` // the grant that allowed it without asking
	Until   int64      `json:"until,omitempty"`
	Form    string     `json:"form,omitempty"` // the request's form (1.1)
}

func AskView(a store.Ask) AskResult {
	r := AskResult{ID: a.Msg.ID, State: a.State, Choice: a.Choice, Scope: a.Scope, By: a.ByName, Text: a.AnswerText,
		Choices: a.Choices, Values: core.AnswerValues(a), Via: a.Via, Grant: a.Grant, Until: a.Until}
	if a.Msg.Ask != nil {
		r.Expires, r.Form = a.Msg.Ask.Expires, a.Msg.Ask.Form
		if a.Choice != nil && *a.Choice < len(a.Msg.Ask.Options) {
			r.Option = a.Msg.Ask.Options[*a.Choice]
		}
	}
	return r
}

func waitParam(r *http.Request) time.Duration {
	s, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	return time.Duration(min(max(s, 0), 3600)) * time.Second
}

// MaxBody is the largest request body of an endpoint, and MaxEntriesBody
// that of POST /v1/one/sessions/{key}/entries. A larger body is refused
// with status 413 and too_large.
const (
	MaxBody        = 1 << 20
	MaxEntriesBody = 16 << 20
)

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeN(w, r, v, MaxBody)
}

// decodeN reads a JSON body of at most limit bytes into v.
func decodeN(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err == nil && int64(len(body)) > limit {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		json.NewEncoder(w).Encode(map[string]string{"error": "too_large", "message": "the body is larger than " + strconv.FormatInt(limit>>20, 10) + " MiB"})
		return false
	}
	if err == nil && len(body) > 0 {
		err = json.Unmarshal(body, v)
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		reply(w, map[string]string{"error": "bad_request", "message": err.Error()})
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, err error) {
	code, msg := "internal", err.Error()
	var ce *contract.Error
	var e *core.Error
	switch {
	case errors.As(err, &ce):
		code, msg = ce.Code, ce.Detail
	case errors.As(err, &e):
		code, msg = e.Code, e.Msg
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": msg})
}

// ------------------------------------------------------------- client

// Client calls the local interface of a running Inbox.
type Client struct {
	Socket string
	http   *http.Client
}

func NewClient(socket string) *Client {
	return &Client{Socket: socket, http: &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}}}
}

// APIError is a refusal of the local interface.
type APIError struct {
	Code    string `json:"error"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return e.Code
	}
	return e.Code + ": " + e.Message
}

// Do calls method path with body (nil for none) and decodes the answer.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://inbox"+path, rd)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("the Inbox is not running (%s): start it with: anet-inbox serve", c.Socket)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		e := &APIError{}
		if json.Unmarshal(raw, e) != nil || e.Code == "" {
			e.Code = resp.Status
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}
