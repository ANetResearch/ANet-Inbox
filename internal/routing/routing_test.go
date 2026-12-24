package routing

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	card    = Device{AID: "card-1", Kind: Card}
	card2   = Device{AID: "card-2", Kind: Card}
	phone   = Device{AID: "phone-1", Kind: Phone}
	desktop = Device{AID: "mac-1", Kind: Desktop}
	noon    = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	night   = time.Date(2026, 12, 11, 23, 15, 0, 0, time.UTC)
)

func TestDefaultMatrix(t *testing.T) {
	p := Default()
	if err := p.Check(); err != nil {
		t.Fatal(err)
	}
	type want struct {
		send bool
		pri  int
	}
	for _, c := range []struct {
		name string
		ev   Event
		d    Device
		w    want
	}{
		{"decision to a card", Event{Class: Decisions, Pri: 2}, card, want{true, 2}},
		{"decision to a phone", Event{Class: Decisions, Pri: 2}, phone, want{true, 2}},
		{"started on the card that submitted it", Event{Class: Lifecycle, Ev: EvStarted, TaskID: "t", TaskFrom: "card-1"}, card, want{true, 0}},
		{"started on another card", Event{Class: Lifecycle, Ev: EvStarted, TaskID: "t", TaskFrom: "card-1"}, card2, want{false, 0}},
		{"started of an agent task on a card", Event{Class: Lifecycle, Ev: EvStarted, TaskID: "t"}, card, want{false, 0}},
		{"started on a phone", Event{Class: Lifecycle, Ev: EvStarted, TaskID: "t"}, phone, want{true, 0}},
		{"started on a desktop", Event{Class: Lifecycle, Ev: EvStarted, TaskID: "t"}, desktop, want{true, 0}},
		{"waiting not on a card", Event{Class: Lifecycle, Ev: EvWaiting, TaskID: "t"}, card, want{false, 0}},
		{"waiting not on a phone", Event{Class: Lifecycle, Ev: EvWaiting, TaskID: "t"}, phone, want{false, 0}},
		{"waiting on a desktop", Event{Class: Lifecycle, Ev: EvWaiting, TaskID: "t"}, desktop, want{true, 0}},
		{"short task done on a card: silent", Event{Class: Lifecycle, Ev: EvDone, TaskID: "t", TaskTook: 30}, card, want{true, 0}},
		{"long task done on a card: normal", Event{Class: Lifecycle, Ev: EvDone, TaskID: "t", TaskTook: 300}, card, want{true, 1}},
		{"done of the card's own task: normal", Event{Class: Lifecycle, Ev: EvDone, TaskID: "t", TaskFrom: "card-1", TaskTook: 5}, card, want{true, 1}},
		{"done on a phone: normal", Event{Class: Lifecycle, Ev: EvDone, TaskID: "t", TaskTook: 5}, phone, want{true, 1}},
		{"failed on a card: urgent", Event{Class: Lifecycle, Ev: EvFailed, TaskID: "t"}, card, want{true, 2}},
		{"failed on a phone: urgent", Event{Class: Lifecycle, Ev: EvFailed, TaskID: "t"}, phone, want{true, 2}},
		{"cancelled: silent", Event{Class: Lifecycle, Ev: EvCancelled, TaskID: "t"}, card, want{true, 0}},
		{"milestone not on a card", Event{Class: Progress, Ev: EvMilestone, TaskID: "t"}, card, want{false, 0}},
		{"milestone on a phone: silent", Event{Class: Progress, Ev: EvMilestone, TaskID: "t", Pri: 1}, phone, want{true, 0}},
		{"milestone on a desktop", Event{Class: Progress, Ev: EvMilestone, TaskID: "t"}, desktop, want{true, 0}},
		{"step not by default", Event{Class: Progress, Ev: EvStep, TaskID: "t"}, desktop, want{false, 0}},
		{"agent text on a card", Event{Class: Conversation, Ev: EvAgent, Pri: 1}, card, want{true, 1}},
		{"owner text not on a card", Event{Class: Conversation, Ev: EvOwner, Pri: 1}, card, want{false, 0}},
		{"owner text on a phone", Event{Class: Conversation, Ev: EvOwner, Pri: 1}, phone, want{true, 1}},
		{"notice by its priority", Event{Class: Notices, Pri: 2}, card, want{true, 2}},
	} {
		r := p.Route(c.ev, c.d, noon)
		if r.Send != c.w.send || (r.Send && r.Pri != c.w.pri) {
			t.Errorf("%s: %+v, want send=%v pri=%d", c.name, r, c.w.send, c.w.pri)
		}
	}
}

func TestSwitches(t *testing.T) {
	p, err := Patch(Default(), []byte(`{
		"classes": {"card": {"progress": true}},
		"devices": {"card-2": {"decisions": false}},
		"agents": [{"thread": "mcp:*", "routing": false}, {"thread": "claude:*", "progress": "all", "card_titles": false}, {"thread": "*"}],
		"apps": {"anet-one": false}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r := p.Route(Event{Class: Progress, Ev: EvMilestone, TaskID: "t", Thread: "claude:x"}, card, noon); !r.Send || r.CKey != "progress:t" || r.Every != 600 {
		t.Errorf("card progress switched on: %+v", r)
	}
	if r := p.Route(Event{Class: Progress, Ev: EvStep, TaskID: "t", Thread: "claude:x"}, phone, noon); !r.Send || r.Every != 60 {
		t.Errorf("steps for claude:*: %+v", r)
	}
	if r := p.Route(Event{Class: Progress, Ev: EvStep, TaskID: "t", Thread: "other"}, phone, noon); r.Send {
		t.Errorf("steps for other agents: %+v", r)
	}
	if r := p.Route(Event{Class: Decisions, Thread: "claude:x"}, card2, noon); r.Send {
		t.Errorf("decisions switched off for card-2: %+v", r)
	}
	if r := p.Route(Event{Class: Decisions, Thread: "claude:x"}, card, noon); !r.Send {
		t.Errorf("decisions for card-1: %+v", r)
	}
	if r := p.Route(Event{Class: Notices, Thread: "mcp:release"}, desktop, noon); r.Send {
		t.Errorf("routing off for mcp:*: %+v", r)
	}
	if r := p.Route(Event{Class: Notices, Thread: "x", App: "anet-one"}, desktop, noon); r.Send {
		t.Errorf("application switched off: %+v", r)
	}
	if p.CardTitles("claude:x") || !p.CardTitles("other") {
		t.Error("card titles")
	}
	for _, c := range []struct {
		thread, app, form, want string
	}{
		{"claude:x", "claude-code", "", Always},
		{"claude:x", "claude-code", "confirm", Always},
		{"claude:x", "claude-code", "question", Away},
		{"claude:x", "claude-code", "plan", Away},
		{"claude:x", "claude-code", "multi", Away},
		{"mcp:x", "mcp", "", Never},
		{"x", "anet-one", "", Never},
	} {
		if got := p.DecisionMode(c.thread, c.app, c.form); got != c.want {
			t.Errorf("DecisionMode(%s, %s, %s) = %s, want %s", c.thread, c.app, c.form, got, c.want)
		}
	}
}

func TestQuietHours(t *testing.T) {
	p := Default()
	loc := time.FixedZone("CST", 8*3600)
	for _, c := range []struct {
		at    time.Time
		quiet bool
		end   time.Time
	}{
		{time.Date(2026, 12, 11, 21, 59, 0, 0, loc), false, time.Time{}},
		{time.Date(2026, 12, 11, 22, 0, 0, 0, loc), true, time.Date(2026, 12, 12, 7, 30, 0, 0, loc)},
		{time.Date(2026, 12, 12, 3, 0, 0, 0, loc), true, time.Date(2026, 12, 12, 7, 30, 0, 0, loc)},
		{time.Date(2026, 12, 12, 7, 30, 0, 0, loc), false, time.Time{}},
		{time.Date(2026, 12, 31, 23, 0, 0, 0, loc), true, time.Date(2027, 1, 1, 7, 30, 0, 0, loc)},
	} {
		end, q := p.QuietUntil(Card, c.at)
		if q != c.quiet || !end.Equal(c.end) {
			t.Errorf("%v: quiet=%v until %v, want %v until %v", c.at, q, end, c.quiet, c.end)
		}
		if _, q := p.QuietUntil(Phone, c.at); q {
			t.Errorf("%v: phones are not quiet by default", c.at)
		}
	}
	// Daytime quiet hours that do not cross midnight.
	p2, _ := Patch(p, []byte(`{"quiet": {"phone": {"on": true, "from": "13:00", "to": "14:00"}}}`))
	if end, q := p2.QuietUntil(Phone, time.Date(2026, 12, 11, 13, 30, 0, 0, loc)); !q || end.Hour() != 14 {
		t.Errorf("13:30: %v %v", end, q)
	}
	// Requests are held for the card, other messages lose their alert;
	// phones are not affected.
	ask := p.Route(Event{Class: Decisions, Pri: 2}, card, night)
	end, _ := p.QuietUntil(Card, night)
	if !ask.Send || ask.HoldUntil != end.Unix() || ask.Quiet || ask.Pri != 2 {
		t.Errorf("held request %+v", ask)
	}
	if r := p.Route(Event{Class: Decisions, Pri: 2}, phone, night); r.HoldUntil != 0 || !r.Wake {
		t.Errorf("phone request at night %+v", r)
	}
	if r := p.Route(Event{Class: Lifecycle, Ev: EvFailed, TaskID: "t"}, card, night); r.Pri != 0 {
		t.Errorf("failure at night %+v", r)
	}
	if r := p.Route(Event{Class: Notices, Pri: 2}, phone, night); r.Pri != 2 {
		t.Errorf("phone notice at night %+v", r)
	}
	for mode, check := range map[string]func(Route) bool{
		"quiet":   func(r Route) bool { return r.Quiet && r.HoldUntil == 0 },
		"deliver": func(r Route) bool { return !r.Quiet && r.HoldUntil == 0 },
	} {
		pm, err := Patch(p, []byte(`{"quiet": {"card": {"asks": "`+mode+`"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if r := pm.Route(Event{Class: Decisions, Pri: 2}, card, night); !check(r) {
			t.Errorf("mode %s: %+v", mode, r)
		}
	}
	// A card that would alert for a quiet request keeps it until the
	// quiet hours end instead.
	pq, _ := Patch(p, []byte(`{"quiet": {"card": {"asks": "quiet"}}}`))
	loud := card
	loud.Alerts = true
	if r := pq.Route(Event{Class: Decisions, Pri: 2}, loud, night); r.Quiet || r.HoldUntil == 0 {
		t.Errorf("quiet request to a card without quiet %+v", r)
	}
}

func TestBudget(t *testing.T) {
	b := NewBudgets()
	lim := Budget{Alerting: 2, Silent: 3}
	var got []int
	for i := 0; i < 7; i++ {
		pri, ok := b.Admit("card-1", 1, "Claude Code", lim, 1000+int64(i))
		if !ok {
			pri = -1
		}
		got = append(got, pri)
	}
	// Two alert, three go silently, two are held back.
	if want := []int{1, 1, 0, 0, 0, -1, -1}; !equal(got, want) {
		t.Fatalf("admitted %v, want %v", got, want)
	}
	if pri, ok := b.Admit("card-2", 2, "x", lim, 1000); !ok || pri != 2 {
		t.Fatal("budgets are per card")
	}
	if ds := b.Due(1000 + WindowSeconds - 1); len(ds) != 0 {
		t.Fatalf("digest before the hour ended: %+v", ds)
	}
	ds := b.Due(1000 + WindowSeconds)
	// Three lost their alert and two were not sent: the digest counts five.
	if len(ds) != 1 || ds[0].Device != "card-1" || ds[0].Count != 5 || ds[0].Agent != "Claude Code" {
		t.Fatalf("digests %+v", ds)
	}
	// A new window starts with the next message.
	if pri, ok := b.Admit("card-1", 1, "a", lim, 1000+WindowSeconds+5); !ok || pri != 1 {
		t.Fatal("the new window has no budget")
	}
	// A window that ends while messages arrive gives its digest too.
	b.Admit("card-1", 1, "a", lim, 1000+WindowSeconds+6)
	b.Admit("card-1", 1, "b", lim, 1000+WindowSeconds+7)
	b.Admit("card-1", 1, "x", lim, 1000+2*WindowSeconds+10)
	if ds := b.Due(1000 + 2*WindowSeconds + 10); len(ds) != 1 || ds[0].Count != 1 || ds[0].Agent != "b" {
		t.Fatalf("digest of the closed window %+v", ds)
	}
	// Concurrent use.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			b.Admit("card-3", i%3, "c", lim, 5000)
			b.Due(5000)
		}(i)
	}
	wg.Wait()
	// Requests and closes never count: Route says so.
	if r := Default().Route(Event{Class: Decisions}, card, noon); r.Budget {
		t.Fatal("a request counts toward the budget")
	}
	if r := Default().Route(Event{Class: Notices}, card, noon); !r.Budget {
		t.Fatal("a notice to a card does not count toward the budget")
	}
	if r := Default().Route(Event{Class: Notices}, phone, noon); r.Budget {
		t.Fatal("a phone has no budget")
	}
}

func equal(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWake(t *testing.T) {
	p := Default()
	if r := p.Route(Event{Class: Decisions, Pri: 2}, phone, noon); !r.Wake {
		t.Error("a request wakes a phone")
	}
	if r := p.Route(Event{Class: Progress, Ev: EvMilestone, TaskID: "t"}, phone, noon); r.Wake {
		t.Error("silent progress does not wake a phone")
	}
	if r := p.Route(Event{Class: Decisions, Pri: 2}, card, noon); r.Wake {
		t.Error("cards are woken on the local network, not by this switch")
	}
	p2, _ := Patch(p, []byte(`{"phone_wake": false}`))
	if r := p2.Route(Event{Class: Decisions, Pri: 2}, phone, noon); r.Wake {
		t.Error("the switch is off")
	}
	if p.WakeEvery != 120 {
		t.Errorf("default interval %d", p.WakeEvery)
	}
	for _, bad := range []string{`{"phone_wake_every_s": 29}`, `{"phone_wake_every_s": 3601}`} {
		if _, err := Patch(p, []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	// Quiet hours of phones: nothing that is not a request wakes; a held
	// request wakes when the hold ends, a quiet one never, one delivered as
	// it is at once.
	q, _ := Patch(p, []byte(`{"quiet": {"phone": {"on": true}}}`))
	if r := q.Route(Event{Class: Notices, Pri: 2}, phone, night); r.Wake {
		t.Errorf("an urgent notice during quiet hours %+v", r)
	}
	if r := q.Route(Event{Class: Lifecycle, Ev: EvFailed, TaskID: "t"}, phone, night); r.Wake {
		t.Errorf("a failure during quiet hours %+v", r)
	}
	if r := q.Route(Event{Class: Decisions, Pri: 2}, phone, night); !r.Wake || r.HoldUntil == 0 {
		t.Errorf("a held request %+v", r)
	}
	q2, _ := Patch(q, []byte(`{"quiet": {"phone": {"asks": "quiet"}}}`))
	if r := q2.Route(Event{Class: Decisions, Pri: 2}, phone, night); r.Wake || !r.Quiet {
		t.Errorf("a quiet request %+v", r)
	}
	q3, _ := Patch(q, []byte(`{"quiet": {"phone": {"asks": "deliver"}}}`))
	if r := q3.Route(Event{Class: Decisions, Pri: 2}, phone, night); !r.Wake || r.HoldUntil != 0 {
		t.Errorf("a request delivered as it is %+v", r)
	}
}

func TestPatchAndCheck(t *testing.T) {
	p := Default()
	q, err := Patch(p, []byte(`{"card_budget": {"alerting": 10}, "quiet": {"card": {"from": "23:00"}}, "redact": false}`))
	if err != nil {
		t.Fatal(err)
	}
	if q.CardBudget.Alerting != 10 || q.CardBudget.Silent != 30 || q.Quiet[Card].From != "23:00" || q.Quiet[Card].To != "07:30" || q.Redact {
		t.Fatalf("merged %+v", q)
	}
	// null takes the default back.
	r, err := Patch(q, []byte(`{"redact": null, "quiet": {"card": null}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Redact || r.Quiet[Card].From != "22:00" {
		t.Fatalf("defaults after null: %+v", r)
	}
	// Stored and parsed again, the policy is the same.
	b, _ := json.Marshal(q)
	back, err := Parse(string(b))
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := json.Marshal(back)
	if string(b) != string(b2) {
		t.Fatalf("round trip:\n%s\n%s", b, b2)
	}
	for _, bad := range []string{
		`[]`, `{"quiet": {"card": {"from": "25:00"}}}`, `{"quiet": {"card": {"asks": "drop"}}}`,
		`{"classes": {"watch": {}}}`, `{"agents": [{"thread": "a b"}]}`, `{"agents": [{"thread": "x", "progress": "some"}]}`,
		`{"card_budget": {"alerting": -1}}`, `{"retention": {"content_days": -5}}`, `{"visible_after_s": 100000}`,
		`{"progress_every_s": {"card": -1}}`, `not json`,
	} {
		if _, err := Patch(p, []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := Parse(""); err != nil {
		t.Fatal(err)
	}
	if got, _ := Parse(`{"retention": {"content_days": 0}}`); got.Retention.ContentDays != 0 || got.Retention.AuditDays != 90 {
		t.Fatalf("retention %+v", got.Retention)
	}
	if !strings.Contains(Default().Agent("claude:anet-card").Progress, "milestones") {
		t.Fatal("default agent rule")
	}
}

func TestRingSwitches(t *testing.T) {
	p := Default()
	if !p.PhoneRing || p.RingHosts == nil || len(p.RingHosts) != 0 {
		t.Fatalf("defaults %v %v", p.PhoneRing, p.RingHosts)
	}
	p2, err := Patch(p, []byte(`{"phone_ring": false, "ring_hosts": ["relay.example.net", "hub.example.org"]}`))
	if err != nil || p2.PhoneRing || len(p2.RingHosts) != 2 {
		t.Fatalf("patch %+v %v", p2.RingHosts, err)
	}
	p3, err := Patch(p2, []byte(`{"ring_hosts": null}`))
	if err != nil || p3.RingHosts == nil || len(p3.RingHosts) != 0 {
		t.Fatalf("reset %v %v", p3.RingHosts, err)
	}
	for _, bad := range []string{`{"ring_hosts": ["10.0.0.1"]}`, `{"ring_hosts": ["Hub.Example.org"]}`, `{"ring_hosts": ["hub.example.org:443"]}`,
		`{"ring_hosts": [""]}`, `{"ring_hosts": ["a..b"]}`, `{"ring_hosts": ["x.123"]}`,
		`{"ring_hosts": ["a","b","c","d","e","f","g","h","i","j","k","l","m","n","o","p","q"]}`} {
		if _, err := Patch(p, []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
