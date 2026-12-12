package loopback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

var (
	localAID  = aid('l') // the owner's Inbox on the computer with ANet One
	remoteAID = aid('r') // an Inbox on another host, where Claude Code runs
)

func errCode(err error) string {
	var e *core.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// TestRemote runs the remote phase with three identities: the owner's local
// Inbox L, a remote Inbox R on another host's node, and a card paired with
// both (as the local core pairs the owner's cards with a remote Inbox).
func TestRemote(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	local := newInbox(t, ctx, n, localAID, "Mac")
	remote := newInbox(t, ctx, n, remoteAID, "Server")
	n.add(cardAID, fakeCard(), secret())
	L, R := local.core, remote.core
	R.Writer = true
	// Progress reaches desktops at once in this test.
	if _, err := R.PatchPolicy([]byte(`{"progress_every_s": {"desktop": 0}}`)); err != nil {
		t.Fatal(err)
	}

	// "Add a computer": R shows its pairing text; L joins with it as a
	// desktop of contract 1.1.
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	u, err := L.JoinUpstream(ctx, pt.String())
	if err != nil {
		t.Fatal(err)
	}
	if u.AID != remoteAID || u.Name != "Server" || u.Peer || !u.AllowedByUs {
		t.Fatalf("upstream %+v", u)
	}
	member, ok, _ := R.Store().Device(localAID)
	if !ok || member.Kind != contract.DeviceDesktop || member.Contract != "1.1" || !member.Has(contract.FeatQuestion) || !member.Has(contract.FeatTask) {
		t.Fatalf("L at R %+v", member)
	}
	if ok, _ := node.New(local.node.dir).Allowed(remoteAID); !ok {
		t.Fatal("R is not on L's allow list")
	}
	if ok, _ := node.New(remote.node.dir).Allowed(localAID); !ok {
		t.Fatal("L is not on R's allow list")
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err == nil {
		t.Fatal("a pairing text was used twice")
	}
	// The card, paired with both.
	for _, ib := range []*core.Core{L, R} {
		if _, err := ib.AddDevice(contract.PairDevice{AID: cardAID, Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}}, "registrar"); err != nil {
			t.Fatal(err)
		}
	}

	// A Claude Code task on R is mirrored to L with its progress and texts.
	task, _, err := R.StartTask(core.TaskRequest{Thread: "claude:anet-card", Agent: "Claude Code", App: "claude-code",
		Title: "Update the firmware version", SourceRef: "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	R.TaskStatus(task.ID, contract.Status{Ev: contract.EvMilestone, Step: "Run the host tests", N: 1, Of: 2})
	say, err := R.Say(task.ID, "The host tests pass. Bump the version now?", nil)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "L mirrors the task with its step and the agent's text", func() bool {
		td, err := L.UpstreamTask(remoteAID, task.ID)
		if err != nil || td.Task.Title != "Update the firmware version" || td.Task.App != "claude-code" || td.Task.Host != "Server" ||
			td.Task.Progress == nil || td.Task.Progress.Step != "Run the host tests" {
			return false
		}
		return slices.ContainsFunc(td.Messages, func(r store.Remote) bool { return r.ID == say })
	})
	ts, _ := L.UpstreamTasks("", "open", 0, 0)
	if len(ts) != 1 || ts[0].InboxName != "Server" || ts[0].State != "running" {
		t.Fatalf("L's task list %+v", ts)
	}

	// A question: the card answers it, at R, and the agent on R has the
	// answer; L learns that it was answered.
	q, err := R.CreateAsk(core.AskRequest{Form: contract.FormQuestion, Text: "Which version?", Options: []string{"0.6.0", "0.5.1"}, Free: 40,
		TaskID: task.ID, Thread: task.Thread, Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	decided := make(chan store.Ask, 1)
	go func() {
		a, _ := R.WaitAsk(ctx, q.Msg.ID)
		decided <- a
	}()
	eventually(t, "L shows the question with its form, and the task waits", func() bool {
		r, ok, _ := L.Store().Remote(remoteAID, q.Msg.ID)
		ts, _ := L.UpstreamTasks(remoteAID, "open", 0, 0)
		return ok && r.Msg.Ask.Form == contract.FormQuestion && r.TaskID == task.ID && len(ts) == 1 && ts[0].State == "waiting"
	})
	eventually(t, "the card receives the question from R", func() bool {
		_, ok := find(messagesTo(n, cardAID), func(m contract.Message) bool { return m.ID == q.Msg.ID })
		return ok
	})
	ack := call[contract.Ack](t, n, cardAID, remoteAID, contract.CapMessage, contract.Message{ID: "card-ans-1", Kind: contract.KindAnswer,
		At: time.Now().Unix(), ReplyTo: q.Msg.ID, Answer: &contract.Answer{Choice: ptrInt(0)}})
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("card answer %+v", ack)
	}
	select {
	case a := <-decided:
		if a.State != "chosen" || a.ByName != "Card" || !equalValues(core.AnswerValues(a), [][]string{{"0.6.0"}}) {
			t.Fatalf("the agent's answer %+v", a)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the agent on R did not get the answer")
	}
	eventually(t, "L learns the card answered, and the task runs again", func() bool {
		r, _, _ := L.Store().Remote(remoteAID, q.Msg.ID)
		ts, _ := L.UpstreamTasks(remoteAID, "open", 0, 0)
		return r.State == "closed" && strings.Contains(r.Verdict, "Card") && len(ts) == 1 && ts[0].State == "running"
	})

	// A multi-select answered at L, through its delivery queue to R.
	mq, err := R.CreateAsk(core.AskRequest{Form: contract.FormMulti, Text: "Which boards?", Options: []string{"B008", "AA74", "C001"},
		TaskID: task.ID, Thread: task.Thread, Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "L shows the multi-select", func() bool {
		r, ok, _ := L.Store().Remote(remoteAID, mq.Msg.ID)
		return ok && r.Msg.Ask.Form == contract.FormMulti
	})
	if _, err := L.AnswerFromPanel(core.PanelAnswer{ID: mq.Msg.ID, Inbox: remoteAID, Choices: []int{0, 3}}); errCode(err) != contract.ReasonBadValues {
		t.Fatalf("a bad multi-select answer: %v", err)
	}
	if _, err := L.AnswerFromPanel(core.PanelAnswer{ID: mq.Msg.ID, Inbox: remoteAID, Choices: []int{0, 1}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R decides the multi-select from L", func() bool {
		a, _, _ := R.Store().Ask(mq.Msg.ID)
		return a.State == "chosen" && a.ByName == "Mac" && len(a.Choices) == 2
	})
	eventually(t, "L shows it answered", func() bool {
		r, _, _ := L.Store().Remote(remoteAID, mq.Msg.ID)
		return r.State == "answered"
	})

	// The owner's message from L reaches the agent on R.
	sent, err := L.SendToUpstreamTask(remoteAID, task.ID, "Also update the release notes.")
	if err != nil {
		t.Fatal(err)
	}
	in, err := R.WaitInbound(ctx, task.ID, 5*time.Second)
	if err != nil || len(in.Inputs) != 1 || in.Inputs[0].Text != "Also update the release notes." || in.Inputs[0].FromName != "Mac" {
		t.Fatalf("inbound at R %+v %v", in, err)
	}
	eventually(t, "L records the message as delivered", func() bool {
		r, _, _ := L.Store().Remote(remoteAID, sent)
		return r.State == "delivered" && r.TaskID == task.ID
	})

	// The query proxy: R's own record of the task, read into L's mirror.
	td, err := L.RefreshUpstreamTask(ctx, remoteAID, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if td.Task.Title != "Update the firmware version" || !slices.ContainsFunc(td.Messages, func(r store.Remote) bool { return r.ID == say }) {
		t.Fatalf("refreshed %+v", td.Task)
	}
	raw, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "tasks", State: "all"})
	if err != nil || !bytes.Contains(raw, []byte("Update the firmware version")) {
		t.Fatalf("proxy tasks %s %v", raw, err)
	}
	if _, err := L.QueryUpstream(ctx, remoteAID, contract.Query{Op: "hello"}); errCode(err) != "bad_op" {
		t.Fatalf("hello through the proxy: %v", err)
	}
	if n, err := L.RefreshUpstreamTasks(ctx, remoteAID); err != nil || n != 1 {
		t.Fatalf("refresh %d %v", n, err)
	}

	// The result ends the mirrored task.
	if err := R.Finish(task.ID, "done", "Version 0.6.0; 21 host tests passed.", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "L mirrors the result", func() bool {
		rt, _, _ := L.Store().RemoteTask(remoteAID, task.ID)
		return rt.State == "done" && rt.Result == "Version 0.6.0; 21 host tests passed."
	})

	// Cancelling from L, and a new task from L.
	t2, _, _ := R.StartTask(core.TaskRequest{Thread: "claude:anet-card", Agent: "Claude Code", App: "claude-code", Title: "Clean up", SourceRef: "session-2"})
	eventually(t, "L mirrors the second task", func() bool {
		_, ok, _ := L.Store().RemoteTask(remoteAID, t2.ID)
		return ok
	})
	cx, err := L.CancelUpstreamTask(remoteAID, t2.ID)
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "R cancels the task, and L mirrors it", func() bool {
		rt, _, _ := L.Store().RemoteTask(remoteAID, t2.ID)
		got, _, _ := R.Store().Task(t2.ID)
		r, _, _ := L.Store().Remote(remoteAID, cx)
		return got.State == "cancelled" && rt.State == "cancelled" && r.State == "delivered"
	})
	if _, err := L.SubmitUpstreamTask(remoteAID, "sched:build", "Build the release"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R takes the new task", func() bool {
		ts, _ := R.Store().OpenTasks()
		return slices.ContainsFunc(ts, func(x store.Task) bool { return x.Thread == "sched:build" && x.Origin == "Mac" })
	})

	// What the card received from either Inbox is contract 1.0.
	for _, b := range n.bodies(cardAID) {
		for _, k := range keys11 {
			if bytes.Contains(b, []byte(k)) {
				t.Errorf("the card received a 1.1 field %s: %s", k, b)
			}
		}
	}
}
