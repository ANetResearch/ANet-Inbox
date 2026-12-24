package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// The hook inputs below have the shapes Claude Code 2.1.339 sends
// (recorded in a scratch session); their content is made up.

const (
	selfAID  = "bafyrei" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cardAID  = "bafyrei" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	phoneAID = "bafyrei" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	session  = "5f1c2a90-0d4e-4c55-9d1a-2b7f6c3e8a10"
)

func common(event string) map[string]any {
	return map[string]any{"session_id": session, "transcript_path": "/home/u/.claude/projects/p/" + session + ".jsonl",
		"cwd": "/home/u/src/anet-card", "permission_mode": "default", "hook_event_name": event, "prompt_id": "8d0c1f4e-1111-4a5b-9c2d-3e4f5a6b7c8d"}
}

func with(base map[string]any, kv ...any) string {
	for i := 0; i+1 < len(kv); i += 2 {
		base[kv[i].(string)] = kv[i+1]
	}
	b, _ := json.Marshal(base)
	return string(b)
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

var (
	inPrompt = func(text string) string { return with(common("UserPromptSubmit"), "prompt", text) }
	inStop   = func(active bool, last string) string {
		return with(common("Stop"), "stop_hook_active", active, "last_assistant_message", last, "background_tasks", []any{}, "session_crons", []any{})
	}
	inQuestions   = raw(`{"questions":[{"question":"Which release channel?","header":"Channel","options":[{"label":"Stable","description":"Promote to latest"},{"label":"Pre-release","description":"Keep latest"}],"multiSelect":false},{"question":"Which boards?","header":"Boards","options":[{"label":"B008","description":"a"},{"label":"AA74","description":"b"},{"label":"8FB4","description":"c"}],"multiSelect":true}]}`)
	inOneQuestion = raw(`{"questions":[{"question":"Which release channel?","header":"Channel","options":[{"label":"Stable","description":"Promote to latest"},{"label":"Pre-release","description":"Keep latest"}],"multiSelect":false}]}`)
)

// inbox is a core served on a Unix socket in a temporary directory, with a
// card of contract 1.0 and a phone of 1.1.
func inbox(t *testing.T) (*core.Core, paths.Layout) {
	t.Helper()
	dir, err := os.MkdirTemp("", "aih")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	lay := paths.Layout{Root: dir}
	if err := lay.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(st, node.New(filepath.Join(dir, "node")), lay, paths.Config{Name: "Studio", Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}, selfAID, t.Logf)
	c.SetLocation(time.FixedZone("test", ((12-time.Now().UTC().Hour()+36)%24-12)*3600))
	for _, d := range []store.Device{
		{AID: cardAID, Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}, Limits: contract.DefaultLimits(contract.DeviceCard), MaxRisk: 1},
		{AID: phoneAID, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask", "result", "status", "task", "question", "multi"},
			Limits: contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2, Contract: "1.1"},
	} {
		if err := st.PutDevice(d); err != nil {
			t.Fatal(err)
		}
	}
	ln, err := net.Listen("unix", lay.LocalSocket())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: localapi.Handler(c)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	away := 600
	terminalIdle = func() *int { return &away }
	t.Cleanup(func() { terminalIdle = TerminalIdle })
	for _, k := range []string{"ANET_INBOX_HEADLESS", "ANET_INBOX_TASK", "ANET_INBOX_THREAD", "ANET_INBOX_AGENT"} {
		t.Setenv(k, "")
	}
	return c, lay
}

func run(lay paths.Layout, event, input string, args ...string) string {
	var out, errw bytes.Buffer
	Run(event, args, lay, strings.NewReader(input), &out, &errw)
	return out.String()
}

// runAsync runs a hook that waits for an answer.
func runAsync(lay paths.Layout, event, input string, args ...string) <-chan string {
	ch := make(chan string, 1)
	go func() { ch <- run(lay, event, input, args...) }()
	return ch
}

// pending waits for the request a hook created.
func pending(t *testing.T, c *core.Core) store.Ask {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ps, _ := c.Store().PendingAsks(); len(ps) == 1 {
			return ps[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no request")
	return store.Ask{}
}

func answer(t *testing.T, c *core.Core, from, id string, a contract.Answer) {
	t.Helper()
	ack, err := c.Receive(from, contract.Message{ID: "ans-" + id[len(id)-6:], Kind: contract.KindAnswer, At: time.Now().Unix(), ReplyTo: id, Answer: &a}, nil)
	if err != nil || ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("answer %+v %v", ack, err)
	}
}

func output(t *testing.T, ch <-chan string) map[string]any {
	t.Helper()
	select {
	case s := <-ch:
		if strings.TrimSpace(s) == "" {
			return nil
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatalf("hook output %q: %v", s, err)
		}
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("the hook did not return")
	}
	return nil
}

func specific(m map[string]any) map[string]any {
	o, _ := m["hookSpecificOutput"].(map[string]any)
	return o
}

func ptr(i int) *int { return &i }

func TestQuestionsAnsweredOnThePhone(t *testing.T) {
	c, lay := inbox(t)
	run(lay, "prompt", inPrompt("Prepare the 0.6 release"), "--messages")
	ch := runAsync(lay, "question", with(common("PreToolUse"), "tool_name", "AskUserQuestion", "tool_input", inQuestions, "tool_use_id", "toolu_01"))
	a := pending(t, c)
	if a.Msg.Ask.Form != contract.FormQuestions || len(a.Msg.Ask.Questions) != 2 || a.TaskID == "" || a.Msg.Thread != "claude:anet-card" {
		t.Fatalf("request %+v %+v", a, a.Msg.Ask)
	}
	answer(t, c, phoneAID, a.Msg.ID, contract.Answer{Values: [][]string{{"Pre-release"}, {"B008", "8FB4"}}, Via: "app"})
	o := specific(output(t, ch))
	if o["permissionDecision"] != "allow" {
		t.Fatalf("output %v", o)
	}
	upd := o["updatedInput"].(map[string]any)
	ans := upd["answers"].(map[string]any)
	if ans["Which release channel?"] != "Pre-release" || ans["Which boards?"] != "B008, 8FB4" || len(upd["questions"].([]any)) != 2 {
		t.Fatalf("updated input %v", upd)
	}
}

func TestOneQuestionOnTheCard(t *testing.T) {
	c, lay := inbox(t)
	in := with(common("PreToolUse"), "tool_name", "AskUserQuestion", "tool_input", inOneQuestion, "tool_use_id", "toolu_02")
	ch := runAsync(lay, "question", in)
	a := pending(t, c)
	if a.Msg.Ask.Form != contract.FormQuestion || len(a.Msg.Ask.Options) != 3 {
		t.Fatalf("request %+v", a.Msg.Ask)
	}
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(0)})
	if ans := specific(output(t, ch))["updatedInput"].(map[string]any)["answers"].(map[string]any); ans["Which release channel?"] != "Stable" {
		t.Fatalf("answers %v", ans)
	}
	// Skip leaves the question to the terminal.
	ch = runAsync(lay, "question", in)
	a = pending(t, c)
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(2)})
	if o := output(t, ch); o != nil {
		t.Fatalf("skipped: %v", o)
	}
	// Free text from the phone.
	ch = runAsync(lay, "question", in)
	a = pending(t, c)
	answer(t, c, phoneAID, a.Msg.ID, contract.Answer{Text: "Stable, but not before Monday", Via: "app"})
	if ans := specific(output(t, ch))["updatedInput"].(map[string]any)["answers"].(map[string]any); ans["Which release channel?"] != "Stable, but not before Monday" {
		t.Fatalf("free text %v", ans)
	}
}

func TestQuestionWhileTheOwnerIsAtTheTerminal(t *testing.T) {
	c, lay := inbox(t)
	typed := 4
	terminalIdle = func() *int { return &typed }
	out := run(lay, "question", with(common("PreToolUse"), "tool_name", "AskUserQuestion", "tool_input", inOneQuestion))
	if out != "" {
		t.Fatalf("output %q", out)
	}
	if ps, _ := c.Store().PendingAsks(); len(ps) != 0 {
		t.Fatal("a request was sent while the owner typed at the terminal")
	}
	// A headless run counts as away; its question is still not for the
	// terminal (Claude Code disables the tool there), but the rule holds.
	t.Setenv("ANET_INBOX_HEADLESS", "1")
	ch := runAsync(lay, "question", with(common("PreToolUse"), "tool_name", "AskUserQuestion", "tool_input", inOneQuestion))
	a := pending(t, c)
	c.CancelAsk(a.Msg.ID)
	if o := output(t, ch); o != nil {
		t.Fatalf("withdrawn: %v", o)
	}
}

func TestPlanApproval(t *testing.T) {
	c, lay := inbox(t)
	planFile := filepath.Join(t.TempDir(), "plan.md")
	os.WriteFile(planFile, []byte("# Release 0.6\n\n1. Bump the version\n2. Run the host tests\n"), 0o600)
	// Claude Code injects the plan file; the model's own input is dropped.
	in := with(common("PreToolUse"), "permission_mode", "plan", "tool_name", "ExitPlanMode", "tool_input", map[string]any{"planFilePath": planFile}, "tool_use_id", "toolu_03")
	ch := runAsync(lay, "plan-approval", in)
	a := pending(t, c)
	if a.Msg.Ask.Form != contract.FormPlan || a.Msg.Text != "Approve plan: Release 0.6" || !strings.Contains(a.Msg.Ask.Detail, "Run the host tests") || a.Msg.Ask.Risk != 1 {
		t.Fatalf("request %q %+v", a.Msg.Text, a.Msg.Ask)
	}
	answer(t, c, phoneAID, a.Msg.ID, contract.Answer{Choice: ptr(1), Via: "app"})
	o := specific(output(t, ch))
	if o["permissionDecision"] != "deny" || !strings.Contains(o["permissionDecisionReason"].(string), "keep planning (on iPhone)") {
		t.Fatalf("keep planning %v", o)
	}
	ch = runAsync(lay, "plan-approval", in)
	a = pending(t, c)
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(0)})
	o = specific(output(t, ch))
	if o["permissionDecision"] != "allow" || o["updatedInput"].(map[string]any)["planFilePath"] != planFile {
		t.Fatalf("approved %v", o)
	}
	// Without a plan to show, nothing is sent; a plan path that is not a
	// Markdown file, or is a link, is not read.
	if out := run(lay, "plan-approval", with(common("PreToolUse"), "tool_name", "ExitPlanMode", "tool_input", map[string]any{})); out != "" {
		t.Fatalf("no plan: %q", out)
	}
	secret := filepath.Join(t.TempDir(), "id_ed25519")
	os.WriteFile(secret, []byte("not a plan\n"), 0o600)
	link := filepath.Join(t.TempDir(), "plan.md")
	os.Symlink(secret, link)
	for _, p := range []string{secret, link} {
		if out := run(lay, "plan-approval", with(common("PreToolUse"), "tool_name", "ExitPlanMode", "tool_input", map[string]any{"planFilePath": p})); out != "" {
			t.Fatalf("read %s: %q", p, out)
		}
	}
	if ps, _ := c.Store().PendingAsks(); len(ps) != 0 {
		t.Fatal("a request was sent for a file that is not a plan")
	}
}

func TestPermissionBelongsToTheTurn(t *testing.T) {
	c, lay := inbox(t)
	run(lay, "prompt", inPrompt("Write the notes"))
	in := with(common("PermissionRequest"), "tool_name", "Write", "tool_input", map[string]any{"file_path": "/home/u/src/anet-card/NOTES.md", "content": "hi\n"},
		"permission_suggestions", []any{map[string]any{"type": "setMode", "mode": "acceptEdits", "destination": "session"}})
	ch := runAsync(lay, "permission", in)
	a := pending(t, c)
	var tk store.Task
	for i := 0; i < 200; i++ { // the request is stored before it shows its task
		if tk, _, _ = c.Store().Task(a.TaskID); !tk.Provisional {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tk.Title != "Write the notes" || tk.Provisional {
		t.Fatalf("task %+v", tk)
	}
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(0)})
	if d := specific(output(t, ch))["decision"].(map[string]any); d["behavior"] != "allow" {
		t.Fatalf("decision %v", d)
	}
}

func TestElicitation(t *testing.T) {
	c, lay := inbox(t)
	enum := with(common("Elicitation"), "mcp_server_name", "release", "message", "Which channel?", "mode", "form",
		"requested_schema", raw(`{"type":"object","properties":{"channel":{"type":"string","description":"Channel","enum":["stable","beta"]}},"required":["channel"]}`))
	ch := runAsync(lay, "elicitation", enum)
	a := pending(t, c)
	if a.Msg.Ask.Form != contract.FormElicitation || strings.Join(a.Msg.Ask.Options, ",") != "stable,beta,Decline" {
		t.Fatalf("request %+v", a.Msg.Ask)
	}
	answer(t, c, cardAID, a.Msg.ID, contract.Answer{Choice: ptr(1)})
	o := specific(output(t, ch))
	if o["action"] != "accept" || o["content"].(map[string]any)["channel"] != "beta" {
		t.Fatalf("accept %v", o)
	}
	ch = runAsync(lay, "elicitation", enum)
	answer(t, c, cardAID, pending(t, c).Msg.ID, contract.Answer{Choice: ptr(2)})
	if o := specific(output(t, ch)); o["action"] != "decline" {
		t.Fatalf("decline %v", o)
	}
	// A boolean, and a short text answered on the phone.
	ch = runAsync(lay, "elicitation", with(common("Elicitation"), "mcp_server_name", "release", "message", "Publish?", "mode", "form",
		"requested_schema", raw(`{"type":"object","properties":{"publish":{"type":"boolean"}}}`)))
	answer(t, c, cardAID, pending(t, c).Msg.ID, contract.Answer{Choice: ptr(0)})
	if o := specific(output(t, ch)); o["content"].(map[string]any)["publish"] != true {
		t.Fatalf("boolean %v", o)
	}
	ch = runAsync(lay, "elicitation", with(common("Elicitation"), "mcp_server_name", "release", "message", "Release name?", "mode", "form",
		"requested_schema", raw(`{"type":"object","properties":{"name":{"type":"string","maxLength":40}}}`)))
	answer(t, c, phoneAID, pending(t, c).Msg.ID, contract.Answer{Text: "Lantern", Via: "app"})
	if o := specific(output(t, ch)); o["content"].(map[string]any)["name"] != "Lantern" {
		t.Fatalf("text %v", o)
	}
	// Forms of more than one field stay at the terminal.
	if out := run(lay, "elicitation", with(common("Elicitation"), "mcp_server_name", "x", "message", "Account", "mode", "form",
		"requested_schema", raw(`{"type":"object","properties":{"user":{"type":"string"},"host":{"type":"string"}}}`))); out != "" {
		t.Fatalf("two fields: %q", out)
	}
}

func TestOwnerMessagesAtToolBoundaryAndStop(t *testing.T) {
	c, lay := inbox(t)
	run(lay, "prompt", inPrompt("Release"), "--messages")
	tk, ok, _ := c.OpenAgentTask("claude:anet-card")
	if !ok {
		t.Fatal("no turn")
	}
	if out := run(lay, "post", with(common("PostToolUse"), "tool_name", "Bash", "tool_input", map[string]any{"command": "make"},
		"tool_response", map[string]any{"stdout": "ok", "stderr": "", "interrupted": false, "isImage": false}, "tool_use_id", "toolu_04", "duration_ms", 58)); out != "" {
		t.Fatalf("nothing pending: %q", out)
	}
	c.Receive(phoneAID, contract.Message{ID: "m-own-1", Kind: contract.KindText, At: 1, ReplyTo: tk.ID, Text: "Also update the notes"}, nil)
	post := with(common("PostToolUse"), "tool_name", "Bash", "tool_input", map[string]any{"command": "make test"}, "tool_response", map[string]any{"stdout": "PASS"})
	o := specific(output(t, runAsync(lay, "post", post)))
	if o["hookEventName"] != "PostToolUse" || o["additionalContext"] != "Message from the owner (iPhone): Also update the notes" {
		t.Fatalf("post %v", o)
	}
	if out := run(lay, "post", post); out != "" {
		t.Fatal("delivered twice")
	}
	// At the end of the turn.
	c.Receive(cardAID, contract.Message{ID: "m-own-2", Kind: contract.KindText, At: 2, ReplyTo: tk.ID, Text: "Tag it too"}, nil)
	o = output(t, runAsync(lay, "stop", inStop(false, "Released 0.6."), "--messages"))
	if o["decision"] != "block" || o["reason"] != "Message from the owner (Card): Tag it too" {
		t.Fatalf("stop %v", o)
	}
	if out := run(lay, "stop", inStop(true, "Tagged."), "--messages"); out != "" {
		t.Fatalf("second stop %q", out)
	}
	if got, _, _ := c.Store().Task(tk.ID); got.State != "done" || got.Result != "Tagged." {
		t.Fatalf("turn %+v", got)
	}
	// After the turn: held, then given with the next prompt.
	c.Receive(phoneAID, contract.Message{ID: "m-own-3", Kind: contract.KindText, At: 3, ReplyTo: tk.ID, Text: "Announce it tomorrow"}, nil)
	o = specific(output(t, runAsync(lay, "prompt", inPrompt("Next"), "--messages")))
	if o["hookEventName"] != "UserPromptSubmit" || o["additionalContext"] != "Message from the owner (iPhone): Announce it tomorrow" {
		t.Fatalf("prompt %v", o)
	}
}

func TestTurnLifecycle(t *testing.T) {
	c, lay := inbox(t)
	// The plan becomes milestones.
	run(lay, "prompt", inPrompt("Release"))
	tk, _, _ := c.OpenAgentTask("claude:anet-card")
	for i, step := range []struct{ tool, in, out string }{
		{"TaskCreate", `{"subject":"Bump the version","description":"to 0.6.0","activeForm":"Bumping the version"}`, `{"task":{"id":"1","subject":"Bump the version","description":"to 0.6.0"}}`},
		{"TaskCreate", `{"subject":"Run the tests","description":"host tests","activeForm":"Running the tests"}`, `{"task":{"id":"2","subject":"Run the tests","description":"host tests"}}`},
		{"TaskUpdate", `{"taskId":"1","status":"in_progress"}`, `{"success":true,"taskId":"1","updatedFields":["status"],"statusChange":{"from":"pending","to":"in_progress"}}`},
	} {
		run(lay, "todo", with(common("PostToolUse"), "tool_name", step.tool, "tool_input", raw(step.in), "tool_response", raw(step.out), "tool_use_id", "toolu_t"+string(rune('0'+i))))
	}
	got, _, _ := c.Store().Task(tk.ID)
	if got.Provisional || got.Progress == nil || got.Progress.Step != "Bump the version" || got.Progress.N != 1 || got.Progress.Of != 2 {
		t.Fatalf("milestone %+v", got.Progress)
	}
	// An error of the model's service fails the turn.
	run(lay, "stop-failure", with(common("StopFailure"), "error", "rate_limit", "error_details", "429 Too Many Requests", "last_assistant_message", "API Error: Rate limit reached"))
	if got, _, _ := c.Store().Task(tk.ID); got.State != "failed" || !strings.Contains(got.Result, "rate limit") {
		t.Fatalf("failed %+v", got)
	}
	// Waiting for a prompt ends a turn that never stopped.
	run(lay, "prompt", inPrompt("Look at this"))
	tk2, _, _ := c.OpenAgentTask("claude:anet-card")
	run(lay, "notification", with(common("Notification"), "message", "Claude is waiting for your input", "notification_type", "idle_prompt"))
	if got, _, _ := c.Store().Task(tk2.ID); got.State != "cancelled" {
		t.Fatalf("idle %+v", got)
	}
	// The end of the session withdraws a request still open.
	run(lay, "prompt", inPrompt("Deploy"))
	ch := runAsync(lay, "permission", with(common("PermissionRequest"), "tool_name", "Bash", "tool_input", map[string]any{"command": "make deploy"}))
	a := pending(t, c)
	run(lay, "session-end", with(common("SessionEnd"), "reason", "prompt_input_exit"))
	if got, _, _ := c.Store().Ask(a.Msg.ID); got.State != "cancelled" {
		t.Fatalf("request after the session %s", got.State)
	}
	if o := output(t, ch); o != nil {
		t.Fatalf("withdrawn request decided: %v", o)
	}
}

func TestBoundToTheSchedulersTask(t *testing.T) {
	c, lay := inbox(t)
	c.Receive(cardAID, contract.Message{ID: "m-task", Kind: contract.KindTask, At: 1, Thread: "agent", Text: "Run the tests"}, nil)
	tk, _, _ := c.NextTask(context.Background(), "agent", 0)
	t.Setenv("ANET_INBOX_TASK", tk.ID)
	t.Setenv("ANET_INBOX_HEADLESS", "1")
	run(lay, "prompt", inPrompt("Run the tests"), "--messages")
	if _, ok, _ := c.Store().AgentTask(Source, ""); ok {
		t.Fatal("a bound run opened a turn")
	}
	c.Receive(cardAID, contract.Message{ID: "m-more", Kind: contract.KindText, At: 2, ReplyTo: tk.ID, Text: "Only the host tests"}, nil)
	if o := specific(output(t, runAsync(lay, "post", with(common("PostToolUse"), "tool_name", "Bash")))); o["additionalContext"] != "Message from the owner (Card): Only the host tests" {
		t.Fatalf("bound delivery %v", o)
	}
	run(lay, "stop", inStop(false, "Done."), "--messages")
	if got, _, _ := c.Store().Task(tk.ID); got.Ended() {
		t.Fatal("the hook ended the scheduler's task")
	}
}

func TestThreads(t *testing.T) {
	cases := map[string]string{"/home/u/src/anet-card": "claude:anet-card", "/home/u/My Project": "claude:My-Project", "/": "claude",
		"/x/" + strings.Repeat("a", 40): "claude:" + strings.Repeat("a", 25)}
	for dir, want := range cases {
		if got := ThreadFor("claude", dir); got != want {
			t.Errorf("ThreadFor(%q) = %q, want %q", dir, got, want)
		}
	}
}

// StopFailure reports the terminal's idle time: a failure while the owner
// types reaches the phone without an alert, one while away alerts.
func TestStopFailureReportsPresence(t *testing.T) {
	c, lay := inbox(t)
	failed := func(idle int) contract.Message {
		t.Helper()
		terminalIdle = func() *int { return &idle }
		run(lay, "prompt", inPrompt("Release"))
		tk, _, _ := c.OpenAgentTask("claude:anet-card")
		// A milestone shows the turn.
		run(lay, "todo", with(common("PostToolUse"), "tool_name", "TaskCreate", "tool_input", raw(`{"subject":"Tag","description":"tag it","activeForm":"Tagging"}`),
			"tool_response", raw(`{"task":{"id":"1","subject":"Tag","description":"tag it"}}`), "tool_use_id", "toolu_f1"))
		run(lay, "todo", with(common("PostToolUse"), "tool_name", "TaskUpdate", "tool_input", raw(`{"taskId":"1","status":"in_progress"}`),
			"tool_response", raw(`{"success":true,"taskId":"1","updatedFields":["status"],"statusChange":{"from":"pending","to":"in_progress"}}`), "tool_use_id", "toolu_f2"))
		run(lay, "stop-failure", with(common("StopFailure"), "error", "server_error"))
		ds, _ := c.Store().DeliveriesTo(phoneAID)
		var m contract.Message
		json.Unmarshal(ds[len(ds)-1].Body, &m)
		if m.Kind != contract.KindResult || m.ReplyTo != tk.ID || m.Result.State != "failed" {
			t.Fatalf("copy %+v", m)
		}
		return m
	}
	if m := failed(4); m.Priority() != contract.PriSilent {
		t.Fatalf("while typing: %d", m.Priority())
	}
	if m := failed(600); m.Priority() != contract.PriUrgent {
		t.Fatalf("away: %d", m.Priority())
	}
}
