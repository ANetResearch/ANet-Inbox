package store

import (
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

func askMsg(id string, risk int) contract.Message {
	return contract.Message{ID: id, Kind: contract.KindAsk, At: 1, Text: "x",
		Ask: &contract.Ask{Type: contract.AskApproval, Risk: risk, Expires: 1 << 40, Options: []string{"Allow once", "Deny"}, Deny: 1}}
}

func TestSessionRows(t *testing.T) {
	st := open(t)
	defer func(n func() int64) { Now = n }(Now)
	clock := int64(1000)
	Now = func() int64 { return clock }

	x := Session{ID: "s-aaaaaaaaaaaaaaaa", Source: "hook:claude", SourceRef: "h1", AgentRef: "sess-1", App: "claude-code",
		Thread: "claude:x", Agent: "Claude Code", Cwd: "/src/x", Transcript: "/t/sess-1.jsonl"}
	if err := st.TouchSession(x); err != nil {
		t.Fatal(err)
	}
	clock = 1010
	// A later event without the transcript keeps the one recorded.
	if err := st.TouchSession(Session{ID: x.ID, Source: x.Source, SourceRef: x.SourceRef, Headless: true}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := st.Session(x.ID)
	if err != nil || !ok || got.Transcript != x.Transcript || got.Cwd != x.Cwd || got.AgentRef != "sess-1" || got.Started != 1000 || got.Seen != 1010 || !got.Headless {
		t.Fatalf("session %+v %v %v", got, ok, err)
	}
	for want := 1; want <= 2; want++ {
		n, err := st.NextTurn(x.ID)
		if err != nil || n != want {
			t.Fatalf("turn %d %v, want %d", n, err, want)
		}
		id := []string{"", "t-1", "t-2"}[want]
		if _, err := st.PutTask(Task{ID: id, Thread: x.Thread, State: "claimed", Source: x.Source, SourceRef: x.SourceRef, Session: x.ID, Turn: n,
			Prompt: "prompt", PromptOrigin: "owner", PromptID: "p-" + id, Provisional: true}); err != nil {
			t.Fatal(err)
		}
		st.SetSessionTurn(x.ID, id, "Title "+id)
	}
	got, _, _ = st.Session(x.ID)
	if got.Turns != 2 || got.LastTask != "t-2" || got.Title != "Title t-1" {
		t.Fatalf("after two turns %+v", got)
	}
	if n, ok := st.TurnOfPrompt(x.ID, "p-t-2"); !ok || n != 2 {
		t.Fatalf("turn of prompt %d %v", n, ok)
	}
	if n, ok := st.TurnNear(x.ID, 1012, 1, 10); !ok || n != 2 {
		t.Fatalf("turn near %d %v", n, ok)
	}
	if _, ok := st.TurnNear(x.ID, 2000, 0, 10); ok {
		t.Fatal("a turn far from the time")
	}
	// Turns newest first, paged by number; provisional turns included.
	ts, more, err := st.SessionTurns(x.ID, 0, 1)
	if err != nil || len(ts) != 1 || ts[0].ID != "t-2" || !more || ts[0].Prompt != "prompt" || ts[0].PromptOrigin != "owner" {
		t.Fatalf("turns %+v %v %v", ts, more, err)
	}
	ts, more, _ = st.SessionTurns(x.ID, 2, 5)
	if len(ts) != 1 || ts[0].ID != "t-1" || more {
		t.Fatalf("older turns %+v %v", ts, more)
	}
	// Milestones: repeats are dropped, the latest kept.
	for _, s := range []Step{{Step: "a", N: 1, Of: 3}, {Step: "a", N: 1, Of: 3}, {Step: "b", N: 2, Of: 3}, {Step: "c", N: 3, Of: 3}} {
		if err := st.AddTaskStep("t-2", s, 2); err != nil {
			t.Fatal(err)
		}
	}
	if tk, _, _ := st.Task("t-2"); len(tk.Steps) != 2 || tk.Steps[0].Step != "b" || tk.Steps[1].Step != "c" {
		t.Fatalf("steps %+v", tk.Steps)
	}
	// Open sessions: a turn open, or a request waiting.
	if ss, _, _ := st.Sessions(SessionFilter{State: "open"}); len(ss) != 1 {
		t.Fatalf("open %+v", ss)
	}
	st.SetTaskState("t-1", "done", "")
	st.SetTaskState("t-2", "done", "")
	if ss, _, _ := st.Sessions(SessionFilter{State: "open"}); len(ss) != 0 {
		t.Fatalf("open after the turns ended %+v", ss)
	}
	st.PutAsk(Ask{Msg: askMsg("a-1", 1), TaskID: "t-2", State: "waiting"})
	if ss, _, _ := st.Sessions(SessionFilter{State: "open"}); len(ss) != 1 {
		t.Fatal("a session with a waiting request is open")
	}
	if as, _ := st.OpenSessionAsks(x.ID); len(as) != 1 || as[0] != "a-1" {
		t.Fatalf("open asks %v", as)
	}
	if ss, _, _ := st.Sessions(SessionFilter{State: "recent", Recent: 5000}); len(ss) != 0 {
		t.Fatal("an old session is recent")
	}
	if ss, more, _ := st.Sessions(SessionFilter{State: "all", Limit: 1}); len(ss) != 1 || more {
		t.Fatalf("all %v %v", ss, more)
	}
	st.EndSession(x.ID)
	if got, _, _ = st.Session(x.ID); got.Ended == 0 {
		t.Fatal("not ended")
	}
	if n, _ := st.NextTurn(x.ID); n != 3 {
		t.Fatal("turn after a resumed session")
	}
	if got, _, _ = st.Session(x.ID); got.Ended != 0 {
		t.Fatal("a new turn did not reopen the session")
	}
	st.SetActivity(x.ID, "Bash: go test ./...")
	if got, _, _ = st.Session(x.ID); got.Activity != "Bash: go test ./..." || got.ActivityAt != clock {
		t.Fatalf("activity %+v", got)
	}
}

func TestSessionGrants(t *testing.T) {
	st := open(t)
	g := Grant{ID: "g-1", Kind: "scope", Scope: "session", Thread: "claude:x", MaxRisk: 1, Session: "s-aaaaaaaaaaaaaaaa", ToolKey: "Bash:abc"}
	if err := st.PutGrant(g); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		session, tool string
		risk          int
		want          bool
	}{
		{"s-aaaaaaaaaaaaaaaa", "Bash:abc", 1, true},
		{"s-aaaaaaaaaaaaaaaa", "Bash:abd", 1, false},
		{"s-bbbbbbbbbbbbbbbb", "Bash:abc", 1, false},
		{"s-aaaaaaaaaaaaaaaa", "Bash:abc", 2, false},
		{"", "", 0, false},
	} {
		_, ok, err := st.MatchGrant("t-9", "claude:x", "exec", c.risk, 100, c.session, c.tool)
		if err != nil || ok != c.want {
			t.Errorf("%+v: %v %v", c, ok, err)
		}
	}
	st.RevokeSessionGrants("s-aaaaaaaaaaaaaaaa")
	if _, ok, _ := st.MatchGrant("t-9", "claude:x", "exec", 1, 100, "s-aaaaaaaaaaaaaaaa", "Bash:abc"); ok {
		t.Fatal("a revoked session grant matched")
	}
}

func TestTranscriptIndexRows(t *testing.T) {
	st := open(t)
	id := "s-aaaaaaaaaaaaaaaa"
	st.TouchSession(Session{ID: id, Source: "hook:claude", SourceRef: "h"})
	_, err := st.UpdateIndex(id, func(ix *Index, s IndexState) (IndexState, error) {
		if s.Off != 0 || s.Seq != 0 {
			t.Fatalf("fresh state %+v", s)
		}
		for i := int64(1); i <= 5; i++ {
			ix.AddEntry(IndexEntry{Seq: i, Role: "agent", Turn: 1})
			ix.AddPart(i, IndexPart{Off: i * 100, Len: 50, Blk: 0})
			ix.PutKey("u:"+string(rune('a'+i)), i)
		}
		ix.AddPart(3, IndexPart{Part: 1, Off: 900, Len: 10, Blk: 0})
		ix.SetState(3, "error")
		return IndexState{Off: 1000, Seq: 5, Turn: 1, File: "1:2"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateIndex(id, func(ix *Index, s IndexState) (IndexState, error) {
		if s.Off != 1000 || s.Seq != 5 || s.File != "1:2" {
			t.Fatalf("state %+v", s)
		}
		if seq, ok := ix.Key("u:c"); !ok || seq != 2 {
			t.Fatalf("key %d %v", seq, ok)
		}
		return s, nil
	})
	es, err := st.IndexEntries(id, 0, 0, 2, true)
	if err != nil || len(es) != 2 || es[0].Seq != 4 || es[1].Seq != 5 {
		t.Fatalf("newest %+v %v", es, err)
	}
	es, _ = st.IndexEntries(id, 1, 4, 10, false)
	if len(es) != 2 || es[0].Seq != 2 || es[1].Seq != 3 || es[1].State != "error" || len(es[1].Parts) != 2 || es[1].Parts[1].Part != 1 {
		t.Fatalf("between %+v", es)
	}
	if lo, hi := st.IndexBounds(id); lo != 1 || hi != 5 {
		t.Fatalf("bounds %d %d", lo, hi)
	}
	// A reset drops the places, not the entries or the keys.
	st.UpdateIndex(id, func(ix *Index, s IndexState) (IndexState, error) { return IndexState{}, ix.Reset() })
	es, _ = st.IndexEntries(id, 0, 0, 10, false)
	if len(es) != 5 || len(es[0].Parts) != 0 {
		t.Fatalf("after reset %+v", es)
	}
}

func TestPruneSessions(t *testing.T) {
	st := open(t)
	defer func(n func() int64) { Now = n }(Now)
	Now = func() int64 { return 100 }
	st.TouchSession(Session{ID: "s-aaaaaaaaaaaaaaaa", Source: "hook:claude", SourceRef: "a"})
	st.TouchSession(Session{ID: "s-bbbbbbbbbbbbbbbb", Source: "hook:claude", SourceRef: "b"})
	st.PutTask(Task{ID: "t-b", Thread: "x", State: "claimed", Session: "s-bbbbbbbbbbbbbbbb", Turn: 1})
	st.UpdateIndex("s-aaaaaaaaaaaaaaaa", func(ix *Index, s IndexState) (IndexState, error) {
		ix.AddEntry(IndexEntry{Seq: 1, Role: "user"})
		ix.AddPart(1, IndexPart{Off: 0, Len: 10})
		ix.PutKey("u:x", 1)
		return s, nil
	})
	Now = func() int64 { return 100 + 40*86400 }
	p, err := st.Prune(Retention{ContentBefore: 200})
	if err != nil {
		t.Fatal(err)
	}
	if p.Sessions != 1 {
		t.Fatalf("pruned %d sessions", p.Sessions)
	}
	if _, ok, _ := st.Session("s-aaaaaaaaaaaaaaaa"); ok {
		t.Fatal("an old session survived")
	}
	if _, ok, _ := st.Session("s-bbbbbbbbbbbbbbbb"); !ok {
		t.Fatal("a session with an open turn was pruned")
	}
	if es, _ := st.IndexEntries("s-aaaaaaaaaaaaaaaa", 0, 0, 10, false); len(es) != 0 {
		t.Fatal("the index of a pruned session survived")
	}
}
