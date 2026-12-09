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
		var req struct{ ID, State, Text, Agent string }
		if !decode(w, r, &req) {
			return
		}
		if err := c.Finish(req.ID, req.State, req.Text, req.Agent); err != nil {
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
		ds, err := c.Store().Devices()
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
		}
		if !decode(w, r, &req) {
			return
		}
		if err := c.AddUpstream(req.AID, req.Name); err != nil {
			fail(w, err)
			return
		}
		reply(w, map[string]any{"ok": true})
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
	return mux
}

// AskResult is how the local interface reports an ask.
type AskResult struct {
	ID      string `json:"id"`
	State   string `json:"state"` // waiting, allowed, denied, chosen, expired, cancelled
	Choice  *int   `json:"choice,omitempty"`
	Option  string `json:"option,omitempty"`
	Scope   string `json:"scope,omitempty"`
	By      string `json:"by,omitempty"`
	Text    string `json:"text,omitempty"`
	Expires int64  `json:"expires"`
}

func AskView(a store.Ask) AskResult {
	r := AskResult{ID: a.Msg.ID, State: a.State, Choice: a.Choice, Scope: a.Scope, By: a.ByName, Text: a.AnswerText}
	if a.Msg.Ask != nil {
		r.Expires = a.Msg.Ask.Expires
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

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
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
