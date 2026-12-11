// Package scheduler runs an agent for each task that the owner's devices
// submit: one run of Claude Code without a terminal (claude -p), or of a
// configured command, in the configured working directory. Progress and the
// result go back through the Inbox; the agent's permission requests reach
// the devices through the Inbox's PermissionRequest hook.
//
// A run is ended only through the process group the scheduler created for
// it, when the owner cancels the task or the run exceeds its time limit.
// The scheduler takes tasks from the owner's devices only (friends cannot
// submit tasks), and it is not a sandbox: what the agent may do is decided
// by the owner's answers to its permission requests.
package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	maxRounds     = 6                // one run and at most five follow-ups
	progressEvery = 10 * time.Second // at most one progress report per task in this time
	killGrace     = 5 * time.Second  // SIGTERM, then SIGKILL after this
	maxResult     = 8000             // bytes of the result kept and sent
)

// Scheduler takes tasks from the Inbox and runs the agent for them.
type Scheduler struct {
	c    *core.Core
	cfg  paths.Scheduler
	exe  string // this program, for the permission hook
	logf func(string, ...any)

	mu      sync.Mutex
	running map[string]int // task id → process group of its run
}

// New returns a scheduler; Run starts it.
func New(c *core.Core, cfg paths.Scheduler, logf func(string, ...any)) (*Scheduler, error) {
	if cfg.Dir == "" {
		return nil, fmt.Errorf("scheduler: dir is required")
	}
	if st, err := os.Stat(cfg.Dir); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("scheduler: %s is not a directory", cfg.Dir)
	}
	switch cfg.Agent {
	case "claude":
		if cfg.Path == "" {
			p, err := exec.LookPath("claude")
			if err != nil {
				return nil, fmt.Errorf("scheduler: claude is not on PATH; set scheduler.path")
			}
			cfg.Path = p
		}
	case "command":
		if len(cfg.Command) == 0 {
			return nil, fmt.Errorf("scheduler: agent \"command\" needs command")
		}
	default:
		return nil, fmt.Errorf("scheduler: unknown agent %q", cfg.Agent)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &Scheduler{c: c, cfg: cfg, exe: exe, logf: logf, running: map[string]int{}}, nil
}

// Run takes tasks one at a time until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	s.logf("scheduler: %s in %s, thread %s, limit %d min", s.cfg.Name, s.cfg.Dir, orAll(s.cfg.Thread), s.cfg.Minutes)
	for ctx.Err() == nil {
		t, ok, err := s.c.NextTask(ctx, s.cfg.Thread, 30*time.Second)
		if err != nil {
			s.logf("scheduler: %v", err)
			sleep(ctx, 5*time.Second)
			continue
		}
		if ok {
			s.do(ctx, t)
		}
	}
}

func orAll(t string) string {
	if t == "" {
		return "(all)"
	}
	return t
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// outcome of one run.
type outcome struct {
	state   string // done, failed, cancelled
	text    string
	session string
}

func (s *Scheduler) do(ctx context.Context, t store.Task) {
	if strings.TrimSpace(t.Text) == "" {
		s.c.Finish(t.ID, "failed", s.c.T("The task has no text.", "任务没有内容。"), s.cfg.Name)
		return
	}
	s.logf("scheduler: task %s: %s", t.ID, contract.Clip(t.Text, 80))
	s.c.Started(t, s.cfg.Name)
	prompt, session := t.Text, ""
	var out outcome
	for round := 0; round < maxRounds; round++ {
		out = s.runOnce(ctx, t, prompt, session)
		if out.session != "" {
			session = out.session
		}
		if out.state != "done" {
			break
		}
		// Follow-ups the owner sent while the agent worked continue the
		// same conversation.
		inputs, _ := s.c.TaskInput(t.ID)
		if len(inputs) == 0 || session == "" || s.cfg.Agent != "claude" {
			break
		}
		prompt = strings.Join(inputs, "\n\n")
		s.c.Progress(t.ID, "running", s.c.T("Follow-up", "继续处理"))
	}
	s.logf("scheduler: task %s %s", t.ID, out.state)
	if err := s.c.Finish(t.ID, out.state, contract.Clip(out.text, maxResult), s.cfg.Name); err != nil {
		s.logf("scheduler: finish %s: %v", t.ID, err)
	}
}

// runOnce runs the agent once and waits for it.
func (s *Scheduler) runOnce(ctx context.Context, t store.Task, prompt, session string) outcome {
	var cmd *exec.Cmd
	if s.cfg.Agent == "claude" {
		settings, err := s.hookSettings()
		if err != nil {
			return outcome{state: "failed", text: err.Error()}
		}
		args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "default"}
		if settings != "" {
			args = append(args, "--settings", settings)
		}
		if s.cfg.Model != "" {
			args = append(args, "--model", s.cfg.Model)
		}
		if session != "" {
			args = append(args, "--resume", session)
		}
		args = append(args, s.cfg.Args...)
		cmd = exec.Command(s.cfg.Path, args...)
	} else {
		cmd = exec.Command(s.cfg.Command[0], s.cfg.Command[1:]...)
	}
	cmd.Dir = s.cfg.Dir
	cmd.Env = s.env(t)
	cmd.Stdin = strings.NewReader(prompt) // the prompt never passes through argument parsing
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return outcome{state: "failed", text: err.Error()}
	}
	var stderr tail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return outcome{state: "failed", text: s.c.T("The agent could not be started: ", "无法启动 Agent：") + err.Error()}
	}
	pgid := cmd.Process.Pid
	s.mu.Lock()
	s.running[t.ID] = pgid
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, t.ID)
		s.mu.Unlock()
	}()

	// Ends the run, by its own process group, on cancel, timeout or shutdown.
	why := make(chan string, 1)
	done := make(chan struct{})
	go s.watch(ctx, t.ID, pgid, done, why)

	var out outcome
	if s.cfg.Agent == "claude" {
		out = s.readStream(t, stdout)
	} else {
		b, _ := io.ReadAll(io.LimitReader(stdout, 1<<20))
		io.Copy(io.Discard, stdout)
		out.text = strings.TrimSpace(string(b))
		out.state = "done"
	}
	werr := cmd.Wait()
	close(done)
	select {
	case reason := <-why:
		switch reason {
		case "cancelled":
			return outcome{state: "cancelled", text: s.c.T("Cancelled by the owner.", "已由本人取消。"), session: out.session}
		case "timeout":
			return outcome{state: "failed", text: fmt.Sprintf(s.c.T("Stopped after %d minutes.", "运行超过 %d 分钟，已停止。"), s.cfg.Minutes), session: out.session}
		default:
			return outcome{state: "failed", text: s.c.T("The Inbox stopped.", "Inbox 已停止。"), session: out.session}
		}
	default:
	}
	if out.state == "" {
		out.state = "done"
		if werr != nil {
			out.state = "failed"
			if out.text == "" {
				out.text = strings.TrimSpace(stderr.String())
			}
			if out.text == "" {
				out.text = werr.Error()
			}
		}
	}
	return out
}

// watch ends the run's process group when the task is cancelled, the time
// limit passes or the Inbox stops.
func (s *Scheduler) watch(ctx context.Context, id string, pgid int, done <-chan struct{}, why chan<- string) {
	limit := time.NewTimer(time.Duration(s.cfg.Minutes) * time.Minute)
	defer limit.Stop()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	end := func(reason string) {
		why <- reason
		syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(killGrace):
			syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			end("stopped")
			return
		case <-limit.C:
			end("timeout")
			return
		case <-tick.C:
			if t, ok, _ := s.c.Store().Task(id); ok && t.State == "cancelled" {
				end("cancelled")
				return
			}
		}
	}
}

// Running reports whether the agent is running for a task.
func (s *Scheduler) Running(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.running[id]
	return ok
}

// env is the agent's environment: the Inbox's own, without the markers of
// an enclosing Claude Code session, plus what the permission hook needs to
// tie its requests to this task.
func (s *Scheduler) env(t store.Task) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "CLAUDECODE" || k == "CLAUDE_CODE_ENTRYPOINT" || strings.HasPrefix(k, "ANET_INBOX_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"ANET_INBOX_DIR="+s.c.Layout().Root,
		"ANET_INBOX_HEADLESS=1",
		"ANET_INBOX_TASK="+t.ID,
		"ANET_INBOX_THREAD="+t.Thread,
		"ANET_INBOX_AGENT="+s.cfg.Name)
}

// hookSettings writes the Claude Code settings that tie the run to its
// task through the Inbox's hooks: permission requests go to the owner's
// devices, and the agent's own plan (its task list) becomes milestones.
// A hook the user's or the project's settings already run (installed with
// `anet-inbox hooks install claude`) is left out, so that nothing is asked
// or reported twice; the run's environment binds those to the task as
// well. It returns "" when nothing is left to add.
func (s *Scheduler) hookSettings() (string, error) {
	home, _ := os.UserHomeDir()
	have := map[string]bool{}
	for _, p := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "settings.local.json"),
		filepath.Join(s.cfg.Dir, ".claude", "settings.json"),
		filepath.Join(s.cfg.Dir, ".claude", "settings.local.json"),
	} {
		for sub := range hooks.InstalledSubs(p) {
			have[sub] = true
		}
	}
	h := map[string]any{}
	if !have["permission"] {
		timeout := max(s.c.Config().HeadlessTTL, 60) + 60
		h["PermissionRequest"] = []any{map[string]any{"matcher": "*", "hooks": []any{map[string]any{
			"type": "command", "command": quote(s.exe) + " hook permission", "timeout": timeout,
		}}}}
	}
	if !have["todo"] {
		h["PostToolUse"] = []any{map[string]any{"matcher": planTools, "hooks": []any{map[string]any{
			"type": "command", "command": quote(s.exe) + " hook todo", "timeout": 10, "async": true,
		}}}}
	}
	if len(h) == 0 {
		return "", nil
	}
	b, _ := json.MarshalIndent(map[string]any{"hooks": h}, "", "  ")
	p := filepath.Join(s.c.Layout().Run(), "scheduler-claude-settings.json")
	if err := paths.WriteFileAtomic(p, append(b, '\n'), 0o600); err != nil {
		return "", err
	}
	return p, nil
}

// planTools are Claude Code's tools for its own plan.
const planTools = "TodoWrite|TaskCreate|TaskUpdate"

func isPlanTool(name string) bool {
	for _, t := range strings.Split(planTools, "|") {
		if t == name {
			return true
		}
	}
	return false
}

// quote makes a path safe for the shell that runs hook commands.
func quote(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// ------------------------------------------------------------- the stream

// event is the part of a line of `claude -p --output-format stream-json`
// that the scheduler reads.
type event struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Result    string `json:"result"`
	IsError   bool   `json:"is_error"`
	Message   struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
}

func (s *Scheduler) readStream(t store.Task, r io.Reader) outcome {
	var out outcome
	last := "" // the agent's latest text, when no result line comes
	var reported time.Time
	planned := false
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.SessionID != "" {
			out.session = e.SessionID
		}
		switch e.Type {
		case "assistant":
			for _, c := range e.Message.Content {
				switch c.Type {
				case "text":
					if strings.TrimSpace(c.Text) != "" {
						last = c.Text
					}
				case "tool_use":
					// Once the agent keeps a plan, its milestones (reported by
					// the plan hook) replace the steps of single tool calls.
					planned = planned || isPlanTool(c.Name)
					if !planned && time.Since(reported) >= progressEvery {
						reported = time.Now()
						s.c.Progress(t.ID, "running", step(c.Name, c.Input))
					}
				}
			}
		case "result":
			out.state = "done"
			if e.IsError || (e.Subtype != "" && e.Subtype != "success") {
				out.state = "failed"
			}
			out.text = strings.TrimSpace(e.Result)
		}
	}
	io.Copy(io.Discard, r)
	if out.text == "" {
		out.text = strings.TrimSpace(last)
	}
	return out
}

// step describes a tool call in a few words, for progress.
func step(tool string, input json.RawMessage) string {
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Pattern  string `json:"pattern"`
		URL      string `json:"url"`
	}
	json.Unmarshal(input, &in)
	arg := ""
	switch {
	case in.Command != "":
		arg = in.Command
	case in.FilePath != "":
		arg = filepath.Base(in.FilePath)
	case in.Path != "":
		arg = filepath.Base(in.Path)
	case in.Pattern != "":
		arg = in.Pattern
	case in.URL != "":
		arg = in.URL
	}
	if arg == "" {
		return tool
	}
	return contract.Clip(tool+": "+strings.Join(strings.Fields(arg), " "), 80)
}

// tail keeps the last 4 KB written to it.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > 4096 {
		t.buf = t.buf[len(t.buf)-4096:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
