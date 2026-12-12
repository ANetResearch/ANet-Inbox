package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// Resumer continues ended Claude Code sessions for the owner's devices
// (contract 1.2, switch resume): one headless run of
// `claude -p --resume <session id>` per session at a time, in the session's
// working directory, with the owner's text as the prompt on its standard
// input. The run's output is discarded: its hooks report the new turn, and
// the transcript holds the rest. Like the scheduler's runs, a run is ended
// only through its own process group, when the time limit passes or the
// Inbox stops.
//
// It needs no scheduler configuration: claude is found on PATH unless the
// scheduler's settings name it.
type Resumer struct {
	c     *core.Core
	ctx   context.Context
	cfg   paths.Scheduler
	exe   string
	limit time.Duration
	logf  func(string, ...any)

	mu      sync.Mutex
	running map[string]int // session key → process group of its run (0 while it starts)
}

// ErrBusy is the error of a session that a run already continues.
var ErrBusy = errors.New("a run continues this session")

// NewResumer returns the resumer of an Inbox; its runs end when ctx ends.
func NewResumer(ctx context.Context, c *core.Core, cfg paths.Scheduler, logf func(string, ...any)) *Resumer {
	exe, _ := os.Executable()
	minutes := cfg.Minutes
	if minutes <= 0 {
		minutes = 30
	}
	return &Resumer{c: c, ctx: ctx, cfg: cfg, exe: exe, limit: time.Duration(minutes) * time.Minute, logf: logf, running: map[string]int{}}
}

// agentRef is the form of a Claude Code session id that is passed on.
var agentRef = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// claude is the Claude Code executable.
func (r *Resumer) claude() (string, error) {
	if r.cfg.Path != "" && (r.cfg.Agent == "" || r.cfg.Agent == "claude") {
		return r.cfg.Path, nil
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", errors.New("claude is not on PATH; set scheduler.path")
	}
	return p, nil
}

// Running reports whether a run continues a session.
func (r *Resumer) Running(session string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.running[session]
	return ok
}

// Resume starts a run that continues a session.
func (r *Resumer) Resume(run core.ResumeRun) error {
	if !agentRef.MatchString(run.AgentRef) {
		return fmt.Errorf("resume: the session id %q cannot be passed on", run.AgentRef)
	}
	if st, err := os.Stat(run.Cwd); err != nil || !st.IsDir() {
		return fmt.Errorf("resume: the working directory of the session no longer exists")
	}
	path, err := r.claude()
	if err != nil {
		return err
	}
	r.mu.Lock()
	if _, ok := r.running[run.Session]; ok {
		r.mu.Unlock()
		return ErrBusy
	}
	r.running[run.Session] = 0
	r.mu.Unlock()
	release := func() {
		r.mu.Lock()
		delete(r.running, run.Session)
		r.mu.Unlock()
	}
	settings, err := r.hookSettings(run)
	if err != nil {
		release()
		return err
	}
	args := []string{"-p", "--resume", run.AgentRef, "--permission-mode", "default"}
	if settings != "" {
		args = append(args, "--settings", settings)
	}
	if r.cfg.Model != "" {
		args = append(args, "--model", r.cfg.Model)
	}
	args = append(args, r.cfg.Args...)
	cmd := exec.Command(path, args...)
	cmd.Dir = run.Cwd
	cmd.Env = r.env(run)
	cmd.Stdin = strings.NewReader(run.Prompt) // the prompt never passes through argument parsing
	cmd.Stdout = io.Discard
	var stderr tail
	cmd.Stderr = &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		release()
		if settings != "" {
			os.Remove(settings)
		}
		return fmt.Errorf("resume: claude could not be started: %w", err)
	}
	pgid := cmd.Process.Pid
	r.mu.Lock()
	r.running[run.Session] = pgid
	r.mu.Unlock()
	r.logf("resume %s: claude started (process group %d)", run.Session, pgid)
	go func() {
		err := r.wait(cmd, pgid)
		release()
		if settings != "" {
			os.Remove(settings)
		}
		if err != nil && stderr.String() != "" {
			err = fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
		}
		r.c.ResumeEnded(run.Session, err)
	}()
	return nil
}

// wait waits for a run, ending its process group when the time limit
// passes or the Inbox stops.
func (r *Resumer) wait(cmd *exec.Cmd, pgid int) error {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit := time.NewTimer(r.limit)
	defer limit.Stop()
	end := func(why string) error {
		syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(killGrace):
			syscall.Kill(-pgid, syscall.SIGKILL)
			<-done
		}
		return errors.New(why)
	}
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("claude ended: %v", err)
		}
		return nil
	case <-limit.C:
		return end(fmt.Sprintf("stopped after %s", r.limit))
	case <-r.ctx.Done():
		return end("the Inbox stopped")
	}
}

// env is the run's environment: the scheduler's, without a task (the run's
// hooks open the session's next turn).
func (r *Resumer) env(run core.ResumeRun) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "CLAUDECODE" || k == "CLAUDE_CODE_ENTRYPOINT" || strings.HasPrefix(k, "ANET_INBOX_") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "ANET_INBOX_DIR="+r.c.Layout().Root, "ANET_INBOX_HEADLESS=1")
	if run.Thread != "" {
		env = append(env, "ANET_INBOX_THREAD="+run.Thread)
	}
	if run.Agent != "" {
		env = append(env, "ANET_INBOX_AGENT="+run.Agent)
	}
	return env
}

// hookSettings writes the Claude Code settings that bring the Inbox's hooks
// to the run: those the user's and the project's settings do not already
// run. It returns "" when they run them all.
func (r *Resumer) hookSettings(run core.ResumeRun) (string, error) {
	home, _ := os.UserHomeDir()
	have := map[string]bool{}
	for _, p := range []string{
		filepath.Join(home, ".claude", "settings.json"),
		filepath.Join(home, ".claude", "settings.local.json"),
		filepath.Join(run.Cwd, ".claude", "settings.json"),
		filepath.Join(run.Cwd, ".claude", "settings.local.json"),
	} {
		for sub := range hooks.InstalledSubs(p) {
			have[sub] = true
		}
	}
	h := map[string][]any{}
	for _, e := range hooks.Entries(hooks.AllProfiles, r.c.Config().HeadlessTTL) {
		if have[strings.Fields(e.Sub)[0]] {
			continue
		}
		hk := map[string]any{"type": "command", "command": quote(r.exe) + " hook " + e.Sub, "timeout": e.Timeout}
		if e.Async {
			hk["async"] = true
		}
		g := map[string]any{"hooks": []any{hk}}
		if e.Matcher != "" {
			g["matcher"] = e.Matcher
		}
		h[e.Event] = append(h[e.Event], g)
	}
	if len(h) == 0 {
		return "", nil
	}
	b, _ := json.MarshalIndent(map[string]any{"hooks": h}, "", "  ")
	p := filepath.Join(r.c.Layout().Run(), "resume-"+run.Session+".json")
	if err := paths.WriteFileAtomic(p, append(b, '\n'), 0o600); err != nil {
		return "", err
	}
	return p, nil
}
