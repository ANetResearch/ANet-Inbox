package loopback

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
)

// TestDelegation runs contract 1.3 between two of the owner's computers:
// L (a desktop of R's group) and R. An agent on L delegates a subtask to
// R, which refuses while its switch is off, accepts once the owner turned
// it on, and returns the result; and the other way round, R delegates to
// L.
func TestDelegation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	n := &network{endpoints: map[string]endpoint{}, received: map[string][]json.RawMessage{}}
	local := newInbox(t, ctx, n, localAID, "Mac")
	remote := newInbox(t, ctx, n, remoteAID, "Server")
	L, R := local.core, remote.core
	R.Writer = true
	pt, err := R.OpenPair(3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := L.JoinUpstream(ctx, pt.String()); err != nil {
		t.Fatal(err)
	}
	member, _, _ := R.Store().Device(localAID)
	if member.Contract != "1.3" || !member.Has(contract.FeatDelegate) {
		t.Fatalf("L at R %+v", member)
	}

	// The delegating tasks on L and on R.
	lp, _, err := L.StartTask(core.TaskRequest{Title: "Quarterly report", App: contract.AppANetOne})
	if err != nil {
		t.Fatal(err)
	}
	rp, _, err := R.StartTask(core.TaskRequest{Title: "Annual report", App: contract.AppANetOne})
	if err != nil {
		t.Fatal(err)
	}

	// The switch on R is off: R refuses, and L records the refusal.
	d, err := L.Delegate(core.DelegateRequest{ID: "d-1", Computer: "Server", Title: "Check the figures", Brief: "Compare the figures with last quarter.", Parent: lp.ID})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "R refuses while its switch is off", func() bool {
		d, _ = L.Delegation("d-1")
		return d.State == "refused" && d.Reason == contract.ReasonDelegationOff
	})
	if _, ok, _ := R.Store().Task("d-1"); ok {
		t.Fatal("R started a refused subtask")
	}

	// The owner turns the switch on: R accepts, runs and returns the result.
	if _, err := R.SetAcceptWork("Mac", true); err != nil {
		t.Fatal(err)
	}
	if _, err := L.Delegate(core.DelegateRequest{ID: "d-2", Computer: remoteAID, Title: "Check the figures", Brief: "Compare the figures with last quarter.", Parent: lp.ID}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R accepts", func() bool {
		d, _ = L.Delegation("d-2")
		return d.State == "accepted" && d.RemoteTask == "d-2"
	})
	tk, ok, _ := R.Store().Task("d-2")
	if !ok || tk.Text != "Compare the figures with last quarter." || tk.Origin != "Mac" {
		t.Fatalf("R's task %+v", tk)
	}
	claimed, ok, _ := R.NextTask(ctx, "", time.Second)
	if !ok || claimed.ID != "d-2" {
		t.Fatalf("R's agents %+v", claimed)
	}
	if err := R.TaskStatus("d-2", contract.Status{State: "running", Step: "Reading the sheets"}); err != nil {
		t.Fatal(err)
	}
	if err := R.Finish("d-2", "done", "The figures match.", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "L has the result", func() bool {
		d, _ = L.Delegation("d-2")
		return d.State == "done" && d.Result == "The figures match."
	})

	// A subtask delegated to R does not delegate again.
	if _, err := R.Delegate(core.DelegateRequest{Computer: "Mac", Brief: "More", Parent: "d-2"}); errCode(err) != contract.ReasonOneHop {
		t.Fatalf("second hop: %v", err)
	}

	// The other way round: R delegates to L, which accepts once its switch
	// for R is on.
	if _, err := L.SetAcceptWork(remoteAID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := R.Delegate(core.DelegateRequest{ID: "d-3", Computer: "Mac", Brief: "Draft the summary.", Parent: rp.ID}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "L accepts", func() bool {
		d, _ := R.Delegation("d-3")
		return d.State == "accepted"
	})
	if err := L.Finish("d-3", "failed", "The sheets are missing.", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R has the failure", func() bool {
		d, _ := R.Delegation("d-3")
		return d.State == "failed" && d.Result == "The sheets are missing."
	})

	// Cancelling an accepted delegation cancels the task on the other side.
	if _, err := L.Delegate(core.DelegateRequest{ID: "d-4", Computer: remoteAID, Brief: "Prepare the charts.", Parent: lp.ID}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R accepts d-4", func() bool { d, _ := L.Delegation("d-4"); return d.State == "accepted" })
	if _, err := L.CancelDelegation("d-4"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "R cancels d-4, and L learns it", func() bool {
		tk, _, _ := R.Store().Task("d-4")
		d, _ := L.Delegation("d-4")
		return tk.State == "cancelled" && d.State == "cancelled"
	})
}
