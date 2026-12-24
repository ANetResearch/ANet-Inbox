// Package hooks adapts agent tools to the Inbox. For Claude Code, three
// profiles of hooks (see install.go):
//
//   - decisions: permission requests, questions (AskUserQuestion), plan
//     approvals (ExitPlanMode) and simple MCP elicitations become requests
//     to the owner's devices; the hook returns the answer, or no decision
//     so that Claude Code asks at the terminal.
//   - progress: every turn of a session is a provisional task, shown on
//     the devices when it runs long, asks, or reaches a milestone of the
//     agent's own plan; it ends with the turn.
//   - messages: the owner's messages to the session reach Claude at its
//     next tool call or at the end of the turn, and wait for the next turn
//     once the turn has ended.
//
// A hook never fails Claude Code: on any problem it gives no decision and
// no output.
package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/risk"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
	"github.com/ANetResearch/ANet-Inbox/internal/transcript"
)

// Source names the Inbox's Claude Code hooks as the source of tasks and
// requests.
const Source = "hook:claude"

// Input is the part of Claude Code's hook input the Inbox reads (Claude
// Code 2.1.339).
type Input struct {
	SessionID        string          `json:"session_id"`
	TranscriptPath   string          `json:"transcript_path"` // the session's transcript (JSON lines)
	PromptID         string          `json:"prompt_id"`       // the prompt of the turn (Claude Code 2.1.100 and later)
	Cwd              string          `json:"cwd"`
	Event            string          `json:"hook_event_name"`
	PermissionMode   string          `json:"permission_mode"`
	ToolName         string          `json:"tool_name"`
	ToolInput        json.RawMessage `json:"tool_input"`
	ToolResponse     json.RawMessage `json:"tool_response"`
	Message          string          `json:"message"`
	Title            string          `json:"title"`
	NotificationType string          `json:"notification_type"`
	// Stop, StopFailure.
	LastAssistantMessage string `json:"last_assistant_message"`
	StopHookActive       bool   `json:"stop_hook_active"`
	Error                string `json:"error"`
	ErrorDetails         string `json:"error_details"`
	// UserPromptSubmit.
	Prompt string `json:"prompt"`
	// SessionEnd.
	Reason string `json:"reason"`
	// Elicitation.
	MCPServerName   string          `json:"mcp_server_name"`
	Mode            string          `json:"mode"`
	RequestedSchema json.RawMessage `json:"requested_schema"`
}

// The environment of a hook. ANET_INBOX_HEADLESS=1 marks a run without a
// person at the terminal (an expired request is then a denial, not a fall
// back to the terminal, and the owner counts as away); ANET_INBOX_TASK
// binds the run to a task (set by the scheduler); ANET_INBOX_THREAD and
// ANET_INBOX_AGENT name the thread and the agent.
func headless() bool { return os.Getenv("ANET_INBOX_HEADLESS") == "1" }

func taskID() string {
	if t := os.Getenv("ANET_INBOX_TASK"); contract.ValidToken(t, contract.MaxIDLen) {
		return t
	}
	return ""
}

// Thread is the thread of a session: ANET_INBOX_THREAD, else
// claude:<directory>, the rule the MCP server follows too.
func Thread(cwd string) string {
	if t := os.Getenv("ANET_INBOX_THREAD"); t != "" {
		return t
	}
	return ThreadFor("claude", cwd)
}

// ThreadFor makes the thread <app>:<base name of dir>, keeping only the
// characters a thread may hold.
func ThreadFor(app, dir string) string {
	base := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, filepath.Base(dir))
	base = strings.Trim(base, "-.")
	t := app + ":" + base
	if len(t) > contract.MaxThreadLen {
		t = t[:contract.MaxThreadLen]
	}
	if base == "" || !contract.ValidToken(t, contract.MaxThreadLen) {
		return app
	}
	return t
}

func agentName() string {
	if a := os.Getenv("ANET_INBOX_AGENT"); a != "" {
		return a
	}
	return "Claude Code"
}

// Run executes one hook: event is the subcommand of `anet-inbox hook`
// (permission, question, plan-approval, elicitation, prompt, todo, post,
// notification, stop, stop-failure, session-end), args its options
// (--messages). It always returns 0.
func Run(event string, args []string, lay paths.Layout, stdin io.Reader, stdout, stderr io.Writer) int {
	raw, _ := io.ReadAll(io.LimitReader(stdin, 4<<20))
	var in Input
	if err := json.Unmarshal(raw, &in); err != nil {
		fmt.Fprintln(stderr, "anet-inbox: unreadable hook input")
		return 0
	}
	h := handler{cl: localapi.NewClient(lay.LocalSocket()), in: in, out: stdout, log: stderr}
	for _, a := range args {
		if a == "--messages" {
			h.messages = true
		}
	}
	switch event {
	case "permission":
		h.permission()
	case "question":
		h.question()
	case "plan-approval":
		h.planApproval()
	case "elicitation":
		h.elicitation()
	case "prompt":
		h.prompt()
	case "todo":
		h.todo()
	case "post":
		h.post()
	case "notification":
		h.notification()
	case "stop":
		h.stop()
	case "stop-failure":
		h.stopFailure()
	case "session-end":
		h.sessionEnd()
	default:
		fmt.Fprintln(stderr, "anet-inbox: unknown hook", event)
	}
	return 0
}

type handler struct {
	cl       *localapi.Client
	in       Input
	out      io.Writer
	log      io.Writer
	messages bool // deliver the owner's messages (profile messages)
}

// terminalIdle measures the owner's presence at the session's terminal
// (replaced in tests).
var terminalIdle = TerminalIdle

func (h handler) emit(v any) { json.NewEncoder(h.out).Encode(v) }

func (h handler) logf(format string, a ...any) { fmt.Fprintf(h.log, "anet-inbox: "+format+"\n", a...) }

func (h handler) thread() string { return Thread(h.in.Cwd) }

// idleS is the time since the last input at the session's terminal, which
// the Inbox compares with the routing policy's away_after_s. A headless
// run has no terminal.
func (h handler) idleS() *int {
	if headless() {
		return nil
	}
	return terminalIdle()
}

// turn reports a turn event and returns the owner's messages it took.
func (h handler) turn(ev core.Turn, timeout time.Duration) []store.Input {
	ev.Source, ev.SourceRef, ev.TaskID = Source, h.in.SessionID, taskID()
	ev.App, ev.Thread, ev.Agent, ev.Headless = contract.AppClaudeCode, h.thread(), agentName(), headless()
	ev.Transcript, ev.Cwd, ev.PromptID = h.in.TranscriptPath, h.in.Cwd, h.in.PromptID
	if ev.SourceRef == "" && ev.TaskID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var res struct {
		Inbound []store.Input `json:"inbound"`
	}
	if err := h.cl.Do(ctx, "POST", "/v1/turns", ev, &res); err != nil {
		h.logf("%v", err)
		return nil
	}
	return res.Inbound
}

// ownerText puts the owner's messages into words for Claude.
func ownerText(ins []store.Input) string {
	var b strings.Builder
	for i, in := range ins {
		if i > 0 {
			b.WriteString("\n")
		}
		if in.Peer {
			b.WriteString(core.InputText(in))
			continue
		}
		from := in.FromName
		if from == "" {
			from = "ANet Inbox"
		}
		fmt.Fprintf(&b, "Message from the owner (%s): %s", from, strings.TrimSpace(in.Text))
	}
	return b.String()
}

// ask creates a request and waits for its outcome. When Claude Code ends
// the hook (the person at the terminal interrupted it), the request is
// withdrawn from the devices.
func (h handler) ask(req core.AskRequest) (localapi.AskResult, error) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	var res localapi.AskResult
	if err := h.cl.Do(ctx, "POST", "/v1/ask", req, &res); err != nil {
		return res, err
	}
	for res.State == "waiting" {
		wait := min(max(time.Until(time.Unix(res.Expires, 0))+5*time.Second, time.Second), time.Hour)
		err := h.cl.Do(ctx, "GET", fmt.Sprintf("/v1/ask?id=%s&wait=%d", res.ID, int(wait.Seconds())), nil, &res)
		if ctx.Err() != nil {
			c2, cancel := context.WithTimeout(context.Background(), time.Second)
			h.cl.Do(c2, "POST", "/v1/ask/cancel", map[string]string{"id": res.ID}, nil)
			cancel()
			return res, ctx.Err()
		}
		if err != nil {
			return res, err
		}
		if res.State == "waiting" && time.Now().Unix() > res.Expires+60 {
			return res, errors.New("the request outlived its expiry")
		}
	}
	return res, nil
}

func (h handler) baseAsk() core.AskRequest {
	return core.AskRequest{Thread: h.thread(), Agent: agentName(), Source: Source, SourceRef: h.in.SessionID, TaskID: taskID(),
		Headless: headless(), App: contract.AppClaudeCode, IdleS: h.idleS()}
}

// ------------------------------------------------------------- decisions

func (h handler) decide(behavior, message string) {
	d := map[string]any{"behavior": behavior}
	if message != "" {
		d["message"] = message
	}
	h.emit(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": d}})
}

// permission: PermissionRequest. Allowed or denied on a device; otherwise
// no decision, so that Claude Code asks at the terminal (in a headless run:
// denied).
func (h handler) permission() {
	in := h.in
	r := risk.Classify(in.ToolName, in.ToolInput)
	detail := ""
	if len(in.ToolInput) > 0 {
		detail = contract.Clip(string(in.ToolInput), contract.MaxDetailByte)
	}
	if in.Cwd != "" {
		detail = contract.Clip("cwd="+in.Cwd+"\n"+detail, contract.MaxDetailByte)
	}
	req := h.baseAsk()
	req.Text, req.Risk, req.Category, req.Reason, req.Detail = r.Summary, r.Risk, r.Category, r.Reason, detail
	// The tool and, for Bash, the exact command: an answer may allow them
	// for the rest of the session (scope session). The command of Bash and
	// PowerShell also tells whether the request's text is the whole command
	// (a ring may then offer Allow on the phone's banner).
	req.Tool = in.ToolName
	if in.ToolName == "Bash" || in.ToolName == "PowerShell" {
		var b struct {
			Command string `json:"command"`
		}
		json.Unmarshal(in.ToolInput, &b)
		req.Command = b.Command
	}
	res, err := h.ask(req)
	if err != nil {
		h.logf("%v", err)
		var api *localapi.APIError
		if headless() && errors.As(err, &api) {
			h.decide("deny", "No device of the owner could be asked: "+api.Code)
		}
		return
	}
	switch res.State {
	case "allowed":
		h.decide("allow", "")
	case "denied":
		h.decide("deny", denial(res))
	case "expired", "cancelled":
		if headless() {
			h.decide("deny", "No answer before the request expired; treated as denied.")
		}
	}
}

// denial is the reason Claude receives for a denial: who denied it and the
// owner's note, when the answer has one. A PermissionRequest hook returns
// it as decision.message, a PreToolUse hook as permissionDecisionReason.
func denial(res localapi.AskResult) string {
	text := "The owner denied this on " + res.By + "."
	if note := strings.Join(strings.Fields(res.Text), " "); note != "" {
		text += " Note from the owner: " + contract.Clip(note, 500)
	}
	return text
}

func (h handler) preToolUse(decision, reason string, updated any) {
	o := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": decision}
	if reason != "" {
		o["permissionDecisionReason"] = reason
	}
	if updated != nil {
		o["updatedInput"] = updated
	}
	h.emit(map[string]any{"hookSpecificOutput": o})
}

// toolInput is the tool's input as Claude Code gave it, to return with
// changes.
func (h handler) toolInput() map[string]any {
	m := map[string]any{}
	json.Unmarshal(h.in.ToolInput, &m)
	return m
}

type questionInput struct {
	Questions []struct {
		Question string `json:"question"`
		Header   string `json:"header"`
		Options  []struct {
			Label       string `json:"label"`
			Description string `json:"description"`
		} `json:"options"`
		MultiSelect bool `json:"multiSelect"`
	} `json:"questions"`
}

// freeAnswer is the longest free-text answer a device may give to a
// question ("Other" at the terminal).
const freeAnswer = 500

// question: PreToolUse for AskUserQuestion. The questions go to the
// devices (by default only while the owner is away); the answers return
// to Claude as the tool's own answers. Skipped, expired or not sent: no
// decision, so that Claude Code asks at the terminal.
func (h handler) question() {
	var qi questionInput
	if json.Unmarshal(h.in.ToolInput, &qi) != nil || len(qi.Questions) == 0 || len(qi.Questions) > contract.MaxQuestions {
		return
	}
	req := h.baseAsk()
	req.Form = contract.FormQuestions
	for _, q := range qi.Questions {
		cq := contract.Question{Text: q.Question, Header: q.Header, Multi: q.MultiSelect, Free: freeAnswer}
		for _, o := range q.Options {
			cq.Options = append(cq.Options, contract.QOption{Label: o.Label, Desc: o.Description})
		}
		req.Questions = append(req.Questions, cq)
	}
	req.Text = qi.Questions[0].Question
	if n := len(qi.Questions); n > 1 {
		req.Text = fmt.Sprintf("%s (and %d more)", req.Text, n-1)
	}
	res, err := h.ask(req)
	if err != nil {
		h.logf("%v", err)
		return
	}
	if res.State != "chosen" {
		return
	}
	answers := map[string]string{}
	for i, q := range qi.Questions {
		if i < len(res.Values) && len(res.Values[i]) > 0 {
			answers[q.Question] = strings.Join(res.Values[i], ", ")
		}
	}
	if len(answers) == 0 {
		return // skipped: the terminal asks
	}
	upd := h.toolInput()
	upd["answers"] = answers
	h.preToolUse("allow", "", upd)
}

// maxPlanFile bounds a plan read from its file.
const maxPlanFile = 64 << 10

// planFile reports whether a path Claude Code names for a plan may be read:
// a regular Markdown file, not a link, so that a plan path never makes the
// hook read and send another file.
func planFile(p string) bool {
	if p == "" || !strings.EqualFold(filepath.Ext(p), ".md") {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
}

// planApproval: PreToolUse for ExitPlanMode. Approved on a device: Claude
// leaves plan mode; "Keep planning": Claude stays in plan mode and learns
// why. Otherwise no decision: the terminal asks.
func (h handler) planApproval() {
	var pi struct {
		Plan         string `json:"plan"`
		PlanFilePath string `json:"planFilePath"`
	}
	json.Unmarshal(h.in.ToolInput, &pi)
	plan := pi.Plan
	if strings.TrimSpace(plan) == "" && planFile(pi.PlanFilePath) {
		if f, err := os.Open(pi.PlanFilePath); err == nil {
			b, _ := io.ReadAll(io.LimitReader(f, maxPlanFile))
			f.Close()
			plan = string(b)
		}
	}
	if strings.TrimSpace(plan) == "" {
		return // nothing a device could show
	}
	req := h.baseAsk()
	req.Form, req.Risk, req.Category = contract.FormPlan, 1, "other"
	req.Text = contract.Clip("Approve plan: "+planTitle(plan), 200)
	req.Detail = contract.Clip(plan, contract.MaxDetailByte)
	res, err := h.ask(req)
	if err != nil {
		h.logf("%v", err)
		return
	}
	switch res.State {
	case "allowed":
		h.preToolUse("allow", "", h.toolInput())
	case "denied":
		reason := "The owner chose to keep planning"
		if res.By != "" {
			reason += " (on " + res.By + ")"
		}
		reason += "."
		if t := strings.TrimSpace(res.Text); t != "" {
			reason += " " + t
		}
		h.preToolUse("deny", reason, nil)
	}
}

// planTitle is the first line of a plan without Markdown marks.
func planTitle(plan string) string {
	for _, l := range strings.Split(plan, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#*-> "))
		if l != "" {
			return contract.Clip(l, contract.MaxTitleBytes)
		}
	}
	return "the plan"
}

// elicitation: an MCP server asks for input. A simple form (one field: a
// choice, yes or no, or a short text) goes to the devices; the answer
// returns as the user's response, "Decline" as a decline. Anything else,
// or no answer: the terminal shows Claude Code's dialog.
func (h handler) elicitation() {
	if h.in.Mode != "" && h.in.Mode != "form" {
		return
	}
	f, ok := simpleForm(h.in.RequestedSchema)
	if !ok {
		return
	}
	req := h.baseAsk()
	req.Form = contract.FormElicitation
	req.Text = strings.TrimSpace(h.in.Message)
	if req.Text == "" {
		req.Text = f.title
	}
	if h.in.MCPServerName != "" {
		req.Text = contract.Clip(h.in.MCPServerName+": "+req.Text, 1000)
	}
	req.Options, req.Free = f.labels, f.free
	if f.desc != "" {
		req.Detail = contract.Clip(f.desc, contract.MaxDetailByte)
	}
	res, err := h.ask(req)
	if err != nil {
		h.logf("%v", err)
		return
	}
	if res.State != "chosen" {
		return
	}
	var vals []string
	if len(res.Values) > 0 {
		vals = res.Values[0]
	}
	if len(vals) == 0 {
		h.emit(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "Elicitation", "action": "decline"}})
		return
	}
	v, ok := f.value(vals[0])
	if !ok {
		return
	}
	h.emit(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "Elicitation", "action": "accept",
		"content": map[string]any{f.name: v}}})
}

// form is a requested schema with one field.
type form struct {
	name, title, desc string
	kind              string   // enum, boolean, string, number, integer
	labels            []string // what a device shows
	values            []any    // enum: the value of each label
	free              int
}

func (f form) value(answer string) (any, bool) {
	switch f.kind {
	case "enum":
		for i, l := range f.labels {
			if l == answer {
				return f.values[i], true
			}
		}
	case "boolean":
		switch answer {
		case f.labels[0]:
			return true, true
		case f.labels[1]:
			return false, true
		}
	case "string":
		return answer, true
	case "number":
		x, err := strconv.ParseFloat(strings.TrimSpace(answer), 64)
		return x, err == nil
	case "integer":
		x, err := strconv.ParseInt(strings.TrimSpace(answer), 10, 64)
		return x, err == nil
	}
	return nil, false
}

// simpleForm reads a requested schema of exactly one field: a string with
// at most 7 choices (enum, or oneOf with const and title), a boolean, a
// short string or a number.
func simpleForm(raw json.RawMessage) (form, bool) {
	var s struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type        string   `json:"type"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Enum        []any    `json:"enum"`
			EnumNames   []string `json:"enumNames"`
			OneOf       []struct {
				Const any    `json:"const"`
				Title string `json:"title"`
			} `json:"oneOf"`
			MaxLength int `json:"maxLength"`
		} `json:"properties"`
	}
	if json.Unmarshal(raw, &s) != nil || (s.Type != "" && s.Type != "object") || len(s.Properties) != 1 {
		return form{}, false
	}
	for name, p := range s.Properties {
		f := form{name: name, title: p.Title, desc: p.Description}
		if f.title == "" {
			f.title = name
		}
		switch {
		case len(p.Enum) > 0 || len(p.OneOf) > 0:
			f.kind = "enum"
			for i, v := range p.Enum {
				label := fmt.Sprint(v)
				if i < len(p.EnumNames) && p.EnumNames[i] != "" {
					label = p.EnumNames[i]
				}
				f.labels, f.values = append(f.labels, label), append(f.values, v)
			}
			for _, o := range p.OneOf {
				label := o.Title
				if label == "" {
					label = fmt.Sprint(o.Const)
				}
				f.labels, f.values = append(f.labels, label), append(f.values, o.Const)
			}
			if len(f.labels) < 1 || len(f.labels) > contract.MaxOptions-1 || !distinct(f.labels) {
				return form{}, false
			}
		case p.Type == "boolean":
			f.kind, f.labels = "boolean", []string{"Yes", "No"}
		case p.Type == "string":
			f.kind, f.free = "string", freeAnswer
			if p.MaxLength > 0 {
				f.free = min(p.MaxLength, contract.MaxFree)
			}
		case p.Type == "number" || p.Type == "integer":
			f.kind, f.free = p.Type, 40
		default:
			return form{}, false
		}
		return f, true
	}
	return form{}, false
}

func distinct(ls []string) bool {
	seen := map[string]bool{}
	for _, l := range ls {
		if l == "" || seen[l] {
			return false
		}
		seen[l] = true
	}
	return true
}

// ------------------------------------------------------------- progress

// prompt: UserPromptSubmit. A turn starts; with --messages, the owner's
// messages held since the last turn reach Claude with the prompt.
func (h handler) prompt() {
	// Only the start of the prompt is needed: the title is its first line,
	// and the Inbox keeps at most 1000 bytes of it, masked.
	ins := h.turn(core.Turn{Event: "start", Title: contract.Clip(h.in.Prompt, 16<<10), Deliver: h.messages}, 3*time.Second)
	if len(ins) > 0 {
		h.emit(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "UserPromptSubmit", "additionalContext": ownerText(ins)}})
	}
}

// post: PostToolUse (profile messages). The owner's messages reach Claude
// with the tool's result, and the tool becomes the session's latest
// activity.
func (h handler) post() {
	act := transcript.Activity(h.in.ToolName, h.in.ToolInput, h.in.Cwd)
	if ins := h.turn(core.Turn{Event: "deliver", Activity: act}, 2*time.Second); len(ins) > 0 {
		h.emit(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PostToolUse", "additionalContext": ownerText(ins)}})
	}
}

// todo: PostToolUse for the plan tools (TaskCreate and TaskUpdate; TodoWrite
// in earlier versions). The plan's progress becomes milestones.
func (h handler) todo() {
	u, ok := PlanFromTool(h.in.ToolName, h.in.ToolInput, h.in.ToolResponse)
	if !ok {
		return
	}
	h.turn(core.Turn{Event: "plan", Plan: &u}, 3*time.Second)
}

// PlanFromTool reads a change of the agent's plan from a call of a plan
// tool and its result.
func PlanFromTool(tool string, input, response json.RawMessage) (core.PlanUpdate, bool) {
	switch tool {
	case "TaskCreate":
		var in struct {
			Subject    string `json:"subject"`
			ActiveForm string `json:"activeForm"`
		}
		var out struct {
			Task struct {
				ID      string `json:"id"`
				Subject string `json:"subject"`
			} `json:"task"`
		}
		json.Unmarshal(input, &in)
		json.Unmarshal(response, &out)
		if out.Task.ID == "" {
			return core.PlanUpdate{}, false
		}
		subject := in.Subject
		if subject == "" {
			subject = out.Task.Subject
		}
		return core.PlanUpdate{Items: []core.PlanItem{{ID: out.Task.ID, Subject: subject, Active: in.ActiveForm, Status: "pending"}}}, true
	case "TaskUpdate":
		var in struct {
			TaskID     string `json:"taskId"`
			Status     string `json:"status"`
			Subject    string `json:"subject"`
			ActiveForm string `json:"activeForm"`
		}
		var out struct {
			StatusChange struct {
				To string `json:"to"`
			} `json:"statusChange"`
		}
		json.Unmarshal(input, &in)
		json.Unmarshal(response, &out)
		if in.TaskID == "" {
			return core.PlanUpdate{}, false
		}
		status := in.Status
		if out.StatusChange.To != "" {
			status = out.StatusChange.To
		}
		return core.PlanUpdate{Items: []core.PlanItem{{ID: in.TaskID, Subject: in.Subject, Active: in.ActiveForm, Status: status}}}, true
	case "TodoWrite":
		var in struct {
			Todos []struct {
				Content    string `json:"content"`
				Status     string `json:"status"`
				ActiveForm string `json:"activeForm"`
			} `json:"todos"`
		}
		if json.Unmarshal(input, &in) != nil {
			return core.PlanUpdate{}, false
		}
		u := core.PlanUpdate{Replace: true, Items: []core.PlanItem{}}
		for i, t := range in.Todos {
			u.Items = append(u.Items, core.PlanItem{ID: strconv.Itoa(i), Subject: t.Content, Active: t.ActiveForm, Status: t.Status})
		}
		return u, true
	}
	return core.PlanUpdate{}, false
}

// notification: Notification. Waiting for a prompt ends a turn that never
// stopped (an interrupted one); Claude needing the owner at the computer
// shows the task waiting, or sends an urgent notice while the owner is
// away.
func (h handler) notification() {
	switch h.in.NotificationType {
	case "idle_prompt":
		h.turn(core.Turn{Event: "idle"}, 3*time.Second)
	case "agent_needs_input", "elicitation_dialog", "elicitation_url_dialog":
		text := h.in.Message
		if text == "" {
			text = "Waiting for input at the computer."
		}
		h.turn(core.Turn{Event: "attention", Text: text, IdleS: h.idleS()}, 3*time.Second)
	}
}

// stop: Stop. With --messages, the owner's messages that arrived during the
// turn keep Claude working with them; otherwise the turn ends, with Claude's
// last message as its result.
func (h handler) stop() {
	text := contract.Clip(strings.Join(strings.Fields(h.in.LastAssistantMessage), " "), 1500)
	ins := h.turn(core.Turn{Event: "stop", Text: text, Deliver: h.messages, IdleS: h.idleS()}, 5*time.Second)
	if len(ins) > 0 {
		h.emit(map[string]any{"decision": "block", "reason": ownerText(ins)})
	}
}

// stopFailure: StopFailure. The turn ended on an error of the model's
// service: the task failed.
func (h handler) stopFailure() {
	why := map[string]string{
		"rate_limit": "the rate limit was reached", "authentication_failed": "authentication failed",
		"billing_error": "a billing error", "server_error": "a server error", "max_output_tokens": "the output limit was reached",
		"invalid_request": "an invalid request", "model_not_found": "the model was not found",
	}[h.in.Error]
	if why == "" {
		why = "an error"
		if h.in.Error != "" && h.in.Error != "unknown" {
			why += " (" + h.in.Error + ")"
		}
	}
	text := "Claude Code stopped: " + why + "."
	if d := strings.TrimSpace(h.in.ErrorDetails); d != "" {
		text += " " + contract.Clip(d, 300)
	}
	h.turn(core.Turn{Event: "fail", Text: text, IdleS: h.idleS()}, 3*time.Second)
}

// sessionEnd: SessionEnd. An open turn is cancelled and its requests
// withdrawn; messages to the session no longer wait for it.
func (h handler) sessionEnd() {
	h.turn(core.Turn{Event: "end"}, time.Second)
}
