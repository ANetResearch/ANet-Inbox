package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// fakeClaude records how it was started, then sleeps FAKE_SLEEP seconds.
const fakeClaude = `#!/bin/sh
prev=
for a; do
  if [ "$prev" = "--settings" ]; then cp "$a" "$FAKE_OUT.settings"; fi
  prev=$a
done
{
  printf 'args:'; for a; do printf ' [%s]' "$a"; done; echo
  echo "cwd: $PWD"
  echo "task: ${ANET_INBOX_TASK-unset}"
  echo "headless: $ANET_INBOX_HEADLESS"
  echo "thread: $ANET_INBOX_THREAD"
  echo "prompt: $(cat)"
} > "$FAKE_OUT.tmp"
mv "$FAKE_OUT.tmp" "$FAKE_OUT"
sleep "${FAKE_SLEEP:-0}"
`

func resumer(t *testing.T) (*Resumer, string, string) {
	t.Helper()
	c, _ := setup(t, "true")
	dir := t.TempDir()
	t.Setenv("HOME", filepath.Join(dir, "home"))
	claude := filepath.Join(dir, "claude")
	if err := os.WriteFile(claude, []byte(fakeClaude), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out")
	t.Setenv("FAKE_OUT", out)
	t.Setenv("ANET_INBOX_TASK", "t-outer")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := NewResumer(ctx, c, paths.Scheduler{Path: claude, Model: "sonnet"}, t.Logf)
	work := filepath.Join(dir, "work")
	os.Mkdir(work, 0o755)
	return r, out, work
}

func waitFile(t *testing.T, p string) string {
	t.Helper()
	for i := 0; i < 200; i++ {
		if b, err := os.ReadFile(p); err == nil {
			return string(b)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("%s was not written", filepath.Base(p))
	return ""
}

func waitIdle(t *testing.T, r *Resumer, session string) {
	t.Helper()
	for i := 0; i < 400 && r.Running(session); i++ {
		time.Sleep(25 * time.Millisecond)
	}
	if r.Running(session) {
		t.Fatal("the run did not end")
	}
}

func TestResumeRun(t *testing.T) {
	r, out, work := resumer(t)
	run := core.ResumeRun{Session: "s-k3m7q2xw7d4ha5ze", AgentRef: "0b6c1a52-7d3e-4f10-9a21-5c8e2b4d6f00", Cwd: work, Thread: "claude:work", Agent: "Claude Code",
		Prompt: "Continue with the docs"}
	if err := r.Resume(run); err != nil {
		t.Fatal(err)
	}
	got := waitFile(t, out)
	for _, want := range []string{
		"args: [-p] [--resume] [0b6c1a52-7d3e-4f10-9a21-5c8e2b4d6f00] [--permission-mode] [default] [--settings] [",
		"[--model] [sonnet]\n", "cwd: " + work + "\n", "task: unset\n", "headless: 1\n", "thread: claude:work\n", "prompt: Continue with the docs\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("run %q lacks %q", got, want)
		}
	}
	settings := waitFile(t, out+".settings")
	for _, want := range []string{`"UserPromptSubmit"`, `hook prompt --messages"`, `"PermissionRequest"`, `hook stop --messages"`, `hook post"`, `"SessionEnd"`} {
		if !strings.Contains(settings, want) {
			t.Errorf("settings lack %s", want)
		}
	}
	waitIdle(t, r, run.Session)
	if _, err := os.Stat(filepath.Join(r.c.Layout().Run(), "resume-"+run.Session+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the settings of the run were kept: %v", err)
	}
}

func TestResumeUsesInstalledHooks(t *testing.T) {
	r, out, work := resumer(t)
	home, _ := os.UserHomeDir()
	ch, err := hooks.PlanInstall(filepath.Join(home, ".claude", "settings.json"), "/usr/local/bin/anet-inbox", "", hooks.AllProfiles, 1800)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
	if err := hooks.Apply(ch); err != nil {
		t.Fatal(err)
	}
	if err := r.Resume(core.ResumeRun{Session: "s-aaaaaaaaaaaaaaaa", AgentRef: "abc", Cwd: work, Prompt: "Go on"}); err != nil {
		t.Fatal(err)
	}
	if got := waitFile(t, out); strings.Contains(got, "--settings") {
		t.Fatalf("settings added to installed hooks: %s", got)
	}
	waitIdle(t, r, "s-aaaaaaaaaaaaaaaa")
}

func TestResumeOneRunPerSessionAndTimeLimit(t *testing.T) {
	r, out, work := resumer(t)
	t.Setenv("FAKE_SLEEP", "30")
	r.limit = time.Second
	run := core.ResumeRun{Session: "s-bbbbbbbbbbbbbbbb", AgentRef: "abc", Cwd: work, Prompt: "Go on"}
	if err := r.Resume(run); err != nil {
		t.Fatal(err)
	}
	waitFile(t, out)
	if !r.Running(run.Session) {
		t.Fatal("not running")
	}
	if err := r.Resume(run); !errors.Is(err, ErrBusy) {
		t.Fatalf("second run: %v", err)
	}
	start := time.Now()
	waitIdle(t, r, run.Session)
	if time.Since(start) > 8*time.Second {
		t.Fatal("the time limit did not end the run")
	}
}

func TestResumeRefusals(t *testing.T) {
	r, _, work := resumer(t)
	for _, run := range []core.ResumeRun{
		{Session: "s-cccccccccccccccc", AgentRef: "--dangerously-skip-permissions", Cwd: work},
		{Session: "s-cccccccccccccccc", AgentRef: "", Cwd: work},
		{Session: "s-cccccccccccccccc", AgentRef: "abc", Cwd: filepath.Join(work, "gone")},
	} {
		if err := r.Resume(run); err == nil {
			t.Errorf("%+v started", run)
		}
	}
	if r.Running("s-cccccccccccccccc") {
		t.Fatal("a refused run is running")
	}
	r.cfg.Path = ""
	t.Setenv("PATH", t.TempDir())
	if err := r.Resume(core.ResumeRun{Session: "s-cccccccccccccccc", AgentRef: "abc", Cwd: work}); err == nil || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("without claude: %v", err)
	}
}
