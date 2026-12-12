package routing

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSessionSwitchDefaults(t *testing.T) {
	p := Default()
	phone := p.Access(Device{AID: "p", Kind: Phone})
	if !phone.Sessions || !phone.Prompts || phone.Transcripts != TranscriptsOff || phone.ToolOutput || phone.Resume {
		t.Fatalf("phone defaults %+v", phone)
	}
	desk := p.Access(Device{AID: "d", Kind: Desktop})
	if !desk.Prompts || desk.Transcripts != TranscriptsOff {
		t.Fatalf("desktop defaults %+v", desk)
	}
	if card := p.Access(Device{AID: "c", Kind: Card}); card.Prompts || card.Transcripts != TranscriptsOff || card.Resume {
		t.Fatalf("card defaults %+v", card)
	}
}

func TestSessionSwitchesByInboxClassAndDevice(t *testing.T) {
	p, err := Patch(Default(), []byte(`{"transcripts":"compact","resume":true,
		"classes":{"desktop":{"transcripts":"off"},"card":{"prompts":true,"transcripts":"compact","resume":true}},
		"devices":{"phone-2":{"prompts":false,"transcripts_tool_output":true,"resume":false}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if a := p.Access(Device{AID: "phone-1", Kind: Phone}); a.Transcripts != TranscriptsCompact || !a.Resume || !a.Prompts || a.ToolOutput {
		t.Errorf("phone-1 %+v", a)
	}
	if a := p.Access(Device{AID: "phone-2", Kind: Phone}); a.Transcripts != TranscriptsCompact || a.Resume || a.Prompts || !a.ToolOutput {
		t.Errorf("phone-2 %+v", a)
	}
	if a := p.Access(Device{AID: "mac", Kind: Desktop}); a.Transcripts != TranscriptsOff || !a.Resume {
		t.Errorf("desktop %+v", a)
	}
	// Cards never, whatever the policy says.
	if a := p.Access(Device{AID: "card", Kind: Card}); a.Prompts || a.Transcripts != TranscriptsOff || a.Resume {
		t.Errorf("card %+v", a)
	}
	// Tool output follows transcripts: without compact transcripts there is
	// no entry to read it from.
	q, _ := Patch(p, []byte(`{"transcripts":"off"}`))
	if a := q.Access(Device{AID: "phone-2", Kind: Phone}); a.ToolOutput || a.Transcripts != TranscriptsOff {
		t.Errorf("tool output without transcripts %+v", a)
	}
	// A class setting removed with null follows the Inbox again.
	r, err := Patch(p, []byte(`{"classes":{"desktop":{"transcripts":null}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if a := r.Access(Device{AID: "mac", Kind: Desktop}); a.Transcripts != TranscriptsCompact {
		t.Errorf("after null %+v", a)
	}
}

func TestTranscriptsMode(t *testing.T) {
	for _, c := range []struct {
		patch string
		want  string
		err   string
	}{
		{`{"transcripts":true}`, TranscriptsCompact, ""},
		{`{"transcripts":false}`, TranscriptsOff, ""},
		{`{"transcripts":"compact"}`, TranscriptsCompact, ""},
		{`{"transcripts":"full"}`, "", "transcripts: off or compact"},
		{`{"transcripts":3}`, "", "off or compact"},
		{`{"classes":{"phone":{"transcripts":"all"}}}`, "", "classes.phone.transcripts"},
		{`{"devices":{"x":{"transcripts":"all"}}}`, "", "devices.x.transcripts"},
	} {
		p, err := Patch(Default(), []byte(c.patch))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v, want %q", c.patch, err, c.err)
			}
			continue
		}
		if err != nil || string(p.Transcripts) != c.want {
			t.Errorf("%s: %q %v", c.patch, p.Transcripts, err)
		}
	}
	// A stored policy of 0.3.1 (without the switches) takes the defaults.
	old := Default()
	b, _ := json.Marshal(old)
	var m map[string]any
	json.Unmarshal(b, &m)
	for _, k := range []string{"sessions", "prompts", "transcripts", "transcripts_tool_output", "resume"} {
		delete(m, k)
	}
	b, _ = json.Marshal(m)
	p, err := Parse(string(b))
	if err != nil || !p.Sessions || !p.Prompts || p.Transcripts != TranscriptsOff || p.Resume {
		t.Fatalf("parse an older policy: %+v %v", p, err)
	}
}

func TestResultsAlertPhonesOnlyWhenAway(t *testing.T) {
	p := Default()
	noon := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	phone := Device{AID: "p", Kind: Phone}
	desk := Device{AID: "d", Kind: Desktop}
	for _, c := range []struct {
		ev      string
		present bool
		dev     Device
		pri     int
		wake    bool
	}{
		{EvDone, false, phone, 1, true},
		{EvDone, true, phone, 0, false},
		{EvFailed, false, phone, 2, true},
		{EvFailed, true, phone, 0, false},
		{EvDone, true, desk, 1, false},
	} {
		r := p.Route(Event{Class: Lifecycle, Ev: c.ev, Thread: "claude:x", Pri: 1, Present: c.present}, c.dev, noon)
		if !r.Send || r.Pri != c.pri || r.Wake != c.wake {
			t.Errorf("%s present=%v %s: %+v", c.ev, c.present, c.dev.Kind, r)
		}
	}
}
