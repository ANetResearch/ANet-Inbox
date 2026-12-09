package scheduler

import (
	"context"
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
