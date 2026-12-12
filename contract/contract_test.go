package contract

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func load(t *testing.T, name string, into any) {
	t.Helper()
	b, err := os.ReadFile("vectors/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestValidateVectors(t *testing.T) {
	var v struct {
		Cases []struct {
			Name    string  `json:"name"`
			Valid   bool    `json:"valid"`
			Code    string  `json:"code"`
			Message Message `json:"message"`
		} `json:"cases"`
	}
	load(t, "validate.json", &v)
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range v.Cases {
		err := Validate(&c.Message)
		if c.Valid && err != nil {
			t.Errorf("%s: refused: %v", c.Name, err)
		}
		if !c.Valid {
			var e *Error
			if !errors.As(err, &e) {
				t.Errorf("%s: accepted, want %s", c.Name, c.Code)
			} else if e.Code != c.Code {
				t.Errorf("%s: code %s, want %s", c.Name, e.Code, c.Code)
			}
		}
	}
}

func TestFitVectors(t *testing.T) {
	var v struct {
		Cases []struct {
			Name    string  `json:"name"`
			Device  string  `json:"device"`
			Message Message `json:"message"`
			Expect  Message `json:"expect"`
		} `json:"cases"`
	}
	load(t, "fit.json", &v)
	for _, c := range v.Cases {
		got := Fit(c.Message, DefaultLimits(c.Device))
		if !reflect.DeepEqual(got, c.Expect) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(c.Expect)
			t.Errorf("%s:\n got  %s\n want %s", c.Name, g, w)
		}
	}
}

func TestClip(t *testing.T) {
	for _, s := range []string{"", "abc", strings.Repeat("中", 100), strings.Repeat("a", 300), "ab中文" + strings.Repeat("é", 200)} {
		for max := 0; max < 260; max += 7 {
			c := Clip(s, max)
			if len(c) > max || !utf8.ValidString(c) {
				t.Fatalf("Clip(%q…, %d) = %d bytes, valid=%v", s[:min(len(s), 8)], max, len(c), utf8.ValidString(c))
			}
			if len(s) <= max && c != s {
				t.Fatalf("Clip changed a string that fits")
			}
		}
	}
}

func TestPair(t *testing.T) {
	code := NewPairCode()
	if len(code) != 10 {
		t.Fatalf("code %q", code)
	}
	p := PairText{AID: "bafyreiexampleexampleexampleexampleexampleexampleexample", Code: code, Name: "dev;box=1", Exp: 1796800000}
	q, err := ParsePairText(p.String())
	if err != nil || q.AID != p.AID || q.Code != code || q.Exp != p.Exp || strings.ContainsAny(q.Name, ";=") {
		t.Fatalf("round trip: %+v %v", q, err)
	}
	proof := PairProof(strings.ToLower(code[:5])+"-"+code[5:], "bdevice", p.AID)
	if !CheckPairProof(proof, code, "bdevice", p.AID) {
		t.Fatal("proof with a typed code does not verify")
	}
	if CheckPairProof(proof, code, "bother", p.AID) {
		t.Fatal("proof verifies for another device")
	}
	if id := NewID("a-"); len(id) != 18 || !ValidToken(id, MaxIDLen) {
		t.Fatalf("id %q", id)
	}
}

func TestCheckAsk(t *testing.T) {
	base := func() Ask {
		return Ask{Type: AskChoice, Risk: 0, Expires: 1796800500, Options: []string{"A", "B", "Skip"}, Deny: 2}
	}
	q2 := []Question{{Text: "One?", Options: []QOption{{Label: "x"}, {Label: "y"}}}, {Text: "Two?", Free: 100}}
	for _, c := range []struct {
		name string
		edit func(*Ask)
		ok   bool
	}{
		{"plain choice", func(a *Ask) {}, true},
		{"unknown form", func(a *Ask) { a.Form = "poll" }, false},
		{"confirm needs an approval", func(a *Ask) { a.Form = FormConfirm }, false},
		{"plan as approval", func(a *Ask) {
			a.Type, a.Form, a.Options, a.Deny = AskApproval, FormPlan, []string{"Approve plan", "Keep planning"}, 1
		}, true},
		{"question needs a choice", func(a *Ask) { a.Type, a.Form, a.Deny = AskApproval, FormQuestion, 1 }, false},
		{"question with free text", func(a *Ask) { a.Form, a.Free = FormQuestion, 500 }, true},
		{"free text above the limit", func(a *Ask) { a.Form, a.Free = FormQuestion, MaxFree+1 }, false},
		{"free text on a plain choice", func(a *Ask) { a.Free = 10 }, false},
		{"free text only", func(a *Ask) { a.Form, a.Free, a.Options, a.Deny = FormQuestion, 10, []string{"Skip"}, 0 }, true},
		{"multi without a range", func(a *Ask) { a.Form = FormMulti }, false},
		{"multi within the options", func(a *Ask) { a.Form, a.Multi = FormMulti, &Range{Min: 1, Max: 2} }, true},
		{"multi above the options", func(a *Ask) { a.Form, a.Multi = FormMulti, &Range{Min: 1, Max: 3} }, false},
		{"multi min above max", func(a *Ask) { a.Form, a.Multi = FormMulti, &Range{Min: 2, Max: 1} }, false},
		{"multi on a question", func(a *Ask) { a.Form, a.Multi = FormQuestion, &Range{Min: 1, Max: 1} }, false},
		{"several questions", func(a *Ask) {
			a.Form, a.Questions, a.Options, a.Deny = FormQuestions, q2, []string{"Answer", "Skip"}, 1
		}, true},
		{"five questions", func(a *Ask) {
			a.Form, a.Options, a.Deny = FormQuestions, []string{"Answer", "Skip"}, 1
			a.Questions = []Question{q2[0], q2[1], q2[0], q2[1], q2[0]}
		}, false},
		{"questions without the form", func(a *Ask) { a.Questions = q2 }, false},
		{"a question with one option and no free text", func(a *Ask) {
			a.Form, a.Options, a.Deny = FormQuestions, []string{"Answer", "Skip"}, 1
			a.Questions = []Question{{Text: "One?", Options: []QOption{{Label: "x"}}}}
		}, false},
		{"a header that is too long", func(a *Ask) {
			a.Form, a.Options, a.Deny = FormQuestions, []string{"Answer", "Skip"}, 1
			a.Questions = []Question{{Text: "One?", Header: "Thirteen chars", Free: 10}}
		}, false},
		{"labels twice", func(a *Ask) {
			a.Form, a.Options, a.Deny = FormQuestions, []string{"Answer", "Skip"}, 1
			a.Questions = []Question{{Text: "One?", Options: []QOption{{Label: "x"}, {Label: "x"}}}}
		}, false},
		{"default names an option", func(a *Ask) { d := 1; a.Default = &d }, true},
		{"default beyond the options", func(a *Ask) { d := 3; a.Default = &d }, false},
	} {
		a := base()
		c.edit(&a)
		err := CheckAsk(&a)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func TestVersionsAndSurfaces(t *testing.T) {
	for _, c := range []struct {
		v, want string
		ok      bool
	}{{"", "1.0", true}, {"", "1.1", false}, {"1.1", "1.1", true}, {"1.10", "1.2", true}, {"2.0", "1.1", true}, {"1.0", "1.1", false}} {
		if AtLeast(c.v, c.want) != c.ok {
			t.Errorf("AtLeast(%q, %q) != %v", c.v, c.want, c.ok)
		}
	}
	for _, v := range []string{"", ViaApp, ViaCard, ViaPanel} {
		if RemoteSurface(v) {
			t.Errorf("%q counted as remote", v)
		}
	}
	for _, v := range []string{ViaNotification, ViaWidget, ViaWatch, ViaLiveActivity, ViaRemoteControl, "car"} {
		if !RemoteSurface(v) {
			t.Errorf("%q not counted as remote", v)
		}
	}
	for _, f := range InboxFeatures {
		if !slices.Contains(DeviceFeatures, f) {
			t.Errorf("Inbox feature %s is not a device feature", f)
		}
	}
}

func TestAnswerable(t *testing.T) {
	card := Receiver{Kind: DeviceCard, Features: []string{FeatAsk}, Limits: DefaultLimits(DeviceCard)}
	reg := Receiver{Kind: DeviceRegistrar, Features: []string{FeatAsk}, Limits: DefaultLimits(DeviceRegistrar)}
	m := Message{ID: "a-1", Kind: KindAsk, At: 1, Text: "x", Ask: &Ask{Type: AskApproval, Expires: 2, Options: []string{"Allow once", "Deny"}, Deny: 1}}
	if !Answerable(m, card) || Answerable(m, reg) {
		t.Fatal("a card answers an approval; a registrar never")
	}
	if _, ok := Shape(m, reg, TextsFor("en")); ok {
		t.Fatal("a registrar receives nothing")
	}
	m.Ask.Form, m.Ask.Type, m.Ask.Options, m.Ask.Deny, m.Ask.Free = FormQuestion, AskChoice, []string{"Skip"}, 0, 10
	if Answerable(m, card) {
		t.Fatal("a card cannot answer a question in free text")
	}
	if got, _ := Shape(m, card, TextsFor("zh")); got.Kind != KindNotice || !strings.HasPrefix(got.Text, "需要在其他设备上回答") {
		t.Fatalf("notice %+v", got)
	}
}

// A card that answers by voice (firmware 0.6.0) receives a question with
// free text as the form question with its free text bounded by its text,
// and nothing else of the form; other forms are as before.
func TestQuestionVoice(t *testing.T) {
	card := Receiver{Kind: DeviceCard, Contract: "1.0", Features: []string{FeatAsk, FeatQuestionVoice}, Limits: DefaultLimits(DeviceCard)}
	q := &Ask{Type: AskChoice, Form: FormQuestion, Expires: 2, Options: []string{"Skip"}, Deny: 0, Free: 2000, Src: "hook:claude", Default: ptrInt(0)}
	m := Message{ID: "a-1", Kind: KindAsk, At: 1, Text: "Which branch?", Ask: q}
	if !Answerable(m, card) {
		t.Fatal("a card with question.voice answers a question in free text")
	}
	got, ok := Shape(m, card, TextsFor("en"))
	if !ok || got.Kind != KindAsk || got.Ask.Form != FormQuestion || got.Ask.Free != 191 || got.Ask.Src != "" || got.Ask.Default != nil {
		t.Fatalf("shaped %+v %+v", got, got.Ask)
	}
	// Without free text the question is a choice, as for any card.
	m.Ask = &Ask{Type: AskChoice, Form: FormQuestion, Expires: 2, Options: []string{"main", "dev", "Skip"}, Deny: 2}
	if got, ok := Shape(m, card, TextsFor("en")); !ok || got.Ask.Form != "" || got.Ask.Free != 0 {
		t.Fatalf("choice %+v", got.Ask)
	}
	// An elicitation is not answered by voice.
	m.Ask = &Ask{Type: AskChoice, Form: FormElicitation, Expires: 2, Options: []string{"Decline"}, Deny: 0, Free: 100}
	if Answerable(m, card) {
		t.Fatal("a card does not answer an elicitation in free text")
	}
}

func ptrInt(i int) *int { return &i }
