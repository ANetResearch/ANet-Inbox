package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const self = "bafyrei" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func setup(t *testing.T, command ...string) (*core.Core, *Scheduler) {
	t.Helper()
	dir := t.TempDir()
	lay := paths.Layout{Root: filepath.Join(dir, "inbox")}
	if err := lay.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := paths.Config{Name: "Test", Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}
	c := core.New(st, node.New(filepath.Join(dir, "node")), lay, cfg, self, t.Logf)
	s, err := New(c, paths.Scheduler{Enabled: true, Agent: "command", Name: "Tester", Command: command, Dir: dir, Minutes: 1}, t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	return c, s
}

func task(t *testing.T, c *core.Core, id, text string) store.Task {
	t.Helper()
	tk := store.Task{ID: id, Thread: "agent", From: self, Text: text, State: "claimed"}
	if _, err := c.Store().PutTask(tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestCommandRun(t *testing.T) {
	c, s := setup(t, "sh", "-c", `read line; echo "got: $line"; echo "dir: $(basename "$PWD")"; echo "task: $ANET_INBOX_TASK"`)
	s.do(context.Background(), task(t, c, "t-1", "hello"))
	tk, _, _ := c.Store().Task("t-1")
	if tk.State != "done" || !strings.Contains(tk.Result, "got: hello") || !strings.Contains(tk.Result, "task: t-1") {
		t.Fatalf("task %+v", tk)
	}
}

func TestCancelEndsTheProcessGroup(t *testing.T) {
	// The shell starts a child; both belong to the run's process group.
	c, s := setup(t, "sh", "-c", `sleep 60 & wait`)
	tk := task(t, c, "t-2", "wait")
	go func() {
		for i := 0; i < 50 && !s.Running("t-2"); i++ {
			time.Sleep(50 * time.Millisecond)
		}
		c.Store().SetTaskState("t-2", "cancelled", "")
	}()
	start := time.Now()
	s.do(context.Background(), tk)
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the run took %v after the cancel", d)
	}
	got, _, _ := c.Store().Task("t-2")
	if got.State != "cancelled" {
		t.Fatalf("state %s, want cancelled", got.State)
	}
}

func TestStep(t *testing.T) {
	cases := map[string]string{
		`{"command":"go   test ./..."}`:           "Bash: go test ./...",
		`{"file_path":"/home/x/project/main.go"}`: "Bash: main.go",
		`{}`: "Bash",
	}
	for in, want := range cases {
		if got := step("Bash", []byte(in)); got != want {
			t.Errorf("step(%s) = %q, want %q", in, got, want)
		}
	}
	if !contract.ValidToken("t-1", contract.MaxIDLen) {
		t.Fatal("token")
	}
}

func TestHookSettingsAddWhatTheUserLacks(t *testing.T) {
	c, s := setup(t, "true")
	home := t.TempDir()
	t.Setenv("HOME", home)
	p, err := s.hookSettings()
	if err != nil || p == "" {
		t.Fatalf("settings %q %v", p, err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "hook permission") || !strings.Contains(string(b), "hook todo") || !strings.Contains(string(b), `"async": true`) {
		t.Fatalf("settings %s", b)
	}
	// The user's own hooks are not added twice.
	user := filepath.Join(home, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(user), 0o700)
	os.WriteFile(user, []byte(`{"hooks":{"PermissionRequest":[{"matcher":"*","hooks":[{"type":"command","command":"/opt/x/anet-inbox hook permission"}]}]}}`), 0o600)
	p, _ = s.hookSettings()
	b, _ = os.ReadFile(p)
	if strings.Contains(string(b), "hook permission") || !strings.Contains(string(b), "hook todo") {
		t.Fatalf("with the user's permission hook %s", b)
	}
	os.WriteFile(user, []byte(`{"hooks":{"PermissionRequest":[{"hooks":[{"type":"command","command":"anet-inbox hook permission"}]}],"PostToolUse":[{"hooks":[{"type":"command","command":"anet-inbox hook todo"}]}]}}`), 0o600)
	if p, _ := s.hookSettings(); p != "" {
		t.Fatalf("nothing to add, got %s", p)
	}
	_ = c
}

func TestPlanToolsReplaceToolSteps(t *testing.T) {
	c, s := setup(t, "true")
	tk := task(t, c, "t-3", "release")
	line := func(tool, input string) string {
		return `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"` + tool + `","input":` + input + `}]}}` + "\n"
	}
	stream := line("TaskCreate", `{"subject":"Bump","description":"d"}`) + line("Bash", `{"command":"make test"}`) +
		`{"type":"result","subtype":"success","result":"Done."}` + "\n"
	out := s.readStream(tk, strings.NewReader(stream))
	got, _, _ := c.Store().Task("t-3")
	if out.state != "done" || (got.Progress != nil && strings.HasPrefix(got.Progress.Step, "Bash")) {
		t.Fatalf("a tool step was reported after the plan began: %+v %+v", out, got.Progress)
	}
	tk2 := task(t, c, "t-4", "build")
	s.readStream(tk2, strings.NewReader(line("Bash", `{"command":"make"}`)))
	if got, _, _ := c.Store().Task("t-4"); got.Progress == nil || got.Progress.Step != "Bash: make" {
		t.Fatalf("without a plan %+v", got.Progress)
	}
}
