package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	peerAID  = "bafyrei" + "pppppppppppppppppppppppppppppppppppppppppppppppppppp"
	otherAID = "bafyrei" + "qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
)

// allowList is the control interface of a node as far as its allow list
// goes.
type allowList struct {
	mu      sync.Mutex
	allowed map[string]bool
}

func (a *allowList) has(aid string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.allowed[aid]
}

// withAllowList gives c a node whose control interface keeps an allow list.
func withAllowList(t *testing.T, c *Core) *allowList {
	t.Helper()
	al := &allowList{allowed: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		json.Unmarshal(body, &req)
		al.mu.Lock()
		defer al.mu.Unlock()
		switch r.URL.Path {
		case "/peers/list":
			var peers []map[string]string
			for a := range al.allowed {
				peers = append(peers, map[string]string{"aid": a})
			}
			json.NewEncoder(w).Encode(map[string]any{"peers": peers})
		case "/peers/allow":
			al.allowed[fmt.Sprint(req["aid"])] = true
			w.Write([]byte(`{}`))
		case "/peers/remove":
			delete(al.allowed, fmt.Sprint(req["aid"]))
			w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "node")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"control_addr":"`+strings.TrimPrefix(srv.URL, "http://")+`"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "control_token.txt"), []byte("test"), 0o600)
	c.node = node.New(dir)
	return al
}

func grant(t *testing.T, c *Core, may ...string) store.Grant {
	t.Helper()
	g, err := c.GrantPeer(PeerGrantRequest{AID: peerAID, Label: "Alice", Threads: []string{"claude:shared"}, May: may})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestPeerGrantRules(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	// Without the node, no grant: the collaborator could not reach the Inbox.
	if _, err := c.GrantPeer(PeerGrantRequest{AID: peerAID, Label: "Alice", Threads: []string{"claude:x"}, May: []string{"view"}}); code(err) != "node_unavailable" {
		t.Fatalf("without the node: %v", err)
	}
	al := withAllowList(t, c)
	ok := PeerGrantRequest{AID: peerAID, Label: "Alice", Threads: []string{"claude:x"}, May: []string{"view"}}
	t0 := now()
	for name, r := range map[string]PeerGrantRequest{
		"not an AID":         {AID: "bafy", Label: "A", Threads: ok.Threads, May: ok.May},
		"this Inbox":         {AID: selfAID, Label: "A", Threads: ok.Threads, May: ok.May},
		"an owner device":    {AID: cardAID, Label: "A", Threads: ok.Threads, May: ok.May},
		"no label":           {AID: peerAID, Label: " \t", Threads: ok.Threads, May: ok.May},
		"no thread":          {AID: peerAID, Label: "A", May: ok.May},
		"a pattern":          {AID: peerAID, Label: "A", Threads: []string{"claude:*"}, May: ok.May},
		"17 threads":         {AID: peerAID, Label: "A", Threads: strings.Split("a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q", ","), May: ok.May},
		"no permission":      {AID: peerAID, Label: "A", Threads: ok.Threads},
		"unknown permission": {AID: peerAID, Label: "A", Threads: ok.Threads, May: []string{"view", "admin"}},
		"medium risk":        {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, MaxRisk: 1},
		"high risk":          {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, MaxRisk: 2},
		"31 days":            {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, Days: 31},
		"negative days":      {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, Days: -1},
		"until in the past":  {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, Until: t0 - 1},
		"until beyond 30 d":  {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, Until: t0 + 30*86400 + 60},
		"days and until":     {AID: peerAID, Label: "A", Threads: ok.Threads, May: ok.May, Days: 2, Until: t0 + 3600},
	} {
		if _, err := c.GrantPeer(r); code(err) != "bad_grant" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if al.has(peerAID) {
		t.Fatal("a refused grant changed the allow list")
	}
	g, err := c.GrantPeer(PeerGrantRequest{AID: peerAID, Label: " Alice\n(ACME) ", Threads: []string{"claude:x", "claude:x", "mcp:y"}, May: []string{"view", "answer", "view"}})
	if err != nil {
		t.Fatal(err)
	}
	if g.Kind != "peer" || g.Label != "Alice (ACME)" || len(g.Threads) != 2 || len(g.May) != 2 || g.MaxRisk != 0 || !g.AllowedByUs {
		t.Fatalf("grant %+v", g)
	}
	if g.Until < t0+7*86400 || g.Until > now()+7*86400 {
		t.Fatalf("default expiry %d", g.Until-t0)
	}
	if !al.has(peerAID) {
		t.Fatal("the collaborator is not on the allow list")
	}
	if g2, err := c.GrantPeer(PeerGrantRequest{AID: peerAID, Label: "Alice", Threads: ok.Threads, May: ok.May, Until: now() + 30*86400}); err != nil || g2.AllowedByUs {
		t.Fatalf("a second grant: %+v %v", g2, err)
	}
	gs, _ := c.Grants(false)
	if len(gs) != 2 {
		t.Fatalf("listed %d", len(gs))
	}
	// Revoking one keeps the other, and the allow list; revoking both ends
	// the collaborator's access.
	if err := c.RevokeGrant(g.ID); err != nil {
		t.Fatal(err)
	}
	if !al.has(peerAID) {
		t.Fatal("removed while a grant is in force")
	}
	if err := c.RevokeGrant(g.ID); code(err) != contract.ReasonUnknown {
		t.Fatalf("revoked twice: %v", err)
	}
	c.RevokeGrant(gs[0].ID)
	if al.has(peerAID) {
		t.Fatal("still on the allow list after every grant ended")
	}
	if ps := c.peers(peerAID); len(ps) != 0 {
		t.Fatalf("access after revocation %+v", ps)
	}
	// A peer the node allowed before stays allowed.
	al.allowed[otherAID] = true
	g3, _ := c.GrantPeer(PeerGrantRequest{AID: otherAID, Label: "Bob", Threads: ok.Threads, May: ok.May})
	c.RevokeGrant(g3.ID)
	if !al.has(otherAID) {
		t.Fatal("removed an allow-list entry the Inbox did not add")
	}
}

func TestPeerGrantExpiry(t *testing.T) {
	c := newCore(t)
	addCard(t, c) // a request needs a device of the owner's that can answer it
	al := withAllowList(t, c)
	clock := now()
	at(t, &clock)
	g, err := c.GrantPeer(PeerGrantRequest{AID: peerAID, Label: "Alice", Threads: []string{"claude:shared"}, May: []string{"answer"}, Days: 1})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := c.CreateAsk(AskRequest{Text: "Read the log", Risk: 0, Category: "read", Thread: "claude:shared", TTL: 86400})
	if q := outbox(t, c, peerAID); len(q) != 1 || q[0].Msg.ID != a.Msg.ID {
		t.Fatalf("queued for the collaborator %+v", q)
	}
	clock = g.Until
	c.releasePeers()
	if al.has(peerAID) {
		t.Fatal("an expired grant kept the allow list entry")
	}
	if q := outbox(t, c, peerAID); len(q) != 0 {
		t.Fatalf("still queued after expiry %+v", q)
	}
	// An answer after expiry is not a collaborator's any more.
	if _, err := c.Receive(peerAID, peerAnswer("p-late", a.Msg.ID, 0, ""), nil); code(err) != contract.ReasonNotOwner {
		t.Fatalf("after expiry: %v", err)
	}
}

func peerAnswer(id, ask string, choice int, scope string) contract.Message {
	return contract.Message{ID: id, Kind: contract.KindAnswer, At: now(), ReplyTo: ask, Answer: &contract.Answer{Choice: &choice, Scope: scope}}
}

func TestPeerAnswers(t *testing.T) {
	c := newCore(t)
	group(t, c)
	withAllowList(t, c)
	g := grant(t, c, MayAnswer)
	low, _ := c.CreateAsk(AskRequest{Text: "Read notes.txt", Risk: 0, Category: "read", Thread: "claude:shared", Scopes: []string{"once", "task"}})
	medium, _ := c.CreateAsk(AskRequest{Text: "Write notes.txt", Risk: 1, Category: "write", Thread: "claude:shared"})
	high, _ := c.CreateAsk(AskRequest{Text: "Delete the repository", Risk: 2, Category: "delete", Thread: "claude:shared"})
	raw, _ := c.CreateAsk(AskRequest{Text: "Send the diary", Risk: 1, Kind: "p0raw", Thread: "claude:shared"})
	elsewhere, _ := c.CreateAsk(AskRequest{Text: "Read secrets", Risk: 0, Category: "read", Thread: "claude:private"})
	// What reaches the collaborator: the requests of its thread, without
	// the one about raw private content.
	var ids []string
	for _, q := range outbox(t, c, peerAID) {
		ids = append(ids, q.Msg.ID)
		if q.Msg.Kind != contract.KindAsk {
			t.Fatalf("not a request %+v", q.Msg)
		}
	}
	if fmt.Sprint(ids) != fmt.Sprint([]string{low.Msg.ID, medium.Msg.ID, high.Msg.ID}) {
		t.Fatalf("sent to the collaborator %v", ids)
	}
	ack := func(m contract.Message) contract.Ack {
		t.Helper()
		a, err := c.Receive(peerAID, m, nil)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	for _, x := range []struct {
		name string
		m    contract.Message
		want string
	}{
		{"medium risk", peerAnswer("p-1", medium.Msg.ID, 0, ""), contract.ReasonNeedsHold},
		{"high risk", peerAnswer("p-2", high.Msg.ID, 0, ""), contract.ReasonNeedsHold},
		{"scope task", peerAnswer("p-3", low.Msg.ID, 0, contract.ScopeTask), contract.ReasonScopeNotAllowed},
		{"another thread", peerAnswer("p-4", elsewhere.Msg.ID, 0, ""), contract.ReasonNotOwner},
		{"unknown request", peerAnswer("p-5", "a-nothing", 0, ""), contract.ReasonUnknown},
	} {
		if a := ack(x.m); a.Accepted == nil || *a.Accepted || a.Reason != x.want {
			t.Errorf("%s: %+v, want %s", x.name, a, x.want)
		}
	}
	// Allowing low risk once, and declining medium risk, are accepted. The
	// phone, which has the request, learns who decided.
	for _, q := range outbox(t, c, phoneAID) {
		if q.Msg.ID == low.Msg.ID {
			c.st.MarkSent(q.Seq, q.MsgID, "x")
		}
	}
	if a := ack(peerAnswer("p-6", low.Msg.ID, 0, "")); a.Accepted == nil || !*a.Accepted || a.By != "Alice" {
		t.Fatalf("low risk %+v", a)
	}
	dec, _, _ := c.st.Ask(low.Msg.ID)
	if dec.State != "allowed" || dec.ByAID != peerAID || dec.Grant != g.ID || dec.Scope != contract.ScopeOnce {
		t.Fatalf("decided %+v", dec)
	}
	if a := ack(peerAnswer("p-7", medium.Msg.ID, 1, "")); a.Accepted == nil || !*a.Accepted {
		t.Fatalf("decline %+v", a)
	}
	// A repeated call gets the first answer; no scope grant came of it.
	if a := ack(peerAnswer("p-6", low.Msg.ID, 0, "")); !*a.Accepted {
		t.Fatalf("repeat %+v", a)
	}
	if gs, _ := c.st.Grants(true, now()); len(gs) != 1 {
		t.Fatalf("grants %+v", gs)
	}
	// The owner's devices learn who decided.
	var closed bool
	for _, q := range outbox(t, c, phoneAID) {
		if q.Msg.Kind == contract.KindClose && q.Msg.ReplyTo == low.Msg.ID && q.Msg.Close.By == "Alice" {
			closed = true
		}
	}
	if !closed {
		t.Fatal("the phone was not told who decided")
	}
	// Without the permission answer, nothing is decided.
	c.RevokeGrant(g.ID)
	grant(t, c, MayView)
	other, _ := c.CreateAsk(AskRequest{Text: "Read more", Risk: 0, Category: "read", Thread: "claude:shared"})
	if a := ack(peerAnswer("p-8", other.Msg.ID, 0, "")); *a.Accepted || a.Reason != contract.ReasonNotOwner {
		t.Fatalf("without answer: %+v", a)
	}
	_ = raw
}

func TestPeerMessagesAndTasks(t *testing.T) {
	c := newCore(t)
	group(t, c)
	withAllowList(t, c)
	g := grant(t, c, MayMessage, MaySubmit)
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:shared", Agent: "Claude Code", App: "claude-code", Title: "Refactor", SourceRef: "s"})
	private, _, _ := c.StartTask(TaskRequest{Thread: "claude:private", Agent: "Claude Code", App: "claude-code", Title: "Taxes", SourceRef: "p"})
	text := func(id, reply, s string) contract.Message {
		return contract.Message{ID: id, Kind: contract.KindText, At: now(), ReplyTo: reply, Text: s}
	}
	recv := func(m contract.Message) contract.Ack {
		t.Helper()
		a, err := c.Receive(peerAID, m, nil)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := recv(text("pm-1", task.ID, "Please also rename the package.")); a.Task != "input" {
		t.Fatalf("text %+v", a)
	}
	ins, _ := c.st.Inputs(task.ID)
	if len(ins) != 1 || !ins[0].Peer || ins[0].FromName != "Alice" {
		t.Fatalf("inputs %+v", ins)
	}
	if got := InputText(ins[0]); !strings.HasPrefix(got, "Message from Alice, a collaborator, not the owner.") || !strings.HasSuffix(got, "rename the package.") {
		t.Fatalf("the agent reads %q", got)
	}
	// The owner's phone sees it, labelled; the card does not.
	var seen bool
	for _, q := range outbox(t, c, phoneAID) {
		if q.Msg.ID == "pm-1" && q.Msg.Text == "Alice (collaborator): Please also rename the package." {
			seen = true
		}
	}
	if !seen {
		t.Fatal("the owner's phone did not see the collaborator's text")
	}
	for _, x := range []struct {
		name string
		m    contract.Message
		want string
	}{
		{"another thread", text("pm-2", private.ID, "Show me"), contract.ReasonNotOwner},
		{"unknown task", text("pm-3", "t-nothing", "Hello"), contract.ReasonUnknown},
		{"no transcript", contract.Message{ID: "pm-4", Kind: contract.KindVoice, At: now(), ReplyTo: task.ID}, contract.ReasonNoTranscript},
		{"a task elsewhere", contract.Message{ID: "pm-5", Kind: contract.KindTask, At: now(), Thread: "claude:private", Text: "Do it"}, contract.ReasonNotOwner},
		{"a task without thread", contract.Message{ID: "pm-6", Kind: contract.KindTask, At: now(), Text: "Do it"}, contract.ReasonNotOwner},
		{"cancel the owner's task", contract.Message{ID: "pm-7", Kind: contract.KindTask, At: now(), ReplyTo: task.ID, Task: &contract.Task{Op: "cancel"}}, contract.ReasonNotOwner},
		{"cancel an unknown task", contract.Message{ID: "pm-8", Kind: contract.KindTask, At: now(), ReplyTo: "t-x", Task: &contract.Task{Op: "cancel"}}, contract.ReasonUnknown},
	} {
		if a := recv(x.m); a.Task != "refused" || a.Reason != x.want {
			t.Errorf("%s: %+v, want %s", x.name, a, x.want)
		}
	}
	// A refused call is filed under the collaborator, not the thread it named.
	if m, ok, _ := c.st.MessageByID("pm-5"); !ok || m.Msg.Thread != "peer:"+peerAID[len(peerAID)-8:] {
		t.Fatalf("filed %+v", m.Msg)
	}
	// A new task, and cancelling it.
	if a := recv(contract.Message{ID: "pm-9", Kind: contract.KindTask, At: now(), Thread: "claude:shared", Text: "Add a test for the parser\nwith fixtures"}); a.Task != "accepted" {
		t.Fatalf("task %+v", a)
	}
	nt, _, _ := c.st.Task("pm-9")
	if nt.Source != "peer" || nt.From != peerAID || nt.Title != "Add a test for the parser" || nt.Origin != "Alice (collaborator)" ||
		!strings.HasPrefix(nt.Text, "Message from Alice, a collaborator") {
		t.Fatalf("stored %+v", nt)
	}
	if a := recv(contract.Message{ID: "pm-10", Kind: contract.KindTask, At: now(), ReplyTo: "pm-9", Task: &contract.Task{Op: "cancel"}}); a.Task != "cancelled" {
		t.Fatalf("cancel %+v", a)
	}
	// After the task ends, a text to it is refused.
	c.Finish(task.ID, "done", "Done.", "")
	if a := recv(text("pm-11", task.ID, "One more thing")); a.Task != "refused" || a.Reason != contract.ReasonTaskEnded {
		t.Fatalf("ended %+v", a)
	}
	// Without message and submit, the same calls are refused.
	c.RevokeGrant(g.ID)
	grant(t, c, MayView)
	t2, _, _ := c.StartTask(TaskRequest{Thread: "claude:shared", Title: "Another", SourceRef: "s2"})
	if a := recv(text("pm-12", t2.ID, "Hi")); a.Reason != contract.ReasonNotOwner {
		t.Fatalf("without message %+v", a)
	}
	if a := recv(contract.Message{ID: "pm-13", Kind: contract.KindTask, At: now(), Thread: "claude:shared", Text: "Do it"}); a.Reason != contract.ReasonNotOwner {
		t.Fatalf("without submit %+v", a)
	}
	// A person-to-person text without a task is a friend's message.
	if a := recv(text("pm-14", "", "Hello there")); a.Task != "" || a.Reason != "" {
		t.Fatalf("friend's text %+v", a)
	}
	// Scheduled follow-ups read collaborator texts marked as such.
	c.st.AddInput(store.Input{TaskID: t2.ID, MsgID: "x", Text: "hi", FromName: "Alice", Peer: true})
	if in, _ := c.TaskInput(t2.ID); len(in) != 1 || !strings.HasPrefix(in[0], "Message from Alice, a collaborator") {
		t.Fatalf("task input %v", in)
	}
}

func TestPeerQueriesAndFanout(t *testing.T) {
	c := newCore(t)
	group(t, c)
	withAllowList(t, c)
	if _, err := c.Query(peerAID, QueryArgs{Op: "tasks"}); code(err) != contract.ReasonNotOwner {
		t.Fatalf("before a grant: %v", err)
	}
	g := grant(t, c, MayAnswer)
	if _, err := c.Query(peerAID, QueryArgs{Op: "tasks"}); code(err) != contract.ReasonNotOwner {
		t.Fatalf("without view: %v", err)
	}
	c.RevokeGrant(g.ID)
	grant(t, c, MayView)
	shared, _, _ := c.StartTask(TaskRequest{Thread: "claude:shared", Agent: "Claude Code", App: "claude-code", Title: "Refactor", SourceRef: "s"})
	private, _, _ := c.StartTask(TaskRequest{Thread: "claude:private", Agent: "Claude Code", App: "claude-code", Title: "Taxes", SourceRef: "p"})
	c.TaskStatus(shared.ID, contract.Status{Ev: contract.EvMilestone, Step: "Parse", N: 1, Of: 2})
	c.Say(shared.ID, "Parsing works.", nil)
	c.Say(private.ID, "Private note.", nil)
	c.Receive(phoneAID, contract.Message{ID: "m-own", Kind: contract.KindText, At: now(), ReplyTo: shared.ID, Text: "The owner's own words"}, nil)
	ask, _ := c.CreateAsk(AskRequest{Text: "Read", Risk: 0, Category: "read", Thread: "claude:shared", TaskID: shared.ID})
	c.Finish(shared.ID, "done", "Refactored.", "")
	c.Finish(private.ID, "done", "Filed.", "")
	// Fan-out: statuses, the agent's text and the result of its thread;
	// no request (no answer permission), nothing of the owner's or of
	// another thread, and no device names.
	var got []string
	for _, q := range outbox(t, c, peerAID) {
		if q.Msg.Thread != "claude:shared" || q.Msg.ID == "m-own" || q.Msg.ID == ask.Msg.ID {
			t.Errorf("sent to the collaborator %+v", q.Msg)
		}
		if q.Msg.Task != nil && q.Msg.Task.From != "" {
			t.Errorf("a device name reached the collaborator %+v", q.Msg.Task)
		}
		got = append(got, q.Msg.Kind)
	}
	// (The start and the milestone still waiting were withdrawn by the
	// result, as for every receiver.)
	if strings.Join(got, ",") != "text,status,result" {
		t.Fatalf("fan-out %v", got)
	}
	// Queries see the granted thread only.
	out, err := c.Query(peerAID, QueryArgs{Op: "tasks", State: "all"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), shared.ID) || strings.Contains(string(b), private.ID) {
		t.Fatalf("tasks %s", b)
	}
	if _, err := c.Query(peerAID, QueryArgs{Op: "task", ID: private.ID}); code(err) != contract.ReasonUnknown {
		t.Fatalf("another thread's task: %v", err)
	}
	td, err := c.Query(peerAID, QueryArgs{Op: "task", ID: shared.ID})
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(td)
	if strings.Contains(string(b), "The owner's own words") || strings.Contains(string(b), phoneAID) || !strings.Contains(string(b), "Parsing works.") {
		t.Fatalf("task %s", b)
	}
	if _, err := c.Query(peerAID, QueryArgs{Op: "messages", Thread: "claude:private"}); code(err) != contract.ReasonNotOwner {
		t.Fatalf("messages elsewhere: %v", err)
	}
	for _, op := range []string{"agents", "devices", "get", "sync", "hello"} {
		if _, err := c.Query(peerAID, QueryArgs{Op: op}); code(err) != contract.ReasonNotOwner {
			t.Errorf("op %s: %v", op, err)
		}
	}
	if _, err := c.Query(otherAID, QueryArgs{Op: "tasks"}); code(err) != contract.ReasonNotOwner {
		t.Fatalf("a stranger: %v", err)
	}
}
