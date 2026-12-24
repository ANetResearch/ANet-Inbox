// Package mcp serves the Inbox to agents as an MCP server over stdio
// (newline-delimited JSON-RPC 2.0). It is a thin client of the local
// interface: every tool call is one request to the running Inbox.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"

	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

type tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func obj(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

func arr(desc string, items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items, "description": desc}
}

func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

const short = " Keep it short; never include secrets, tokens or passwords."

// tools are the MCP tools of contract 1.1. A tool that concerns a task
// takes its id, else the task this run is bound to (ANET_INBOX_TASK), else
// the task the agent of this thread works on (the turn a session's hooks
// opened, or a task declared with start_task).
var tools = []tool{
	{"notify", "Send a notice to the owner's devices (ANet Card, phone, desktop): a long job finished or failed, or something needs attention. A card shows about 190 bytes." + short,
		obj(map[string]any{"text": str("The notice"), "title": str("Optional short title"), "priority": num("0 silent, 1 normal (default), 2 urgent: vibrates the card")}, "text")},
	{"say", "Send a message to the owner about the current task; the owner may reply, and the reply reaches you at your next tool call or through the messages tool. Without a task, a plain message." + short,
		obj(map[string]any{"text": str("The message"), "task_id": str("The task (default: the current one)"), "priority": num("0 silent, 1 normal (default), 2 urgent")}, "text")},
	{"ask", "Ask the owner to decide, on their card, phone or desktop, and wait for the answer. An approval returns allowed, denied or expired (treat expired as denied). A choice (options) returns the option chosen. A question (form question) accepts the options as suggestions or the owner's own words; form multi lets the owner choose several; form questions asks up to 4 questions at once. A card shows at most 3 options of 18 bytes. Never proceed with a risky action unless the result is allowed." + short,
		obj(map[string]any{
			"question": str("One line: what you want to do or ask"),
			"form":     map[string]any{"type": "string", "enum": []string{"approval", "confirm", "choice", "question", "multi", "questions"}, "description": "Default: approval, or choice when options are given"},
			"risk":     num("0 low, 1 medium, 2 high (deleting, sending outside, paying, credentials). A card cannot approve risk 2."),
			"category": str("exec, write, delete, send, read, files, calendar, pay or other"),
			"options":  arr("The options of a choice, multi or question", map[string]any{"type": "string"}),
			"free":     num("question: the longest answer in words, in bytes (default 500, at most 2000)"),
			"min":      num("multi: the fewest options to choose (default 1)"),
			"max":      num("multi: the most options to choose (default all)"),
			"questions": arr("questions: up to 4", obj(map[string]any{
				"text": str("The question"), "header": str("A label of at most 12 characters"),
				"options": arr("2 to 4 suggested answers", obj(map[string]any{"label": str("At most 64 bytes"), "desc": str("Optional")}, "label")),
				"multi":   boolean("Several answers may be chosen"),
			}, "text")),
			"ttl_s":   num("Seconds to wait before the request expires (default 300)"),
			"detail":  str("Details shown on phones and desktops"),
			"task_id": str("The task (default: the current one)"),
		}, "question")},
	{"start_task", "Declare the task you are working on, so that the owner's devices show it with its progress and result. Returns the task id; in a session whose turns the Inbox already tracks, the current turn becomes this task.",
		obj(map[string]any{"title": str("At most 120 bytes: what the task achieves")}, "title")},
	{"report_progress", "Report a milestone of the current task: the step you are on and its place in the plan. Devices coalesce frequent reports; report milestones, not every action.",
		obj(map[string]any{"step": str("At most 80 bytes"), "n": num("The step's place in the plan"), "of": num("The number of steps"),
			"pct": num("Optional percentage 0–100"), "state": str("running (default) or waiting"), "task_id": str("The task (default: the current one)")}, "step")},
	{"finish_task", "Finish the current task and send its result to the owner's devices. Start the text with the outcome; a card shows only the first 190 bytes." + short,
		obj(map[string]any{"text": str("The result"), "state": str("done (default), failed or cancelled"), "task_id": str("The task (default: the current one)")}, "text")},
	{"next_task", "Take the next task the owner sent from a device (for example a voice instruction from ANet Card). Waits up to wait_s seconds. Returns the task id and text, or nothing.",
		obj(map[string]any{"wait_s": num("Seconds to wait for a task (0–600, default 0)"), "thread": str("Only tasks of this thread")})},
	{"messages", "Read the owner's messages to the current task, waiting up to wait_s seconds for one. Also tells whether the owner cancelled the task.",
		obj(map[string]any{"wait_s": num("Seconds to wait (0–600, default 0)"), "task_id": str("The task (default: the current one)")})},
	{"inbox", "List recent messages between the owner's devices and this machine.", obj(map[string]any{"limit": num("At most this many (default 20)")})},
}

// server is one MCP session.
type server struct {
	cl      *localapi.Client
	version string
	app     string // claude-code when the client is Claude Code, else mcp
	thread  string
	agent   string
	task    string // the task this run is bound to (ANET_INBOX_TASK)
}

// Serve runs the MCP server until in ends.
func Serve(cl *localapi.Client, in io.Reader, out io.Writer, version string) error {
	srv := &server{cl: cl, version: version, app: contract.AppMCP, task: os.Getenv("ANET_INBOX_TASK")}
	if !contract.ValidToken(srv.task, contract.MaxIDLen) {
		srv.task = ""
	}
	srv.setClient("")
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	enc := json.NewEncoder(out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
			continue
		}
		if len(req.ID) == 0 {
			continue // a notification
		}
		result, rpcErr := srv.handle(req.Method, req.Params)
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

// setClient takes the thread from ANET_INBOX_THREAD or the working
// directory, the rule of the hooks: claude:<directory> for Claude Code,
// mcp:<directory> for other clients.
func (s *server) setClient(name string) {
	wd, _ := os.Getwd()
	s.app, s.agent = contract.AppMCP, "Agent"
	if name == "claude-code" {
		s.app, s.agent = contract.AppClaudeCode, "Claude Code"
	}
	if a := os.Getenv("ANET_INBOX_AGENT"); a != "" {
		s.agent = a
	}
	if t := os.Getenv("ANET_INBOX_THREAD"); t != "" {
		s.thread = t
	} else if s.app == contract.AppClaudeCode {
		s.thread = hooks.ThreadFor("claude", wd)
	} else {
		s.thread = hooks.ThreadFor("mcp", wd)
	}
}

func (s *server) handle(method string, params json.RawMessage) (any, map[string]any) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
			ClientInfo      struct {
				Name string `json:"name"`
			} `json:"clientInfo"`
		}
		json.Unmarshal(params, &p)
		s.setClient(p.ClientInfo.Name)
		v := p.ProtocolVersion
		if v == "" {
			v = "2025-06-18"
		}
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo":   map[string]any{"name": "anet-inbox", "version": s.version},
			"instructions": "ANet Inbox reaches the owner's devices (ANet Card, ANetHi, desktop). Ask before risky actions with ask; declare a long task with start_task, report its milestones and finish it; talk to the owner with say and read the replies with messages. Keep texts short and never include secrets."}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params"}
		}
		text, err := s.call(p.Name, p.Arguments)
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + method}
}

func arg(args map[string]any, k string) string { v, _ := args[k].(string); return v }

func n(args map[string]any, k string, def int) int {
	switch v := args[k].(type) {
	case float64:
		return int(v)
	case string:
		var i int
		if _, err := fmt.Sscan(v, &i); err == nil {
			return i
		}
	}
	return def
}

func strs(args map[string]any, k string) []string {
	var out []string
	if vs, ok := args[k].([]any); ok {
		for _, v := range vs {
			out = append(out, fmt.Sprint(v))
		}
	}
	return out
}

// taskOf returns the task a call concerns: its task_id, else the bound
// task, else the task the agent of the thread works on.
func (s *server) taskOf(ctx context.Context, args map[string]any) (string, error) {
	if id := arg(args, "task_id"); id != "" {
		return id, nil
	}
	if s.task != "" {
		return s.task, nil
	}
	var r struct {
		Task *struct {
			ID string `json:"id"`
		} `json:"task"`
	}
	if err := s.cl.Do(ctx, "GET", "/v1/agent/tasks/open?thread="+url.QueryEscape(s.thread), nil, &r); err != nil {
		return "", err
	}
	if r.Task == nil {
		return "", nil
	}
	return r.Task.ID, nil
}

var errNoTask = fmt.Errorf("no current task: declare one with start_task, or give task_id")

func (s *server) call(name string, args map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	cl := s.cl
	switch name {
	case "notify":
		pri := n(args, "priority", 1)
		var r struct {
			ID      string `json:"id"`
			Devices int    `json:"devices"`
		}
		if err := cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Text: arg(args, "text"), Title: arg(args, "title"), Pri: &pri, Agent: s.agent, Thread: s.thread}, &r); err != nil {
			return "", err
		}
		return fmt.Sprintf("Sent %s to %d devices.", r.ID, r.Devices), nil
	case "say", "send":
		id := ""
		if name == "say" {
			var err error
			if id, err = s.taskOf(ctx, args); err != nil {
				return "", err
			}
		}
		if id == "" {
			var r struct {
				ID      string `json:"id"`
				Devices int    `json:"devices"`
			}
			if err := cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Text: arg(args, "text"), Kind: "text", Thread: s.thread, Agent: s.agent}, &r); err != nil {
				return "", err
			}
			return fmt.Sprintf("Sent %s to %d devices.", r.ID, r.Devices), nil
		}
		body := map[string]any{"text": arg(args, "text")}
		if _, ok := args["priority"]; ok {
			body["pri"] = n(args, "priority", 1)
		}
		var r struct {
			ID string `json:"id"`
		}
		if err := cl.Do(ctx, "POST", "/v1/agent/tasks/"+id+"/say", body, &r); err != nil {
			return "", err
		}
		return fmt.Sprintf("Sent %s about task %s.", r.ID, id), nil
	case "ask":
		return s.ask(ctx, args)
	case "start_task":
		var r struct {
			ID    string `json:"id"`
			Fresh bool   `json:"fresh"`
		}
		if err := cl.Do(ctx, "POST", "/v1/agent/tasks", core.TaskRequest{Thread: s.thread, Agent: s.agent, App: s.app, Source: "mcp",
			Title: arg(args, "title"), Attach: true}, &r); err != nil {
			return "", err
		}
		s.task = r.ID
		if !r.Fresh {
			return fmt.Sprintf("Task %s (the current turn, now shown on the owner's devices).", r.ID), nil
		}
		return fmt.Sprintf("Task %s.", r.ID), nil
	case "report_progress":
		id, err := s.taskOf(ctx, args)
		if err != nil {
			return "", err
		}
		if id == "" {
			id = arg(args, "id") // contract 1.0 callers
		}
		if id == "" {
			return "", errNoTask
		}
		st := contract.Status{State: arg(args, "state"), Ev: contract.EvMilestone, Step: arg(args, "step"), N: n(args, "n", 0), Of: n(args, "of", 0)}
		if st.State == "waiting" {
			st.Ev = contract.EvWaiting
		}
		if _, ok := args["pct"]; ok {
			p := n(args, "pct", 0)
			st.Pct = &p
		}
		if err := cl.Do(ctx, "POST", "/v1/agent/tasks/"+id+"/status", st, nil); err != nil {
			return "", err
		}
		return "Reported.", nil
	case "finish_task":
		id, err := s.taskOf(ctx, args)
		if err != nil {
			return "", err
		}
		if id == "" {
			id = arg(args, "id")
		}
		if id == "" {
			return "", errNoTask
		}
		// The terminal's idle time, as for ask: a result reaches phones
		// without an alert while the owner is at the computer.
		body := map[string]any{"State": arg(args, "state"), "Text": arg(args, "text")}
		if os.Getenv("ANET_INBOX_HEADLESS") != "1" {
			if idle := terminalIdle(); idle != nil {
				body["idle_s"] = *idle
			}
		}
		if err := cl.Do(ctx, "POST", "/v1/agent/tasks/"+id+"/finish", body, nil); err != nil {
			return "", err
		}
		if id == s.task {
			s.task = os.Getenv("ANET_INBOX_TASK")
		}
		return "Finished; the result was sent to the owner's devices.", nil
	case "next_task":
		var r struct {
			Task *store.Task `json:"task"`
		}
		wait := min(max(n(args, "wait_s", 0), 0), 600)
		q := fmt.Sprintf("/v1/tasks/next?wait=%d", wait)
		if t := arg(args, "thread"); t != "" {
			q += "&thread=" + url.QueryEscape(t)
		}
		if err := cl.Do(ctx, "GET", q, nil, &r); err != nil {
			return "", err
		}
		if r.Task == nil {
			return "No task.", nil
		}
		b, _ := json.Marshal(map[string]any{"id": r.Task.ID, "text": r.Task.Text, "thread": r.Task.Thread, "voice_file": r.Task.Voice})
		return string(b), nil
	case "messages", "task_input":
		id, err := s.taskOf(ctx, args)
		if err != nil {
			return "", err
		}
		if id == "" {
			id = arg(args, "id")
		}
		if id == "" {
			return "", errNoTask
		}
		wait := min(max(n(args, "wait_s", 0), 0), 600)
		var in core.Inbound
		if err := cl.Do(ctx, "GET", fmt.Sprintf("/v1/agent/tasks/%s/inbound?wait=%d", id, wait), nil, &in); err != nil {
			return "", err
		}
		var b strings.Builder
		for _, m := range in.Inputs {
			if m.Peer {
				b.WriteString(core.InputText(m) + "\n")
				continue
			}
			from := m.FromName
			if from == "" {
				from = "the owner"
			}
			fmt.Fprintf(&b, "Message from the owner (%s): %s\n", from, m.Text)
		}
		if in.Ended {
			fmt.Fprintf(&b, "The task has ended (%s); stop working on it.\n", in.State)
		}
		if b.Len() == 0 {
			return "No new messages.", nil
		}
		return strings.TrimSpace(b.String()), nil
	case "inbox":
		var r struct {
			Messages []store.Message `json:"messages"`
		}
		if err := cl.Do(ctx, "GET", fmt.Sprintf("/v1/messages?limit=%d", n(args, "limit", 20)), nil, &r); err != nil {
			return "", err
		}
		var b strings.Builder
		for _, m := range r.Messages {
			fmt.Fprintf(&b, "%s %s %s %s: %s\n", time.Unix(m.Received, 0).Format("01-02 15:04"), m.Dir, m.Msg.Kind, m.Msg.ID, m.Msg.Text)
		}
		if b.Len() == 0 {
			return "No messages.", nil
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("unknown tool %s", name)
}

// terminalIdle measures the owner's presence at the agent's terminal
// (replaced in tests).
var terminalIdle = hooks.TerminalIdle

// ask builds a request of any form and reports its outcome in words.
func (s *server) ask(ctx context.Context, args map[string]any) (string, error) {
	req := core.AskRequest{Text: arg(args, "question"), Risk: n(args, "risk", 1), Category: arg(args, "category"), TTL: n(args, "ttl_s", 0),
		Detail: arg(args, "detail"), Source: "mcp", Thread: s.thread, Agent: s.agent, App: s.app, Headless: os.Getenv("ANET_INBOX_HEADLESS") == "1"}
	if !req.Headless {
		req.IdleS = terminalIdle()
	}
	id, err := s.taskOf(ctx, args)
	if err != nil {
		return "", err
	}
	req.TaskID = id
	opts := strs(args, "options")
	form := arg(args, "form")
	if form == "" && len(opts) > 0 {
		form = "choice"
	}
	switch form {
	case "", "approval":
	case "confirm":
		req.Form = contract.FormConfirm
	case "choice":
		req.Type, req.Options = contract.AskChoice, opts
		d := len(opts) - 1
		req.Deny = &d
	case "question":
		req.Form, req.Options, req.Risk = contract.FormQuestion, opts, n(args, "risk", 0)
		req.Free = min(max(n(args, "free", 500), 1), contract.MaxFree)
	case "multi":
		req.Form, req.Options, req.Risk = contract.FormMulti, opts, n(args, "risk", 0)
		if _, ok := args["min"]; ok {
			req.Multi = &contract.Range{Min: n(args, "min", 1), Max: n(args, "max", len(opts))}
		}
	case "questions":
		req.Form, req.Risk = contract.FormQuestions, n(args, "risk", 0)
		qs, _ := args["questions"].([]any)
		for _, q := range qs {
			qm, _ := q.(map[string]any)
			cq := contract.Question{Text: arg(qm, "text"), Header: arg(qm, "header"), Free: 500}
			cq.Multi, _ = qm["multi"].(bool)
			qopts, _ := qm["options"].([]any)
			for _, o := range qopts {
				om, _ := o.(map[string]any)
				cq.Options = append(cq.Options, contract.QOption{Label: arg(om, "label"), Desc: arg(om, "desc")})
			}
			req.Questions = append(req.Questions, cq)
		}
		if req.Text == "" && len(req.Questions) > 0 {
			req.Text = req.Questions[0].Text
		}
	default:
		return "", fmt.Errorf("unknown form %q", form)
	}
	var r localapi.AskResult
	if err := s.cl.Do(ctx, "POST", "/v1/ask?wait=3600", req, &r); err != nil {
		var api *localapi.APIError
		if errors.As(err, &api) && api.Code == "owner_present" {
			return "The owner is at the computer: ask in the conversation instead.", nil
		}
		return "", err
	}
	switch r.State {
	case "allowed":
		return fmt.Sprintf("allowed (by %s)", r.By), nil
	case "denied":
		return fmt.Sprintf("denied (by %s); do not proceed", r.By), nil
	case "chosen":
		if len(r.Values) > 0 {
			var parts []string
			for i, v := range r.Values {
				label := ""
				if len(req.Questions) > 1 && i < len(req.Questions) {
					label = req.Questions[i].Text + " "
				}
				parts = append(parts, label+strings.Join(v, ", "))
			}
			return fmt.Sprintf("answered by %s: %s", r.By, strings.Join(parts, "; ")), nil
		}
		if r.Choice != nil && r.Form == "" {
			return fmt.Sprintf("chosen: %q (option %d, by %s)", r.Option, *r.Choice, r.By), nil
		}
		return fmt.Sprintf("skipped by %s: no answer", r.By), nil
	default:
		return fmt.Sprintf("%s: no answer; treat as denied", r.State), nil
	}
}
