package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	selfAID = "bafyrei" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cardAID = "bafyrei" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	regAID  = "bafyrei" + "cccccccccccccccccccccccccccccccccccccccccccccccccccc"
	upAID   = "bafyrei" + "ddddddddddddddddddddddddddddddddddddddddddddddddddd2"
)

func newCore(t *testing.T) *Core {
	t.Helper()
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
	cfg := paths.Config{Name: "Test", Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}
	c := New(st, node.New(filepath.Join(dir, "node")), lay, cfg, selfAID, t.Logf)
	c.SetLocation(zoneAt(12))
	return c
}

// zoneAt returns a time zone in which it is now about hour o'clock, so that
// a test meets the quiet hours of the default policy only when it wants
// to.
func zoneAt(hour int) *time.Location {
	return time.FixedZone("test", ((hour-time.Now().UTC().Hour()+36)%24-12)*3600)
}

// addDevice puts a device in the group directly (AddDevice also edits the
// node's allow list, which the tests do not have).
func addDevice(t *testing.T, c *Core, aid, kind, name string, feats ...string) {
	t.Helper()
	lim := contract.DefaultLimits(kind)
	if err := c.st.PutDevice(store.Device{AID: aid, Kind: kind, Name: name, Features: feats, Limits: lim, MaxRisk: lim.MaxRisk, Added: now()}); err != nil {
		t.Fatal(err)
	}
}

func addCard(t *testing.T, c *Core) {
	addDevice(t, c, cardAID, contract.DeviceCard, "Card", contract.FeatAsk)
}

func TestValidAID(t *testing.T) {
	for _, a := range []string{selfAID, cardAID, upAID} {
		if !contract.ValidAID(a) {
			t.Errorf("%s should be valid", a)
		}
	}
	for _, a := range []string{"", "bafy", strings.ToUpper(cardAID), cardAID + "a", "Qm" + cardAID[2:]} {
		if contract.ValidAID(a) {
			t.Errorf("%q should not be valid", a)
		}
	}
}

func TestVoiceWithoutTranscript(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	ack, err := c.Receive(cardAID, contract.Message{ID: "v-1", Kind: contract.KindVoice, At: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ack.Task != "refused" || ack.Reason != contract.ReasonNoTranscript {
		t.Fatalf("ack %+v, want refused no_transcript", ack)
	}
	if ts, _ := c.st.OpenTasks(); len(ts) != 0 {
		t.Fatalf("a task was created: %+v", ts)
	}
	ack, _ = c.Receive(cardAID, contract.Message{ID: "v-2", Kind: contract.KindVoice, At: 2, Text: "run the tests"}, nil)
	if ack.Task != "accepted" {
		t.Fatalf("ack %+v, want accepted", ack)
	}
}

func TestQuery(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	addDevice(t, c, regAID, contract.DeviceRegistrar, "Mac")
	c.Receive(cardAID, contract.Message{ID: "m-1", Kind: contract.KindText, At: 1, Text: "first"}, nil)
	if _, err := c.CreateAsk(AskRequest{Text: "Edit a.go", Risk: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(regAID, QueryArgs{Op: "pending"}); err == nil {
		t.Fatal("a registrar may not query")
	}
	if _, err := c.Query(upAID, QueryArgs{Op: "pending"}); err == nil {
		t.Fatal("a stranger may not query")
	}
	out, err := c.Query(cardAID, QueryArgs{Op: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	p := out.(PendingInfo)
	if len(p.Asks) != 1 || len(p.Tasks) != 1 || p.Tasks[0].Text != "first" {
		t.Fatalf("pending %+v", p)
	}
	out, _ = c.Query(cardAID, QueryArgs{Op: "agents"})
	b, _ := json.Marshal(out)
	if !strings.Contains(string(b), `"state":"waiting"`) {
		t.Fatalf("agents %s", b)
	}
	out, _ = c.Query(cardAID, QueryArgs{Op: "messages", Limit: 10})
	b, _ = json.Marshal(out)
	if !strings.Contains(string(b), `"first"`) {
		t.Fatalf("messages %s", b)
	}
	if _, err := c.Query(cardAID, QueryArgs{Op: "get", ID: "m-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(cardAID, QueryArgs{Op: "nonsense"}); err == nil {
		t.Fatal("unknown op accepted")
	}
}

func TestPanelAnswersOwnAsk(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	low, _ := c.CreateAsk(AskRequest{Text: "Edit a.go", Risk: 1})
	high, _ := c.CreateAsk(AskRequest{Text: "Delete build", Risk: 2})
	p, _ := c.Panel()
	if len(p.Asks) != 2 || p.Asks[0].ID != high.Msg.ID {
		t.Fatalf("panel asks %+v, want the high-risk one first", p.Asks)
	}
	// Allowing a high-risk request needs a press and hold.
	ack, _ := c.AnswerFromPanel(PanelAnswer{ID: high.Msg.ID, Choice: ptr(0)})
	if *ack.Accepted || ack.Reason != contract.ReasonNeedsHold {
		t.Fatalf("ack %+v, want needs_hold", ack)
	}
	ack, _ = c.AnswerFromPanel(PanelAnswer{ID: high.Msg.ID, Choice: ptr(0), Hold: true})
	if !*ack.Accepted || ack.By != "Test" {
		t.Fatalf("ack %+v, want accepted by this computer", ack)
	}
	// The card answers second and is told who decided.
	ack, _ = c.Receive(cardAID, contract.Message{ID: "x-1", Kind: contract.KindAnswer, At: 3, ReplyTo: high.Msg.ID,
		Answer: &contract.Answer{Choice: ptr(1)}}, nil)
	if *ack.Accepted || ack.Reason != contract.ReasonClosed || ack.By != "Test" {
		t.Fatalf("second answer %+v, want closed by Test", ack)
	}
	ack, _ = c.AnswerFromPanel(PanelAnswer{ID: low.Msg.ID, Choice: ptr(1)})
	if !*ack.Accepted {
		t.Fatalf("deny refused: %+v", ack)
	}
	if a, _, _ := c.st.Ask(low.Msg.ID); a.State != "denied" {
		t.Fatalf("state %s, want denied", a.State)
	}
}

func ptr(i int) *int { return &i }

func TestUpstreamAsk(t *testing.T) {
	c := newCore(t)
	if err := c.AddUpstream(upAID, "Linux dev", false); err != nil {
		t.Fatal(err)
	}
	if err := c.AddUpstream("bafynotanaid", "x", false); err == nil {
		t.Fatal("a bad AID was accepted")
	}
	ask := contract.Message{ID: "a-up1", Kind: contract.KindAsk, At: now(), Text: "Edit notes.txt", Agent: "Claude Code",
		Ask: &contract.Ask{Type: contract.AskApproval, Risk: 1, Options: []string{"Allow once", "Deny"}, Deny: 1, Expires: now() + 300}}
	ack, err := c.Receive(upAID, ask, nil)
	if err != nil || ack.State != "delivered" {
		t.Fatalf("receive: %+v %v", ack, err)
	}
	if _, err := c.Receive(upAID, contract.Message{ID: "r-up1", Kind: contract.KindResult, At: now(), ReplyTo: "t-up1", Text: "Done.", Result: &contract.Result{State: "done"}}, nil); err != nil {
		t.Fatal(err)
	}
	p, _ := c.Panel()
	if len(p.Asks) != 1 || p.Asks[0].Inbox != upAID || p.Asks[0].InboxName != "Linux dev" || p.Asks[0].State != "waiting" {
		t.Fatalf("panel %+v", p.Asks)
	}
	if len(p.Recent) != 1 || p.Recent[0].Msg.Text != "Done." {
		t.Fatalf("recent %+v", p.Recent)
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-up1", Inbox: upAID, Choice: ptr(5)}); err == nil {
		t.Fatal("a bad choice was accepted")
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-up1", Inbox: upAID, Choice: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	due, _ := c.st.DueDeliveries(now()+1, 10)
	if len(due) != 1 || due[0].Device != upAID || due[0].Kind != contract.KindAnswer || due[0].Ref != "a-up1" {
		t.Fatalf("outbox %+v", due)
	}
	var sent contract.Message
	json.Unmarshal(due[0].Body, &sent)
	if sent.ReplyTo != "a-up1" || sent.Answer == nil || *sent.Answer.Choice != 0 {
		t.Fatalf("sent %+v", sent)
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: "a-up1", Inbox: upAID, Choice: ptr(0)}); err == nil {
		t.Fatal("answered twice")
	}
	// The upstream accepts it.
	c.settleUpstream(due[0], []byte(`{"id":"x","state":"delivered","accepted":true,"by":"Test","choice":0}`), "")
	p, _ = c.Panel()
	if p.Asks[0].State != "answered" {
		t.Fatalf("state %s, want answered", p.Asks[0].State)
	}
	// A request another device decided first is closed here.
	c.Receive(upAID, contract.Message{ID: "a-up2", Kind: contract.KindAsk, At: now(), Text: "Run tests",
		Ask: &contract.Ask{Type: contract.AskApproval, Risk: 1, Options: []string{"Allow once", "Deny"}, Deny: 1, Expires: now() + 300}}, nil)
	c.Receive(upAID, contract.Message{ID: "c-up2", Kind: contract.KindClose, At: now(), ReplyTo: "a-up2",
		Close: &contract.Close{Reason: contract.CloseAnswered, By: "Card B008", Choice: ptr(0)}}, nil)
	if r, _, _ := c.st.Remote(upAID, "a-up2"); r.State != "closed" || !strings.Contains(r.Verdict, "Card B008") {
		t.Fatalf("remote %+v", r)
	}
	// An upstream is not an owner device: it cannot submit tasks here.
	if ts, _ := c.st.OpenTasks(); len(ts) != 0 {
		t.Fatalf("tasks %+v", ts)
	}
}

func TestPlain(t *testing.T) {
	in := "I added the line `x` to **notes.txt**:\n\n```\nNotes\n```\n## Summary\n- one\n- two"
	want := "I added the line x to notes.txt: Notes Summary · one · two"
	if got := contract.Plain(in); got != want {
		t.Fatalf("Plain = %q, want %q", got, want)
	}
}

func TestSendDueWaves(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	addDevice(t, c, regAID, contract.DeviceDesktop, "Mac", contract.FeatAsk)
	addDevice(t, c, upAID, contract.DeviceCard, "Card 2", contract.FeatAsk)
	if _, _, err := c.Notify(NoticeRequest{Text: "one"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.Notify(NoticeRequest{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	// The test node is not running: every send fails and is retried later.
	c.sendDue(context.Background())
	due, _ := c.st.DueDeliveries(now()+3600, 50)
	if len(due) != 6 {
		t.Fatalf("%d deliveries, want 6", len(due))
	}
	for _, d := range due {
		if d.Attempts != 1 {
			t.Fatalf("delivery %d to %s: %d attempts, want 1", d.Seq, short(d.Device), d.Attempts)
		}
	}
}

func TestCloseAfterExpiryIsWithdrawn(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	a, err := c.CreateAsk(AskRequest{Text: "old", TTL: 60})
	if err != nil {
		t.Fatal(err)
	}
	due, _ := c.st.DueDeliveries(now()+3600, 50)
	var close store.Delivery
	for _, d := range due {
		if d.Kind == contract.KindAsk {
			c.st.MarkSent(d.Seq, d.MsgID, "t-1")
		}
	}
	c.closeAsk(a, contract.CloseCancelled, "", nil)
	due, _ = c.st.DueDeliveries(now()+3600, 50)
	for _, d := range due {
		if d.Kind == contract.KindClose {
			close = d
		}
	}
	if close.Seq == 0 {
		t.Fatal("no close queued for the device that holds the ask")
	}
	clock := store.Now
	defer func() { store.Now = clock }()
	store.Now = func() int64 { return a.Msg.Ask.Expires + closeGrace + 1 }
	close.Attempts = 1
	c.sendOne(context.Background(), close)
	if ds, _ := c.st.DeliveriesFor(close.MsgID); len(ds) != 1 || ds[0].State != "failed" {
		t.Fatalf("close after expiry: %+v, want one failed delivery", ds)
	}
}

// A 1.1 answer may carry text instead of a choice; for an approval it is
// refused, and never taken as option 0.
func TestAnswerWithoutChoice(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	a, err := c.CreateAsk(AskRequest{Text: "Edit a.go", Risk: 1})
	if err != nil {
		t.Fatal(err)
	}
	ack, err := c.Receive(cardAID, contract.Message{ID: "x-1", Kind: contract.KindAnswer, At: 3, ReplyTo: a.Msg.ID,
		Answer: &contract.Answer{Text: "yes"}}, nil)
	if err != nil || *ack.Accepted || ack.Reason != contract.ReasonBadChoice {
		t.Fatalf("ack %+v %v, want bad_choice", ack, err)
	}
	if got, _, _ := c.st.Ask(a.Msg.ID); got.State != "waiting" {
		t.Fatalf("state %s, want waiting", got.State)
	}
}

func TestPruneRemovesOldVoiceFiles(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	audio := []IncomingFile{{Name: "m-v1.ul", Data: []byte{1, 2, 3}}}
	if ack, _ := c.Receive(cardAID, contract.Message{ID: "m-v1", Kind: contract.KindVoice, At: 1, Text: "run it"}, audio); ack.Task != "accepted" {
		t.Fatalf("ack %+v", ack)
	}
	task, _, _ := c.st.Task("m-v1")
	if task.Voice == "" {
		t.Fatal("no voice file")
	}
	c.st.SetTaskState("m-v1", "done", "ok")
	clock := store.Now
	defer func() { store.Now = clock }()
	later := now() + int64(c.Policy().Retention.ContentDays+1)*86400
	store.Now = func() int64 { return later }
	c.Prune()
	if _, ok, _ := c.st.Task("m-v1"); ok {
		t.Fatal("the task was kept")
	}
	if _, err := os.Stat(task.Voice); !os.IsNotExist(err) {
		t.Fatalf("the voice file was kept: %v", err)
	}
}
