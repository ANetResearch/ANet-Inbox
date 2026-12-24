package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	peerUpAID = "bafyrei" + "ffffffffffffffffffffffffffffffffffffffffffffffffffff"
	memberAID = "bafyrei" + "gggggggggggggggggggggggggggggggggggggggggggggggggggg"
)

// knownInfo records what the upstream upAID declared, as its answer to
// hello would.
func knownInfo(c *Core, version string, feats ...string) {
	c.recordUpstreamInfo(upAID, UpstreamInfo{Name: "Server", Contract: version, Features: feats})
}

// TestRunOnComputers: which computers Run on reaches, and the refusals
// made here before anything is sent.
func TestRunOnComputers(t *testing.T) {
	c := newCore(t)
	ctx := context.Background()
	c.AddUpstream(upAID, "Server", false)
	c.AddUpstream(peerUpAID, "Li Wei", true)
	addDevice(t, c, memberAID, contract.DeviceDesktop, "Laptop", "ask", "task")

	for name, want := range map[string]string{
		"Nowhere":  "unknown_computer",
		"Li Wei":   contract.ReasonNotOwner,
		peerUpAID:  contract.ReasonNotOwner,
		"Laptop":   "not_supported", // it joined this Inbox
		memberAID:  "not_supported",
		"":         "unknown_computer",
		"  Server": "", // found; nothing is known of it and it cannot be asked
	} {
		_, err := c.ComputerProjects(ctx, name)
		if want == "" {
			if code(err) != "unreachable" && code(err) != "timeout" {
				t.Errorf("%q: %v", name, err)
			}
			continue
		}
		if code(err) != want {
			t.Errorf("%q: %v, want %s", name, err, want)
		}
	}
	knownInfo(c, "1.3", contract.InboxFeatures...)
	for name, r := range map[string]ComputerTaskRequest{
		"bad_text":    {Computer: "Server", Text: "  "},
		"bad_project": {Computer: "Server", Text: "x", Project: "/home/u"},
		"bad_role":    {Computer: "Server", Text: "x", Role: "a b"},
		"too_large":   {Computer: "Server", Text: strings.Repeat("<", 4000)},
	} {
		if _, err := c.StartOnComputer(ctx, r); code(err) != name {
			t.Errorf("%s: %v", name, err)
		}
	}
	if ds, _ := c.st.DeliveriesTo(upAID); len(ds) != 0 {
		t.Fatalf("refused here, yet queued: %+v", ds)
	}
}

// TestRunOnOlderComputer: a computer of contract 1.2, or one without
// start, answers not_supported; it is asked again after ten minutes.
func TestRunOnOlderComputer(t *testing.T) {
	c := newCore(t)
	ctx := context.Background()
	c.AddUpstream(upAID, "Server", false)
	knownInfo(c, "1.2", "ask", "task", "session")
	if _, err := c.ComputerProjects(ctx, "Server"); code(err) != "not_supported" || !strings.Contains(err.Error(), "1.2") {
		t.Fatalf("projects of 1.2: %v", err)
	}
	if _, err := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: upAID, Text: "Build it"}); code(err) != "not_supported" {
		t.Fatalf("start on 1.2: %v", err)
	}
	knownInfo(c, "1.3", "ask", "task")
	if _, err := c.ComputerProjects(ctx, "Server"); code(err) != "not_supported" {
		t.Fatalf("1.3 without start: %v", err)
	}
	if ds, _ := c.st.DeliveriesTo(upAID); len(ds) != 0 {
		t.Fatalf("queued for an older computer: %+v", ds)
	}
	// Ten minutes later the computer is asked again (here it cannot be
	// reached, which is reported as such).
	info, _ := c.cachedUpstreamInfo(upAID)
	info.At -= infoRecheck + 1
	b, _ := json.Marshal(info)
	c.st.Set(upstreamInfoKey(upAID), string(b))
	if _, err := c.ComputerProjects(ctx, "Server"); code(err) != "unreachable" && code(err) != "timeout" {
		t.Fatalf("asked again: %v", err)
	}
	// Removing the computer forgets what it declared.
	c.RemoveUpstream(upAID)
	if _, ok := c.cachedUpstreamInfo(upAID); ok {
		t.Fatal("kept after removal")
	}
}

// TestRunOnQueued: a computer that does not answer gets the task through
// the outbox, under the same id; its later refusal ends the task as known
// here, and its acceptance leaves it waiting.
func TestRunOnQueued(t *testing.T) {
	c := newCore(t)
	ctx := context.Background()
	c.AddUpstream(upAID, "Server", false)
	knownInfo(c, "1.3", contract.InboxFeatures...)
	out, err := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: "Server", Text: "Fix the broken link\nOn the home page", Project: "p-web", Title: "Broken link"})
	if err != nil || out.State != "queued" || out.Computer.AID != upAID || !strings.HasPrefix(out.ID, "m-") {
		t.Fatalf("start %+v %v", out, err)
	}
	ds, _ := c.st.DeliveriesTo(upAID)
	if len(ds) != 1 || ds[0].MsgID != out.ID || ds[0].Kind != contract.KindTask {
		t.Fatalf("outbox %+v", ds)
	}
	var m contract.Message
	json.Unmarshal(ds[0].Body, &m)
	if m.Task == nil || m.Task.Op != contract.OpNew || m.Task.Project != "p-web" || m.Task.Title != "Broken link" || m.Text != "Fix the broken link\nOn the home page" {
		t.Fatalf("message %+v", m)
	}
	rt, ok, _ := c.st.RemoteTask(upAID, out.ID)
	if !ok || rt.State != "queued" || rt.Title != "Broken link" {
		t.Fatalf("mirror %+v", rt)
	}
	ts, _ := c.UpstreamTasks(upAID, "open", 0, 0)
	if len(ts) != 1 || ts[0].ID != out.ID {
		t.Fatalf("listed %+v", ts)
	}

	// The computer refuses the project later.
	ack, _ := json.Marshal(contract.Ack{ID: out.ID, State: "delivered", Task: "refused", Reason: contract.ReasonUnknownProject})
	c.settleUpstream(ds[0], ack, "")
	rt, _, _ = c.st.RemoteTask(upAID, out.ID)
	if rt.State != "failed" || rt.Result != "The project is not available on Server." {
		t.Fatalf("after the refusal %+v", rt)
	}
	if r, _, _ := c.st.Remote(upAID, out.ID); r.State != "refused" {
		t.Fatalf("sent message %+v", r)
	}

	// Another one is accepted later: it stays as the computer reports it.
	out2, _ := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: "Server", Text: "Update the notes"})
	ack, _ = json.Marshal(contract.Ack{ID: out2.ID, State: "delivered", Task: "accepted", TaskID: out2.ID})
	c.settleUpstream(store.Delivery{Device: upAID, MsgID: out2.ID, Kind: contract.KindTask, Ref: out2.ID}, ack, "")
	if rt, _, _ := c.st.RemoteTask(upAID, out2.ID); rt.State != "queued" || rt.Title != "Update the notes" {
		t.Fatalf("accepted later %+v", rt)
	}
	// A third one is never delivered.
	out3, _ := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: "Server", Text: "Tidy up"})
	c.settleUpstream(store.Delivery{Device: upAID, MsgID: out3.ID, Kind: contract.KindTask, Ref: out3.ID}, nil, "connection refused")
	if rt, _, _ := c.st.RemoteTask(upAID, out3.ID); rt.State != "failed" || rt.Result != "The task did not reach Server: the computer is not responding." {
		t.Fatalf("undelivered %+v", rt)
	}
	// A fourth one fails for good with a node's reason: its code is kept.
	out4, _ := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: "Server", Text: "Deploy"})
	c.settleUpstream(store.Delivery{Device: upAID, MsgID: out4.ID, Kind: contract.KindTask, Ref: out4.ID}, nil, "capability_not_public")
	if again, _ := c.StartOnComputer(ctx, ComputerTaskRequest{ID: out4.ID, Computer: "Server", Text: "Deploy"}); again.State != "refused" || again.Reason != "capability_not_public" {
		t.Fatalf("kept code %+v", again)
	}
}

// TestStartWithTitle: a task started with a title (from another of the
// owner's computers) keeps it; without one, the text's first line.
func TestStartWithTitle(t *testing.T) {
	c := newCore(t)
	addDevice(t, c, memberAID, contract.DeviceDesktop, "Laptop", "ask", "task")
	m := newTaskMsg("n-t1", "Fix the broken link\nOn the home page", "", "")
	m.Task.Title = "Broken link"
	if ack, _ := c.Receive(memberAID, m, nil); ack.Task != "accepted" {
		t.Fatalf("start %+v", ack)
	}
	if tk := mustTask(t, c, "n-t1"); tk.Title != "Broken link" || tk.Origin != "Laptop" {
		t.Fatalf("task %+v", tk)
	}
	if ack, _ := c.Receive(memberAID, newTaskMsg("n-t2", "Update the notes\nand the index", "", ""), nil); ack.Task != "accepted" {
		t.Fatalf("start %+v", ack)
	}
	if tk := mustTask(t, c, "n-t2"); tk.Title != "Update the notes" {
		t.Fatalf("task %+v", tk)
	}
}

// TestRunOnNames: the owner's computers are found before a collaborator's
// of the same name; a name two of the owner's computers have is refused as
// ambiguous, and each is still found by its AID.
func TestRunOnNames(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Server", false)
	c.AddUpstream(peerUpAID, "Server", true)
	if x, err := c.runOnComputer("server"); err != nil || x.AID != upAID {
		t.Fatalf("owner's Server: %+v %v", x, err)
	}
	if _, err := c.runOnComputer(peerUpAID); code(err) != contract.ReasonNotOwner {
		t.Fatalf("collaborator's by AID: %v", err)
	}
	addDevice(t, c, memberAID, contract.DeviceDesktop, "Server", "ask", "task")
	if _, err := c.runOnComputer("Server"); code(err) != "ambiguous_computer" {
		t.Fatalf("two of the owner's computers: %v", err)
	}
	if x, err := c.runOnComputer(upAID); err != nil || x.AID != upAID {
		t.Fatalf("by AID: %+v %v", x, err)
	}
	if _, err := c.runOnComputer(memberAID); code(err) != "not_supported" {
		t.Fatalf("member by AID: %v", err)
	}
}

// TestRunOnRepeat: a start repeated with the caller's id starts nothing
// new and gives the outcome known here; a caller that has left gets
// nothing sent; an id of another message is refused.
func TestRunOnRepeat(t *testing.T) {
	c := newCore(t)
	ctx := context.Background()
	c.AddUpstream(upAID, "Server", false)
	knownInfo(c, "1.3", contract.InboxFeatures...)
	r := ComputerTaskRequest{ID: "r-1", Computer: "Server", Text: "Build the site", Project: "p-web"}
	out, err := c.StartOnComputer(ctx, r)
	if err != nil || out.State != "queued" || out.ID != "r-1" || strings.Contains(out.Message, "a2a") || strings.Contains(out.Message, "modules") {
		t.Fatalf("start %+v %v", out, err)
	}
	again, err := c.StartOnComputer(ctx, r)
	if err != nil || again.State != "queued" || again.ID != "r-1" {
		t.Fatalf("repeated %+v %v", again, err)
	}
	if ds, _ := c.st.DeliveriesTo(upAID); len(ds) != 1 {
		t.Fatalf("outbox %+v", ds)
	}
	ack, _ := json.Marshal(contract.Ack{ID: "r-1", State: "delivered", Task: "accepted", TaskID: "r-1"})
	c.settleUpstream(store.Delivery{Device: upAID, MsgID: "r-1", Kind: contract.KindTask, Ref: "r-1"}, ack, "")
	if again, _ = c.StartOnComputer(ctx, r); again.State != "accepted" {
		t.Fatalf("after acceptance %+v", again)
	}
	if _, err := c.StartOnComputer(ctx, ComputerTaskRequest{ID: "not a token", Computer: "Server", Text: "x"}); code(err) != "bad_id" {
		t.Fatalf("bad id: %v", err)
	}
	c.st.PutRemote(upAID, contract.Message{ID: "n-9", Kind: contract.KindText, At: now(), Text: "hi"}, "new")
	if _, err := c.StartOnComputer(ctx, ComputerTaskRequest{ID: "n-9", Computer: "Server", Text: "x"}); code(err) != "bad_id" {
		t.Fatalf("id of another message: %v", err)
	}

	// The caller left before the task was sent: nothing is recorded or sent.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.StartOnComputer(gone, ComputerTaskRequest{ID: "r-2", Computer: "Server", Text: "Deploy"}); code(err) != "cancelled" {
		t.Fatalf("cancelled: %v", err)
	}
	if _, ok, _ := c.st.Remote(upAID, "r-2"); ok {
		t.Fatal("a cancelled start was recorded")
	}
	if _, ok, _ := c.st.RemoteTask(upAID, "r-2"); ok {
		t.Fatal("a cancelled start was mirrored")
	}
	if ds, _ := c.st.DeliveriesTo(upAID); len(ds) != 1 {
		t.Fatalf("a cancelled start was queued: %+v", ds)
	}
}

// a2aFake makes the node of c answer every capability call with answer.
func a2aFake(t *testing.T, c *Core, answer func(w http.ResponseWriter)) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		answer(w)
	}))
	t.Cleanup(srv.Close)
	for rel, v := range map[string]string{"modules/a2a/a2a_addr.txt": strings.TrimPrefix(srv.URL, "http://"), "modules/a2a/a2a_token.txt": "t"} {
		p := filepath.Join(c.node.DataDir, rel)
		os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestRunOnPermanent: a call refused for good, by the node (an error that
// repeating cannot help) or with a permanent reason, is a refusal with its
// code, not a queued start; bad_task (a computer downgraded within the
// hour) makes the computer be asked again.
func TestRunOnPermanent(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, want string
		answer     string
	}{
		{"node error", "capability_not_public", `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"capability_not_public"}}`},
		{"invalid params", "refused", `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"params"}}`},
		{"refused call", "not_allowed", `{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"t1","status":{"state":"TASK_STATE_FAILED"},"metadata":{"anet.reason":"not_allowed"}}}}`},
		{"downgraded", "bad_task", `{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"t1","status":{"state":"TASK_STATE_FAILED"},"metadata":{"anet.reason":"bad_task"}}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCore(t)
			c.AddUpstream(upAID, "Server", false)
			knownInfo(c, "1.3", contract.InboxFeatures...)
			a2aFake(t, c, func(w http.ResponseWriter) { w.Write([]byte(tc.answer)) })
			out, err := c.StartOnComputer(ctx, ComputerTaskRequest{Computer: "Server", Text: "Deploy"})
			if err != nil || out.State != "refused" || out.Reason != tc.want {
				t.Fatalf("start %+v %v", out, err)
			}
			if ds, _ := c.st.DeliveriesTo(upAID); len(ds) != 0 {
				t.Fatalf("queued %+v", ds)
			}
			rt, _, _ := c.st.RemoteTask(upAID, out.ID)
			if rt.State != "failed" || strings.Contains(rt.Result, tc.want) {
				t.Fatalf("mirror %+v", rt)
			}
			_, kept := c.cachedUpstreamInfo(upAID)
			if kept == (tc.want == "bad_task") {
				t.Fatalf("record kept: %v", kept)
			}
		})
	}
}

// TestRunOnTwoWay: when two of the owner's computers each joined the
// other's Inbox, the caller is both an upstream and a desktop here; a task
// started there (task.op "new") is taken from the desktop, and a
// delegation still from the upstream.
func TestRunOnTwoWay(t *testing.T) {
	c := newCore(t)
	c.AddUpstream(upAID, "Mac", false)
	addDevice(t, c, upAID, contract.DeviceDesktop, "Mac", "ask", "task", contract.FeatStart)
	m := newTaskMsg("n-w1", "Fix the link", "", "")
	m.Task.Title = "Link"
	ack, err := c.Receive(upAID, m, nil)
	if err != nil || ack.Task != "accepted" {
		t.Fatalf("start from the Mac %+v %v", ack, err)
	}
	if tk := mustTask(t, c, "n-w1"); tk.Origin != "Mac" || tk.Title != "Link" {
		t.Fatalf("task %+v", tk)
	}
	// The same message again gets the first answer.
	if ack, _ := c.Receive(upAID, m, nil); ack.Task != "accepted" {
		t.Fatalf("repeated %+v", ack)
	}
	// A project not listed here: refused as for any desktop.
	if ack, _ := c.Receive(upAID, newTaskMsg("n-w2", "x", "p-none", ""), nil); ack.Task != "refused" || ack.Reason != contract.ReasonUnknownProject {
		t.Fatalf("unknown project %+v", ack)
	}
	// The desktop cancels it.
	cm := contract.Message{ID: "n-w3", Kind: contract.KindTask, At: now(), ReplyTo: "n-w1", Task: &contract.Task{Op: contract.OpCancel}}
	if ack, _ := c.Receive(upAID, cm, nil); ack.Task != "cancelled" {
		t.Fatalf("cancel %+v", ack)
	}
	// A collaborator's Inbox is never taken as a desktop.
	if c.asOwnerDevice(store.Upstream{AID: upAID, Peer: true}, m) {
		t.Fatal("a peer upstream taken as a desktop")
	}
	// Without the desktop record, op "new" from the upstream is refused.
	c.st.RemoveDevice(upAID)
	if ack, _ := c.Receive(upAID, newTaskMsg("n-w4", "x", "", ""), nil); ack.Task != "refused" || ack.Reason != contract.ReasonNotOwner {
		t.Fatalf("upstream only %+v", ack)
	}
}
