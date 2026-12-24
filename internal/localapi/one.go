package localapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// oneRoutes serve ANet One on this computer (contract 1.3): its
// registration, the copies of its sessions, the projects a device may
// start work in, the tasks devices start and other computers delegate,
// and the presence of its windows. docs/reference/local-api.rst describes
// every endpoint.
func oneRoutes(mux *http.ServeMux, c *core.Core) {
	mux.HandleFunc("POST /v1/one/hello", func(w http.ResponseWriter, r *http.Request) {
		var h core.OneHello
		if !decode(w, r, &h) {
			return
		}
		reply(w, c.OneRegister(h))
	})

	mux.HandleFunc("GET /v1/one/status", func(w http.ResponseWriter, r *http.Request) { reply(w, c.OneStatus()) })

	mux.HandleFunc("POST /v1/one/bye", func(w http.ResponseWriter, r *http.Request) {
		n, err := c.OneUnregister()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true, "tasks": n})
	})

	mux.HandleFunc("POST /v1/one/projects", func(w http.ResponseWriter, r *http.Request) {
		var p core.OneProjects
		if !decode(w, r, &p) {
			return
		}
		if err := c.SetOneProjects(p); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	})

	// ?wait=<s> (at most 60): wait for a task to arrive.
	mux.HandleFunc("GET /v1/one/work", func(w http.ResponseWriter, r *http.Request) {
		wk, ok, err := c.NextWork(r.Context(), min(waitParam(r), 60*time.Second))
		if err != nil {
			fail(w, err)
			return
		}
		if !ok {
			reply(w, map[string]any{"work": nil})
			return
		}
		reply(w, map[string]any{"work": wk})
	})

	mux.HandleFunc("POST /v1/one/work/{id}/session", func(w http.ResponseWriter, r *http.Request) {
		var ref core.OneRef
		if !decode(w, r, &ref) {
			return
		}
		out, err := c.LinkWork(r.PathValue("id"), ref)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	mux.HandleFunc("POST /v1/one/sessions", func(w http.ResponseWriter, r *http.Request) {
		var s core.OneSession
		if !decode(w, r, &s) {
			return
		}
		out, err := c.PublishSession(s)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	mux.HandleFunc("POST /v1/one/sessions/{key}/entries", func(w http.ResponseWriter, r *http.Request) {
		var p core.OneEntries
		if !decodeN(w, r, &p, MaxEntriesBody) {
			return
		}
		out, err := c.PublishEntries(r.PathValue("key"), p)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	deleteSession := func(w http.ResponseWriter, r *http.Request) {
		if err := c.DeleteOneSession(r.PathValue("key")); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
	}
	mux.HandleFunc("POST /v1/one/sessions/{key}/delete", deleteSession)
	mux.HandleFunc("DELETE /v1/one/sessions/{key}", deleteSession)

	mux.HandleFunc("POST /v1/one/presence", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Visible bool   `json:"visible"`
			Focus   string `json:"focus"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.ReportDesktopPresence(req.Visible, req.Focus); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true, "time": time.Now().Unix()})
	})
}

// computerRoutes serve the owner's other computers, the switch that
// accepts work from their agents, and the subtasks delegated to them.
func computerRoutes(mux *http.ServeMux, c *core.Core) {
	mux.HandleFunc("GET /v1/computers", func(w http.ResponseWriter, r *http.Request) {
		cs, err := c.Computers()
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"computers": cs})
	})

	mux.HandleFunc("POST /v1/computers/accept", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Computer string `json:"computer"`
			Accept   bool   `json:"accept"`
		}
		if !decode(w, r, &req) {
			return
		}
		x, err := c.SetAcceptWork(req.Computer, req.Accept)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, x)
	})

	// Run on: the projects of a computer whose Inbox this one joined, and a
	// task started there (task.op "new"), answered by that computer.
	mux.HandleFunc("POST /v1/computers/projects", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Computer string `json:"computer"`
		}
		if !decode(w, r, &req) {
			return
		}
		out, err := c.ComputerProjects(r.Context(), req.Computer)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	mux.HandleFunc("POST /v1/computers/tasks", func(w http.ResponseWriter, r *http.Request) {
		var req core.ComputerTaskRequest
		if !decode(w, r, &req) {
			return
		}
		out, err := c.StartOnComputer(r.Context(), req)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	mux.HandleFunc("POST /v1/delegations", func(w http.ResponseWriter, r *http.Request) {
		var req core.DelegateRequest
		if !decode(w, r, &req) {
			return
		}
		d, err := c.Delegate(req)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, d)
	})

	// ?since=<rev>&limit=<n>&wait=<s> (at most 60): the delegations changed
	// after the revision since, waiting for a change.
	mux.HandleFunc("GET /v1/delegations", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		since, _ := strconv.ParseInt(q.Get("since"), 10, 64)
		limit, _ := strconv.Atoi(q.Get("limit"))
		out, err := c.WaitDelegations(r.Context(), since, limit, min(waitParam(r), 60*time.Second))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, out)
	})

	mux.HandleFunc("GET /v1/delegations/{id}", func(w http.ResponseWriter, r *http.Request) {
		d, err := c.Delegation(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, d)
	})

	mux.HandleFunc("POST /v1/delegations/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		d, err := c.CancelDelegation(r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, d)
	})
}
