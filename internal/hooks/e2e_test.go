package hooks

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// TestHeadlessClaudeCode runs Claude Code itself (claude -p) with the
// Inbox's hooks installed in a temporary settings file and a temporary
// home. A scripted stand-in for the model service on a loopback port plays
// the model's part, so no account, key or network is used; a fake card
// answers. It runs only when ANET_INBOX_E2E_CLAUDE names the claude
// program.
func TestHeadlessClaudeCode(t *testing.T) {
	claude := os.Getenv("ANET_INBOX_E2E_CLAUDE")
	if claude == "" {
		t.Skip("set ANET_INBOX_E2E_CLAUDE to the claude program to run Claude Code against a scripted model service")
	}
	c, lay := inbox(t)
	home := t.TempDir()
	work := filepath.Join(home, "anet-card")
	os.MkdirAll(work, 0o700)
	bin := filepath.Join(home, "bin", "anet-inbox")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/anet-inbox").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	model := &scriptedModel{steps: [][]block{
		{{tool: "ToolSearch", input: `{"query":"select:TaskCreate,TaskUpdate","max_results":5}`}},
		{{tool: "TaskCreate", input: `{"subject":"Bump the version","description":"to 0.6.0","activeForm":"Bumping the version"}`}},
		{{tool: "TaskCreate", input: `{"subject":"Write the notes","description":"release notes","activeForm":"Writing the notes"}`}},
		{{tool: "TaskUpdate", input: `{"taskId":"1","status":"in_progress"}`}},
		{{tool: "Write", input: fmt.Sprintf(`{"file_path":%q,"content":"0.6.0\n"}`, filepath.Join(work, "VERSION"))}},
		{{text: "Version bumped to 0.6.0."}},
	}}
	api := httptest.NewServer(model)
	defer api.Close()

	settings := filepath.Join(home, "settings.json")
	ch, err := PlanInstall(settings, bin, lay.Root, AllProfiles, 300)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(ch); err != nil {
		t.Fatal(err)
	}
	// The key is a placeholder for the stand-in service.
	s := readJSON(t, settings)
	s["apiKeyHelper"] = "echo placeholder-key-for-a-local-stand-in"
	b, _ := json.Marshal(s)
	os.WriteFile(settings, b, 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, "-p", "Bump the version to 0.6.0", "--setting-sources", "project", "--settings", settings,
		"--strict-mcp-config", "--no-session-persistence", "--model", "claude-haiku-4-5", "--output-format", "json")
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("")
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "CLAUDECODE", k == "CLAUDE_CODE_ENTRYPOINT", k == "HOME", k == "CLAUDE_CONFIG_DIR", strings.HasPrefix(k, "ANTHROPIC_"),
			strings.HasPrefix(k, "ANET_INBOX_"), k == "CLAUDE_CODE_OAUTH_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "HOME="+home, "ANTHROPIC_BASE_URL="+api.URL, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_TELEMETRY=1",
		"DISABLE_ERROR_REPORTING=1", "DISABLE_AUTOUPDATER=1")
	done := make(chan []byte, 1)
	go func() {
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("claude: %v", err)
		}
		done <- out
	}()

	// The write needs a permission: the card allows it, after the owner
	// sent a message to the task.
	a := pendingWithin(t, c, 60*time.Second)
	if a.TaskID == "" || a.Msg.Ask.Category == "" {
		t.Fatalf("request %+v", a)
	}
	c.Receive(cardAID, contract.Message{ID: "m-e2e-1", Kind: contract.KindText, At: time.Now().Unix(), ReplyTo: a.TaskID, Text: "Also tag it"}, nil)
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(0)})
	out := <-done
	if b, err := os.ReadFile(filepath.Join(work, "VERSION")); err != nil || string(b) != "0.6.0\n" {
		t.Fatalf("the write did not happen: %v\n%s", err, out)
	}
	tk, _, _ := c.Store().Task(a.TaskID)
	if tk.State != "done" || tk.Result != "Version bumped to 0.6.0." || tk.Title != "Bump the version to 0.6.0" {
		t.Fatalf("task %+v\n%s", tk, out)
	}
	// The owner's message reached the model with the write's result.
	if !model.saw("Message from the owner (Card): Also tag it") {
		t.Fatalf("the model never saw the owner's message\n%s", out)
	}
}

func pendingWithin(t *testing.T, c *core.Core, d time.Duration) store.Ask {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ps, _ := c.Store().PendingAsks(); len(ps) == 1 {
			return ps[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no request")
	return store.Ask{}
}

type block struct{ text, tool, input string }

// scriptedModel answers the Messages API with a fixed script, one step for
// each request of the main conversation, and records what it was sent.
type scriptedModel struct {
	mu    sync.Mutex
	steps [][]block
	n     int
	seen  []string
}

func (m *scriptedModel) saw(s string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.seen {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if !strings.HasSuffix(r.URL.Path, "/v1/messages") {
		if strings.HasSuffix(r.URL.Path, "/count_tokens") {
			w.Write([]byte(`{"input_tokens":100}`))
			return
		}
		http.NotFound(w, r)
		return
	}
	var req struct {
		Tools  []json.RawMessage `json:"tools"`
		Stream bool              `json:"stream"`
	}
	json.Unmarshal(body, &req)
	blocks := []block{{text: "OK"}}
	if len(req.Tools) >= 3 {
		m.mu.Lock()
		m.seen = append(m.seen, string(body))
		if m.n < len(m.steps) {
			blocks = m.steps[m.n]
		} else {
			blocks = []block{{text: "Done."}}
		}
		m.n++
		m.mu.Unlock()
	}
	stop := "end_turn"
	for _, b := range blocks {
		if b.tool != "" {
			stop = "tool_use"
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	bw := bufio.NewWriter(w)
	ev := func(name string, v any) {
		d, _ := json.Marshal(v)
		fmt.Fprintf(bw, "event: %s\ndata: %s\n\n", name, d)
	}
	ev("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": "msg_s", "type": "message", "role": "assistant",
		"model": "stand-in", "content": []any{}, "stop_reason": nil, "usage": map[string]any{"input_tokens": 100, "output_tokens": 1}}})
	for i, b := range blocks {
		if b.tool != "" {
			ev("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_s%d_%d", m.n, i), "name": b.tool, "input": map[string]any{}}})
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "input_json_delta", "partial_json": b.input}})
		} else {
			ev("content_block_start", map[string]any{"type": "content_block_start", "index": i, "content_block": map[string]any{"type": "text", "text": ""}})
			ev("content_block_delta", map[string]any{"type": "content_block_delta", "index": i, "delta": map[string]any{"type": "text_delta", "text": b.text}})
		}
		ev("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	ev("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 10}})
	ev("message_stop", map[string]any{"type": "message_stop"})
	bw.Flush()
}
