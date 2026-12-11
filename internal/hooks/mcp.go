package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// MCPName is the name under which the Inbox's MCP server is registered.
const MCPName = "anet-inbox"

// MCPStatus is the registration of the Inbox's MCP server with Claude Code.
type MCPStatus struct {
	Config     string   `json:"config"` // the file read
	Scope      string   `json:"scope"`  // user or project
	Registered bool     `json:"registered"`
	Command    string   `json:"command,omitempty"`
	Args       []string `json:"args,omitempty"`
	Current    bool     `json:"current"` // registered with this program and Inbox directory
	Error      string   `json:"error,omitempty"`
}

// ClaudeJSON is Claude Code's configuration file, which holds the MCP
// servers of the user scope: $CLAUDE_CONFIG_DIR/.claude.json, else
// ~/.claude.json.
func ClaudeJSON() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

type mcpEntry struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// MCPState reads the registration from Claude Code's configuration
// (claudeJSON, user scope) or from an MCP configuration file (mcpFile,
// project scope).
func MCPState(claudeJSON, mcpFile, self, inboxDir string) MCPStatus {
	st := MCPStatus{Config: claudeJSON, Scope: "user"}
	if mcpFile != "" {
		st.Config, st.Scope = mcpFile, "project"
	}
	e, ok, err := readMCPEntry(st.Config)
	if err != nil {
		st.Error = err.Error()
		return st
	}
	if !ok {
		return st
	}
	st.Registered, st.Command, st.Args = true, e.Command, e.Args
	st.Current = sameFile(e.Command, self) && len(e.Args) == 1 && e.Args[0] == "mcp" && e.Env["ANET_INBOX_DIR"] == inboxDir
	return st
}

func readMCPEntry(path string) (mcpEntry, bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return mcpEntry{}, false, nil
	}
	if err != nil {
		return mcpEntry{}, false, err
	}
	var doc struct {
		MCPServers map[string]mcpEntry `json:"mcpServers"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return mcpEntry{}, false, fmt.Errorf("%s is not valid JSON: %w", path, err)
		}
	}
	e, ok := doc.MCPServers[MCPName]
	return e, ok, nil
}

// MCPOptions say where and how the MCP server is registered.
type MCPOptions struct {
	Scope      string // user (through `claude mcp`) or project (an MCP configuration file)
	File       string // project scope: the file, default ./.mcp.json
	ClaudeJSON string // user scope: Claude Code's configuration, which `claude mcp` changes
	Claude     string // the claude program
	Self       string // this program
	InboxDir   string // the Inbox directory, when it is not the default
}

// MCPChange is what registering or removing the MCP server does.
type MCPChange struct {
	Scope   string         `json:"scope"`
	Config  string         `json:"config"` // the file that changes
	Backup  string         `json:"backup,omitempty"`
	Run     [][]string     `json:"run,omitempty"` // user scope: the commands run, in order
	Entry   map[string]any `json:"entry,omitempty"`
	Remove  bool           `json:"remove,omitempty"`
	Nothing bool           `json:"nothing,omitempty"` // already so: nothing changes
}

func (o MCPOptions) entry() map[string]any {
	e := map[string]any{"type": "stdio", "command": o.Self, "args": []string{"mcp"}}
	if o.InboxDir != "" {
		e["env"] = map[string]string{"ANET_INBOX_DIR": o.InboxDir}
	}
	return e
}

func (o MCPOptions) config() (string, error) {
	switch o.Scope {
	case "", "user":
		if o.Claude == "" {
			return "", errors.New("Claude Code (claude) was not found on PATH; name it with --claude, or use --scope project")
		}
		return o.ClaudeJSON, nil
	case "project":
		if o.File == "" {
			return ".mcp.json", nil
		}
		return o.File, nil
	}
	return "", fmt.Errorf("unknown scope %q: user or project", o.Scope)
}

// PlanMCP works out what registering (remove false) or removing the MCP
// server changes, without changing anything.
func PlanMCP(o MCPOptions, remove bool) (MCPChange, error) {
	cfg, err := o.config()
	if err != nil {
		return MCPChange{}, err
	}
	scope := "user"
	if o.Scope == "project" {
		scope = "project"
	}
	ch := MCPChange{Scope: scope, Config: cfg, Remove: remove}
	mcpFile := ""
	if scope == "project" {
		mcpFile = cfg
	}
	st := MCPState(o.ClaudeJSON, mcpFile, o.Self, o.InboxDir)
	if st.Error != "" {
		return ch, errors.New(st.Error)
	}
	if remove && !st.Registered || !remove && st.Current {
		ch.Nothing = true
		return ch, nil
	}
	if !remove {
		ch.Entry = o.entry()
	}
	if _, err := os.Stat(cfg); err == nil {
		ch.Backup = backupName(cfg)
	}
	if scope == "user" {
		if st.Registered {
			ch.Run = append(ch.Run, []string{o.Claude, "mcp", "remove", "--scope", "user", MCPName})
		}
		if !remove {
			add := []string{o.Claude, "mcp", "add", "--scope", "user"}
			if o.InboxDir != "" {
				add = append(add, "-e", "ANET_INBOX_DIR="+o.InboxDir)
			}
			ch.Run = append(ch.Run, append(add, MCPName, "--", o.Self, "mcp"))
		}
	}
	return ch, nil
}

// ApplyMCP carries out a change, after a copy of the file to ch.Backup.
func ApplyMCP(ch MCPChange) error {
	if ch.Nothing {
		return nil
	}
	if ch.Backup != "" {
		raw, err := os.ReadFile(ch.Config)
		if err != nil {
			return err
		}
		if err := os.WriteFile(ch.Backup, raw, 0o600); err != nil {
			return err
		}
	}
	if ch.Scope == "user" {
		for _, args := range ch.Run {
			out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
			if err != nil {
				return fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
			}
		}
		return nil
	}
	settings, raw, err := readSettings(ch.Config)
	if err != nil {
		return err
	}
	servers, _ := settings["mcpServers"].(map[string]any)
	if servers == nil {
		servers = map[string]any{}
	}
	if ch.Remove {
		delete(servers, MCPName)
	} else {
		servers[MCPName] = ch.Entry
	}
	settings["mcpServers"] = servers
	return writeSettings(ch.Config, settings, raw, "-")
}
