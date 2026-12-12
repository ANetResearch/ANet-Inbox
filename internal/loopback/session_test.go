package loopback

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// replayResumer stands in for the resumer of the Inbox where the agent
// runs: a run reports the session's next prompt as its hook would.
type replayResumer struct {
	c    *core.Core
	turn core.Turn
}

func (r replayResumer) Resume(run core.ResumeRun) error {
	go func() {
		time.Sleep(50 * time.Millisecond)
		t := r.turn
		t.Title, t.Headless = run.Prompt, true
		r.c.Turn(t)
	}()
	return nil
}

func (replayResumer) Running(string) bool { return false }

// TestRemoteSessions: the owner's application on the Mac reads the
// sessions of the Inbox where Claude Code runs through its own Inbox's
// query proxy, and resumes one (contract 1.2).
func TestRemoteSessions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	L := newInbox(t, ctx, n, localAID, "Mac").core
	R := newInbox(t, ctx, n, remoteAID, "Server").core
	R.Writer = true
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}

	// A session at R with one turn, ended.
	tp := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(tp, []byte(`{"type":"user","uuid":"r1","promptId":"p-r1","timestamp":"2026-12-12T10:00:00Z","message":{"role":"user","content":"Fix the build"}}`+"\n"+
		`{"type":"assistant","uuid":"r2","timestamp":"2026-12-12T10:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Fixed."}]}}`+"\n"), 0o600)
	hook := func(event string) core.Turn {
		return core.Turn{Event: event, App: contract.AppClaudeCode, Source: "hook:claude", SourceRef: "0b6c1a52-session", Thread: "claude:firmware",
			Agent: "Claude Code", Transcript: tp, Cwd: t.TempDir()}
	}
	start := hook("start")
	start.Title, start.PromptID = "Fix the build", "p-r1"
	tr, err := R.Turn(start)
	if err != nil {
		t.Fatal(err)
	}
	R.TaskStatus(tr.Task.ID, contract.Status{State: "running", Ev: contract.EvMilestone, Step: "Build", N: 1, Of: 1})
	stop := hook("stop")
	stop.Text = "Fixed."
	R.Turn(stop)
	R.Turn(hook("end"))

	// Before L declares the features of 1.2, R refuses the queries.
	if _, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "sessions"}); errCode(err) != "bad_op" {
		t.Fatalf("sessions before hello: %v", err)
	}
	if _, err := L.HelloUpstream(ctx, remoteAID, []string{"session", "transcript", "resume", "pull"}); err != nil {
		t.Fatal(err)
	}
	member, _, _ := R.Store().Device(localAID)
	for _, f := range []string{"session", "transcript", "resume", "ask", "task"} {
		if !member.Has(f) {
			t.Errorf("L at R lacks %s: %v", f, member.Features)
		}
	}
	if member.Has("pull") {
		t.Errorf("L declared pull: %v", member.Features)
	}
	// A later hello without features keeps them.
	if _, err := L.HelloUpstream(ctx, remoteAID, nil); err != nil {
		t.Fatal(err)
	}
	if member, _, _ = R.Store().Device(localAID); !member.Has("transcript") {
		t.Fatalf("features lost: %v", member.Features)
	}

	raw, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "sessions"})
	var ss contract.SessionsReply
	if err != nil || json.Unmarshal(raw, &ss) != nil || len(ss.Sessions) != 1 || ss.Sessions[0].State != contract.SessionEnded || ss.Sessions[0].Title != "Fix the build" {
		t.Fatalf("sessions %s %v", raw, err)
	}
	key := ss.Sessions[0].ID
	if _, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "transcript", Session: key}); errCode(err) != contract.ReasonTranscriptOff {
		t.Fatalf("transcript off: %v", err)
	}
	if _, err := R.PatchPolicy([]byte(`{"transcripts":"compact"}`)); err != nil {
		t.Fatal(err)
	}
	raw, err = L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "transcript", Session: key})
	var page contract.TranscriptReply
	if err != nil || json.Unmarshal(raw, &page) != nil || len(page.Entries) != 2 || page.Entries[1].Text != "Fixed." || page.Entries[0].Turn != 1 {
		t.Fatalf("transcript %s %v", raw, err)
	}
	raw, err = L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "session", ID: key})
	var one contract.SessionReply
	if err != nil || json.Unmarshal(raw, &one) != nil || len(one.Turns) != 1 || one.Turns[0].Prompt != "Fix the build" || len(one.Turns[0].Steps) != 1 {
		t.Fatalf("session %s %v", raw, err)
	}

	// Resume from the Mac.
	if _, err := L.ResumeUpstreamTask(ctx, remoteAID, tr.Task.ID, "Also run the tests"); errCode(err) != contract.ReasonResumeOff {
		t.Fatalf("resume off: %v", err)
	}
	if _, err := R.PatchPolicy([]byte(`{"classes":{"desktop":{"resume":true}}}`)); err != nil {
		t.Fatal(err)
	}
	R.Resumer = replayResumer{c: R, turn: hook("start")}
	res, err := L.ResumeUpstreamTask(ctx, remoteAID, tr.Task.ID, "Also run the tests")
	if err != nil || !res.Resumed || res.Turn == "" || res.Task != "accepted" {
		t.Fatalf("resume %+v %v", res, err)
	}
	nt, ok, _ := R.Store().Task(res.Turn)
	if !ok || nt.Session != key || nt.Turn != 2 || nt.From != localAID || nt.Origin != "Mac" {
		t.Fatalf("the resumed turn %+v", nt)
	}
	// The session now runs: another resume is a text to the open turn.
	res, err = L.ResumeUpstreamTask(ctx, remoteAID, res.Turn, "And tag it")
	if err != nil || res.Resumed || res.Task != "input" {
		t.Fatalf("to the open turn %+v %v", res, err)
	}
	if !slices.Contains(core.ProxyOps, "entry") {
		t.Fatal("the proxy does not pass entry")
	}
}
