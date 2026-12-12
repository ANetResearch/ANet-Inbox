// Package loopback runs two Inboxes, a card and a phone against a fake
// anet network in one process: every call between them goes through the
// same node client, service handlers and queues as in production, with
// temporary directories and loopback sockets only.
package loopback

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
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
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/service"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

func aid(c byte) string { return "bafyrei" + strings.Repeat(string(c), 52) }

var (
	studioAID = aid('a') // the owner's Inbox
	macAID    = aid('b') // a second Inbox, a 1.0 member of the owner's group
	cardAID   = aid('c')
	phoneAID  = aid('e')
)

func secret() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// network routes capability calls between the fake nodes' identities.
type network struct {
	mu        sync.Mutex
	endpoints map[string]endpoint
	received  map[string][]json.RawMessage // by target AID: message.send/1 arguments
}

type endpoint struct {
	handler http.Handler
	token   string
}

func (n *network) add(aid string, h http.Handler, token string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.endpoints[aid] = endpoint{h, token}
}

func (n *network) bodies(aid string) []json.RawMessage {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]json.RawMessage(nil), n.received[aid]...)
}

// call delivers a capability call from caller to target as the daemon
// does: the service route of the capability, the bearer token only the
// daemon holds, and the caller's verified AID.
func (n *network) call(caller, target, capability string, args json.RawMessage) (int, []byte) {
	n.mu.Lock()
	ep, ok := n.endpoints[target]
	if ok && capability == contract.CapMessage {
		n.received[target] = append(n.received[target], args)
	}
	n.mu.Unlock()
	if !ok {
		return http.StatusNotFound, []byte(`{"error":"unknown_agent"}`)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/cap/"+capability, bytes.NewReader(args))
	req.Header.Set("Authorization", "Bearer "+ep.token)
	req.Header.Set("X-ANet-Caller", caller)
	rec := httptest.NewRecorder()
	ep.handler.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// fakeNode is the part of an anet daemon the Inbox uses: the loopback A2A
// interface and the control interface.
type fakeNode struct {
	self    string
	net     *network
	dir     string
	a2aTok  string
	ctlTok  string
	mu      sync.Mutex
	tasks   map[string]json.RawMessage
	allowed map[string]bool
}

func newNode(t *testing.T, self string, n *network) *fakeNode {
	f := &fakeNode{self: self, net: n, dir: t.TempDir(), a2aTok: secret(), ctlTok: secret(), tasks: map[string]json.RawMessage{}, allowed: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	write := func(rel, s string) {
		p := filepath.Join(f.dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.json", `{"control_addr":"`+addr+`"}`)
	write("control_token.txt", f.ctlTok)
	write("modules/a2a/a2a_addr.txt", addr)
	write("modules/a2a/a2a_token.txt", f.a2aTok)
	return f
}

func (f *fakeNode) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(r.URL.Path, "/a2a/v1/agents/") {
		if auth != "Bearer "+f.a2aTok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		target := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/a2a/v1/agents/"), "/jsonrpc")
		f.rpc(w, target, body)
		return
	}
	if auth != "Bearer "+f.ctlTok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req map[string]any
	json.Unmarshal(body, &req)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/status":
		json.NewEncoder(w).Encode(map[string]any{"aid": f.self, "version": "test"})
	case "/peers/list":
		var peers []map[string]string
		for a := range f.allowed {
			peers = append(peers, map[string]string{"aid": a})
		}
		json.NewEncoder(w).Encode(map[string]any{"peers": peers})
	case "/peers/allow":
		f.allowed[fmt.Sprint(req["aid"])] = true
		w.Write([]byte(`{}`))
	case "/peers/remove":
		delete(f.allowed, fmt.Sprint(req["aid"]))
		w.Write([]byte(`{}`))
	case "/inbound/policy":
		w.Write([]byte(`{"public_capabilities":[]}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeNode) rpc(w http.ResponseWriter, target string, body []byte) {
	var env struct {
		Method string `json:"method"`
		Params struct {
			ID      string `json:"id"`
			Message struct {
				MessageID string `json:"messageId"`
				Parts     []struct {
					Data struct {
						Skill string          `json:"skill"`
						Args  json.RawMessage `json:"args"`
					} `json:"data"`
				} `json:"parts"`
			} `json:"message"`
		} `json:"params"`
	}
	json.Unmarshal(body, &env)
	reply := func(result any) {
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
	}
	switch env.Method {
	case "GetTask":
		f.mu.Lock()
		task, ok := f.tasks[env.Params.ID]
		f.mu.Unlock()
		if !ok {
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 2, "error": map[string]any{"code": -32001, "message": "no task"}})
			return
		}
		reply(task)
	case "SendMessage":
		if len(env.Params.Message.Parts) == 0 {
			json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32602, "message": "no parts"}})
			return
		}
		p := env.Params.Message.Parts[0].Data
		code, out := f.net.call(f.self, target, p.Skill, p.Args)
		id := "task-" + secret()[:12]
		task := map[string]any{"id": id}
		if code == http.StatusOK {
			var data any
			json.Unmarshal(out, &data)
			task["status"] = map[string]any{"state": "TASK_STATE_COMPLETED"}
			task["artifacts"] = []any{map[string]any{"parts": []any{map[string]any{"data": data}}}}
		} else {
			var e struct {
				Error string `json:"error"`
			}
			json.Unmarshal(out, &e)
			task["status"] = map[string]any{"state": "TASK_STATE_FAILED"}
			task["metadata"] = map[string]any{"anet.reason": e.Error}
		}
		b, _ := json.Marshal(task)
		f.mu.Lock()
		f.tasks[id] = b
		f.mu.Unlock()
		reply(map[string]any{"task": json.RawMessage(b)})
	default:
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "no method"}})
	}
}

// inbox is one Inbox with its own identity, node and store.
type inbox struct {
	core  *core.Core
	node  *fakeNode
	token string
}

func newInbox(t *testing.T, ctx context.Context, n *network, self, name string) *inbox {
	dir := t.TempDir()
	lay := paths.Layout{Root: dir}
	if err := lay.Ensure(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fn := newNode(t, self, n)
	cfg := paths.Config{Name: name, Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}
	c := core.New(st, node.New(fn.dir), lay, cfg, self, func(f string, a ...any) { t.Logf(name+": "+f, a...) })
	// Midday, so that quiet hours do not apply.
	c.SetLocation(time.FixedZone("test", ((12-time.Now().UTC().Hour()+36)%24-12)*3600))
	c.Version = "test"
	ib := &inbox{core: c, node: fn, token: secret()}
	n.add(self, service.Handler(c, func() string { return ib.token }), ib.token)
	go c.Run(ctx)
	return ib
}

// fakeCard answers message.send/1 as today's card firmware does: it reads
// the named fields of contract 1.0 and acknowledges.
func fakeCard() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+service.RouteMessage, func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			ID string `json:"id"`
		}
		json.NewDecoder(r.Body).Decode(&m)
		json.NewEncoder(w).Encode(map[string]any{"id": m.ID, "state": "delivered"})
	})
	return mux
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// messagesTo decodes what a target received, in order.
func messagesTo(n *network, target string) []contract.Message {
	var out []contract.Message
	for _, b := range n.bodies(target) {
		var m contract.Message
		json.Unmarshal(b, &m)
		out = append(out, m)
	}
	return out
}

func find(ms []contract.Message, ok func(contract.Message) bool) (contract.Message, bool) {
	for _, m := range ms {
		if ok(m) {
			return m, true
		}
	}
	return contract.Message{}, false
}

// call is a device's capability call to an Inbox.
func call[T any](t *testing.T, n *network, caller, target, capability string, args any) T {
	t.Helper()
	b, _ := json.Marshal(args)
	code, out := n.call(caller, target, capability, b)
	var v T
	if code != http.StatusOK {
		t.Fatalf("%s from %s: %d %s", capability, caller, code, out)
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("%s: %v: %s", capability, err, out)
	}
	return v
}

// keys11 are fields that only contract 1.1 receivers read.
var keys11 = []string{`"ev"`, `"form"`, `"free"`, `"src"`, `"questions"`, `"title"`, `"host"`, `"pct"`, `"choices"`, `"values"`, `"via"`}

func TestLoopback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	studio := newInbox(t, ctx, n, studioAID, "Studio")
	mac := newInbox(t, ctx, n, macAID, "Mac")
	n.add(cardAID, fakeCard(), secret())
	n.add(phoneAID, fakeCard(), secret()) // the phone's node takes the wakes
	A := studio.core

	// The group: today's card, a phone, and the Mac's Inbox as a desktop
	// member of contract 1.0 (as ANet Local pairs a Mac).
	for _, d := range []contract.PairDevice{
		{AID: cardAID, Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}},
		{AID: phoneAID, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask"}, Contract: "1.1"},
		{AID: macAID, Kind: contract.DeviceDesktop, Name: "Mac", Features: []string{"ask", "result", "status"}},
	} {
		if _, err := A.AddDevice(d, "local"); err != nil {
			t.Fatal(err)
		}
	}
	if d, _, _ := A.Store().Device(phoneAID); d.Contract != "1.1" {
		t.Fatalf("the version declared at pairing was not kept: %+v", d)
	}
	if d, _, _ := A.Store().Device(macAID); d.Contract != "" {
		t.Fatalf("a member that declared no version: %+v", d)
	}
	if ok, _ := node.New(studio.node.dir).Allowed(cardAID); !ok {
		t.Fatal("the card is not on the node's allow list")
	}
	if err := mac.core.AddUpstream(studioAID, "Studio", false); err != nil {
		t.Fatal(err)
	}

	// The phone declares contract 1.1 and fetches its messages.
	lim := contract.DefaultLimits(contract.DevicePhone)
	hello := call[core.Hello](t, n, phoneAID, studioAID, contract.CapQuery, contract.Query{Op: "hello", Contract: "1.1",
		Features: []string{"ask", "result", "status", "read", "task", "question", "multi", "pull"}, Limits: &lim})
	if hello.Inbox.Contract != contract.Version || contract.Agreed(hello.Device.Contract, hello.Inbox.Contract) != "1.1" || !hello.Device.Has(contract.FeatPull) {
		t.Fatalf("hello %+v", hello)
	}

	// An agent task, and a question with suggestions.
	task, _, err := A.StartTask(core.TaskRequest{Thread: "claude:anet-card", Agent: "Claude Code", App: "claude-code", Title: "Prepare the 0.6 release", SourceRef: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := A.CreateAsk(core.AskRequest{Form: contract.FormQuestion, Text: "Which version?", Options: []string{"0.6.0", "0.5.1"}, Free: 40,
		TaskID: task.ID, Thread: task.Thread, Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card receives the question", func() bool {
		_, ok := find(messagesTo(n, cardAID), func(m contract.Message) bool { return m.ID == q.Msg.ID })
		return ok
	})
	cardAsk, _ := find(messagesTo(n, cardAID), func(m contract.Message) bool { return m.ID == q.Msg.ID })
	if cardAsk.Ask.Form != "" || len(cardAsk.Ask.Options) != 3 || cardAsk.Task != nil {
		t.Fatalf("the card's copy %+v", cardAsk.Ask)
	}
	eventually(t, "the Mac shows the question", func() bool {
		rs, _ := mac.core.Store().Remotes(true, []string{"waiting"}, 10)
		return len(rs) == 1 && rs[0].ID == q.Msg.ID
	})

	// The phone fetches it with the form and the task.
	sync1 := call[core.SyncReply](t, n, phoneAID, studioAID, contract.CapQuery, contract.Query{Op: "sync"})
	var phoneAsk contract.Message
	for _, raw := range sync1.Messages {
		var m contract.Message
		json.Unmarshal(raw, &m)
		if m.ID == q.Msg.ID {
			phoneAsk = m
		}
	}
	if phoneAsk.Ask == nil || phoneAsk.Ask.Form != contract.FormQuestion || phoneAsk.Task == nil || phoneAsk.Task.Title != "Prepare the 0.6 release" {
		t.Fatalf("the phone's copy %+v", phoneAsk)
	}

	// The card answers by index; the others are told it is closed.
	ack := call[contract.Ack](t, n, cardAID, studioAID, contract.CapMessage, contract.Message{ID: "card-ans-1", Kind: contract.KindAnswer, At: time.Now().Unix(),
		ReplyTo: q.Msg.ID, Answer: &contract.Answer{Choice: ptrInt(0)}})
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("card answer %+v", ack)
	}
	if a, _, _ := A.Store().Ask(q.Msg.ID); !equalValues(core.AnswerValues(a), [][]string{{"0.6.0"}}) {
		t.Fatalf("decided %+v", a)
	}
	eventually(t, "the Mac learns the question was answered", func() bool {
		r, ok, _ := mac.core.Store().Remote(studioAID, q.Msg.ID)
		return ok && r.State != "waiting"
	})
	sync2 := call[core.SyncReply](t, n, phoneAID, studioAID, contract.CapQuery, contract.Query{Op: "sync", Since: sync1.Cursor})
	if !containsKind(sync2.Messages, contract.KindClose) {
		t.Fatalf("the phone was not told: %s", sync2.Messages)
	}

	// An approval answered in the Mac's panel reaches the Studio.
	ap, err := A.CreateAsk(core.AskRequest{Text: "Bash: git tag v0.6.0", Risk: 1, Category: "exec", TaskID: task.ID, Thread: task.Thread})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Mac shows the approval", func() bool {
		_, ok, _ := mac.core.Store().Remote(studioAID, ap.Msg.ID)
		return ok
	})
	if _, err := mac.core.AnswerFromPanel(core.PanelAnswer{ID: ap.Msg.ID, Inbox: studioAID, Choice: ptrInt(0)}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the Studio decides the approval from the Mac", func() bool {
		a, _, _ := A.Store().Ask(ap.Msg.ID)
		return a.State == "allowed" && a.ByName == "Mac"
	})

	// Progress, and the agent's text, which the owner answers from the card.
	for i, step := range []string{"Bump the version", "Run the tests", "Build"} {
		A.TaskStatus(task.ID, contract.Status{Ev: contract.EvMilestone, Step: step, N: i + 1, Of: 3})
	}
	say, err := A.Say(task.ID, "Shall I push the tag?", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card receives the agent's text", func() bool {
		_, ok := find(messagesTo(n, cardAID), func(m contract.Message) bool { return m.ID == say })
		return ok
	})
	ack = call[contract.Ack](t, n, cardAID, studioAID, contract.CapMessage, contract.Message{ID: "card-txt-1", Kind: contract.KindText, At: time.Now().Unix(),
		ReplyTo: say, Text: "Yes, push it"})
	if ack.Task != "input" {
		t.Fatalf("reply %+v", ack)
	}
	in, err := A.WaitInbound(ctx, task.ID, time.Second)
	if err != nil || len(in.Inputs) != 1 || in.Inputs[0].Text != "Yes, push it" || in.Inputs[0].FromName != "Card" {
		t.Fatalf("inbound %+v %v", in, err)
	}
	if err := A.Finish(task.ID, "done", "Tagged and pushed v0.6.0.", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the card receives the result", func() bool {
		_, ok := find(messagesTo(n, cardAID), func(m contract.Message) bool {
			return m.Kind == contract.KindNotice && strings.HasPrefix(m.Text, "Done: ")
		})
		return ok
	})
	eventually(t, "the Mac receives the result", func() bool {
		_, ok := find(messagesTo(n, macAID), func(m contract.Message) bool { return m.Kind == contract.KindResult && m.ReplyTo == task.ID })
		return ok
	})
	sync3 := call[core.SyncReply](t, n, phoneAID, studioAID, contract.CapQuery, contract.Query{Op: "sync", Since: sync2.Cursor})
	if !containsKind(sync3.Messages, contract.KindResult) || !containsText(sync3.Messages, "Yes, push it") {
		t.Fatalf("the phone's later messages %s", sync3.Messages)
	}
	// Three milestones in a row reach the Mac as at most one: the start
	// was sent, and a desktop receives progress every 10 seconds at most,
	// the newest replacing what still waits; the result withdrew it.
	steps := 0
	for _, m := range messagesTo(n, macAID) {
		if m.Kind == contract.KindStatus && m.Status.Step != "" {
			steps++
		}
	}
	if steps > 1 {
		t.Fatalf("the Mac received %d milestones", steps)
	}

	// The Mac reads the Studio's tasks through its own node.
	raw, err := mac.core.QueryUpstream(ctx, studioAID, contract.Query{Op: "tasks", State: "all"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "Prepare the 0.6 release") {
		t.Fatalf("upstream tasks %s", raw)
	}

	// Compatibility: what the card and the 1.0 member received is
	// contract 1.0, and fits the card.
	for _, target := range []string{cardAID, macAID} {
		for _, b := range n.bodies(target) {
			for _, k := range keys11 {
				if bytes.Contains(b, []byte(k)) {
					t.Errorf("%s received a 1.1 field %s: %s", target[:12], k, b)
				}
			}
			var m contract.Message
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			if m.Task != nil && (m.Task.Title != "" || m.Task.App != "") {
				t.Errorf("%s received a task object: %s", target[:12], b)
			}
			if err := contract.Validate(&m); err != nil {
				t.Errorf("not valid: %v: %s", err, b)
			}
			if target == cardAID && m.Ask != nil {
				if !contract.Fits(m.Ask, contract.DefaultLimits(contract.DeviceCard)) {
					t.Errorf("does not fit the card: %s", b)
				}
			}
		}
	}
	// The phone that fetches its messages was called with wakes only: the
	// kind and a counter that grows, nothing else.
	wakes := n.bodies(phoneAID)
	if len(wakes) == 0 {
		t.Fatal("the phone that fetches was never woken")
	}
	for i, b := range wakes {
		if want := fmt.Sprintf(`{"kind":"wake","n":%d}`, i+1); string(b) != want {
			t.Fatalf("call %d to the phone: %s, want %s", i, b, want)
		}
	}
}

func ptrInt(i int) *int { return &i }

func equalValues(a, b [][]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func containsKind(ms []json.RawMessage, kind string) bool {
	for _, raw := range ms {
		var m contract.Message
		json.Unmarshal(raw, &m)
		if m.Kind == kind {
			return true
		}
	}
	return false
}

func containsText(ms []json.RawMessage, text string) bool {
	for _, raw := range ms {
		var m contract.Message
		json.Unmarshal(raw, &m)
		if m.Text == text {
			return true
		}
	}
	return false
}
