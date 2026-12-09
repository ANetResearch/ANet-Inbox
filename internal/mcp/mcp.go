// Package mcp serves the Inbox to agents as an MCP server over stdio
// (newline-delimited JSON-RPC 2.0). It is a thin client of the local
// interface: every tool call is one request to the running Inbox.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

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

var tools = []tool{
	{"notify", "Send a notice to the owner's devices (ANet Card, phone, desktop). Use it to report that a long job finished or failed. Keep text short: a card shows about 60 Chinese characters or 190 bytes.",
		obj(map[string]any{"text": str("The notice"), "title": str("Optional short title"), "priority": num("0 silent, 1 normal (default), 2 urgent: vibrates the card")}, "text")},
	{"ask", "Ask the owner to decide, on their card, phone or desktop, and wait for the answer. For an approval the result is allowed, denied or expired (expired counts as denied). For a choice, give 2–3 short options (a card holds at most 3 of 18 bytes). Never proceed with a risky action unless the result is allowed.",
		obj(map[string]any{
			"question": str("One line, what you want to do or ask"),
			"risk":     num("0 low, 1 medium, 2 high (deleting, sending outside, paying, credentials). A card cannot approve risk 2."),
			"category": str("exec, write, delete, send, read, files, calendar, pay or other"),
			"options":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "For a choice: the options. Omit for an approval."},
			"ttl_s":    num("Seconds to wait before the request expires (default 300)"),
			"detail":   str("Details shown on phones and desktops"),
		}, "question")},
	{"send", "Send a plain text message to the owner's devices.", obj(map[string]any{"text": str("The message")}, "text")},
	{"next_task", "Take the next task the owner sent from a device (for example a voice instruction from ANet Card). Waits up to wait_s seconds. Returns the task id and text, or nothing.",
		obj(map[string]any{"wait_s": num("Seconds to wait for a task (0–600, default 0)"), "thread": str("Only tasks of this thread")})},
	{"task_input", "Read follow-up messages the owner sent to a running task.", obj(map[string]any{"id": str("Task id")}, "id")},
	{"report_progress", "Report the progress of a task to devices that show it.", obj(map[string]any{"id": str("Task id"), "step": str("Current step"), "state": str("running or waiting")}, "id")},
	{"finish_task", "Finish a task and send the result to the owner's devices. Start the text with the outcome; a card shows only the first 190 bytes.",
		obj(map[string]any{"id": str("Task id"), "text": str("The result"), "state": str("done (default), failed or cancelled")}, "id", "text")},
	{"inbox", "List recent messages between the owner's devices and this machine.", obj(map[string]any{"limit": num("At most this many (default 20)")})},
}

// Serve runs the MCP server until in ends.
func Serve(cl *localapi.Client, in io.Reader, out io.Writer, version string) error {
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
		result, rpcErr := handle(cl, req.Method, req.Params, version)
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

func handle(cl *localapi.Client, method string, params json.RawMessage, version string) (any, map[string]any) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(params, &p)
		v := p.ProtocolVersion
		if v == "" {
			v = "2025-06-18"
		}
		return map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo":   map[string]any{"name": "anet-inbox", "version": version},
			"instructions": "ANet Inbox reaches the owner's devices (ANet Card, ANetHi, desktop). Ask before risky actions with the ask tool; report long jobs with notify; take tasks the owner sends with next_task."}, nil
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
		text, err := call(cl, p.Name, p.Arguments)
		if err != nil {
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + method}
}

func s(args map[string]any, k string) string { v, _ := args[k].(string); return v }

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

func call(cl *localapi.Client, name string, args map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	switch name {
	case "notify":
		pri := n(args, "priority", 1)
		var r struct {
			ID      string `json:"id"`
			Devices int    `json:"devices"`
		}
		if err := cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Text: s(args, "text"), Title: s(args, "title"), Pri: &pri, Agent: "Agent"}, &r); err != nil {
			return "", err
		}
		return fmt.Sprintf("Sent %s to %d devices.", r.ID, r.Devices), nil
	case "send":
		var r struct {
			ID      string `json:"id"`
			Devices int    `json:"devices"`
		}
		if err := cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Text: s(args, "text"), Kind: "text"}, &r); err != nil {
			return "", err
		}
		return fmt.Sprintf("Sent %s to %d devices.", r.ID, r.Devices), nil
	case "ask":
		req := core.AskRequest{Text: s(args, "question"), Risk: n(args, "risk", 1), Category: s(args, "category"), TTL: n(args, "ttl_s", 0), Detail: s(args, "detail"), Source: "mcp"}
		if opts, ok := args["options"].([]any); ok && len(opts) > 0 {
			req.Type = "choice"
			for _, o := range opts {
				req.Options = append(req.Options, fmt.Sprint(o))
			}
			// The last option of a choice is the one a device offers as
			// "refuse".
			d := len(req.Options) - 1
			req.Deny = &d
		}
		var r localapi.AskResult
		if err := cl.Do(ctx, "POST", "/v1/ask?wait=3600", req, &r); err != nil {
			return "", err
		}
		switch r.State {
		case "allowed":
			return fmt.Sprintf("allowed (by %s)", r.By), nil
		case "denied":
			return fmt.Sprintf("denied (by %s); do not proceed", r.By), nil
		case "chosen":
			return fmt.Sprintf("chosen: %q (option %d, by %s)", r.Option, *r.Choice, r.By), nil
		default:
			return fmt.Sprintf("%s: no answer; treat as denied", r.State), nil
		}
	case "next_task":
		var r struct {
			Task *store.Task `json:"task"`
		}
		wait := min(max(n(args, "wait_s", 0), 0), 600)
		q := fmt.Sprintf("/v1/tasks/next?wait=%d", wait)
		if t := s(args, "thread"); t != "" {
			q += "&thread=" + t
		}
		if err := cl.Do(ctx, "GET", q, nil, &r); err != nil {
			return "", err
		}
		if r.Task == nil {
			return "No task.", nil
		}
		b, _ := json.Marshal(map[string]any{"id": r.Task.ID, "text": r.Task.Text, "thread": r.Task.Thread, "voice_file": r.Task.Voice})
		return string(b), nil
	case "task_input":
		var r struct {
			Input []string `json:"input"`
		}
		if err := cl.Do(ctx, "GET", "/v1/tasks/input?id="+s(args, "id"), nil, &r); err != nil {
			return "", err
		}
		if len(r.Input) == 0 {
			return "No new input.", nil
		}
		return strings.Join(r.Input, "\n"), nil
	case "report_progress":
		state := s(args, "state")
		if err := cl.Do(ctx, "POST", "/v1/tasks/progress", map[string]string{"ID": s(args, "id"), "State": state, "Step": s(args, "step")}, nil); err != nil {
			return "", err
		}
		return "Reported.", nil
	case "finish_task":
		if err := cl.Do(ctx, "POST", "/v1/tasks/finish", map[string]string{"ID": s(args, "id"), "State": s(args, "state"), "Text": s(args, "text")}, nil); err != nil {
			return "", err
		}
		return "Finished; the result was sent to the owner's devices.", nil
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
