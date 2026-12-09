// Package hooks adapts agent tools to the Inbox. For Claude Code:
//
//   - PermissionRequest: the request becomes an ask that the owner answers on
//     a card, a phone or a desktop; the hook returns allow or deny. When the
//     Inbox is not running or no device can answer, the hook gives no
//     decision and Claude Code shows its own prompt.
//   - UserPromptSubmit and Stop: a turn that ran longer than a threshold
//     ends with a notice ("finished"), so a long job reports back.
//   - Notification: Claude Code waiting for input becomes a notice.
package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/risk"
)

// Input is the part of Claude Code's hook input the Inbox reads.
type Input struct {
	SessionID            string          `json:"session_id"`
	Cwd                  string          `json:"cwd"`
	Event                string          `json:"hook_event_name"`
	PermissionMode       string          `json:"permission_mode"`
	ToolName             string          `json:"tool_name"`
	ToolInput            json.RawMessage `json:"tool_input"`
	Message              string          `json:"message"`
	Title                string          `json:"title"`
	NotificationType     string          `json:"notification_type"`
	LastAssistantMessage string          `json:"last_assistant_message"`
	StopHookActive       bool            `json:"stop_hook_active"`
	Prompt               string          `json:"prompt"`
}

// Env controls the hooks (ANET_INBOX_TASK: see taskID): ANET_INBOX_HEADLESS=1 marks a run without a
// person at the terminal (an expired ask is then a denial, not a fall back
// to the terminal prompt); ANET_INBOX_THREAD and ANET_INBOX_AGENT name the
// thread and the agent; ANET_INBOX_LONG_TURN_S sets the threshold for the
// finished notice (default 120 s).
func headless() bool { return os.Getenv("ANET_INBOX_HEADLESS") == "1" }

// taskID is the task a scheduled run works on (ANET_INBOX_TASK, set by the
// scheduler), so that its requests belong to the task.
func taskID() string {
	if t := os.Getenv("ANET_INBOX_TASK"); contract.ValidToken(t, contract.MaxIDLen) {
		return t
	}
	return ""
}

func thread(in Input) string {
	if t := os.Getenv("ANET_INBOX_THREAD"); t != "" {
		return t
	}
	base := filepath.Base(in.Cwd)
	t := "claude:" + base
	if !contract.ValidToken(t, contract.MaxThreadLen) {
		t = "claude"
	}
	return t
}

func agentName() string {
	if a := os.Getenv("ANET_INBOX_AGENT"); a != "" {
		return a
	}
	return "Claude Code"
}

// Run executes one hook: event is permission, notification, stop or prompt.
// It never fails Claude Code: on any problem it gives no decision.
func Run(event string, lay paths.Layout, stdin io.Reader, stdout, stderr io.Writer) int {
	raw, _ := io.ReadAll(io.LimitReader(stdin, 4<<20))
	var in Input
	if err := json.Unmarshal(raw, &in); err != nil {
		fmt.Fprintln(stderr, "anet-inbox: unreadable hook input")
		return 0
	}
	cl := localapi.NewClient(lay.LocalSocket())
	switch event {
	case "permission":
		return permission(cl, in, stdout, stderr)
	case "prompt":
		markTurn(lay, in.SessionID)
	case "stop":
		stop(cl, lay, in)
	case "notification":
		notification(cl, in)
	default:
		fmt.Fprintln(stderr, "anet-inbox: unknown hook", event)
	}
	return 0
}

type decision struct {
	Behavior  string `json:"behavior"`
	Message   string `json:"message,omitempty"`
	Interrupt bool   `json:"interrupt,omitempty"`
}

func decide(w io.Writer, d decision) {
	json.NewEncoder(w).Encode(map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName": "PermissionRequest", "decision": d,
	}})
}

func permission(cl *localapi.Client, in Input, stdout, stderr io.Writer) int {
	r := risk.Classify(in.ToolName, in.ToolInput)
	detail := ""
	if len(in.ToolInput) > 0 {
		detail = contract.Clip(string(in.ToolInput), contract.MaxDetailByte)
	}
	if in.Cwd != "" {
		detail = contract.Clip("cwd="+in.Cwd+"\n"+detail, contract.MaxDetailByte)
	}
	req := core.AskRequest{Text: r.Summary, Thread: thread(in), Agent: agentName(), Risk: r.Risk, Category: r.Category,
		Reason: r.Reason, Detail: detail, Source: "hook:claude", Headless: headless(), TaskID: taskID()}
	ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
	defer cancel()
	var res localapi.AskResult
	err := cl.Do(ctx, "POST", "/v1/ask?wait=3600", req, &res)
	if err != nil {
		// No Inbox, or no device can answer: Claude Code asks at the terminal.
		fmt.Fprintln(stderr, "anet-inbox:", err)
		if headless() {
			var api *localapi.APIError
			if errors.As(err, &api) {
				decide(stdout, decision{Behavior: "deny", Message: "No device of the owner could be asked: " + api.Code})
			}
		}
		return 0
	}
	switch res.State {
	case "allowed":
		decide(stdout, decision{Behavior: "allow"})
	case "denied":
		decide(stdout, decision{Behavior: "deny", Message: "The owner denied this on " + res.By + "."})
	case "expired", "cancelled":
		if headless() {
			decide(stdout, decision{Behavior: "deny", Message: "No answer before the request expired; treated as denied."})
		}
		// With a person at the terminal: no decision, Claude Code prompts.
	}
	return 0
}

func turnFile(lay paths.Layout, session string) string {
	session = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, session)
	return filepath.Join(lay.Run(), "turns", session)
}

func markTurn(lay paths.Layout, session string) {
	if session == "" {
		return
	}
	p := turnFile(lay, session)
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600)
}

func stop(cl *localapi.Client, lay paths.Layout, in Input) {
	if in.StopHookActive || in.SessionID == "" {
		return
	}
	p := turnFile(lay, in.SessionID)
	b, err := os.ReadFile(p)
	os.Remove(p)
	if err != nil {
		return
	}
	started, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	threshold := int64(120)
	if v, err := strconv.ParseInt(os.Getenv("ANET_INBOX_LONG_TURN_S"), 10, 64); err == nil && v >= 0 {
		threshold = v
	}
	took := time.Now().Unix() - started
	if started == 0 || took < threshold {
		return
	}
	text := strings.Join(strings.Fields(in.LastAssistantMessage), " ")
	if text == "" {
		text = "The turn ended."
	}
	pri := contract.PriNormal
	title := fmt.Sprintf("%s finished after %s", agentName(), human(took))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Title: title, Text: contract.Clip(text, 1500), Thread: thread(in), Agent: agentName(), Pri: &pri}, nil)
}

func human(s int64) string {
	if s < 90 {
		return fmt.Sprintf("%d s", s)
	}
	if s < 5400 {
		return fmt.Sprintf("%d min", (s+30)/60)
	}
	return fmt.Sprintf("%.1f h", float64(s)/3600)
}

func notification(cl *localapi.Client, in Input) {
	var pri int
	switch in.NotificationType {
	case "idle_prompt":
		pri = contract.PriNormal
	case "agent_needs_input", "elicitation_dialog", "elicitation_url_dialog":
		pri = contract.PriUrgent
	default:
		// permission_prompt is covered by the PermissionRequest hook; the
		// other types are not for the owner's devices.
		return
	}
	text := in.Message
	if text == "" {
		text = "Waiting for input."
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl.Do(ctx, "POST", "/v1/notify", core.NoticeRequest{Title: agentName(), Text: text, Thread: thread(in), Agent: agentName(), Pri: &pri}, nil)
}

// ------------------------------------------------------------- install

const marker = "anet-inbox hook "

// InstallClaude merges the Inbox's hooks into a Claude Code settings file,
// keeping every other entry, and writes a backup first. ttl is the life of
// an interactive ask; the hook's timeout is set above it.
func InstallClaude(settingsPath, binary string, ttl int) (string, error) {
	settings, raw, err := readSettings(settingsPath)
	if err != nil {
		return "", err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	add := func(event, matcher, sub string, timeout int) {
		groups, _ := hooks[event].([]any)
		groups = withoutOurs(groups)
		h := map[string]any{"type": "command", "command": shellQuote(binary) + " hook " + sub}
		if timeout > 0 {
			h["timeout"] = timeout
		}
		g := map[string]any{"hooks": []any{h}}
		if matcher != "" {
			g["matcher"] = matcher
		}
		hooks[event] = append(groups, g)
	}
	add("PermissionRequest", "*", "permission", max(ttl, 60)+60)
	add("UserPromptSubmit", "", "prompt", 10)
	add("Stop", "", "stop", 15)
	add("Notification", "", "notification", 15)
	settings["hooks"] = hooks
	return writeSettings(settingsPath, settings, raw)
}

// UninstallClaude removes only the entries the Inbox wrote.
func UninstallClaude(settingsPath string) (string, error) {
	settings, raw, err := readSettings(settingsPath)
	if err != nil {
		return "", err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	for event, v := range hooks {
		groups, _ := v.([]any)
		groups = withoutOurs(groups)
		if len(groups) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = groups
		}
	}
	if hooks != nil && len(hooks) == 0 {
		delete(settings, "hooks")
	}
	return writeSettings(settingsPath, settings, raw)
}

func withoutOurs(groups []any) []any {
	var out []any
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		hs, _ := gm["hooks"].([]any)
		var keep []any
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); strings.Contains(cmd, marker) {
				continue
			}
			keep = append(keep, h)
		}
		if len(keep) == 0 && len(hs) > 0 {
			continue
		}
		if len(keep) != len(hs) {
			gm["hooks"] = keep
		}
		out = append(out, g)
	}
	return out
}

func readSettings(path string) (map[string]any, []byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON; not changed: %w", path, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, raw, nil
}

func writeSettings(path string, settings map[string]any, original []byte) (string, error) {
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	backup := ""
	if original != nil {
		backup = path + ".anet-inbox-" + time.Now().Format("20060102-150405") + ".bak"
		if err := os.WriteFile(backup, original, 0o600); err != nil {
			return "", err
		}
	}
	return backup, paths.WriteFileAtomic(path, append(out, '\n'), 0o600)
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"$`\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
