package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

// This file is the golden test of the feature ring against ANet Inbox
// 0.4.0. goldenScenario runs one script of events and returns what the
// Inbox queued for each device and the wake calls it sent to the phones.
// The script uses only what 0.4.0 offers, so that the same file, run in a
// checkout of 0.4.0 with ANET_INBOX_GOLDEN_WRITE set, wrote
// testdata/golden-0.4.0.json. In 0.4.1 the script runs twice: once with no
// phone armed, and once with the phone of 1.3 declaring ring. Copies and
// wakes of the card, the desktop and the phone without ring, and the
// copies of the armed phone, must equal those of 0.4.0 byte for byte (after
// the random ids are numbered in order of appearance).
//
// To write the file again: export the tree of 0.4.0 (git archive v0.4.0),
// copy this file into its internal/core with goldenArmed defined as a
// function that returns nil, and run
// ANET_INBOX_GOLDEN_WRITE=1 go test ./internal/core -run TestGoldenAgainst040.

const goldenFile = "testdata/golden-0.4.0.json"

// goldenT0 is the script's clock.
const goldenT0 = int64(1766570000)

var goldenID = regexp.MustCompile(`\b[a-z]+-[a-z2-7]{16}\b`)

// goldenNormal numbers the random ids of a text in order of appearance.
type goldenNormal struct{ seen map[string]string }

func (g *goldenNormal) text(s string) string {
	return goldenID.ReplaceAllStringFunc(s, func(id string) string {
		if n, ok := g.seen[id]; ok {
			return n
		}
		n := "#" + strconv.Itoa(len(g.seen)+1)
		g.seen[id] = n
		return n
	})
}

// goldenRingHello is the hello of the phone of 1.3. With ring, it
// declares the feature and a ring object, which 0.4.0 ignores.
func goldenRingHello(ring bool) string {
	feats := append([]string{}, phone13...)
	if ring {
		feats = append(feats, "ring")
	}
	b, _ := json.Marshal(feats)
	h := `{"op":"hello","contract":"1.3","features":` + string(b) + `,"name":"Phone 13"`
	if ring {
		h += `,"ring":{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"https://hub.example.org/push/v1/ring","seq":1766570000123}`
	}
	return h + "}"
}

// goldenScenario runs the script; inspect, when not nil, sees the Inbox at
// its end.
func goldenScenario(t *testing.T, ring bool, inspect func(*Core)) map[string]map[string][]string {
	t.Helper()
	c, rec := wakeCore(t)
	clock := goldenT0
	at(t, &clock)
	c.SetLocation(zoneFor(clock, 12))
	addCard(t, c)
	addDevice(t, c, macAID, contract.DeviceDesktop, "Mac", "ask", "result", "status")
	addDevice(t, c, phone13AID, contract.DevicePhone, "Phone 13", phone13...)
	if _, err := c.PatchPolicy([]byte(`{"ring_hosts":["hub.example.org"]}`)); err != nil {
		t.Fatal(err)
	}
	var q contract.Query
	if err := json.Unmarshal([]byte(goldenRingHello(ring)), &q); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(phone13AID, q); err != nil {
		t.Fatal(err)
	}
	idle := func(s int) *int { return &s }
	thread := "claude:golden"

	// A task with a milestone, a text, a notice, a request answered on the
	// phone, a request made while the owner types and then withdrawn, and
	// its result while the owner is away.
	t1, _, err := c.StartTask(TaskRequest{Thread: thread, Agent: "Claude Code", App: "claude-code", Title: "Fix the login test"})
	if err != nil {
		t.Fatal(err)
	}
	c.TaskStatus(t1.ID, contract.Status{State: "running", Ev: contract.EvMilestone, Step: "Run the tests", N: 1, Of: 2})
	c.Say(t1.ID, "Halfway there", nil)
	c.Notify(NoticeRequest{Text: "The disk is almost full", Thread: thread})
	a1, err := c.CreateAsk(AskRequest{Text: "Bash: npm test", Risk: 1, TaskID: t1.ID, Thread: thread, Tool: "Bash", Command: "npm test", Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	clock += 5
	c.Receive(phoneAID, contract.Message{ID: "m-answer-1", Kind: contract.KindAnswer, At: clock, ReplyTo: a1.Msg.ID, Answer: &contract.Answer{Choice: &zero}}, nil)
	a2, err := c.CreateAsk(AskRequest{Text: "Write: config.yaml", Risk: 1, TaskID: t1.ID, Thread: thread, Detail: "content", IdleS: idle(5), Source: "hook:claude"})
	if err != nil {
		t.Fatal(err)
	}
	clock += 5
	c.CancelAsk(a2.Msg.ID)
	clock += 30
	if err := c.Finish(t1.ID, "done", "All 214 tests pass.", ""); err != nil {
		t.Fatal(err)
	}
	// A task that fails while the owner types, and one that fails away.
	t2, _, _ := c.StartTask(TaskRequest{Thread: thread, Agent: "Claude Code", App: "claude-code", Title: "Deploy"})
	c.finish(t2.ID, "failed", "Claude Code stopped: a server error.", "", idle(5))
	t3, _, _ := c.StartTask(TaskRequest{Thread: thread, Agent: "Claude Code", App: "claude-code", Title: "Migrate"})
	c.finish(t3.ID, "failed", "Claude Code stopped: the rate limit was reached.", "", nil)
	// The agent needs the owner at the computer, without a task shown.
	c.Turn(Turn{Event: "attention", Source: "hook:claude", SourceRef: "sess-golden", Thread: thread, Agent: "Claude Code", Text: "Claude needs your input"})
	// The interval of wakes passes.
	clock += 300
	c.sendWakes()
	c.wk.out.Wait()
	if inspect != nil {
		inspect(c)
	}

	g := &goldenNormal{seen: map[string]string{}}
	out := map[string]map[string][]string{"copies": {}, "wakes": {}}
	names := map[string]string{cardAID: "card", phoneAID: "phone", macAID: "desktop", phone13AID: "phone13"}
	aids := []string{cardAID, phoneAID, macAID, phone13AID}
	for _, aid := range aids {
		ds, err := c.st.DeliveriesTo(aid)
		if err != nil {
			t.Fatal(err)
		}
		list := []string{}
		for _, d := range ds {
			list = append(list, g.text(d.State+" next="+strconv.FormatInt(max(d.NextAt-goldenT0, 0), 10)+" "+string(d.Body)))
		}
		out["copies"][names[aid]] = list
	}
	for _, aid := range []string{phoneAID, phone13AID} {
		list := []string{}
		for _, x := range rec.to(aid) {
			if x.Skill == contract.CapMessage && json.Valid([]byte(x.Args)) && goldenWake(x.Args) {
				list = append(list, x.Args)
			}
		}
		out["wakes"][names[aid]] = list
	}
	return out
}

func goldenWake(args string) bool {
	var m struct {
		Kind string `json:"kind"`
	}
	json.Unmarshal([]byte(args), &m)
	return m.Kind == KindWake
}

func TestGoldenAgainst040(t *testing.T) {
	if os.Getenv("ANET_INBOX_GOLDEN_WRITE") != "" {
		got := goldenScenario(t, false, nil)
		b, _ := json.MarshalIndent(got, "", "  ")
		os.MkdirAll(filepath.Dir(goldenFile), 0o755)
		if err := os.WriteFile(goldenFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(goldenFile)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]map[string][]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	compare := func(name string, got map[string]map[string][]string, skipWakes string) {
		for _, part := range []string{"copies", "wakes"} {
			keys := []string{}
			for k := range want[part] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if part == "wakes" && k == skipWakes {
					continue
				}
				w, g := want[part][k], got[part][k]
				if len(w) != len(g) {
					t.Errorf("%s: %s of %s: %d, 0.4.0 had %d\n got %q\nwant %q", name, part, k, len(g), len(w), g, w)
					continue
				}
				for i := range w {
					if w[i] != g[i] {
						t.Errorf("%s: %s of %s [%d]:\n got %s\nwant %s", name, part, k, i, g[i], w[i])
					}
				}
			}
		}
	}
	compare("no phone armed", goldenScenario(t, false, nil), "")
	compare("phone 13 armed", goldenScenario(t, true, goldenArmed(t)), "phone13")
}
