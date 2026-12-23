package store

import (
	"testing"
)

func TestPublishedChanges(t *testing.T) {
	st := open(t)
	if err := st.PutPubSession(Session{ID: "s-aaaaaaaaaaaaaaaa", Source: "anet-one", SourceRef: "ws:1", App: "anet-one", State: "working"}); err != nil {
		t.Fatal(err)
	}
	id := "s-aaaaaaaaaaaaaaaa"
	if err := st.ResetPublished(id, "e1"); err != nil {
		t.Fatal(err)
	}
	epoch, rev0, floor, ok := st.SessionCursor(id)
	if !ok || epoch == "" || floor != rev0 {
		t.Fatalf("cursor %q %d %d %v", epoch, rev0, floor, ok)
	}
	put := []PubEntry{{Seq: 1, Role: "agent", Turn: 1, Body: `{"text":"a"}`}, {Seq: 2, Role: "agent", Turn: 1, Body: `{"text":"b"}`, SrcRev: 3}}
	rev, n, err := st.PublishEntries(id, put, nil)
	if err != nil || n != 2 || rev != rev0+2 {
		t.Fatalf("publish %d %d %v", rev, n, err)
	}
	// The same content, an older publisher revision: nothing changes.
	if _, n, _ := st.PublishEntries(id, put, nil); n != 0 {
		t.Fatalf("repeated %d", n)
	}
	if _, n, _ := st.PublishEntries(id, []PubEntry{{Seq: 2, Role: "agent", Body: `{"text":"old"}`, SrcRev: 2}}, nil); n != 0 {
		t.Fatalf("older revision %d", n)
	}
	// A change and a removal, in revision order.
	rev2, n, err := st.PublishEntries(id, []PubEntry{{Seq: 2, Role: "agent", Body: `{"text":"c"}`, SrcRev: 4}}, []int64{1, 9})
	if err != nil || n != 2 {
		t.Fatalf("change %d %v", n, err)
	}
	ch, more, err := st.Changes(id, rev, 10)
	if err != nil || more || len(ch) != 2 || ch[0].Seq != 2 || ch[0].Removed || ch[1].Seq != 1 || !ch[1].Removed || ch[1].Rev != rev2 {
		t.Fatalf("changes %+v %v %v", ch, more, err)
	}
	ch, more, _ = st.Changes(id, rev, 1)
	if len(ch) != 1 || !more {
		t.Fatalf("limited %+v %v", ch, more)
	}
	// Forgetting the tombstone raises the floor to its revision.
	if n, err := st.PruneRemoved(Now() + 1); err != nil || n != 1 {
		t.Fatalf("prune %d %v", n, err)
	}
	if _, _, floor, _ := st.SessionCursor(id); floor != rev2 {
		t.Fatalf("floor %d, want %d", floor, rev2)
	}
	// Dropping the copies starts the publisher over in a new epoch.
	if n, err := st.DropPublished("anet-one"); err != nil || n != 1 || st.HasEntries(id) {
		t.Fatalf("drop %d %v", n, err)
	}
	e2, r2, f2, _ := st.SessionCursor(id)
	if e2 == epoch || f2 != r2 {
		t.Fatalf("after drop %q %d %d", e2, r2, f2)
	}
	if err := st.DeleteSession(id); err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := st.SessionCursor(id); ok {
		t.Fatal("deleted session still has a cursor")
	}
}

func TestRoutedAndDelegations(t *testing.T) {
	st := open(t)
	st.PutTask(Task{ID: "t-1", Thread: "x", Text: "a", State: "open", Route: "anet-one"})
	st.PutTask(Task{ID: "t-2", Thread: "x", Text: "b", State: "open"})
	if tk, ok, _ := st.ClaimTask(""); !ok || tk.ID != "t-2" {
		t.Fatalf("claim %+v", tk)
	}
	if _, ok, _ := st.ClaimTask(""); ok {
		t.Fatal("an agent claimed a routed task")
	}
	if tk, ok, _ := st.ClaimRouted("anet-one"); !ok || tk.ID != "t-1" || tk.State != "claimed" {
		t.Fatalf("routed %+v", tk)
	}
	fresh, err := st.PutDelegation(Delegation{ID: "d-1", Target: "x", State: "sent", Body: "{}"})
	if err != nil || !fresh {
		t.Fatal(err)
	}
	if fresh, _ := st.PutDelegation(Delegation{ID: "d-1", Target: "x", State: "sent"}); fresh {
		t.Fatal("put twice")
	}
	r0 := st.DelegationRev()
	d, changed, err := st.UpdateDelegation("d-1", func(d *Delegation) bool { d.State = "accepted"; return true })
	if err != nil || !changed || d.Rev <= r0 || st.DelegationRev() != d.Rev {
		t.Fatalf("update %+v %v %v", d, changed, err)
	}
	ds, more, _ := st.Delegations(r0, 0)
	if len(ds) != 1 || more || ds[0].State != "accepted" {
		t.Fatalf("since %+v", ds)
	}
	st.Enqueue(Delivery{Device: "x", MsgID: "d-1", Kind: "task", Body: []byte("{}")})
	if err := st.CancelDelivery("d-1", "x"); err != nil {
		t.Fatal(err)
	}
	q, _ := st.DeliveriesTo("x")
	if len(q) != 1 || q[0].State != "cancelled" {
		t.Fatalf("cancelled %+v", q)
	}
}
