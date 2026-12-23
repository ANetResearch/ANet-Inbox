package loopback

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// TestLiveAcrossTheNetwork runs the reads of contract 1.3 through the
// service handler, as a phone's capability calls reach an Inbox: a
// transcript read with since as an object and wait_s, a waiting read that
// ends with its call, the projects, a task started from the phone, and the
// projects through the query proxy of the owner's other computer.
func TestLiveAcrossTheNetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	L := newInbox(t, ctx, n, localAID, "Mac").core
	R := newInbox(t, ctx, n, remoteAID, "Server").core
	R.Writer = true
	n.add(phoneAID, fakeCard(), secret())
	if _, err := R.AddDevice(contract.PairDevice{AID: phoneAID, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask"}, Contract: "1.3"}, "local"); err != nil {
		t.Fatal(err)
	}
	lim := contract.DefaultLimits(contract.DevicePhone)
	feats := []string{"ask", "result", "status", "task", "question", "multi", "session", "transcript", "live", "presence", "subtasks", "start"}
	hello := call[core.Hello](t, n, phoneAID, remoteAID, contract.CapQuery, contract.Query{Op: "hello", Contract: "1.3", Features: feats, Limits: &lim})
	if hello.Inbox.Contract != "1.3" || !hello.Device.Has(contract.FeatLive) || !hello.Device.Has(contract.FeatStart) {
		t.Fatalf("hello %+v", hello)
	}
	if _, err := R.PatchPolicy([]byte(`{"transcripts":"compact"}`)); err != nil {
		t.Fatal(err)
	}

	// A Claude Code session at R.
	tp := filepath.Join(t.TempDir(), "s.jsonl")
	os.WriteFile(tp, []byte(`{"type":"user","uuid":"r1","promptId":"p-r1","timestamp":"2026-12-12T10:00:00Z","message":{"role":"user","content":"Fix the build"}}`+"\n"+
		`{"type":"assistant","uuid":"r2","timestamp":"2026-12-12T10:00:05Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"Looking."}]}}`+"\n"), 0o600)
	hook := func(event string) core.Turn {
		return core.Turn{Event: event, App: contract.AppClaudeCode, Source: "hook:claude", SourceRef: "5c1e-session", Thread: "claude:firmware",
			Agent: "Claude Code", Transcript: tp, Cwd: t.TempDir()}
	}
	start := hook("start")
	start.Title, start.PromptID = "Fix the build", "p-r1"
	if _, err := R.Turn(start); err != nil {
		t.Fatal(err)
	}
	ss := call[contract.SessionsReply](t, n, phoneAID, remoteAID, contract.CapQuery, map[string]any{"op": "sessions"})
	if len(ss.Sessions) != 1 || ss.Epoch == "" {
		t.Fatalf("sessions %+v", ss)
	}
	key := ss.Sessions[0].ID
	first := call[contract.TranscriptReply](t, n, phoneAID, remoteAID, contract.CapQuery, map[string]any{"op": "transcript", "session": key})
	if len(first.Entries) != 2 || first.Epoch == "" || first.Rev == 0 {
		t.Fatalf("first page %+v", first)
	}

	// A waiting read with since as an object: the agent writes, the read
	// answers with what it wrote.
	go func() {
		time.Sleep(300 * time.Millisecond)
		f, _ := os.OpenFile(tp, os.O_APPEND|os.O_WRONLY, 0o600)
		f.WriteString(`{"type":"assistant","uuid":"r3","timestamp":"2026-12-12T10:00:09Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"Fixed the build."}]}}` + "\n")
		f.Close()
		d := hook("deliver")
		d.Activity = "Bash: make"
		R.Turn(d)
	}()
	began := time.Now()
	since := map[string]any{"epoch": first.Epoch, "rev": first.Rev}
	next := call[contract.TranscriptReply](t, n, phoneAID, remoteAID, contract.CapQuery, map[string]any{"op": "transcript", "session": key, "since": since, "wait_s": 10})
	if next.Reset || len(next.Entries) != 1 || next.Entries[0].Text != "Fixed the build." || next.Rev <= first.Rev || time.Since(began) > 8*time.Second {
		t.Fatalf("waiting read %+v after %v", next, time.Since(began))
	}
	// A cursor of another epoch: reset with the newest page.
	reset := call[contract.TranscriptReply](t, n, phoneAID, remoteAID, contract.CapQuery, map[string]any{"op": "transcript", "session": key, "since": map[string]any{"epoch": "eother", "rev": 1}})
	if !reset.Reset || len(reset.Entries) != 3 {
		t.Fatalf("reset %+v", reset)
	}
	// A waiting read ends with its call: the handler answers when the
	// call's context ends, well before wait_s.
	body, _ := json.Marshal(map[string]any{"op": "transcript", "session": key, "since": map[string]any{"epoch": next.Epoch, "rev": next.Rev}, "wait_s": 15})
	cctx, stop := context.WithTimeout(ctx, 300*time.Millisecond)
	defer stop()
	req := httptest.NewRequest(http.MethodPost, "/v1/cap/"+contract.CapQuery, bytes.NewReader(body)).WithContext(cctx)
	n.mu.Lock()
	ep := n.endpoints[remoteAID]
	n.mu.Unlock()
	req.Header.Set("Authorization", "Bearer "+ep.token)
	req.Header.Set("X-ANet-Caller", phoneAID)
	rec := httptest.NewRecorder()
	began = time.Now()
	ep.handler.ServeHTTP(rec, req)
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("the waiting read outlived its call: %v", took)
	}
	var ended contract.TranscriptReply
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &ended) != nil || len(ended.Entries) != 0 {
		t.Fatalf("ended read %d %s", rec.Code, rec.Body.Bytes())
	}

	// Projects, and a task the phone starts in one; ANet One takes it.
	R.OneRegister(core.OneHello{Version: "4.11.0"})
	if err := R.SetOneProjects(core.OneProjects{Projects: []core.OneProject{
		{ID: "p-tasks", Name: "ANet Tasks", Tasks: true},
		{ID: "p-web", Name: "Website", Opened: time.Now().Unix() - 3600},
	}}); err != nil {
		t.Fatal(err)
	}
	ps := call[contract.ProjectsReply](t, n, phoneAID, remoteAID, contract.CapQuery, map[string]any{"op": "projects"})
	if ps.App != contract.AppANetOne || len(ps.Projects) != 2 || ps.Projects[0].ID != "p-tasks" {
		t.Fatalf("projects %+v", ps)
	}
	ack := call[contract.Ack](t, n, phoneAID, remoteAID, contract.CapMessage, map[string]any{"id": "n-1", "kind": "task", "at": time.Now().Unix(),
		"text": "Fix the broken link", "task": map[string]any{"op": "new", "project": "p-web"}})
	if ack.Task != "accepted" || ack.TaskID != "n-1" {
		t.Fatalf("start %+v", ack)
	}
	refused := call[contract.Ack](t, n, phoneAID, remoteAID, contract.CapMessage, map[string]any{"id": "n-2", "kind": "task", "at": time.Now().Unix(),
		"text": "x", "task": map[string]any{"op": "new", "project": "p-unknown"}})
	if refused.Task != "refused" || refused.Reason != contract.ReasonUnknownProject {
		t.Fatalf("unknown project %+v", refused)
	}
	w, ok, err := R.NextWork(ctx, time.Second)
	if err != nil || !ok || w.ID != "n-1" || w.Project != "p-web" || w.From != "iPhone" {
		t.Fatalf("work %+v %v %v", w, ok, err)
	}

	// The projects through the query proxy of the Mac, a member of R's
	// group.
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := L.HelloUpstream(ctx, remoteAID, []string{"start", "session", "transcript", "live"}); err != nil {
		t.Fatal(err)
	}
	raw, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "projects"})
	var proxied contract.ProjectsReply
	if err != nil || json.Unmarshal(raw, &proxied) != nil || len(proxied.Projects) != 2 || proxied.App != contract.AppANetOne {
		t.Fatalf("proxied projects %s %v", raw, err)
	}
}

// TestRedeclareAfterUpgrade: a member Inbox that last declared an older
// contract to its upstream declares itself again when it runs, so that
// the upstream may delegate to it.
func TestRedeclareAfterUpgrade(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	L := newInbox(t, ctx, n, localAID, "Linux").core
	R := newInbox(t, ctx, n, remoteAID, "Mac").core
	R.Writer = true
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}
	// As before the upgrade: R knows L as a member of 1.2 without delegate.
	old := []string{"ask", "result", "status", "task", "question", "multi"}
	if err := R.Store().Declare(localAID, "1.2", old, contract.DefaultLimits(contract.DeviceDesktop), 2, ""); err != nil {
		t.Fatal(err)
	}
	L.Store().Set("upstream-declared:"+remoteAID, "1.2 ask,result,status,task,question,multi")
	parent, _, _ := R.StartTask(core.TaskRequest{Title: "Release notes", App: contract.AppANetOne})
	if _, err := R.Delegate(core.DelegateRequest{Computer: "Linux", Brief: "Build the packages.", Parent: parent.ID}); errCode(err) != "not_supported" {
		t.Fatalf("before the new declaration: %v", err)
	}
	L.RedeclareUpstreams(ctx)
	member, _, _ := R.Store().Device(localAID)
	if member.Contract != contract.Version || !member.Has(contract.FeatDelegate) {
		t.Fatalf("L at R after the new declaration %+v", member)
	}
	if _, err := R.Delegate(core.DelegateRequest{Computer: "Linux", Brief: "Build the packages.", Parent: parent.ID}); err != nil {
		t.Fatalf("after the new declaration: %v", err)
	}
	// Declared once: nothing is sent again while nothing changed here.
	R.Store().Declare(localAID, "1.2", old, contract.DefaultLimits(contract.DeviceDesktop), 2, "")
	L.RedeclareUpstreams(ctx)
	if member, _, _ := R.Store().Device(localAID); member.Contract != "1.2" {
		t.Fatalf("declared again without a change %+v", member)
	}
}
