package store

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

func open(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// withClock sets the store's clock for the rest of the test.
func withClock(t *testing.T, at *int64) {
	t.Helper()
	old := Now
	Now = func() int64 { return *at }
	t.Cleanup(func() { Now = old })
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// columns describes the schema of a database: every table with its columns
// (name, type, default, not null) and every index.
func columns(t *testing.T, st *Store) map[string]string {
	t.Helper()
	out := map[string]string{}
	rows, err := st.db.Query(`SELECT type, name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var typ, name string
		rows.Scan(&typ, &name)
		out[typ+" "+name] = ""
		if typ == "table" {
			tables = append(tables, name)
		}
	}
	rows.Close()
	for _, tb := range tables {
		rows, err := st.db.Query(`SELECT name, type, "notnull", COALESCE(dflt_value, '') FROM pragma_table_info(?) ORDER BY name`, tb)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var name, typ, def string
			var notnull int
			rows.Scan(&name, &typ, &notnull, &def)
			out["column "+tb+"."+name] = fmt.Sprintf("%s notnull=%d default=%s", typ, notnull, def)
		}
		rows.Close()
	}
	return out
}

// TestMigrateFrom01 opens a copy of a database written by ANet Inbox 0.1
// (testdata/inbox-0.1.db, produced at commit b78fc37 with the store and core
// of that version: two devices, a finished and an open task, a decided and
// a waiting request, a notice, an upstream with a request and a status, and
// deliveries that were tried once) and checks that it migrates in place,
// keeps every record, and ends with the schema of a new database.
func TestMigrateFrom01(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	copyFile(t, "testdata/inbox-0.1.db", path)
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]int{}
	for _, tb := range []string{"device", "message", "ask", "task", "task_input", "outbox", "audit", "upstream", "remote"} {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&n); err != nil {
			t.Fatal(err)
		}
		before[tb] = n
	}
	var v0 int
	raw.QueryRow(`PRAGMA user_version`).Scan(&v0)
	raw.Close()
	if v0 != 0 || before["task"] == 0 || before["outbox"] == 0 {
		t.Fatalf("the fixture is not a 0.1 database: version %d, %v", v0, before)
	}

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version() != SchemaVersion {
		t.Fatalf("version %d, want %d", st.Version(), SchemaVersion)
	}
	for tb, n := range before {
		var m int
		st.db.QueryRow(`SELECT COUNT(*) FROM ` + tb).Scan(&m)
		if m != n {
			t.Errorf("%s: %d rows after the migration, %d before", tb, m, n)
		}
	}
	devs, err := st.Devices()
	if err != nil || len(devs) != 2 {
		t.Fatalf("devices %v %v", devs, err)
	}
	for _, d := range devs {
		if d.Contract != "" || len(d.Features) == 0 || d.Limits.Text == 0 {
			t.Errorf("device %+v", d)
		}
	}
	done, ok, err := st.Task("m-000231")
	if err != nil || !ok || done.State != "done" || done.Provisional || done.Result == "" || done.Source != "" {
		t.Fatalf("finished task %+v %v", done, err)
	}
	if ins, _ := st.Inputs("m-000231"); len(ins) != 1 || ins[0].Text != "Also the firmware build" {
		t.Fatalf("inputs %+v", ins)
	}
	open, err := st.Tasks(TaskFilter{})
	if err != nil || len(open) != 1 || open[0].ID != "m-000234" {
		t.Fatalf("open tasks %+v %v", open, err)
	}
	if claimed, ok, _ := st.ClaimTask("agent"); !ok || claimed.ID != "m-000234" {
		t.Fatalf("claim %+v", claimed)
	}
	pend, _ := st.PendingAsks()
	if len(pend) != 1 || pend[0].Msg.Ask == nil || len(pend[0].Msg.Ask.Options) != 3 {
		t.Fatalf("pending %+v", pend)
	}
	asks, _ := st.TaskAsks("m-000231")
	if len(asks) != 1 || asks[0].State != "allowed" || asks[0].Choice == nil || *asks[0].Choice != 0 || asks[0].ByName != "Card B008" {
		t.Fatalf("decided ask %+v", asks)
	}
	due, err := st.DueDeliveries(Now()+7200, 50)
	if err != nil || len(due) == 0 {
		t.Fatalf("due %v %v", due, err)
	}
	for _, d := range due {
		if d.CKey != "" || d.State != "pending" {
			t.Errorf("delivery %+v", d)
		}
	}
	if r, ok, _ := st.Remote("bafyrei"+"ddddddddddddddddddddddddddddddddddddddddddddddddddd2", "a-up1"); !ok || r.State != "waiting" {
		t.Fatalf("remote %+v", r)
	}
	if ms, _ := st.TaskMessages("m-000231", 50); len(ms) < 2 {
		t.Fatalf("task messages %+v", ms)
	}
	// The migrated database takes the records of 1.1.
	if _, err := st.PutTask(Task{ID: "t-new", Thread: "claude:x", State: "claimed", Source: "mcp", SourceRef: "r", Provisional: true, PromoteAt: 5}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutGrant(Grant{ID: "g-1", Kind: "scope", Scope: "task", TaskID: "t-new", Category: "exec", MaxRisk: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRouting(`{"redact":true}`); err != nil {
		t.Fatal(err)
	}
	migrated := columns(t, st)
	st.Close()

	// Opening it again changes nothing.
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Version() != SchemaVersion || st.Routing() == "" {
		t.Fatal("reopened database lost its version or its routing")
	}
	st.Close()

	// A new database has the same schema as a migrated one.
	fresh := columns(t, open1(t))
	for k, v := range fresh {
		if migrated[k] != v {
			t.Errorf("%s: migrated %q, new %q", k, migrated[k], v)
		}
	}
	for k := range migrated {
		if _, ok := fresh[k]; !ok {
			t.Errorf("%s only in the migrated database", k)
		}
	}
}

func open1(t *testing.T) *Store { return open(t) }

func TestDecideAskConcurrent(t *testing.T) {
	st := open(t)
	m := contract.Message{ID: "a-1", Kind: contract.KindAsk, At: 1, Text: "x",
		Ask: &contract.Ask{Type: contract.AskApproval, Expires: Now() + 300, Options: []string{"Allow once", "Deny"}, Deny: 1}}
	if err := st.PutAsk(Ask{Msg: m, State: "waiting"}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := i % 2
			_, won, err := st.DecideAsk("a-1", Decision{State: "chosen", Choice: &c, ByName: fmt.Sprint(i), Choices: []int{c}, Via: "app"})
			if err != nil {
				t.Error(err)
			}
			if won {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d decisions won, want 1", wins)
	}
	a, _, _ := st.Ask("a-1")
	if a.Via != "app" || len(a.Choices) != 1 {
		t.Fatalf("answer fields %+v", a)
	}
}

func TestCoalesce(t *testing.T) {
	st := open(t)
	at := int64(1000)
	withClock(t, &at)
	d := Delivery{Device: "card", MsgID: "m-1", Kind: contract.KindNotice, Body: []byte(`{"n":1}`), CKey: "progress:t-1"}
	if r, err := st.EnqueueCoalesced(d, 600); err != nil || r {
		t.Fatal(r, err)
	}
	d.MsgID, d.Body = "m-2", []byte(`{"n":2}`)
	if r, _ := st.EnqueueCoalesced(d, 600); !r {
		t.Fatal("a waiting delivery with the same key was not replaced")
	}
	due, _ := st.DueDeliveries(at, 10)
	if len(due) != 1 || due[0].MsgID != "m-2" || string(due[0].Body) != `{"n":2}` {
		t.Fatalf("due %+v", due)
	}
	st.MarkSent(due[0].Seq, due[0].MsgID, "x")
	st.MarkDone(due[0].Seq, "{}")
	// The next one waits until the interval has passed since the last.
	at += 60
	d.MsgID = "m-3"
	st.EnqueueCoalesced(d, 600)
	if due, _ := st.DueDeliveries(at, 10); len(due) != 0 {
		t.Fatalf("sent before the interval: %+v", due)
	}
	if due, _ := st.DueDeliveries(1600, 10); len(due) != 1 || due[0].MsgID != "m-3" {
		t.Fatalf("due after the interval %+v", due)
	}
	// Another device and another key are separate.
	st.EnqueueCoalesced(Delivery{Device: "phone", MsgID: "m-4", Kind: contract.KindStatus, Body: []byte(`{}`), CKey: "progress:t-1"}, 60)
	st.EnqueueCoalesced(Delivery{Device: "card", MsgID: "m-5", Kind: contract.KindNotice, Body: []byte(`{}`), CKey: "progress:t-2"}, 600)
	// A result removes the task's waiting progress on every device.
	if err := st.CancelKey("progress:t-1"); err != nil {
		t.Fatal(err)
	}
	due, _ = st.DueDeliveries(5000, 10)
	if len(due) != 1 || due[0].MsgID != "m-5" {
		t.Fatalf("due after cancel %+v", due)
	}
}

// A coalesced delivery rewritten while its earlier message is on its way
// is not marked as sent: the newer message follows.
func TestCoalesceWhileSending(t *testing.T) {
	st := open(t)
	at := int64(1000)
	withClock(t, &at)
	d := Delivery{Device: "mac", MsgID: "m-1", Kind: contract.KindStatus, Body: []byte(`{"n":1}`), CKey: "progress:t-1"}
	st.EnqueueCoalesced(d, 0)
	due, _ := st.DueDeliveries(at, 10) // the sender takes m-1 ...
	d.MsgID, d.Body = "m-2", []byte(`{"n":2}`)
	if r, _ := st.EnqueueCoalesced(d, 0); !r { // ... while m-2 replaces it
		t.Fatal("not replaced")
	}
	if ok, err := st.MarkSent(due[0].Seq, due[0].MsgID, "x"); ok || err != nil {
		t.Fatalf("marked as sent with the older message: %v %v", ok, err)
	}
	due, _ = st.DueDeliveries(at, 10)
	if len(due) != 1 || due[0].MsgID != "m-2" || string(due[0].Body) != `{"n":2}` {
		t.Fatalf("due %+v", due)
	}
	if ok, _ := st.MarkSent(due[0].Seq, due[0].MsgID, "y"); !ok {
		t.Fatal("not marked as sent")
	}
	// Once sent, a newer message is a new delivery.
	d.MsgID = "m-3"
	if r, _ := st.EnqueueCoalesced(d, 0); r {
		t.Fatal("a sent delivery was rewritten")
	}
}

func TestSyncPull(t *testing.T) {
	st := open(t)
	at := int64(1000)
	withClock(t, &at)
	put := func(id, kind, ref, state string, next int64) {
		if err := st.Enqueue(Delivery{Device: "phone", MsgID: id, Kind: kind, Ref: ref, Body: []byte(`{"id":"` + id + `"}`), State: state, NextAt: next}); err != nil {
			t.Fatal(err)
		}
	}
	put("n-1", contract.KindNotice, "", "pull", 0)
	put("a-1", contract.KindAsk, "a-1", "pull", 0)
	put("a-2", contract.KindAsk, "a-2", "pull", 2000) // held
	put("n-2", contract.KindNotice, "", "pull", 0)
	// The delivery loop never sends to a device that fetches.
	if due, _ := st.DueDeliveries(5000, 10); len(due) != 0 {
		t.Fatalf("pull deliveries are due for sending: %+v", due)
	}
	got, cur, more, err := st.Sync("phone", true, 0, 1<<20)
	if err != nil || len(got) != 3 || more {
		t.Fatalf("sync %+v %v %v", got, more, err)
	}
	// Not acknowledged: returned again.
	again, cur2, _, _ := st.Sync("phone", true, 0, 1<<20)
	if len(again) != 3 || cur2 != cur {
		t.Fatalf("again %+v", again)
	}
	// Acknowledged with the cursor: gone. The held one comes when due.
	if got, _, _, _ := st.Sync("phone", true, cur, 1<<20); len(got) != 0 {
		t.Fatalf("after ack %+v", got)
	}
	// a-2 is closed before it was fetched: cancelled, the phone holds only a-1.
	holders, _ := st.CancelPending("a-2")
	if len(holders) != 0 {
		t.Fatalf("holders of a-2 %v", holders)
	}
	if holders, _ := st.CancelPending("a-1"); !slices.Equal(holders, []string{"phone"}) {
		t.Fatalf("holders of a-1 %v", holders)
	}
	at = 3000
	if got, _, _, _ := st.Sync("phone", true, cur, 1<<20); len(got) != 0 {
		t.Fatalf("a cancelled delivery was returned: %+v", got)
	}
	// The size limit splits an answer; at least one item always comes.
	for i := 0; i < 5; i++ {
		put(fmt.Sprintf("n-%d", 10+i), contract.KindNotice, "", "pull", 0)
	}
	got, cur, more, _ = st.Sync("phone", true, cur, 20)
	if len(got) != 1 || !more {
		t.Fatalf("limited sync %d %v", len(got), more)
	}
	// A device the Inbox calls reads what was queued for it after the cursor.
	st.Enqueue(Delivery{Device: "mac", MsgID: "n-20", Kind: contract.KindNotice, Body: []byte(`{}`)})
	got, c, _, _ := st.Sync("mac", false, 0, 1<<20)
	if len(got) != 1 || c == 0 {
		t.Fatalf("push device sync %+v", got)
	}
	if got, _, _, _ := st.Sync("mac", false, c, 1<<20); len(got) != 0 {
		t.Fatalf("push device sync after cursor %+v", got)
	}
}

func TestGrants(t *testing.T) {
	st := open(t)
	at := int64(1000)
	withClock(t, &at)
	st.PutGrant(Grant{ID: "g-task", Kind: "scope", Scope: "task", TaskID: "t-1", Thread: "claude:x", Category: "write", MaxRisk: 1})
	st.PutGrant(Grant{ID: "g-timed", Kind: "scope", Scope: "timed", Thread: "claude:y", Category: "exec", MaxRisk: 1, Until: 2000})
	for _, c := range []struct {
		task, thread, cat string
		risk              int
		now               int64
		want              string
	}{
		{"t-1", "claude:x", "write", 1, 1000, "g-task"},
		{"t-1", "claude:x", "write", 2, 1000, ""},
		{"t-1", "claude:x", "exec", 1, 1000, ""},
		{"t-2", "claude:x", "write", 1, 1000, ""},
		{"", "claude:y", "exec", 0, 1500, "g-timed"},
		{"", "claude:y", "exec", 0, 2000, ""},
		{"", "claude:x", "exec", 0, 1500, ""},
	} {
		g, ok, err := st.MatchGrant(c.task, c.thread, c.cat, c.risk, c.now, "", "")
		if err != nil || (c.want == "") == ok || (ok && g.ID != c.want) {
			t.Errorf("%+v: %v %v %v", c, g.ID, ok, err)
		}
	}
	if gs, _ := st.Grants(true, 1500); len(gs) != 2 {
		t.Fatalf("active %+v", gs)
	}
	if gs, _ := st.Grants(true, 2500); len(gs) != 1 {
		t.Fatalf("active after the timed one ended %+v", gs)
	}
	st.RevokeTaskGrants("t-1")
	if _, ok, _ := st.MatchGrant("t-1", "claude:x", "write", 1, 1000, "", ""); ok {
		t.Fatal("a grant of an ended task still decides")
	}
	if ok, _ := st.RevokeGrant("g-timed"); !ok {
		t.Fatal("revoke")
	}
	if ok, _ := st.RevokeGrant("g-timed"); ok {
		t.Fatal("revoked twice")
	}
	if gs, _ := st.Grants(false, 0); len(gs) != 2 || gs[0].Revoked == 0 {
		t.Fatalf("all %+v", gs)
	}
}

func TestAgentTasks(t *testing.T) {
	st := open(t)
	at := int64(1000)
	withClock(t, &at)
	st.PutTask(Task{ID: "m-1", Thread: "agent", From: "card", Text: "device task", State: "open"})
	st.PutTask(Task{ID: "t-1", Thread: "claude:x", Text: "turn", Title: "turn", State: "claimed", Source: "turn", SourceRef: "h1", App: "claude-code", Provisional: true, PromoteAt: 1120})
	if t1, ok, _ := st.AgentTask("turn", "h1"); !ok || t1.ID != "t-1" || !t1.Provisional {
		t.Fatalf("agent task %+v", t1)
	}
	if ts, _ := st.Tasks(TaskFilter{}); len(ts) != 1 || ts[0].ID != "m-1" {
		t.Fatalf("visible open tasks %+v", ts)
	}
	if ts, _ := st.Tasks(TaskFilter{Provisional: true}); len(ts) != 2 {
		t.Fatalf("all open tasks %+v", ts)
	}
	if due, _ := st.DueProvisional(1100); len(due) != 0 {
		t.Fatal("due too early")
	}
	if due, _ := st.DueProvisional(1120); len(due) != 1 {
		t.Fatal("not due")
	}
	if ok, _ := st.ShowTask("t-1"); !ok {
		t.Fatal("show")
	}
	if ok, _ := st.ShowTask("t-1"); ok {
		t.Fatal("shown twice")
	}
	st.SetTaskProgress("t-1", contract.Status{State: "running", Ev: contract.EvMilestone, Step: "Build", N: 1, Of: 3})
	t1, _, _ := st.Task("t-1")
	if t1.Progress == nil || t1.Progress.N != 1 || t1.Provisional {
		t.Fatalf("progress %+v", t1)
	}
	st.AddInput(Input{TaskID: "t-1", MsgID: "m-9", Text: "also the docs", FromName: "Card B008"})
	if !st.PendingInputs("t-1") {
		t.Fatal("no pending input")
	}
	ins, _ := st.TakeInputs("t-1")
	if len(ins) != 1 || ins[0].FromName != "Card B008" || st.PendingInputs("t-1") {
		t.Fatalf("inputs %+v", ins)
	}
	st.SetTaskState("t-1", "done", "ok")
	if _, ok, _ := st.AgentTask("turn", "h1"); ok {
		t.Fatal("an ended task is found by its reference")
	}
	if ts, _ := st.Tasks(TaskFilter{State: "ended"}); len(ts) != 1 || !ts[0].Ended() {
		t.Fatalf("ended %+v", ts)
	}
}

func TestPrune(t *testing.T) {
	st := open(t)
	at := int64(1_000_000)
	withClock(t, &at)
	old := at
	st.PutMessage("", "out", contract.Message{ID: "n-old", Kind: contract.KindNotice, At: old, Text: "old"})
	st.PutTask(Task{ID: "t-old", Thread: "a", State: "done", Voice: "/x/t-old.ul"})
	st.AddInput(Input{TaskID: "t-old", MsgID: "m-1", Text: "x"})
	st.PutTask(Task{ID: "t-open", Thread: "a", State: "claimed"})
	waiting := contract.Message{ID: "a-w", Kind: contract.KindAsk, At: old, Text: "x", Ask: &contract.Ask{Type: contract.AskApproval, Expires: old + 60, Options: []string{"Allow once", "Deny"}, Deny: 1}}
	st.PutAsk(Ask{Msg: waiting, State: "waiting"})
	decided := waiting
	decided.ID = "a-d"
	st.PutAsk(Ask{Msg: decided, State: "denied"})
	st.PutRemote("up", contract.Message{ID: "r-1", Kind: contract.KindResult, At: old}, "new")
	st.Audit("x", "old", nil)
	st.Enqueue(Delivery{Device: "d", MsgID: "n-old", Kind: contract.KindNotice, Body: []byte(`{}`)})
	st.db.Exec(`UPDATE outbox SET state='done'`)
	st.Enqueue(Delivery{Device: "p", MsgID: "n-old", Kind: contract.KindNotice, Body: []byte(`{}`), State: "pull"})
	st.PutGrant(Grant{ID: "g-1", Kind: "scope", Scope: "timed", Thread: "a", Category: "exec", Until: old + 60})

	at = old + 40*86400
	st.PutMessage("", "out", contract.Message{ID: "n-new", Kind: contract.KindNotice, At: at, Text: "new"})
	p, err := st.Prune(Retention{ContentBefore: at - 30*86400, AuditBefore: at - 90*86400, SettledBefore: at - 2*86400, PullBefore: at - 30*86400})
	if err != nil {
		t.Fatal(err)
	}
	if p.Messages != 1 || p.Asks != 1 || p.Tasks != 1 || p.Remote != 1 || p.Deliveries != 2 || p.Audit != 0 || p.Grants != 0 {
		t.Fatalf("pruned %+v", p)
	}
	if !slices.Equal(p.Files, []string{"/x/t-old.ul"}) {
		t.Fatalf("files %v", p.Files)
	}
	if _, ok, _ := st.Task("t-open"); !ok {
		t.Fatal("an open task was removed")
	}
	if _, ok, _ := st.Ask("a-w"); !ok {
		t.Fatal("a waiting request was removed")
	}
	if ins, _ := st.Inputs("t-old"); len(ins) != 0 {
		t.Fatal("inputs of a removed task remain")
	}
	at = old + 100*86400
	p, _ = st.Prune(Retention{AuditBefore: at - 90*86400})
	if p.Audit != 1 || p.Grants != 1 || p.Messages != 0 {
		t.Fatalf("audit prune %+v", p)
	}
	// Zero keeps everything.
	if p, _ := st.Prune(Retention{}); p.Messages+p.Asks+p.Tasks+p.Audit+p.Deliveries != 0 {
		t.Fatalf("zero retention removed %+v", p)
	}
}

func TestDeclare(t *testing.T) {
	st := open(t)
	l := contract.DefaultLimits(contract.DeviceCard)
	st.PutDevice(Device{AID: "card", Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}, Limits: l, MaxRisk: 1})
	l.MaxRisk = 0
	if err := st.Declare("card", "1.1", []string{"ask", "task"}, l, 0, ""); err != nil {
		t.Fatal(err)
	}
	d, _, _ := st.Device("card")
	if d.Contract != "1.1" || !d.Has("task") || d.MaxRisk != 0 || d.Name != "Card" || d.HelloAt == 0 {
		t.Fatalf("declared %+v", d)
	}
	if err := st.Declare("nobody", "1.1", nil, l, 0, ""); err == nil {
		t.Fatal("declared an unknown device")
	}
}

func TestRingStore(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const a, b = "bafyrei-phone-a", "bafyrei-phone-b"
	if err := st.PutRing(Ring{Device: a, Secret: [32]byte{1}, URL: "https://h/push/v1/ring", Seq: 5, Tag: "01020304"}); err != nil {
		t.Fatal(err)
	}
	r, ok, _ := st.Ring(a)
	if !ok || r.Secret != [32]byte{1} || r.State != "armed" || r.DeclaredAt == 0 || st.RingSeq(a) != 5 {
		t.Fatalf("ring %+v", r)
	}
	st.DeleteRing(a)
	if _, ok, _ := st.Ring(a); ok || st.RingSeq(a) != 5 {
		t.Fatal("the highest seq is kept after a deletion")
	}
	q := func(dev, msg, state string, due int64) int64 {
		st.QueueRing(RingEntry{Device: dev, Msg: msg, Kind: "done", Group: msg, Body: []byte("{}"), State: state, DueAt: due, Deadline: due + 900})
		es, _ := st.ringEntries(`device=? AND msg=?`, dev, msg)
		return es[0].ID
	}
	a1 := q(a, "r-1", RingDue, 100)
	q(a, "r-2", RingDue, 50) // after r-1, though due earlier
	b1 := q(b, "r-3", RingCheck, 10)
	if fresh, _ := st.QueueRing(RingEntry{Device: a, Msg: "r-1", Kind: "done", Body: []byte("{}"), State: RingDue}); fresh {
		t.Fatal("queued twice")
	}
	if ds, _ := st.RingDevices(60); len(ds) != 1 || ds[0] != b {
		t.Fatalf("devices at 60: %v (a's oldest entry is due at 100)", ds)
	}
	if ds, _ := st.RingDevices(100); len(ds) != 2 || ds[0] != a {
		t.Fatalf("devices at 100: %v", ds)
	}
	if h, _, _ := st.HeadRing(a); h.ID != a1 {
		t.Fatalf("head %+v", h)
	}
	if due, _ := st.DueRings(100); len(due) != 1 || due[0].ID != a1 {
		t.Fatalf("due %+v", due)
	}
	st.FinishRing(a1, RingSent)
	if ok, _ := st.FinishRing(a1, RingDropped); ok {
		t.Fatal("ended twice")
	}
	// An entry that ended stays ended: an update does not bring it back.
	if ok, _ := st.UpdateRing(RingEntry{ID: a1, State: RingDue, DueAt: 1}); ok {
		t.Fatal("an ended entry was updated")
	}
	if h, _, _ := st.HeadRing(a); h.ID == a1 {
		t.Fatal("an ended entry is due again")
	}
	if ok, _ := st.UpdateRing(RingEntry{ID: b1, State: RingCheck, DueAt: 20, Wake: true}); !ok {
		t.Fatal("an open entry was not updated")
	}
	if ok, wake, _ := st.EndRing(b1, RingSkipped); !ok || !wake {
		t.Fatalf("end %v %v", ok, wake)
	}
	if ok, _, _ := st.EndRing(b1, RingDropped); ok {
		t.Fatal("ended twice")
	}
	if ok, _ := st.UpdateRing(RingEntry{ID: b1, State: RingCheck, DueAt: 20}); ok {
		t.Fatal("an ended entry was updated")
	}
	if c := st.RingCounts(); c[RingSent] != 1 || c[RingDue] != 1 || c[RingSkipped] != 1 {
		t.Fatalf("counts %v", c)
	}
	if n, _ := st.PruneRings(Now() + 1); n != 2 {
		t.Fatalf("pruned %d", n)
	}
	st.PutDevice(Device{AID: b, Kind: "phone", Name: "b"})
	st.PutRing(Ring{Device: b, URL: "https://h/push/v1/ring", Seq: 1})
	st.RemoveDevice(b)
	if _, ok, _ := st.Ring(b); ok || st.RingSeq(b) != 0 {
		t.Fatal("removed device kept its ring")
	}
	if es, _ := st.OpenRings(b); len(es) != 0 {
		t.Fatal("removed device kept its entries")
	}
}
