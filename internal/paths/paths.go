// Package paths locates the files of ANet Inbox and of the anet node it
// serves.
package paths

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Layout is the set of files of one Inbox.
type Layout struct {
	Root string // ~/.anet-inbox, or $ANET_INBOX_DIR
}

// Default returns the layout named by $ANET_INBOX_DIR, else ~/.anet-inbox.
func Default() (Layout, error) {
	if d := os.Getenv("ANET_INBOX_DIR"); d != "" {
		abs, err := filepath.Abs(d)
		return Layout{Root: abs}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Layout{}, err
	}
	return Layout{Root: filepath.Join(home, ".anet-inbox")}, nil
}

func (l Layout) Run() string           { return filepath.Join(l.Root, "run") }
func (l Layout) LocalSocket() string   { return filepath.Join(l.Run(), "inbox.sock") }
func (l Layout) ServiceSocket() string { return filepath.Join(l.Run(), "svc.sock") }
func (l Layout) ServiceToken() string  { return filepath.Join(l.Run(), "svc.token") }
func (l Layout) DB() string            { return filepath.Join(l.Root, "inbox.db") }
func (l Layout) Files() string         { return filepath.Join(l.Root, "files") }
func (l Layout) Config() string        { return filepath.Join(l.Root, "config.json") }
func (l Layout) Log() string           { return filepath.Join(l.Root, "inbox.log") }

// Ensure creates the directories with private modes.
func (l Layout) Ensure() error {
	if strings.ContainsAny(l.Root, " \t\n") {
		// The node reads the socket path from a URL: no spaces (anet's
		// service module takes unix://<path>:<route>).
		return errors.New("the Inbox directory must not contain spaces: " + l.Root)
	}
	for _, d := range []string{l.Root, l.Run(), l.Files()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// Config is the Inbox's own settings (config.json in its directory).
type Config struct {
	Name        string `json:"name"`                // shown to devices; defaults to the host name
	Lang        string `json:"lang"`                // "en" or "zh": the language of the texts the Inbox writes
	AnetDataDir string `json:"anet_data_dir"`       // the node's data directory
	Agent       string `json:"agent,omitempty"`     // default agent name in messages
	Thread      string `json:"thread,omitempty"`    // default thread
	AskTTL      int    `json:"ask_ttl_s,omitempty"` // default life of an interactive ask
	HeadlessTTL int    `json:"headless_ttl_s,omitempty"`

	Scheduler *Scheduler `json:"scheduler,omitempty"` // runs an agent for each task; off when absent
}

// Scheduler runs an agent, without a terminal, for each task that the
// owner's devices submit (section "Scheduler" of the documentation).
type Scheduler struct {
	Enabled bool     `json:"enabled"`
	Agent   string   `json:"agent,omitempty"`   // "claude" (default): Claude Code; "command": Command, with the task text on its standard input
	Name    string   `json:"name,omitempty"`    // the agent's name shown to devices; default "Claude Code"
	Path    string   `json:"path,omitempty"`    // the claude executable; default: found on PATH
	Model   string   `json:"model,omitempty"`   // claude --model
	Args    []string `json:"args,omitempty"`    // further claude arguments, for example --allowedTools
	Command []string `json:"command,omitempty"` // for agent "command": the program and its arguments
	Dir     string   `json:"dir"`               // working directory of every run (required)
	Thread  string   `json:"thread,omitempty"`  // the thread whose tasks it takes; empty: every thread
	Minutes int      `json:"minutes,omitempty"` // time limit of one run; default 30
}

// LoadConfig reads the Inbox's settings, with defaults filled in.
func (l Layout) LoadConfig() (Config, error) {
	var c Config
	b, err := os.ReadFile(l.Config())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return c, err
	}
	if len(b) > 0 {
		if err := json.Unmarshal(b, &c); err != nil {
			return c, err
		}
	}
	if c.Name == "" {
		h, _ := os.Hostname()
		c.Name = h
	}
	if c.Lang == "" {
		c.Lang = "en"
	}
	if c.AnetDataDir == "" {
		c.AnetDataDir = AnetDataDir()
	}
	if c.Thread == "" {
		c.Thread = "agent"
	}
	if c.AskTTL <= 0 {
		c.AskTTL = 300
	}
	if c.HeadlessTTL <= 0 {
		c.HeadlessTTL = 1800
	}
	if s := c.Scheduler; s != nil {
		if s.Agent == "" {
			s.Agent = "claude"
		}
		if s.Name == "" {
			s.Name = "Claude Code"
		}
		if s.Minutes <= 0 {
			s.Minutes = 30
		}
	}
	return c, nil
}

// SaveConfig writes the settings with a private mode.
func (l Layout) SaveConfig(c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(l.Config(), append(b, '\n'), 0o600)
}

// AnetDataDir is the anet node's data directory: $ANET_DATA_DIR, else
// $ANET_HOME/.anet, else ~/.anet.
func AnetDataDir() string {
	if d := os.Getenv("ANET_DATA_DIR"); d != "" {
		return d
	}
	home := os.Getenv("ANET_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".anet")
}

// WriteFileAtomic writes a file through a temporary file and a rename.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
