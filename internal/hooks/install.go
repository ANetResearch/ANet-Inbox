package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// Profiles of the Claude Code hooks.
const (
	Decisions = "decisions"
	Progress  = "progress"
	Messages  = "messages"
)

// AllProfiles is every profile, the default of an installation.
var AllProfiles = []string{Decisions, Progress, Messages}

// Entry is one hook the Inbox adds to a Claude Code settings file.
type Entry struct {
	Profile string `json:"profile"` // the profile it belongs to (progress also covers messages for prompt and stop)
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	Sub     string `json:"sub"` // the hook subcommand and its options
	Timeout int    `json:"timeout"`
	Async   bool   `json:"async,omitempty"`
	Status  string `json:"status_message,omitempty"`
}

const waitingStatus = "Waiting for the owner's answer on their devices (ANet Inbox)"

// Entries returns the hooks of a set of profiles. ttl is the life of an
// interactive request; the hooks that wait for one have a timeout above it.
// The profile messages needs the turns of progress and brings them.
func Entries(profiles []string, ttl int) []Entry {
	has := map[string]bool{}
	for _, p := range profiles {
		has[p] = true
	}
	if has[Messages] {
		has[Progress] = true
	}
	wait := max(ttl, 60) + 60
	var out []Entry
	if has[Decisions] {
		out = append(out,
			Entry{Profile: Decisions, Event: "PermissionRequest", Matcher: "*", Sub: "permission", Timeout: wait, Status: waitingStatus},
			Entry{Profile: Decisions, Event: "PreToolUse", Matcher: "AskUserQuestion", Sub: "question", Timeout: wait, Status: waitingStatus},
			Entry{Profile: Decisions, Event: "PreToolUse", Matcher: "ExitPlanMode", Sub: "plan-approval", Timeout: wait, Status: waitingStatus},
			Entry{Profile: Decisions, Event: "Elicitation", Matcher: "*", Sub: "elicitation", Timeout: wait, Status: waitingStatus})
	}
	if has[Progress] {
		msg := ""
		if has[Messages] {
			msg = " --messages"
		}
		out = append(out,
			Entry{Profile: Progress, Event: "UserPromptSubmit", Sub: "prompt" + msg, Timeout: 10},
			Entry{Profile: Progress, Event: "PostToolUse", Matcher: "TodoWrite|TaskCreate|TaskUpdate", Sub: "todo", Timeout: 10, Async: true},
			Entry{Profile: Progress, Event: "Notification", Matcher: "idle_prompt|agent_needs_input|elicitation_dialog|elicitation_url_dialog", Sub: "notification", Timeout: 10, Async: true},
			Entry{Profile: Progress, Event: "Stop", Sub: "stop" + msg, Timeout: 15},
			Entry{Profile: Progress, Event: "StopFailure", Sub: "stop-failure", Timeout: 10, Async: true},
			Entry{Profile: Progress, Event: "SessionEnd", Sub: "session-end", Timeout: 5})
	}
	if has[Messages] {
		out = append(out, Entry{Profile: Messages, Event: "PostToolUse", Matcher: "*", Sub: "post", Timeout: 5})
	}
	return out
}

// ParseProfiles reads a comma-separated list of profiles.
func ParseProfiles(s string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		switch p {
		case "":
		case Decisions, Progress, Messages:
			out = append(out, p)
		default:
			return nil, fmt.Errorf("unknown profile %q: decisions, progress or messages", p)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no profile given")
	}
	return out, nil
}

// Command is the shell command of a hook: the binary, quoted, with the
// Inbox directory when it is not the default one.
func Command(binary, inboxDir, sub string) string {
	cmd := ShellQuote(binary) + " hook " + sub
	if inboxDir != "" {
		cmd = "ANET_INBOX_DIR=" + ShellQuote(inboxDir) + " " + cmd
	}
	return cmd
}

// Change is what an installation does to a settings file.
type Change struct {
	Settings string   `json:"settings"`
	Backup   string   `json:"backup,omitempty"` // "" when the file does not exist yet
	Remove   []Found  `json:"remove"`           // the Inbox's entries found in the file
	Add      []Entry  `json:"add"`
	Commands []string `json:"commands"` // the command of each entry of Add
}

// Found is an entry of the Inbox found in a settings file.
type Found struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	Command string `json:"command"`
	Sub     string `json:"sub"`
	Timeout int    `json:"timeout,omitempty"`
	Async   bool   `json:"async,omitempty"`
}

// PlanInstall works out what installing profiles changes in a settings
// file, without changing it.
func PlanInstall(settingsPath, binary, inboxDir string, profiles []string, ttl int) (Change, error) {
	settings, raw, err := readSettings(settingsPath)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Settings: settingsPath, Remove: ours(settings), Add: Entries(profiles, ttl)}
	if raw != nil {
		ch.Backup = backupName(settingsPath)
	}
	for _, e := range ch.Add {
		ch.Commands = append(ch.Commands, Command(binary, inboxDir, e.Sub))
	}
	return ch, nil
}

// PlanUninstall works out what removing the Inbox's hooks changes.
func PlanUninstall(settingsPath string) (Change, error) {
	settings, raw, err := readSettings(settingsPath)
	if err != nil {
		return Change{}, err
	}
	ch := Change{Settings: settingsPath, Remove: ours(settings)}
	if raw != nil && len(ch.Remove) > 0 {
		ch.Backup = backupName(settingsPath)
	}
	return ch, nil
}

// Apply carries out a change: the Inbox's earlier entries are removed and
// the new ones added; every other entry and setting is kept. The previous
// file is copied to ch.Backup first.
func Apply(ch Change) error {
	settings, raw, err := readSettings(ch.Settings)
	if err != nil {
		return err
	}
	hooks, _ := settings["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for event, v := range hooks {
		groups, _ := v.([]any)
		groups = withoutOurs(groups)
		if len(groups) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = groups
		}
	}
	for i, e := range ch.Add {
		h := map[string]any{"type": "command", "command": ch.Commands[i], "timeout": e.Timeout}
		if e.Async {
			h["async"] = true
		}
		if e.Status != "" {
			h["statusMessage"] = e.Status
		}
		g := map[string]any{"hooks": []any{h}}
		if e.Matcher != "" {
			g["matcher"] = e.Matcher
		}
		groups, _ := hooks[e.Event].([]any)
		hooks[e.Event] = append(groups, g)
	}
	if len(hooks) == 0 {
		delete(settings, "hooks")
	} else {
		settings["hooks"] = hooks
	}
	return writeSettings(ch.Settings, settings, raw, ch.Backup)
}

func backupName(path string) string {
	return path + ".anet-inbox-" + time.Now().Format("20060102-150405") + ".bak"
}

// ours lists the Inbox's entries in a settings file.
func ours(settings map[string]any) []Found {
	hooks, _ := settings["hooks"].(map[string]any)
	events := make([]string, 0, len(hooks))
	for e := range hooks {
		events = append(events, e)
	}
	sort.Strings(events)
	var out []Found
	for _, event := range events {
		groups, _ := hooks[event].([]any)
		for _, g := range groups {
			gm, _ := g.(map[string]any)
			matcher, _ := gm["matcher"].(string)
			hs, _ := gm["hooks"].([]any)
			for _, h := range hs {
				hm, _ := h.(map[string]any)
				cmd, _ := hm["command"].(string)
				sub, ok := HookSub(cmd)
				if !ok {
					continue
				}
				f := Found{Event: event, Matcher: matcher, Command: cmd, Sub: sub}
				if t, ok := hm["timeout"].(float64); ok {
					f.Timeout = int(t)
				}
				f.Async, _ = hm["async"].(bool)
				out = append(out, f)
			}
		}
	}
	return out
}

// HookSub recognises the command of one of the Inbox's hooks and returns
// its subcommand with options: [ANET_INBOX_DIR=<dir>] <path>/anet-inbox
// hook <sub> [options]. The path may be quoted.
func HookSub(cmd string) (string, bool) {
	words := shellWords(cmd)
	if len(words) > 0 && strings.HasPrefix(words[0], "ANET_INBOX_DIR=") {
		words = words[1:]
	}
	if len(words) < 3 || filepath.Base(words[0]) != "anet-inbox" || words[1] != "hook" {
		return "", false
	}
	return strings.Join(words[2:], " "), true
}

// shellWords splits a command into words, with single and double quotes
// and backslashes, as far as the Inbox's own commands need.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, quote := false, rune(0)
	esc := false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' {
				esc = true
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == '\\':
			esc, in = true, true
		case r == ' ' || r == '\t':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

func withoutOurs(groups []any) []any {
	var out []any
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		hs, _ := gm["hooks"].([]any)
		var keep []any
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); cmd != "" {
				if _, ok := HookSub(cmd); ok {
					continue
				}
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
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, raw, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, fmt.Errorf("%s is not valid JSON; not changed: %w", path, err)
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, raw, nil
}

func writeSettings(path string, settings map[string]any, original []byte, backup string) error {
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if original != nil && backup != "-" { // "-": the caller kept its own copy
		if backup == "" {
			backup = backupName(path)
		}
		if err := os.WriteFile(backup, original, 0o600); err != nil {
			return err
		}
	}
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	return paths.WriteFileAtomic(path, append(out, '\n'), mode)
}

// ShellQuote makes a word safe for the shell that runs hook commands.
func ShellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=:,@", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ------------------------------------------------------------- status

// Status is the state of the Inbox's connection to Claude Code, for the
// owner and for ANet One (`anet-inbox hooks status claude --json`).
type Status struct {
	Agent    string            `json:"agent"`
	Settings string            `json:"settings"`
	Exists   bool              `json:"exists"`
	Error    string            `json:"error,omitempty"` // the settings file cannot be read
	Profiles map[string]string `json:"profiles"`        // decisions, progress, messages: installed, partial or absent
	Hooks    []Found           `json:"hooks"`
	Binary   string            `json:"binary,omitempty"` // the anet-inbox the hooks call
	// BinaryFound: that file exists; Current: the hooks are exactly those
	// this version installs for the installed profiles, calling this
	// program.
	BinaryFound bool       `json:"binary_found"`
	Current     bool       `json:"current"`
	MCP         MCPStatus  `json:"mcp"`
	Claude      *Installed `json:"claude"` // Claude Code on this computer, or null
	Inbox       bool       `json:"inbox_running"`
}

// Installed is a program found on this computer.
type Installed struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

// StatusOptions locate what Status reads.
type StatusOptions struct {
	Settings   string // the Claude Code settings file
	Self       string // this program
	InboxDir   string // the Inbox directory written into commands ("" for the default)
	TTL        int
	ClaudeJSON string                   // Claude Code's configuration with the MCP servers of the user scope
	MCPFile    string                   // or an MCP configuration file (.mcp.json)
	Claude     string                   // the claude program; "" to look it up on PATH
	Running    func() bool              // whether the Inbox answers
	Version    func(path string) string // claude --version
}

// GetStatus reads the settings file and Claude Code's configuration.
func GetStatus(o StatusOptions) Status {
	s := Status{Agent: "claude", Settings: o.Settings, Profiles: map[string]string{Decisions: "absent", Progress: "absent", Messages: "absent"}, Hooks: []Found{}}
	settings, raw, err := readSettings(o.Settings)
	if err != nil {
		s.Error = err.Error()
	}
	s.Exists = raw != nil
	if err == nil {
		s.Hooks = ours(settings)
		if s.Hooks == nil {
			s.Hooks = []Found{}
		}
	}
	have := map[key]bool{}
	for _, f := range s.Hooks {
		have[key{f.Event, f.Matcher, f.Sub}] = true
		if s.Binary == "" {
			if w := shellWords(f.Command); len(w) > 0 {
				if strings.HasPrefix(w[0], "ANET_INBOX_DIR=") && len(w) > 1 {
					w = w[1:]
				}
				s.Binary = w[0]
			}
		}
	}
	if s.Binary != "" {
		_, err := os.Stat(s.Binary)
		s.BinaryFound = err == nil
	}
	var installed []string
	for _, p := range AllProfiles {
		switch n, total := profileState(have, p, o.TTL); {
		case n == total:
			s.Profiles[p] = "installed"
			installed = append(installed, p)
		case n > 0:
			s.Profiles[p] = "partial"
		}
	}
	if len(installed) > 0 && s.BinaryFound && sameFile(s.Binary, o.Self) {
		exp := Entries(installed, o.TTL)
		s.Current = len(exp) == len(s.Hooks)
		for _, e := range exp {
			found := false
			for _, f := range s.Hooks {
				if f.Event == e.Event && f.Matcher == e.Matcher && f.Sub == e.Sub && f.Timeout == e.Timeout && f.Async == e.Async &&
					f.Command == Command(o.Self, o.InboxDir, e.Sub) {
					found = true
				}
			}
			s.Current = s.Current && found
		}
	}
	s.MCP = MCPState(o.ClaudeJSON, o.MCPFile, o.Self, o.InboxDir)
	claude := o.Claude
	if claude == "" {
		claude, _ = exec.LookPath("claude")
	}
	if claude != "" {
		if _, err := os.Stat(claude); err == nil {
			s.Claude = &Installed{Path: claude}
			if o.Version != nil {
				s.Claude.Version = o.Version(claude)
			}
		}
	}
	if o.Running != nil {
		s.Inbox = o.Running()
	}
	return s
}

type key struct{ event, matcher, sub string }

// profileState counts the hooks of a profile present in a settings file.
// The turn hooks count for progress in either form; messages needs their
// --messages form.
func profileState(have map[key]bool, p string, ttl int) (n, total int) {
	var want [][]key // alternatives for each hook
	switch p {
	case Decisions:
		for _, e := range Entries([]string{Decisions}, ttl) {
			want = append(want, []key{{e.Event, e.Matcher, e.Sub}})
		}
	case Progress:
		for _, e := range Entries([]string{Progress}, ttl) {
			want = append(want, []key{{e.Event, e.Matcher, e.Sub}, {e.Event, e.Matcher, e.Sub + " --messages"}})
		}
	case Messages:
		want = [][]key{{{"PostToolUse", "*", "post"}}, {{"UserPromptSubmit", "", "prompt --messages"}}, {{"Stop", "", "stop --messages"}}}
	}
	for _, alts := range want {
		for _, k := range alts {
			if have[k] {
				n++
				break
			}
		}
	}
	return n, len(want)
}

func sameFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

// ClaudeVersion runs `claude --version` for at most five seconds.
func ClaudeVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

// InstalledSubs returns the subcommands (without options) of the Inbox's
// hooks in a settings file, by event: {"permission": true, ...}.
func InstalledSubs(path string) map[string]bool {
	out := map[string]bool{}
	settings, _, err := readSettings(path)
	if err != nil {
		return out
	}
	for _, f := range ours(settings) {
		out[strings.Fields(f.Sub)[0]] = true
	}
	return out
}
