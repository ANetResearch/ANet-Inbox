package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

func newTaskMsg(id, text, project, role string) contract.Message {
	return contract.Message{ID: id, Kind: contract.KindTask, At: now(), Text: text, Task: &contract.Task{Op: contract.OpNew, Project: project, Role: role}}
}

func TestStartFromDevice(t *testing.T) {
	c := newCore(t)
	liveGroup(t, c)
	d := device(t, c, phone13AID)

	// Without ANet One: no projects; a task in the default folder goes to
	// the Inbox's agents; a project is refused.
	p, err := c.Projects(d)
	if err != nil || len(p.Projects) != 0 || p.App != "" {
		t.Fatalf("projects without ANet One %+v %v", p, err)
	}
	ack, _ := c.Receive(phone13AID, newTaskMsg("n-1", "Summarise the open issues", "", ""), nil)
	if ack.Task != "accepted" || ack.TaskID != "n-1" {
		t.Fatalf("new task %+v", ack)
	}
	if tk, ok, _ := c.NextTask(context.Background(), "", 0); !ok || tk.ID != "n-1" {
		t.Fatalf("the Inbox's agents did not get it: %+v", tk)
	}
	if ack, _ := c.Receive(phone13AID, newTaskMsg("n-2", "x", "p-web", ""), nil); ack.Reason != contract.ReasonUnknownProject {
		t.Fatalf("project without ANet One %+v", ack)
	}

	// With ANet One: the projects opened within 30 days and the folder
	// ANet Tasks, the latter first.
	c.OneRegister(OneHello{Version: "4.11.0"})
	err = c.SetOneProjects(OneProjects{
		Projects: []OneProject{
			{ID: "p-old", Name: "Archive", Opened: now() - 40*86400},
			{ID: "p-web", Name: "Website", Opened: now() - 3600},
			{ID: "p-tasks", Name: "ANet Tasks", Tasks: true},
			{ID: "p-api", Name: "  API   server ", Opened: now() - 60},
		},
		Roles: []contract.Role{{ID: "writer", Name: "Writer"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, _ = c.Projects(d)
	ids := []string{}
	for _, x := range p.Projects {
		ids = append(ids, x.ID)
	}
	if strings.Join(ids, ",") != "p-tasks,p-api,p-web" || p.Projects[1].Name != "API server" || p.App != contract.AppANetOne || len(p.Roles) != 1 {
		t.Fatalf("projects %+v", p)
	}
	raw, err := c.Query(phone13AID, contract.Query{Op: "projects"})
	if err != nil || len(raw.(contract.ProjectsReply).Projects) != 3 {
		t.Fatalf("query projects %+v %v", raw, err)
	}
	for name, m := range map[string]contract.Message{
		contract.ReasonUnknownProject: newTaskMsg("n-3", "x", "p-old", ""),
		contract.ReasonUnknownRole:    newTaskMsg("n-4", "x", "p-web", "lawyer"),
	} {
		if ack, _ := c.Receive(phone13AID, m, nil); ack.Task != "refused" || ack.Reason != name {
			t.Errorf("%s: %+v", name, ack)
		}
	}
	ack, _ = c.Receive(phone13AID, newTaskMsg("n-5", "Fix the broken link on the home page", "p-web", "writer"), nil)
	if ack.Task != "accepted" {
		t.Fatalf("project task %+v", ack)
	}
	// Repeated: accepted again, one task.
	if ack, _ := c.Receive(phone13AID, newTaskMsg("n-5", "Fix the broken link on the home page", "p-web", "writer"), nil); ack.Task != "accepted" {
		t.Fatalf("repeated %+v", ack)
	}
	// It goes to ANet One, not to the other agents.
	if tk, ok, _ := c.NextTask(context.Background(), "", 0); ok {
		t.Fatalf("the Inbox's agents took ANet One's task %+v", tk)
	}
	w, ok, err := c.NextWork(context.Background(), 0)
	if err != nil || !ok || w.ID != "n-5" || w.Kind != "new" || w.Project != "p-web" || w.Role != "writer" || w.From != "Phone 13" {
		t.Fatalf("work %+v %v %v", w, ok, err)
	}
	if _, ok, _ := c.NextWork(context.Background(), 0); ok {
		t.Fatal("the same work twice")
	}
	// ANet One links its session; the device then reads it by reference.
	s, err := c.LinkWork("n-5", OneRef{Workspace: "ws-1", Session: "sess-9"})
	if err != nil || s.Session == "" {
		t.Fatalf("link %+v %v", s, err)
	}
	if tk := mustTask(t, c, "n-5"); tk.Session != s.Session || tk.Ref != s.Ref {
		t.Fatalf("linked task %+v", tk)
	}
	// Cards, registrars and collaborators do not start work.
	if ack, _ := c.Receive(cardAID, newTaskMsg("n-6", "x", "", ""), nil); ack.Reason != contract.ReasonNotOwner {
		t.Fatalf("card %+v", ack)
	}
	if _, err := c.Projects(device(t, c, cardAID)); reason(err) != contract.ReasonNotOwner {
		t.Fatalf("card projects: %v", err)
	}
	// Bad publications.
	for name, p := range map[string]OneProjects{
		"duplicate": {Projects: []OneProject{{ID: "a", Name: "A"}, {ID: "a", Name: "B"}}},
		"no name":   {Projects: []OneProject{{ID: "a", Name: " "}}},
		"two tasks": {Projects: []OneProject{{ID: "a", Name: "A", Tasks: true}, {ID: "b", Name: "B", Tasks: true}}},
		"bad id":    {Projects: []OneProject{{ID: "/home/u", Name: "Home"}}},
	} {
		if err := c.SetOneProjects(p); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// ANet One leaves: its unclaimed tasks go to the other agents.
	c.Receive(phone13AID, newTaskMsg("n-7", "Draft the notes", "p-web", ""), nil)
	if n, err := c.OneUnregister(); err != nil || n != 1 {
		t.Fatalf("unregister %d %v", n, err)
	}
	if tk, ok, _ := c.NextTask(context.Background(), "", 0); !ok || tk.ID != "n-7" {
		t.Fatalf("after ANet One left %+v", tk)
	}
}

func TestCollaboratorsDoNotStartWork(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(macAID, "Colleague", true)
	ack, err := c.Receive(macAID, newTaskMsg("n-1", "x", "", ""), nil)
	if err != nil || ack.Reason != contract.ReasonNotOwner {
		t.Fatalf("collaborator %+v %v", ack, err)
	}
}

// ------------------------------------------------------------- delegation

func delegateMsg(id, brief string) contract.Message {
	yes := true
	return contract.Message{ID: id, Kind: contract.KindTask, At: now(), Text: "Check the figures", Thread: oneThread,
		Task: &contract.Task{Op: contract.OpDelegate, Title: "Check the figures", Brief: brief, Notify: &yes, ParentTitle: "Quarterly report",
			Parent: "t-report", Ref: upAID + "/" + contract.SessionPrefix + "abcdefgh234567ab"}}
}

func TestDelegationReceiver(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(upAID, "Server", false)

	// The switch is off by default.
	ack, err := c.Receive(upAID, delegateMsg("d-1", "Compare the figures with last quarter."), nil)
	if err != nil || ack.Task != "refused" || ack.Reason != contract.ReasonDelegationOff {
		t.Fatalf("switch off %+v %v", ack, err)
	}
	cs, _ := c.Computers()
	if len(cs) != 2 || cs[0].AID != upAID || cs[0].Accept || cs[1].AID != macAID {
		t.Fatalf("computers %+v", cs)
	}
	if _, err := c.SetAcceptWork("Server", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetAcceptWork("Elsewhere", true); reason(err) != "unknown_computer" {
		t.Fatalf("unknown computer: %v", err)
	}
	ack, _ = c.Receive(upAID, delegateMsg("d-1", "Compare the figures with last quarter."), nil)
	if ack.Task != "accepted" || ack.TaskID != "d-1" {
		t.Fatalf("accepted %+v", ack)
	}
	tk := mustTask(t, c, "d-1")
	if tk.Source != sourceDelegate || tk.Text != "Compare the figures with last quarter." || tk.ParentTitle != "Quarterly report" || !tk.Headless || tk.Origin != "Server" {
		t.Fatalf("task %+v", tk)
	}
	// The same delegation again: accepted, one task.
	if ack, _ := c.Receive(upAID, delegateMsg("d-1", "Compare the figures with last quarter."), nil); ack.Task != "accepted" {
		t.Fatalf("repeated %+v", ack)
	}
	// A request of the delegated task names both titles on the devices.
	a, err := c.CreateAsk(AskRequest{Text: "Include the forecast?", TaskID: "d-1", Type: contract.AskApproval})
	if err != nil {
		t.Fatal(err)
	}
	shown := false
	for _, q := range outbox(t, c, phoneAID) {
		if q.Msg.ID == a.Msg.ID {
			shown = q.Msg.Task != nil && q.Msg.Task.Title == "Check the figures"
		}
	}
	if !shown {
		t.Fatal("the request did not reach the phone with the task's title")
	}
	if tk := c.taskObject(mustTask(t, c, "d-1")); tk.ParentTitle != "Quarterly report" {
		t.Fatalf("task object %+v", tk)
	}
	// A delegated task does not delegate again.
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: "More", Parent: "d-1"}); reason(err) != contract.ReasonOneHop {
		t.Fatalf("second hop: %v", err)
	}
	// Progress and the result go back to the delegating computer.
	if err := c.TaskStatus("d-1", contract.Status{State: "running", Step: "Reading the sheets"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Finish("d-1", "done", "The figures match.", ""); err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, q := range outbox(t, c, upAID) {
		if q.Msg.ReplyTo == "d-1" {
			kinds = append(kinds, q.Msg.Kind)
			if q.Msg.Kind == contract.KindResult && (q.Msg.Text != "The figures match." || q.Msg.Result.State != "done") {
				t.Errorf("result %+v", q.Msg)
			}
		}
	}
	if !strings.Contains(strings.Join(kinds, ","), contract.KindResult) || !strings.Contains(strings.Join(kinds, ","), contract.KindStatus) {
		t.Fatalf("returned %v", kinds)
	}
	// At most eight open subtasks per computer.
	for i := range MaxOpenDelegated {
		id := "d-many-" + string(rune('a'+i))
		if ack, _ := c.Receive(upAID, delegateMsg(id, "Brief"), nil); ack.Task != "accepted" {
			t.Fatalf("%s %+v", id, ack)
		}
	}
	if ack, _ := c.Receive(upAID, delegateMsg("d-too-many", "Brief"), nil); ack.Reason != contract.ReasonTooMany {
		t.Fatalf("too many %+v", ack)
	}
	// The upstream cancels one.
	cancel := contract.Message{ID: "x-1", Kind: contract.KindTask, At: now(), ReplyTo: "d-many-a", Task: &contract.Task{Op: contract.OpCancel}}
	if ack, _ := c.Receive(upAID, cancel, nil); ack.Task != "cancelled" {
		t.Fatalf("cancel %+v", ack)
	}
	// A desktop of the group may delegate too; a collaborator may not.
	c.SetAcceptWork(macAID, true)
	if ack, _ := c.Receive(macAID, delegateMsg("d-mac", "Brief"), nil); ack.Task != "accepted" {
		t.Fatalf("desktop %+v", ack)
	}
	if ack, _ := c.Receive(phoneAID, delegateMsg("d-phone", "Brief"), nil); ack.Reason != contract.ReasonNotOwner {
		t.Fatalf("phone %+v", ack)
	}
	// A brief over 12 KiB is not a valid message.
	big := delegateMsg("d-big", strings.Repeat("b", contract.MaxBriefBytes+1))
	if err := contract.Validate(&big); err == nil {
		t.Fatal("a large brief validated")
	}
}

func TestDelegationSender(t *testing.T) {
	c := newCore(t)
	group(t, c)
	c.AddUpstream(upAID, "Server", false)
	if _, err := c.Delegate(DelegateRequest{Computer: "nowhere", Brief: "x"}); reason(err) != "unknown_computer" {
		t.Fatalf("unknown computer: %v", err)
	}
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: " "}); reason(err) != "bad_brief" {
		t.Fatalf("empty brief: %v", err)
	}
	if _, err := c.Delegate(DelegateRequest{Computer: upAID, Brief: strings.Repeat("b", contract.MaxBriefBytes+1)}); reason(err) != "too_large" {
		t.Fatalf("large brief: %v", err)
	}
	parent, _, _ := c.StartTask(TaskRequest{Title: "Quarterly report", App: contract.AppANetOne})
	no := false
	d, err := c.Delegate(DelegateRequest{ID: "d-1", Computer: "server", Title: "Check the figures", Brief: "Compare with last quarter. ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		Project: "p-fin", Parent: parent.ID, Notify: &no})
	if err != nil || d.State != "sent" || d.Target != upAID || d.Notify {
		t.Fatalf("delegate %+v %v", d, err)
	}
	q := outbox(t, c, upAID)
	if len(q) != 1 || q[0].Msg.Task == nil || q[0].Msg.Task.Op != contract.OpDelegate || q[0].Msg.Task.ParentTitle != "Quarterly report" ||
		strings.Contains(q[0].Msg.Task.Brief, "0123456789") || q[0].Msg.Task.Notify == nil || *q[0].Msg.Task.Notify {
		t.Fatalf("sent %+v", q)
	}
	// The same id again changes nothing.
	if d2, err := c.Delegate(DelegateRequest{ID: "d-1", Computer: upAID, Brief: "Other"}); err != nil || d2.Created != d.Created || len(outbox(t, c, upAID)) != 1 {
		t.Fatalf("repeated %+v %v", d2, err)
	}
	// The other computer accepts, reports, finishes.
	ack, _ := json.Marshal(contract.Ack{ID: "d-1", State: "delivered", Task: "accepted", TaskID: "d-1"})
	c.settleDelegation(q[0].Delivery, ack, "")
	if d, _ := c.Delegation("d-1"); d.State != "accepted" || d.RemoteTask != "d-1" {
		t.Fatalf("accepted %+v", d)
	}
	start := c.st.DelegationRev()
	go func() {
		time.Sleep(50 * time.Millisecond)
		c.Receive(upAID, contract.Message{ID: "r-1", Kind: contract.KindResult, At: now(), ReplyTo: "d-1", Text: "The figures match.", Result: &contract.Result{State: "done"}}, nil)
	}()
	r, err := c.WaitDelegations(context.Background(), start, 0, 5*time.Second)
	if err != nil || len(r.Delegations) != 1 || r.Delegations[0].State != "done" || r.Delegations[0].Result != "The figures match." || r.Rev <= start {
		t.Fatalf("result %+v %v", r, err)
	}
	// Only the computer delegated to reports on it.
	if c.delegationProgress(macAID, contract.Message{Kind: contract.KindResult, ReplyTo: "d-1", Result: &contract.Result{State: "failed"}}) {
		t.Fatal("another computer reported on the delegation")
	}
	// A refusal ends a delegation with the reason.
	d3, _ := c.Delegate(DelegateRequest{ID: "d-3", Computer: upAID, Brief: "x", Parent: parent.ID})
	ack, _ = json.Marshal(contract.Ack{ID: "d-3", State: "delivered", Task: "refused", Reason: contract.ReasonDelegationOff})
	c.settleDelegation(store.Delivery{Device: upAID, MsgID: "d-3", Kind: contract.KindTask}, ack, "")
	if d, _ := c.Delegation(d3.ID); d.State != "refused" || d.Reason != contract.ReasonDelegationOff {
		t.Fatalf("refused %+v", d)
	}
	// Unreachable for 24 hours: unstarted.
	d4, _ := c.Delegate(DelegateRequest{ID: "d-4", Computer: upAID, Brief: "x", Parent: parent.ID})
	c.settleDelegation(store.Delivery{Device: upAID, MsgID: "d-4", Kind: contract.KindTask}, nil, "the node is offline")
	if d, _ := c.Delegation(d4.ID); d.State != "sent" {
		t.Fatalf("a transient failure ended it %+v", d)
	}
	clock := store.Now
	later := now() + delegateGiveUp + 1
	store.Now = func() int64 { return later }
	c.expireDelegations()
	store.Now = clock
	if d, _ := c.Delegation(d4.ID); d.State != "unstarted" || d.Reason != "unreachable" {
		t.Fatalf("expired %+v", d)
	}
	for _, x := range outbox(t, c, upAID) {
		if x.MsgID == "d-4" && x.State == "pending" {
			t.Fatal("the expired delegation is still queued")
		}
	}
	// Cancelling an accepted delegation asks the other computer.
	d5, _ := c.Delegate(DelegateRequest{ID: "d-5", Computer: upAID, Brief: "x", Parent: parent.ID})
	ack, _ = json.Marshal(contract.Ack{ID: "d-5", State: "delivered", Task: "accepted", TaskID: "d-5"})
	c.settleDelegation(store.Delivery{Device: upAID, MsgID: "d-5", Kind: contract.KindTask}, ack, "")
	if _, err := c.CancelDelegation(d5.ID); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range outbox(t, c, upAID) {
		found = found || (x.Msg.ReplyTo == "d-5" && x.Msg.Task != nil && x.Msg.Task.Op == contract.OpCancel)
	}
	if !found {
		t.Fatal("no cancel sent")
	}
	if _, err := c.CancelDelegation("d-1"); reason(err) != contract.ReasonTaskEnded {
		t.Fatalf("cancel an ended delegation: %v", err)
	}
	// The parent's session counts the delegations as children.
	if got := c.children(store.Session{ID: "none"}); got != nil && (got.Working+got.Done+got.Failed+got.Waiting) != 0 {
		t.Fatalf("children of nothing %+v", got)
	}
}
