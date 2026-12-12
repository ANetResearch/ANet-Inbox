package hooks

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const phone12AID = "bafyrei" + "ffffffffffffffffffffffffffffffffffffffffffffffffffff"

// addPhone12 pairs a phone of contract 1.2 that reads sessions.
func addPhone12(t *testing.T, s *store.Store) {
	t.Helper()
	err := s.PutDevice(store.Device{AID: phone12AID, Kind: contract.DevicePhone, Name: "Phone 1.2", Contract: "1.2",
		Features: []string{"ask", "result", "status", "task", "question", "multi", "session", "transcript", "resume"},
		Limits:   contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionFromHookInput(t *testing.T) {
	c, lay := inbox(t)
	tp := t.TempDir() + "/" + session + ".jsonl"
	in := func(event string, kv ...any) string {
		return with(common(event), append([]any{"transcript_path", tp}, kv...)...)
	}
	run(lay, "prompt", in("UserPromptSubmit", "prompt", "Fix the parser\nThe token is ghp_abcdefghijklmnopqrstuvwxyz0123456789"))
	tk, ok, _ := c.OpenAgentTask("claude:anet-card")
	if !ok || !contract.ValidSession(tk.Session) || tk.Turn != 1 || tk.PromptOrigin != contract.OriginOwner || tk.Title != "Fix the parser" ||
		tk.PromptID != "8d0c1f4e-1111-4a5b-9c2d-3e4f5a6b7c8d" || strings.Contains(tk.Prompt, "0123456789") || !strings.HasPrefix(tk.Prompt, "Fix the parser\n") {
		t.Fatalf("turn %+v", tk)
	}
	s, ok, _ := c.Store().Session(tk.Session)
	if !ok || s.AgentRef != session || s.Transcript != tp || s.Cwd != "/home/u/src/anet-card" || s.Turns != 1 || s.LastTask != tk.ID || s.Title != "Fix the parser" {
		t.Fatalf("session %+v", s)
	}
	if c.SessionKey(contract.AppClaudeCode, session) != tk.Session {
		t.Fatal("the session key is not stable")
	}
	// The tool that ran becomes the session's activity.
	run(lay, "post", in("PostToolUse", "tool_name", "Bash", "tool_input", map[string]any{"command": "go test ./...", "description": "Run the tests"},
		"tool_response", map[string]any{"stdout": "ok"}, "tool_use_id", "toolu_1"))
	if s, _, _ = c.Store().Session(tk.Session); s.Activity != "Bash: Run the tests" {
		t.Fatalf("activity %q", s.Activity)
	}
	// The end of the turn; then a notification of a background task is a
	// system turn of the same session, without its prompt.
	run(lay, "stop", in("Stop", "stop_hook_active", false, "last_assistant_message", "Fixed."))
	run(lay, "prompt", in("UserPromptSubmit", "prompt", "<task-notification>\n<task-id>b1</task-id>\n<summary>Background command \"make\" completed (exit code 0)</summary>\n</task-notification>"))
	tk2, _, _ := c.OpenAgentTask("claude:anet-card")
	if tk2.Session != tk.Session || tk2.Turn != 2 || tk2.PromptOrigin != contract.OriginSystem || tk2.Prompt != "" || tk2.Title != `Background command "make" completed (exit code 0)` {
		t.Fatalf("system turn %+v", tk2)
	}
	if s, _, _ = c.Store().Session(tk.Session); s.Title != "Fix the parser" || s.Turns != 2 {
		t.Fatalf("session after the system turn %+v", s)
	}
	run(lay, "session-end", in("SessionEnd", "reason", "prompt_input_exit"))
	if s, _, _ = c.Store().Session(tk.Session); s.Ended == 0 {
		t.Fatalf("session not ended %+v", s)
	}
}

func TestAllowForTheSessionAndDenyWithANote(t *testing.T) {
	c, lay := inbox(t)
	addPhone12(t, c.Store())
	run(lay, "prompt", inPrompt("Build it"))
	bash := func(cmd string) string {
		return with(common("PermissionRequest"), "tool_name", "Bash", "tool_input", map[string]any{"command": cmd})
	}
	ch := runAsync(lay, "permission", bash("make build"))
	a := pending(t, c)
	if a.Session == "" || !strings.HasPrefix(a.ToolKey, "Bash:") || !contains(a.Msg.Ask.Scopes, contract.ScopeSession) {
		t.Fatalf("request %+v %+v", a, a.Msg.Ask)
	}
	// The 1.1 phone is not offered the scope session; the phone of 1.2 is.
	for aid, want := range map[string]bool{phoneAID: false, phone12AID: true} {
		m, ok := delivered(c.Store(), aid, a.Msg.ID)
		if !ok {
			t.Errorf("%s did not receive the request", aid[:12])
		} else if got := contains(m.Ask.Scopes, contract.ScopeSession); got != want {
			t.Errorf("%s offered session: %v", aid[:12], got)
		}
	}
	// The 1.1 phone cannot answer with it.
	ack, _ := c.Receive(phoneAID, contract.Message{ID: "ans-11", Kind: contract.KindAnswer, At: time.Now().Unix(), ReplyTo: a.Msg.ID,
		Answer: &contract.Answer{Choice: ptr(0), Scope: contract.ScopeSession, Via: "app"}}, nil)
	if ack.Reason != contract.ReasonScopeNotAllowed {
		t.Fatalf("1.1 answer %+v", ack)
	}
	answer(t, c, phone12AID, a.Msg.ID, contract.Answer{Choice: ptr(0), Scope: contract.ScopeSession, Via: "app"})
	if d := specific(output(t, ch))["decision"].(map[string]any); d["behavior"] != "allow" {
		t.Fatalf("decision %v", d)
	}
	// The same command again is allowed without asking; another is asked.
	o := output(t, runAsync(lay, "permission", bash("make build")))
	if d := specific(o)["decision"].(map[string]any); d["behavior"] != "allow" {
		t.Fatalf("second decision %v", d)
	}
	ch = runAsync(lay, "permission", bash("make deploy"))
	b := pending(t, c)
	// Denied with a note: Claude reads the note.
	answer(t, c, phone12AID, b.Msg.ID, contract.Answer{Choice: ptr(b.Msg.Ask.Deny), Text: "Deploy after the review.", Via: "app"})
	d := specific(output(t, ch))["decision"].(map[string]any)
	if d["behavior"] != "deny" || d["message"] != "The owner denied this on Phone 1.2. Note from the owner: Deploy after the review." {
		t.Fatalf("denial %v", d)
	}
	// The end of the session ends the grant.
	run(lay, "session-end", with(common("SessionEnd"), "reason", "prompt_input_exit"))
	run(lay, "prompt", inPrompt("Build again"))
	ch = runAsync(lay, "permission", bash("make build"))
	pending(t, c)
	run(lay, "session-end", with(common("SessionEnd"), "reason", "prompt_input_exit"))
	output(t, ch)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// delivered waits for the message a device receives.
func delivered(s *store.Store, aid, id string) (contract.Message, bool) {
	for i := 0; i < 200; i++ {
		ds, _ := s.DeliveriesTo(aid)
		for _, d := range ds {
			var m contract.Message
			json.Unmarshal(d.Body, &m)
			if m.ID == id {
				return m, true
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return contract.Message{}, false
}
