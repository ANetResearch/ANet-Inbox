package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// ------------------------------------------------------------- task

// taskCmd declares and reports an agent task from a script.
func taskCmd(lay paths.Layout, args []string) error {
	usage := errors.New("usage: anet-inbox task start|step|say|finish|cancel|followup …")
	if len(args) == 0 {
		return usage
	}
	cl := client(lay)
	sub, args := args[0], args[1:]
	switch sub {
	case "start":
		fs := flag.NewFlagSet("start", flag.ExitOnError)
		thread := fs.String("thread", "", "thread (default cli:<directory>)")
		agent := fs.String("agent", "", "the agent's name shown on devices")
		fs.Parse(args)
		th := *thread
		if th == "" {
			wd, _ := os.Getwd()
			th = hooks.ThreadFor("cli", wd)
		}
		var r struct {
			ID string `json:"id"`
		}
		if err := cl.Do(ctx(), "POST", "/v1/agent/tasks", core.TaskRequest{Thread: th, Agent: *agent, App: contract.AppCLI, Source: "cli",
			Title: strings.Join(fs.Args(), " ")}, &r); err != nil {
			return err
		}
		fmt.Println(r.ID)
	case "step":
		fs := flag.NewFlagSet("step", flag.ExitOnError)
		n := fs.Int("n", 0, "the step's place")
		of := fs.Int("of", 0, "the number of steps")
		if len(args) < 1 {
			return errors.New("usage: anet-inbox task step ID [--n N --of M] TEXT")
		}
		fs.Parse(args[1:])
		return cl.Do(ctx(), "POST", "/v1/agent/tasks/"+args[0]+"/status",
			contract.Status{State: "running", Ev: contract.EvMilestone, Step: strings.Join(fs.Args(), " "), N: *n, Of: *of}, nil)
	case "say":
		if len(args) < 2 {
			return errors.New("usage: anet-inbox task say ID TEXT")
		}
		return cl.Do(ctx(), "POST", "/v1/agent/tasks/"+args[0]+"/say", map[string]string{"text": strings.Join(args[1:], " ")}, nil)
	case "finish":
		fs := flag.NewFlagSet("finish", flag.ExitOnError)
		failed := fs.Bool("failed", false, "the task failed")
		cancelled := fs.Bool("cancelled", false, "the task was cancelled")
		if len(args) < 1 {
			return errors.New("usage: anet-inbox task finish ID [--failed | --cancelled] TEXT")
		}
		fs.Parse(args[1:])
		state := "done"
		if *failed {
			state = "failed"
		} else if *cancelled {
			state = "cancelled"
		}
		return cl.Do(ctx(), "POST", "/v1/agent/tasks/"+args[0]+"/finish", map[string]string{"State": state, "Text": strings.Join(fs.Args(), " ")}, nil)
	case "cancel":
		if len(args) != 1 {
			return errors.New("usage: anet-inbox task cancel ID")
		}
		return cl.Do(ctx(), "POST", "/v1/tasks/"+args[0]+"/cancel", nil, nil)
	case "followup":
		if len(args) != 1 {
			return errors.New("usage: anet-inbox task followup ID")
		}
		var r struct {
			ID string `json:"id"`
		}
		if err := cl.Do(ctx(), "POST", "/v1/tasks/"+args[0]+"/followup", nil, &r); err != nil {
			return err
		}
		fmt.Println(r.ID)
	default:
		return usage
	}
	return nil
}

// messagesCmd prints the owner's messages to a task, waiting for them.
func messagesCmd(lay paths.Layout, args []string) error {
	fs := flag.NewFlagSet("messages", flag.ExitOnError)
	wait := fs.Int("wait", 0, "seconds to wait for a message (at most 600)")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("usage: anet-inbox messages [--wait S] ID")
	}
	var in core.Inbound
	if err := client(lay).Do(ctx(), "GET", fmt.Sprintf("/v1/agent/tasks/%s/inbound?wait=%d", fs.Arg(0), min(max(*wait, 0), 600)), nil, &in); err != nil {
		return err
	}
	for _, m := range in.Inputs {
		fmt.Printf("%s: %s\n", m.FromName, m.Text)
	}
	if in.Ended {
		fmt.Println("(the task has ended: " + in.State + ")")
	}
	return nil
}

// ------------------------------------------------------------- hooks

// confirmIn asks a yes-or-no question on r.
func confirmIn(r io.Reader, w io.Writer, yes bool, question string) bool {
	if yes {
		return true
	}
	fmt.Fprintf(w, "%s [y/N] ", question)
	line, _ := bufio.NewReader(r).ReadString('\n')
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

// self is this program, with symbolic links resolved (replaced in tests).
var self = func() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return exe, nil
}

// inboxDirArg is the Inbox directory to write into hook and MCP commands:
// "" for the default directory.
func inboxDirArg(lay paths.Layout) string {
	home, _ := os.UserHomeDir()
	if lay.Root == filepath.Join(home, ".anet-inbox") {
		return ""
	}
	return lay.Root
}

func defaultSettings() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "settings.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "settings.json")
}

func printJSON(w io.Writer, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Fprintln(w, string(b))
}

func hooksCmd(lay paths.Layout, args []string, stdin io.Reader, stdout io.Writer) error {
	usage := errors.New("usage: anet-inbox hooks install|uninstall|status claude [--settings PATH] …")
	if len(args) < 2 || args[1] != "claude" {
		return usage
	}
	fs := flag.NewFlagSet("hooks", flag.ExitOnError)
	settings := fs.String("settings", defaultSettings(), "the Claude Code settings file")
	profile := fs.String("profile", strings.Join(hooks.AllProfiles, ","), "install: decisions, progress, messages (comma separated)")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	dry := fs.Bool("dry-run", false, "show what would change and change nothing")
	asJSON := fs.Bool("json", false, "print JSON")
	claude := fs.String("claude", "", "status: the claude program (default: found on PATH)")
	fs.Parse(args[2:])
	cfg, _ := lay.LoadConfig()
	exe, err := self()
	if err != nil {
		return err
	}
	switch args[0] {
	case "status":
		cl := *claude
		if cl == "" {
			cl, _ = exec.LookPath("claude")
		}
		st := hooks.GetStatus(hooks.StatusOptions{Settings: *settings, Self: exe, InboxDir: inboxDirArg(lay), TTL: cfg.AskTTL,
			ClaudeJSON: hooks.ClaudeJSON(), Claude: cl, Version: hooks.ClaudeVersion, Running: func() bool {
				c, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				return client(lay).Do(c, "GET", "/v1/status", nil, nil) == nil
			}})
		if *asJSON {
			printJSON(stdout, st)
			return nil
		}
		printStatus(stdout, st)
		return nil
	case "install", "uninstall":
	default:
		return usage
	}
	var ch hooks.Change
	if args[0] == "install" {
		profiles, err := hooks.ParseProfiles(*profile)
		if err != nil {
			return err
		}
		if ch, err = hooks.PlanInstall(*settings, exe, inboxDirArg(lay), profiles, cfg.AskTTL); err != nil {
			return err
		}
	} else if ch, err = hooks.PlanUninstall(*settings); err != nil {
		return err
	}
	if *asJSON {
		printJSON(stdout, ch)
	} else {
		printChange(stdout, ch)
	}
	if *dry {
		return nil
	}
	if args[0] == "uninstall" && len(ch.Remove) == 0 {
		return nil
	}
	if !confirmIn(stdin, stdout, *yes, "Change the file?") {
		return errors.New("not changed")
	}
	if err := hooks.Apply(ch); err != nil {
		return err
	}
	if !*asJSON {
		fmt.Fprintln(stdout, "Done. Claude Code loads the change in new sessions; in a running session, open /hooks once.")
	}
	return nil
}

func printChange(w io.Writer, ch hooks.Change) {
	fmt.Fprintf(w, "Claude Code settings file: %s\n", ch.Settings)
	if len(ch.Remove) > 0 {
		fmt.Fprintf(w, "Remove the Inbox's entries already in the file (%d):\n", len(ch.Remove))
		for _, f := range ch.Remove {
			fmt.Fprintf(w, "  %-18s %-24s %s\n", f.Event, orDash(f.Matcher), f.Command)
		}
	}
	if len(ch.Add) > 0 {
		fmt.Fprintf(w, "Add (%d):\n", len(ch.Add))
		for i, e := range ch.Add {
			mode := fmt.Sprintf("timeout %d s", e.Timeout)
			if e.Async {
				mode += ", in the background"
			}
			fmt.Fprintf(w, "  %-18s %-24s %s  (%s; %s)\n", e.Event, orDash(e.Matcher), ch.Commands[i], e.Profile, mode)
		}
	}
	if len(ch.Add) == 0 && len(ch.Remove) == 0 {
		fmt.Fprintln(w, "The file holds no entries of the Inbox; nothing to change.")
		return
	}
	fmt.Fprintln(w, "Every other entry and setting is kept.")
	if ch.Backup != "" {
		fmt.Fprintf(w, "A copy of the current file is kept as %s\n", ch.Backup)
	} else {
		fmt.Fprintln(w, "The file does not exist yet and is created.")
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printStatus(w io.Writer, st hooks.Status) {
	fmt.Fprintf(w, "settings   %s", st.Settings)
	if !st.Exists {
		fmt.Fprint(w, " (does not exist)")
	}
	fmt.Fprintln(w)
	if st.Error != "" {
		fmt.Fprintf(w, "error      %s\n", st.Error)
	}
	for _, p := range hooks.AllProfiles {
		fmt.Fprintf(w, "%-10s %s\n", p, st.Profiles[p])
	}
	if st.Binary != "" {
		state := "found"
		if !st.BinaryFound {
			state = "missing"
		}
		fmt.Fprintf(w, "program    %s (%s)\n", st.Binary, state)
	}
	if len(st.Hooks) > 0 && !st.Current {
		fmt.Fprintln(w, "note       the hooks differ from those this version installs; run: anet-inbox hooks install claude")
	}
	mcp := "not registered"
	if st.MCP.Registered {
		mcp = "registered: " + st.MCP.Command + " " + strings.Join(st.MCP.Args, " ")
	}
	fmt.Fprintf(w, "mcp        %s (%s)\n", mcp, st.MCP.Config)
	if st.Claude != nil {
		fmt.Fprintf(w, "claude     %s %s\n", st.Claude.Path, st.Claude.Version)
	} else {
		fmt.Fprintln(w, "claude     not found")
	}
	fmt.Fprintf(w, "inbox      %s\n", map[bool]string{true: "running", false: "not running"}[st.Inbox])
}

// ------------------------------------------------------------- mcp

func mcpCmd(lay paths.Layout, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) < 2 || args[1] != "claude" {
		return errors.New("usage: anet-inbox mcp install|uninstall claude [--scope user|project] [--file PATH] [--claude PATH] [--dry-run] [--json] [--yes]")
	}
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	scope := fs.String("scope", "user", "user: for every project (through `claude mcp`); project: an MCP configuration file")
	file := fs.String("file", "", "with --scope project: the file (default ./.mcp.json)")
	claude := fs.String("claude", "", "the claude program (default: found on PATH)")
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	dry := fs.Bool("dry-run", false, "show what would change and change nothing")
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Parse(args[2:])
	exe, err := self()
	if err != nil {
		return err
	}
	cl := *claude
	if cl == "" {
		cl, _ = exec.LookPath("claude")
	}
	if *file != "" {
		*scope = "project"
	}
	o := hooks.MCPOptions{Scope: *scope, File: *file, ClaudeJSON: hooks.ClaudeJSON(), Claude: cl, Self: exe, InboxDir: inboxDirArg(lay)}
	ch, err := hooks.PlanMCP(o, args[0] == "uninstall")
	if err != nil {
		return err
	}
	if *asJSON {
		printJSON(stdout, ch)
	} else {
		printMCPChange(stdout, ch)
	}
	if *dry || ch.Nothing {
		return nil
	}
	if !confirmIn(stdin, stdout, *yes, "Change it?") {
		return errors.New("not changed")
	}
	if err := hooks.ApplyMCP(ch); err != nil {
		return err
	}
	if !*asJSON {
		fmt.Fprintln(stdout, "Done. Claude Code starts the server in new sessions.")
	}
	return nil
}

func printMCPChange(w io.Writer, ch hooks.MCPChange) {
	if ch.Nothing {
		if ch.Remove {
			fmt.Fprintf(w, "The MCP server %s is not registered in %s; nothing to change.\n", hooks.MCPName, ch.Config)
		} else {
			fmt.Fprintf(w, "The MCP server %s is already registered in %s with this program; nothing to change.\n", hooks.MCPName, ch.Config)
		}
		return
	}
	verb := "Register"
	if ch.Remove {
		verb = "Remove"
	}
	fmt.Fprintf(w, "%s the MCP server %s (%s scope) in %s.\n", verb, hooks.MCPName, ch.Scope, ch.Config)
	for _, r := range ch.Run {
		fmt.Fprintf(w, "  run: %s\n", strings.Join(quoteAll(r), " "))
	}
	if ch.Scope == "project" {
		if ch.Remove {
			fmt.Fprintf(w, "  remove mcpServers.%s\n", hooks.MCPName)
		} else {
			b, _ := json.Marshal(ch.Entry)
			fmt.Fprintf(w, "  set mcpServers.%s = %s\n", hooks.MCPName, b)
		}
	}
	fmt.Fprintln(w, "Every other entry is kept.")
	if ch.Backup != "" {
		fmt.Fprintf(w, "A copy of the current file is kept as %s\n", ch.Backup)
	}
}

func quoteAll(ws []string) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = hooks.ShellQuote(w)
	}
	return out
}
