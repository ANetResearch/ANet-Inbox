package contract

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the generated vectors (shape.json, the outputs of ring.json)")

type namedReceiver struct {
	Name string `json:"name"`
	Receiver
}

type shapeCase struct {
	Name    string                     `json:"name"`
	Message Message                    `json:"message"`
	Expect  map[string]json.RawMessage `json:"expect"`
}

type shapeFile struct {
	Contract  string          `json:"contract"`
	About     string          `json:"about"`
	Texts     Texts           `json:"texts"`
	Receivers []namedReceiver `json:"receivers"`
	Cases     []shapeCase     `json:"cases"`
}

// TestShapeVectors checks Shape against vectors/shape.json. With -update
// it computes the expected messages and rewrites the file.
func TestShapeVectors(t *testing.T) {
	var v shapeFile
	load(t, "shape.json", &v)
	v.Texts = TextsFor("en")
	if len(v.Cases) == 0 || len(v.Receivers) == 0 {
		t.Fatal("no cases")
	}
	for i, c := range v.Cases {
		got := map[string]json.RawMessage{}
		for _, r := range v.Receivers {
			raw := json.RawMessage("null")
			if m, ok := Shape(c.Message, r.Receiver, v.Texts); ok {
				if err := Validate(&m); err != nil && !(m.Ask != nil && m.Ask.Form != "") {
					t.Errorf("%s → %s: the shaped message is not valid 1.0: %v", c.Name, r.Name, err)
				}
				raw, _ = json.Marshal(m)
			}
			got[r.Name] = raw
		}
		if *update {
			v.Cases[i].Expect = got
			continue
		}
		for _, r := range v.Receivers {
			want, ok := c.Expect[r.Name]
			if !ok || len(want) == 0 {
				t.Errorf("%s: no expectation for %s", c.Name, r.Name)
				continue
			}
			if !sameJSON(got[r.Name], want) {
				t.Errorf("%s → %s:\n got  %s\n want %s", c.Name, r.Name, got[r.Name], want)
			}
		}
	}
	if *update {
		if err := os.WriteFile("vectors/shape.json", formatShape(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// formatShape writes the vectors one message per line, in a stable order.
func formatShape(v shapeFile) []byte {
	var b bytes.Buffer
	enc := func(x any) string {
		var buf bytes.Buffer
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		e.Encode(x)
		return string(bytes.TrimSpace(buf.Bytes()))
	}
	fmt.Fprintf(&b, "{\n  \"contract\": %s,\n  \"about\": %s,\n  \"texts\": %s,\n  \"receivers\": [\n", enc(v.Contract), enc(v.About), enc(v.Texts))
	for i, r := range v.Receivers {
		fmt.Fprintf(&b, "    %s%s\n", enc(r), map[bool]string{true: ",", false: ""}[i < len(v.Receivers)-1])
	}
	b.WriteString("  ],\n  \"cases\": [\n")
	for i, c := range v.Cases {
		fmt.Fprintf(&b, "    {\"name\": %s,\n     \"message\": %s,\n     \"expect\": {\n", enc(c.Name), enc(c.Message))
		for j, r := range v.Receivers {
			raw := c.Expect[r.Name]
			fmt.Fprintf(&b, "       %s: %s%s\n", enc(r.Name), string(raw), map[bool]string{true: ",", false: ""}[j < len(v.Receivers)-1])
		}
		fmt.Fprintf(&b, "     }}%s\n", map[bool]string{true: ",", false: ""}[i < len(v.Cases)-1])
	}
	b.WriteString("  ]\n}\n")
	return b.Bytes()
}

// TestAnswerVectors checks Judge against vectors/answer.json.
func TestAnswerVectors(t *testing.T) {
	var v struct {
		Now      int64              `json:"now"`
		Surfaces map[string]Surface `json:"surfaces"`
		Asks     map[string]Ask     `json:"asks"`
		Cases    []struct {
			Name    string   `json:"name"`
			Ask     string   `json:"ask"`
			Surface string   `json:"surface"`
			Answer  Answer   `json:"answer"`
			Verdict *Verdict `json:"verdict"`
			Reason  string   `json:"reason"`
		} `json:"cases"`
	}
	load(t, "answer.json", &v)
	reasons := map[string]bool{}
	for _, c := range v.Cases {
		a, ok := v.Asks[c.Ask]
		if !ok {
			t.Fatalf("%s: no ask %s", c.Name, c.Ask)
		}
		if err := CheckAsk(&a); err != nil {
			t.Fatalf("%s: the ask is not valid: %v", c.Name, err)
		}
		got, reason := Judge(&a, &c.Answer, v.Surfaces[c.Surface], v.Now)
		if reason != c.Reason {
			t.Errorf("%s: reason %q, want %q", c.Name, reason, c.Reason)
			continue
		}
		reasons[reason] = true
		if c.Verdict != nil && !reflect.DeepEqual(got, *c.Verdict) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(c.Verdict)
			t.Errorf("%s:\n got  %s\n want %s", c.Name, g, w)
		}
	}
	for _, r := range []string{ReasonBadChoice, ReasonNeedsHold, ReasonScopeNotAllowed, ReasonRemoteSurface, ReasonTextRequired, ReasonBadValues, ReasonTextTooLong} {
		if !reasons[r] {
			t.Errorf("no vector for the refusal %s", r)
		}
	}
}

// TestSchema checks that the JSON Schema names the values this package
// defines: as an enumeration for the fields of 1.0, as examples for the
// fields of 1.1, whose unknown values a receiver treats as absent.
func TestSchema(t *testing.T) {
	b, err := os.ReadFile("schema/message.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Properties map[string]struct {
			Properties map[string]struct {
				Enum     []any `json:"enum"`
				Examples []any `json:"examples"`
			} `json:"properties"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	enum := func(obj, field string) []string {
		var out []string
		p := s.Properties[obj].Properties[field]
		for _, v := range append(p.Enum, p.Examples...) {
			out = append(out, fmt.Sprint(v))
		}
		return out
	}
	for _, c := range []struct {
		obj, field string
		want       []string
	}{
		{"ask", "form", Forms},
		{"ask", "category", Categories},
		{"status", "ev", []string{EvStarted, EvStep, EvMilestone, EvWaiting, EvResumed}},
		{"answer", "via", []string{ViaApp, ViaNotification, ViaWidget, ViaWatch, ViaLiveActivity, ViaCard, ViaPanel, ViaRemoteControl}},
		{"task", "app", []string{AppClaudeCode, AppANetOne, AppMCP, AppCLI, AppScheduler}},
	} {
		got := enum(c.obj, c.field)
		if !slices.Equal(got, c.want) {
			t.Errorf("schema %s.%s: %v, want %v", c.obj, c.field, got, c.want)
		}
	}
}
