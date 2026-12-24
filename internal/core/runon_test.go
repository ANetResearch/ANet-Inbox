package core

import (
	"context"
	"encoding/json"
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
	if rt.State != "failed" || !strings.Contains(rt.Result, contract.ReasonUnknownProject) {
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
	if rt, _, _ := c.st.RemoteTask(upAID, out3.ID); rt.State != "failed" || !strings.Contains(rt.Result, "unreachable") {
		t.Fatalf("undelivered %+v", rt)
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
