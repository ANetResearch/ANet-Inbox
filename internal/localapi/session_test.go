package localapi

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// replay stands in for the scheduler's resumer: a run reports the
// session's next prompt as its hook would.
type replay struct {
	c    *core.Core
	turn core.Turn
}

func (r replay) Resume(run core.ResumeRun) error {
	go func() {
		time.Sleep(50 * time.Millisecond)
		t := r.turn
		t.Title, t.Headless = run.Prompt, true
		r.c.Turn(t)
	}()
	return nil
}

func (replay) Running(string) bool { return false }

func TestLocalQueryAndResume(t *testing.T) {
	srv, c := server(t)
	tp := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(tp, []byte(`{"type":"user","uuid":"u1","promptId":"p-1","timestamp":"2026-12-12T10:00:00Z","message":{"role":"user","content":"Fix the build"}}`+"\n"), 0o600)
	hook := func(event string) core.Turn {
		return core.Turn{Event: event, App: contract.AppClaudeCode, Source: "hook:claude", SourceRef: "0b6c1a52-local", Thread: "claude:firmware",
			Agent: "Claude Code", Transcript: tp, Cwd: t.TempDir(), PromptID: "p-1"}
	}
	start := hook("start")
	start.Title = "Fix the build"
	tr, err := c.Turn(start)
	if err != nil {
		t.Fatal(err)
	}
	c.Turn(hook("stop"))
	c.Turn(hook("end"))

	code, out := do(t, srv, "POST", "/v1/query", `{"op":"sessions"}`)
	ss, _ := out["sessions"].([]any)
	if code != 200 || len(ss) != 1 {
		t.Fatalf("sessions %d %v", code, out)
	}
	s := ss[0].(map[string]any)
	key, _ := s["id"].(string)
	if !contract.ValidSession(key) || s["state"] != "ended" || s["title"] != "Fix the build" || s["transcript"] != false {
		t.Fatalf("session %v", s)
	}
	// Every query of the node is answered (a turn that ended before it was
	// shown is not among the tasks, but is among the sessions).
	if code, out := do(t, srv, "POST", "/v1/query", `{"op":"tasks","state":"all"}`); code != 200 || out["tasks"] == nil {
		t.Fatalf("tasks %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/query", `{"op":"transcript","session":"`+key+`"}`); code != 422 || out["error"] != contract.ReasonTranscriptOff {
		t.Fatalf("transcript off %d %v", code, out)
	}
	do(t, srv, "POST", "/v1/routing", `{"classes":{"desktop":{"transcripts":"compact"}}}`)
	code, out = do(t, srv, "POST", "/v1/query", `{"op":"transcript","session":"`+key+`"}`)
	if es, _ := out["entries"].([]any); code != 200 || len(es) != 1 {
		t.Fatalf("transcript %d %v", code, out)
	}
	for _, c := range []struct{ body, code string }{
		{`{"op":"sync"}`, "bad_op"},
		{`{"op":"nothing"}`, "bad_op"},
		{`{"op":"session","id":"s-aaaaaaaaaaaaaaaa"}`, contract.ReasonUnknownSession},
	} {
		if code, out := do(t, srv, "POST", "/v1/query", c.body); code != 422 || out["error"] != c.code {
			t.Errorf("%s: %d %v", c.body, code, out)
		}
	}
	// What the application declares with hello counts.
	code, out = do(t, srv, "POST", "/v1/query", `{"op":"hello","contract":"1.2","features":["session","resume","unknown"]}`)
	if dev, _ := out["device"].(map[string]any); code != 200 || dev["contract"] != "1.2" || len(dev["features"].([]any)) != 2 {
		t.Fatalf("hello %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/query", `{"op":"transcript","session":"`+key+`"}`); code != 422 || out["error"] != "bad_op" {
		t.Fatalf("transcript without the feature %d %v", code, out)
	}

	// Resume.
	path := "/v1/tasks/" + tr.Task.ID + "/message"
	if code, out := do(t, srv, "POST", path, `{"text":"Also run the tests","resume":true}`); code != 422 || out["error"] != contract.ReasonResumeOff {
		t.Fatalf("resume off %d %v", code, out)
	}
	do(t, srv, "POST", "/v1/routing", `{"classes":{"desktop":{"resume":true}}}`)
	if code, out := do(t, srv, "POST", path, `{"text":"Also run the tests","resume":true}`); code != 422 || out["error"] != contract.ReasonNoAgent {
		t.Fatalf("no resumer %d %v", code, out)
	}
	c.Resumer = replay{c: c, turn: hook("start")}
	code, out = do(t, srv, "POST", path, `{"text":"Also run the tests","resume":true}`)
	turn, _ := out["turn"].(string)
	if code != 200 || out["resumed"] != true || out["task"] != "accepted" || turn == "" {
		t.Fatalf("resumed %d %v", code, out)
	}
	if nt, _, _ := c.Store().Task(turn); nt.Session != key || nt.Turn != 2 || nt.Title != "Also run the tests" {
		t.Fatalf("the new turn %+v", nt)
	}
	// The session holds a turn now: the text reaches it.
	if code, out := do(t, srv, "POST", "/v1/tasks/"+turn+"/message", `{"text":"And tag it","resume":true}`); code != 200 || out["task"] != "input" || out["resumed"] != nil {
		t.Fatalf("to the open turn %d %v", code, out)
	}
}
