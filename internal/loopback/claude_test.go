package loopback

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
	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// The hooks of an interactive Claude Code session drive the Studio's Inbox
// through its local interface; a card of today's firmware, a phone of
// contract 1.1 and the Mac's Inbox (a desktop member of contract 1.0)
// receive and answer through the fake network. The hook inputs have the
// shapes of Claude Code 2.1.339; their content is made up.

const ccSession = "0b6e7f52-9a3c-4d1e-8f20-6c5d4b3a2f19"

func hookInput(event string, kv ...any) string {
	m := map[string]any{"session_id": ccSession, "transcript_path": "/home/u/.claude/projects/p/" + ccSession + ".jsonl",
		"cwd": "/home/u/src/anet-card", "permission_mode": "default", "hook_event_name": event}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func hook(lay paths.Layout, event, input string, args ...string) string {
	var out, errw bytes.Buffer
	hooks.Run(event, args, lay, strings.NewReader(input), &out, &errw)
	return out.String()
}

func hookAsync(lay paths.Layout, event, input string) <-chan string {
	ch := make(chan string, 1)
	go func() { ch <- hook(lay, event, input) }()
	return ch
}

func decoded(t *testing.T, ch <-chan string) map[string]any {
	t.Helper()
	select {
	case s := <-ch:
		var m map[string]any
		if strings.TrimSpace(s) != "" {
			if err := json.Unmarshal([]byte(s), &m); err != nil {
				t.Fatalf("hook output %q", s)
			}
		}
		return m
	case <-time.After(15 * time.Second):
		t.Fatal("the hook did not return")
	}
	return nil
}

func serveLocal(t *testing.T, c *core.Core) paths.Layout {
	t.Helper()
	lay := c.Layout()
	ln, err := net.Listen("unix", lay.LocalSocket())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: localapi.Handler(c)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return lay
}

func TestClaudeCodeSession(t *testing.T) {
	for _, k := range []string{"ANET_INBOX_HEADLESS", "ANET_INBOX_TASK", "ANET_INBOX_THREAD", "ANET_INBOX_AGENT"} {
		t.Setenv(k, "")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	studio := newInbox(t, ctx, n, studioAID, "Studio")
	mac := newInbox(t, ctx, n, macAID, "Mac")
	n.add(cardAID, fakeCard(), secret())
	A := studio.core
	for _, d := range []contract.PairDevice{
		{AID: cardAID, Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}},
		{AID: macAID, Kind: contract.DeviceDesktop, Name: "Mac", Features: []string{"ask", "result", "status"}},
	} {
		if _, err := A.AddDevice(d, "local"); err != nil {
			t.Fatal(err)
		}
	}
	if err := mac.core.AddUpstream(studioAID, "Studio", false); err != nil {
		t.Fatal(err)
	}
	// The owner is away: input at the terminal does not count, and a turn
	// is shown after a second instead of two minutes.
	if _, err := A.PatchPolicy([]byte(`{"away_after_s": 0, "visible_after_s": 1}`)); err != nil {
		t.Fatal(err)
	}
	lay := serveLocal(t, A)
	thread := "claude:anet-card"
	ofThread := func(target string) []contract.Message {
		var out []contract.Message
		for _, m := range messagesTo(n, target) {
			if m.Thread == thread {
				out = append(out, m)
			}
		}
		return out
	}

	// A short turn produces nothing on any device.
	hook(lay, "prompt", hookInput("UserPromptSubmit", "prompt", "What does this function do?"), "--messages")
	hook(lay, "stop", hookInput("Stop", "stop_hook_active", false, "last_assistant_message", "It parses the header."), "--messages")
	time.Sleep(1500 * time.Millisecond)
	if got := len(ofThread(cardAID)) + len(ofThread(macAID)); got != 0 {
		t.Fatalf("a short turn reached the devices: %d messages", got)
	}

	// A turn with a question: it becomes a task, the card answers.
	hook(lay, "prompt", hookInput("UserPromptSubmit", "prompt", "Prepare the 0.6 release"), "--messages")
	q := hookAsync(lay, "question", hookInput("PreToolUse", "tool_name", "AskUserQuestion", "tool_use_id", "toolu_q",
		"tool_input", json.RawMessage(`{"questions":[{"question":"Which release channel?","header":"Channel","options":[{"label":"Stable","description":"Promote to latest"},{"label":"Pre-release","description":"Keep latest"}],"multiSelect":false}]}`)))
	var ask contract.Message
	eventually(t, "the card receives the question", func() bool {
		m, ok := find(ofThread(cardAID), func(m contract.Message) bool { return m.Kind == contract.KindAsk })
		ask = m
		return ok
	})
	if len(ask.Ask.Options) != 3 || ask.Ask.Form != "" || ask.ReplyTo == "" {
		t.Fatalf("the card's question %+v", ask)
	}
	taskID := ask.ReplyTo
	call[contract.Ack](t, n, cardAID, studioAID, contract.CapMessage, contract.Message{ID: "card-q-1", Kind: contract.KindAnswer, At: time.Now().Unix(),
		ReplyTo: ask.ID, Answer: &contract.Answer{Choice: ptrInt(1)}})
	out := decoded(t, q)["hookSpecificOutput"].(map[string]any)
	if out["permissionDecision"] != "allow" || out["updatedInput"].(map[string]any)["answers"].(map[string]any)["Which release channel?"] != "Pre-release" {
		t.Fatalf("question output %v", out)
	}
	eventually(t, "the Mac sees the task started", func() bool {
		_, ok := find(ofThread(macAID), func(m contract.Message) bool {
			return m.Kind == contract.KindStatus && m.ReplyTo == taskID && m.Status.State == "running"
		})
		return ok
	})

	// A plan approved on the Mac's panel.
	plan := filepath.Join(t.TempDir(), "plan.md")
	os.WriteFile(plan, []byte("# Release 0.6 as a pre-release\n\n1. Bump the version\n2. Tag\n"), 0o600)
	p := hookAsync(lay, "plan-approval", hookInput("PreToolUse", "permission_mode", "plan", "tool_name", "ExitPlanMode", "tool_use_id", "toolu_p",
		"tool_input", map[string]any{"planFilePath": plan}))
	var planID string
	eventually(t, "the Mac shows the plan", func() bool {
		rs, _ := mac.core.Store().Remotes(true, []string{"waiting"}, 10)
		for _, r := range rs {
			if strings.HasPrefix(r.Msg.Text, "Approve plan: Release 0.6") {
				planID = r.ID
			}
		}
		return planID != ""
	})
	if _, err := mac.core.AnswerFromPanel(core.PanelAnswer{ID: planID, Inbox: studioAID, Choice: ptrInt(0)}); err != nil {
		t.Fatal(err)
	}
	if o := decoded(t, p)["hookSpecificOutput"].(map[string]any); o["permissionDecision"] != "allow" {
		t.Fatalf("plan output %v", o)
	}

	// A message from the card reaches Claude at the next tool call.
	ack := call[contract.Ack](t, n, cardAID, studioAID, contract.CapMessage, contract.Message{ID: "card-t-1", Kind: contract.KindText, At: time.Now().Unix(),
		ReplyTo: taskID, Text: "Also update the release notes"})
	if ack.Task != "input" {
		t.Fatalf("ack %+v", ack)
	}
	post := hookInput("PostToolUse", "tool_name", "Bash", "tool_use_id", "toolu_b", "tool_input", map[string]any{"command": "make test"},
		"tool_response", map[string]any{"stdout": "PASS", "stderr": "", "interrupted": false, "isImage": false}, "duration_ms", 812)
	o := decoded(t, hookAsync(lay, "post", post))["hookSpecificOutput"].(map[string]any)
	if o["additionalContext"] != "Message from the owner (Card): Also update the release notes" {
		t.Fatalf("post output %v", o)
	}

	// The turn ends: the Mac receives the result, the card a notice.
	hook(lay, "stop", hookInput("Stop", "stop_hook_active", false, "last_assistant_message", "Released 0.6.0 as a pre-release; notes updated."), "--messages")
	eventually(t, "the Mac receives the result", func() bool {
		_, ok := find(ofThread(macAID), func(m contract.Message) bool {
			return m.Kind == contract.KindResult && m.ReplyTo == taskID && m.Result.State == "done"
		})
		return ok
	})

	// A long turn without a decision: started after the delay, then done.
	hook(lay, "prompt", hookInput("UserPromptSubmit", "prompt", "Run the soak test"), "--messages")
	var long string
	eventually(t, "the long turn is shown", func() bool {
		m, ok := find(ofThread(macAID), func(m contract.Message) bool {
			return m.Kind == contract.KindStatus && m.ReplyTo != taskID && m.Status.State == "running"
		})
		long = m.ReplyTo
		return ok
	})
	hook(lay, "stop", hookInput("Stop", "stop_hook_active", false, "last_assistant_message", "Soak test passed: 60 minutes."), "--messages")
	eventually(t, "the long turn ends", func() bool {
		_, ok := find(ofThread(macAID), func(m contract.Message) bool {
			return m.Kind == contract.KindResult && m.ReplyTo == long && strings.HasPrefix(m.Text, "Soak test passed")
		})
		return ok
	})

	// What the card and the 1.0 member received is contract 1.0.
	for _, target := range []string{cardAID, macAID} {
		for _, b := range n.bodies(target) {
			for _, k := range keys11 {
				if bytes.Contains(b, []byte(k)) {
					t.Errorf("%s received a 1.1 field %s: %s", target[:12], k, b)
				}
			}
		}
	}
}
