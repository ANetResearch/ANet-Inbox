// Package transcript reads an agent's own transcript of a session for the
// compact transcripts of contract 1.2. For Claude Code that is the JSONL
// file whose path every hook input carries (transcript_path), written for
// Claude Code 2.1.339 and tested with synthetic records of its shape.
//
// The Inbox keeps an index of each transcript (Index): for every compact
// entry, where its records are in the file, never their content. A page is
// mapped when a device asks for it (Render, Detail), and every text is
// masked by the Inbox's redaction rules on the way out. The mapping follows
// the rules of Happy's Claude session protocol mapper (Happy, MIT licence,
// Copyright (c) 2026 Happy Coder Contributors), reimplemented here: the
// owner's prompts and the agent's text, text blocks of one message merged
// into one entry, thinking dropped, each tool call one entry with a short
// label and the state its result gave it (never the output), subagent
// records marked, and records read twice counted once (by the agent's
// record id).
package transcript

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

// record is the part of a line of a Claude Code transcript that the
// mapping reads.
type record struct {
	Type             string `json:"type"`
	UUID             string `json:"uuid"`
	Timestamp        string `json:"timestamp"`
	Cwd              string `json:"cwd"`
	IsSidechain      bool   `json:"isSidechain"`
	IsMeta           bool   `json:"isMeta"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	IsAPIError       bool   `json:"isApiErrorMessage"`
	PromptID         string `json:"promptId"`
	TurnOrigin       string `json:"turnOrigin"`
	ToolDenialKind   string `json:"toolDenialKind"`
	PermissionDec    *struct {
		Decision string `json:"decision"`
	} `json:"permissionDecision"`
	Summary string `json:"summary"` // type summary
	AITitle string `json:"aiTitle"` // type ai-title
	Message struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// block is one block of a message's content.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func parse(line []byte) (record, bool) {
	var r record
	if json.Unmarshal(line, &r) != nil {
		return r, false
	}
	return r, true
}

// text returns the content of a message as text (a string), or nil and its
// blocks.
func (r record) content() (string, []block, bool) {
	c := r.Message.Content
	if len(c) == 0 {
		return "", nil, false
	}
	if c[0] == '"' {
		var s string
		if json.Unmarshal(c, &s) != nil {
			return "", nil, false
		}
		return s, nil, true
	}
	var bs []block
	if json.Unmarshal(c, &bs) != nil {
		return "", nil, false
	}
	return "", bs, false
}

// at is the record's time in Unix seconds (0 when unknown).
func (r record) at() int64 {
	t, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// item is what one record, or one block of it, becomes.
type item struct {
	role   string // contract.RoleUser, RoleAgent, RoleTool, RoleEvent, or result (a tool's result)
	blk    int    // the block, -1 for the record as a whole
	msgID  string // agent text: the message it belongs to
	toolID string // tool: the call; result: the call it answers
	state  string // result: the call's state
	prompt bool   // the record may start a turn
}

const roleResult = "result"

// Tags that Claude Code puts at the start of text it injects as a user
// message, and the events they become.
var harness = map[string]bool{
	"task-notification": true, "system-reminder": true, "local-command-stdout": true, "local-command-stderr": true,
	"local-command-caveat": true, "command-name": true, "command-message": true, "command-args": true,
	"bash-input": true, "bash-stdout": true, "bash-stderr": true, "user-prompt-submit-hook": true,
}

var leading = regexp.MustCompile(`^\s*<([a-z][a-z-]*)>`)

// tagOf returns the harness tag a text starts with, or "".
func tagOf(s string) string {
	if m := leading.FindStringSubmatch(s); m != nil && harness[m[1]] {
		return m[1]
	}
	return ""
}

// items maps a record of type user or assistant.
func items(r record) []item {
	s, bs, isText := r.content()
	switch r.Type {
	case "user":
		if r.IsCompactSummary {
			return []item{{role: contract.RoleEvent, blk: -1}}
		}
		if r.IsMeta {
			if r.TurnOrigin == "peer" || r.TurnOrigin == "scheduled" {
				return []item{{role: contract.RoleEvent, blk: -1, prompt: true}}
			}
			return nil
		}
		if isText {
			if strings.TrimSpace(s) == "" {
				return nil
			}
			switch tagOf(s) {
			case "":
				return []item{{role: contract.RoleUser, blk: -1, prompt: true}}
			case "task-notification", "bash-input", "command-name":
				return []item{{role: contract.RoleEvent, blk: -1, prompt: true}}
			default:
				return []item{{role: contract.RoleEvent, blk: -1}}
			}
		}
		var out []item
		results := false
		for i, b := range bs {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				results = true
				out = append(out, item{role: roleResult, blk: i, toolID: b.ToolUseID, state: resultState(r, b)})
			}
		}
		if results {
			return out
		}
		if t := blocksText(bs); strings.TrimSpace(t) != "" {
			if tagOf(t) != "" {
				return []item{{role: contract.RoleEvent, blk: -1}}
			}
			return []item{{role: contract.RoleUser, blk: -1, prompt: true}}
		}
		return nil
	case "assistant":
		if r.IsAPIError {
			return []item{{role: contract.RoleEvent, blk: -1}}
		}
		var out []item
		for i, b := range bs {
			switch {
			case b.Type == "text" && strings.TrimSpace(b.Text) != "":
				out = append(out, item{role: contract.RoleAgent, blk: i, msgID: r.Message.ID})
			case (b.Type == "tool_use" || b.Type == "server_tool_use") && b.ID != "":
				out = append(out, item{role: contract.RoleTool, blk: i, toolID: b.ID})
			case strings.HasSuffix(b.Type, "_tool_result") && b.ToolUseID != "":
				out = append(out, item{role: roleResult, blk: i, toolID: b.ToolUseID, state: contract.ToolDone})
			}
		}
		if isText && strings.TrimSpace(s) != "" {
			out = append(out, item{role: contract.RoleAgent, blk: -1, msgID: r.Message.ID})
		}
		return out
	}
	return nil
}

// resultState is the state a tool's result gives its call: denied when
// the owner, a permission rule or a hook refused it, error when it failed
// (or was interrupted), else done.
func resultState(r record, b block) string {
	switch r.ToolDenialKind {
	case "":
	case "interrupted":
		return contract.ToolError
	default:
		return contract.ToolDenied
	}
	if p := r.PermissionDec; p != nil && (p.Decision == "reject" || p.Decision == "deny") {
		return contract.ToolDenied
	}
	if !b.IsError {
		return contract.ToolDone
	}
	t := strings.TrimSpace(resultText(b.Content))
	if strings.HasPrefix(t, "The user doesn't want to proceed with this tool use") || strings.HasPrefix(t, "Permission to use") && strings.Contains(t, "denied") {
		return contract.ToolDenied
	}
	return contract.ToolError
}

// blocksText joins the text blocks of a content; an image counts as
// "[image]".
func blocksText(bs []block) string {
	var parts []string
	for _, b := range bs {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// resultText is the text of a tool's result: a string, or text blocks.
func resultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var bs []block
	if json.Unmarshal(raw, &bs) == nil {
		return blocksText(bs)
	}
	return ""
}

// ------------------------------------------------------------- labels

var tagged = func(tag string) *regexp.Regexp {
	return regexp.MustCompile(`(?s)<` + tag + `>(.*?)</` + tag + `>`)
}

var (
	summaryTag = tagged("summary")
	commandTag = tagged("command-name")
	bashTag    = tagged("bash-input")
)

// EventLabel is the short label of text the harness injected (a record
// whose role is event): never the raw text.
func eventLabel(r record) string {
	if r.IsCompactSummary {
		return "Conversation compacted"
	}
	if r.IsAPIError {
		return "The model service returned an error"
	}
	if r.IsMeta {
		if r.TurnOrigin == "scheduled" {
			return "Scheduled prompt"
		}
		return "Message from another session"
	}
	s, bs, isText := r.content()
	if !isText {
		s = blocksText(bs)
	}
	return EventLabel(s)
}

// EventLabel names a prompt that the agent's harness injected, by its
// leading tag: a background task's summary, a command's name, a shell
// command typed at the terminal.
func EventLabel(s string) string {
	switch tagOf(s) {
	case "task-notification":
		if m := summaryTag.FindStringSubmatch(s); m != nil {
			if t := oneLine(m[1]); t != "" {
				return t
			}
		}
		return "Background task finished"
	case "command-name", "command-message", "command-args":
		if m := commandTag.FindStringSubmatch(s); m != nil {
			if t := oneLine(m[1]); t != "" {
				return "Command: " + t
			}
		}
		return "Command"
	case "local-command-stdout", "local-command-stderr", "local-command-caveat":
		return "Command output"
	case "bash-input":
		if m := bashTag.FindStringSubmatch(s); m != nil {
			if t := oneLine(m[1]); t != "" {
				return "Shell: " + t
			}
		}
		return "Shell command"
	case "bash-stdout", "bash-stderr":
		return "Shell output"
	case "system-reminder":
		return "System reminder"
	case "user-prompt-submit-hook":
		return "Hook output"
	}
	return "Notification"
}

// Injected reports whether a prompt is text the agent's harness injected
// (contract origin system): a background task's notification, a system
// reminder, a command's output.
func Injected(prompt string) bool {
	switch tagOf(prompt) {
	case "", "command-name", "command-message", "command-args", "bash-input":
		return false
	}
	return true
}

// oneLine collapses whitespace.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ToolLabel describes a tool call in a few words, from its input: Bash its
// description or the command's first line; Read, Edit, Write and their
// kin the path relative to cwd; Grep and Glob the pattern; WebFetch the
// host; Task and Agent the description; any other tool its name. At most
// contract.MaxActivityBytes, not masked.
func ToolLabel(name string, input json.RawMessage, cwd string) string {
	var in struct {
		Command      string `json:"command"`
		Description  string `json:"description"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Path         string `json:"path"`
		Pattern      string `json:"pattern"`
		URL          string `json:"url"`
	}
	json.Unmarshal(input, &in)
	label := ""
	switch name {
	case "Bash", "PowerShell":
		label = oneLine(in.Description)
		if label == "" {
			label = firstLine(in.Command)
		}
	case "Read", "Edit", "Write", "MultiEdit", "NotebookEdit", "NotebookRead":
		p := in.FilePath
		if p == "" {
			p = in.NotebookPath
		}
		label = relative(p, cwd)
	case "Grep", "Glob":
		label = oneLine(in.Pattern)
	case "WebFetch":
		if u, err := url.Parse(strings.TrimSpace(in.URL)); err == nil {
			label = u.Hostname()
		}
	case "Task", "Agent":
		label = oneLine(in.Description)
	}
	if label == "" {
		label = name
	}
	return clip(label, contract.MaxActivityBytes)
}

// Activity is the line "Name: label" of a tool call, at most
// contract.MaxActivityBytes, not masked.
func Activity(name string, input json.RawMessage, cwd string) string {
	label := ToolLabel(name, input, cwd)
	if label == name {
		return clip(name, contract.MaxActivityBytes)
	}
	return clip(name+": "+label, contract.MaxActivityBytes)
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = oneLine(l); l != "" {
			return l
		}
	}
	return ""
}

// relative is p relative to cwd when it lies within it.
func relative(p, cwd string) string {
	p = strings.TrimSpace(p)
	if p == "" || cwd == "" || !filepath.IsAbs(p) {
		return p
	}
	if rel, err := filepath.Rel(cwd, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		return rel
	}
	return p
}

// clip shortens s to n bytes at a character boundary.
func clip(s string, n int) string { return contract.Clip(s, n) }

// clipRunes keeps at most n characters, and reports whether it cut.
func clipRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)
	return string(r[:n-1]) + "…", true
}
