package core

import (
	"encoding/json"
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
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// a2aRecorder is the A2A interface of a node as far as calls go: it keeps
// the target and the exact argument bytes of every message.send/1 call and
// answers with a completed task.
type a2aRecorder struct {
	mu    sync.Mutex
	calls []a2aCall
}

type a2aCall struct {
	Target string
	Skill  string
	Args   string
	MsgID  string
}

func (r *a2aRecorder) serve(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	var env struct {
		Params struct {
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
	target := strings.TrimSuffix(strings.TrimPrefix(req.URL.Path, "/a2a/v1/agents/"), "/jsonrpc")
	if len(env.Params.Message.Parts) > 0 {
		p := env.Params.Message.Parts[0].Data
		r.mu.Lock()
		r.calls = append(r.calls, a2aCall{Target: target, Skill: p.Skill, Args: string(p.Args), MsgID: env.Params.Message.MessageID})
		r.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"task-1","status":{"state":"TASK_STATE_WORKING"}}}}`))
}

func (r *a2aRecorder) to(aid string) []a2aCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []a2aCall
	for _, c := range r.calls {
		if c.Target == aid {
			out = append(out, c)
		}
	}
	return out
}

// wakeCore is a core whose node records calls, with a phone of contract
// 1.1 that fetches its messages.
func wakeCore(t *testing.T) (*Core, *a2aRecorder) {
	t.Helper()
	c := newCore(t)
	rec := &a2aRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(rec.serve))
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "node")
	os.MkdirAll(filepath.Join(dir, "modules", "a2a"), 0o700)
	os.WriteFile(filepath.Join(dir, "modules", "a2a", "a2a_addr.txt"), []byte(strings.TrimPrefix(srv.URL, "http://")), 0o600)
	os.WriteFile(filepath.Join(dir, "modules", "a2a", "a2a_token.txt"), []byte("test-token"), 0o600)
	c.node = node.New(dir)
	feats := []string{contract.FeatAsk, contract.FeatResult, contract.FeatStatus, contract.FeatTask, contract.FeatPull}
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", feats...)
	c.st.Declare(phoneAID, "1.1", feats, contract.DefaultLimits(contract.DevicePhone), 2, "")
	return c, rec
}

// at sets the store's clock for the rest of the test.
func at(t *testing.T, when *int64) {
	t.Helper()
	old := store.Now
	store.Now = func() int64 { return *when }
	t.Cleanup(func() { store.Now = old })
}

func TestWakeBody(t *testing.T) {
	c, rec := wakeCore(t)
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:secret-project", Agent: "Claude Code", App: "claude-code", Title: "Rotate the API key of host db-7"})
	if _, err := c.CreateAsk(AskRequest{Text: "Bash: cat ~/.ssh/id_ed25519", Risk: 2, Category: "exec", TaskID: task.ID, Thread: task.Thread, Detail: "detail"}); err != nil {
		t.Fatal(err)
	}
	c.wk.out.Wait()
	calls := rec.to(phoneAID)
	if len(calls) != 1 {
		t.Fatalf("wakes %+v", calls)
	}
	// The exact bytes: the kind and the counter, nothing else.
	if calls[0].Skill != contract.CapMessage || calls[0].Args != `{"kind":"wake","n":1}` {
		t.Fatalf("wake %+v", calls[0])
	}
	if string(WakeBody(42)) != `{"kind":"wake","n":42}` {
		t.Fatalf("body %s", WakeBody(42))
	}
	for _, s := range []string{"secret", "Rotate", "db-7", "Claude", "ssh", "Test", task.ID} {
		if strings.Contains(calls[0].Args, s) || strings.Contains(calls[0].MsgID, s) {
			t.Fatalf("the wake carries %q: %+v", s, calls[0])
		}
	}
	// The request itself waits for the phone to fetch it; the Inbox never
	// calls the phone with it.
	if q := outbox(t, c, phoneAID); len(q) == 0 || q[0].State != "pull" {
		t.Fatalf("queue %+v", q)
	}
	for _, x := range rec.to(phoneAID) {
		if strings.Contains(x.Args, `"ask"`) {
			t.Fatal("a request was sent to a phone that fetches")
		}
	}
}

func TestWakeRateLimitAndCoalescing(t *testing.T) {
	c, rec := wakeCore(t)
	t0 := now()
	clock := t0
	at(t, &clock)
	// A burst wakes the phone once, at once.
	for i := 0; i < 5; i++ {
		if _, err := c.CreateAsk(AskRequest{Text: "Write file", Risk: 1, Category: "write"}); err != nil {
			t.Fatal(err)
		}
	}
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("%d wakes for a burst", n)
	}
	// Within the interval nothing more is sent.
	clock = t0 + 60
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("%d wakes within the interval", n)
	}
	// At its end, one more wake for what the phone has not fetched.
	clock = t0 + 120
	c.sendWakes()
	c.sendWakes()
	c.wk.out.Wait()
	calls := rec.to(phoneAID)
	if len(calls) != 2 || calls[1].Args != `{"kind":"wake","n":2}` {
		t.Fatalf("after the interval %+v", calls)
	}
	// Nothing is left to wake for.
	clock = t0 + 400
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 2 {
		t.Fatalf("%d wakes without a cause", n)
	}
	// A burst the phone fetches before the interval ends leads to no
	// second wake.
	c.Notify(NoticeRequest{Text: "one"})
	c.Notify(NoticeRequest{Text: "two"})
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 3 {
		t.Fatalf("%d wakes", n)
	}
	if _, err := c.Query(phoneAID, QueryArgs{Op: "sync"}); err != nil {
		t.Fatal(err)
	}
	clock = t0 + 600
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 3 {
		t.Fatalf("woken for messages already fetched: %d", n)
	}
	// Silent messages never wake.
	c.Notify(NoticeRequest{Text: "quiet", Pri: ptr(contract.PriSilent)})
	clock = t0 + 1000
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 3 {
		t.Fatalf("a silent notice woke the phone: %d", n)
	}
	// The interval is the policy's.
	if _, err := c.PatchPolicy([]byte(`{"phone_wake_every_s": 10}`)); err == nil {
		t.Fatal("an interval below 30 s was accepted")
	}
	c.PatchPolicy([]byte(`{"phone_wake_every_s": 600}`))
	c.Notify(NoticeRequest{Text: "a"})
	c.Notify(NoticeRequest{Text: "b"})
	clock = t0 + 1000 + 300
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 4 {
		t.Fatalf("interval of 600 s: %d wakes", n)
	}
	clock = t0 + 1000 + 600
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 5 {
		t.Fatalf("interval of 600 s, at its end: %d wakes", n)
	}
}

// zoneFor returns a time zone in which the Unix time when is about hour
// o'clock.
func zoneFor(when int64, hour int) *time.Location {
	return time.FixedZone("test", ((hour-time.Unix(when, 0).UTC().Hour()+36)%24-12)*3600)
}

func TestWakeQuietHours(t *testing.T) {
	c, rec := wakeCore(t)
	clock := now()
	at(t, &clock)
	c.SetLocation(zoneFor(clock, 23))
	c.PatchPolicy([]byte(`{"quiet": {"phone": {"on": true, "from": "22:00", "to": "07:30", "asks": "hold"}}}`))
	// Notices lose their alert during quiet hours and wake nothing.
	c.Notify(NoticeRequest{Text: "urgent notice", Pri: ptr(contract.PriUrgent)})
	// A held request wakes the phone only when the quiet hours end.
	var got []Wake
	waker := c.Waker
	c.Waker = func(d store.Device, w Wake) { got = append(got, w); waker(d, w) }
	a, err := c.CreateAsk(AskRequest{Text: "Deploy?", Risk: 1, TTL: 86400})
	if err != nil {
		t.Fatal(err)
	}
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 0 {
		t.Fatalf("woken during quiet hours: %d", n)
	}
	q := outbox(t, c, phoneAID)
	held := q[len(q)-1]
	if held.Msg.ID != a.Msg.ID || held.NextAt <= clock {
		t.Fatalf("not held %+v", held.Delivery)
	}
	if len(got) != 1 || got[0].At != held.NextAt || !got[0].Urgent {
		t.Fatalf("wake asked for %+v", got)
	}
	clock = held.NextAt - 1
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 0 {
		t.Fatalf("woken before the end of quiet hours: %d", n)
	}
	clock = held.NextAt
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("not woken when quiet hours ended: %d", n)
	}
	// Delivered quietly: no wake. Delivered as it is: a wake, at once.
	clock += 1000
	c.SetLocation(zoneFor(clock, 23))
	c.PatchPolicy([]byte(`{"quiet": {"phone": {"asks": "quiet"}}}`))
	c.CreateAsk(AskRequest{Text: "Quietly?", Risk: 1})
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("a quiet request woke the phone: %d", n)
	}
	clock += 1000
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("a quiet request woke the phone later: %d", n)
	}
	c.PatchPolicy([]byte(`{"quiet": {"phone": {"asks": "deliver"}}}`))
	clock += 1000
	c.CreateAsk(AskRequest{Text: "Now?", Risk: 1})
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 2 {
		t.Fatalf("an urgent request did not wake the phone: %d", n)
	}
	// A notice queued in the day whose second wake would fall into the
	// quiet hours is not sent then.
	clock += 1000
	c.SetLocation(zoneFor(clock, 12))
	c.Notify(NoticeRequest{Text: "first"})
	c.Notify(NoticeRequest{Text: "second"})
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 3 {
		t.Fatalf("%d wakes", n)
	}
	clock += 200
	c.SetLocation(zoneFor(clock, 23))
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 3 {
		t.Fatalf("a deferred wake was sent during quiet hours: %d", n)
	}
}

func TestWakeSwitchOff(t *testing.T) {
	c, rec := wakeCore(t)
	clock := now()
	at(t, &clock)
	c.CreateAsk(AskRequest{Text: "a", Risk: 1})
	c.CreateAsk(AskRequest{Text: "b", Risk: 1})
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("%d wakes", n)
	}
	// Switched off: the deferred wake is dropped, and nothing new is sent.
	c.PatchPolicy([]byte(`{"phone_wake": false}`))
	clock += 200
	c.sendWakes()
	c.CreateAsk(AskRequest{Text: "c", Risk: 1})
	clock += 200
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("woken with the switch off: %d", n)
	}
	// The counter goes on after the switch is turned on again.
	c.PatchPolicy([]byte(`{"phone_wake": true}`))
	clock += 200
	c.CreateAsk(AskRequest{Text: "d", Risk: 1})
	c.wk.out.Wait()
	calls := rec.to(phoneAID)
	if len(calls) != 2 || calls[1].Args != `{"kind":"wake","n":2}` {
		t.Fatalf("wakes %+v", calls)
	}
	// A device that leaves the group is not woken, and its counter is gone.
	clock += 30
	c.CreateAsk(AskRequest{Text: "e", Risk: 1})
	c.forgetWakes(phoneAID)
	c.st.RemoveDevice(phoneAID)
	clock += 200
	c.sendWakes()
	c.wk.out.Wait()
	if n := len(rec.to(phoneAID)); n != 2 || c.st.Get(wakeKey(phoneAID)) != "" {
		t.Fatalf("a removed device: %d wakes", n)
	}
}

func TestWakeOnlyPullPhonesOf11(t *testing.T) {
	c, rec := wakeCore(t)
	const (
		phone10 = "bafyrei" + "hhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhhh"
		callee  = "bafyrei" + "iiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiiii"
	)
	// A phone of contract 1.0 that fetches, a phone of 1.1 that the Inbox
	// calls, a card and a desktop.
	addDevice(t, c, phone10, contract.DevicePhone, "Old phone", contract.FeatAsk, contract.FeatPull)
	addDevice(t, c, callee, contract.DevicePhone, "Called phone", contract.FeatAsk)
	c.st.Declare(callee, "1.1", []string{contract.FeatAsk}, contract.DefaultLimits(contract.DevicePhone), 2, "")
	addCard(t, c)
	addDevice(t, c, macAID, contract.DeviceDesktop, "Mac", contract.FeatAsk)
	if _, err := c.CreateAsk(AskRequest{Text: "x", Risk: 1}); err != nil {
		t.Fatal(err)
	}
	c.wk.out.Wait()
	for _, aid := range []string{phone10, callee, cardAID, macAID} {
		if n := len(rec.to(aid)); n != 0 {
			t.Errorf("%s woken %d times", aid[len(aid)-4:], n)
		}
	}
	if n := len(rec.to(phoneAID)); n != 1 {
		t.Fatalf("the 1.1 phone that fetches: %d wakes", n)
	}
	for _, d := range []struct {
		aid  string
		want bool
	}{{phoneAID, true}, {phone10, false}, {callee, false}, {cardAID, false}, {macAID, false}} {
		dev, _, _ := c.st.Device(d.aid)
		if Wakeable(dev) != d.want {
			t.Errorf("Wakeable(%s) = %v", dev.Name, !d.want)
		}
	}
}
