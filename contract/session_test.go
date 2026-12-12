package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
)

// schemaAt reads a JSON Schema and follows a path of object keys.
func schemaAt(t *testing.T, file string, path ...string) map[string]any {
	t.Helper()
	b, err := os.ReadFile("schema/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var cur any
	if err := json.Unmarshal(b, &cur); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%s: no %v", file, path)
		}
		cur = m[p]
	}
	m, ok := cur.(map[string]any)
	if !ok {
		t.Fatalf("%s: %v is not an object", file, path)
	}
	return m
}

func strs(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			out = append(out, fmt.Sprint(x))
		}
	}
	return out
}

// TestSchema12 checks that the schemas name the values of contract 1.2.
func TestSchema12(t *testing.T) {
	for _, c := range []struct {
		file  string
		path  []string
		field string
		want  []string
	}{
		{"message.schema.json", []string{"properties", "task", "properties", "origin"}, "examples", []string{OriginOwner, OriginSystem}},
		{"message.schema.json", []string{"properties", "answer", "properties", "scope"}, "enum", []string{ScopeOnce, ScopeTask, ScopeTimed, ScopeSession}},
		{"query.schema.json", []string{"properties", "features", "items"}, "enum", DeviceFeatures},
		{"session.schema.json", []string{"$defs", "entry", "properties", "role"}, "examples", []string{RoleUser, RoleAgent, RoleTool, RoleEvent}},
		{"session.schema.json", []string{"$defs", "entry", "properties", "tool", "properties", "state"}, "examples", []string{ToolRunning, ToolDone, ToolError, ToolDenied}},
		{"session.schema.json", []string{"$defs", "sessionInfo", "properties", "state"}, "examples", []string{SessionWorking, SessionWaiting, SessionIdle, SessionEnded}},
	} {
		got := strs(schemaAt(t, c.file, c.path...)[c.field])
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %v: %v, want %v", c.file, c.path, got, c.want)
		}
	}
	ops := strs(schemaAt(t, "query.schema.json", "properties", "op")["enum"])
	for _, op := range []string{"sessions", "session", "transcript", "entry"} {
		if !slices.Contains(ops, op) {
			t.Errorf("query.schema.json: no op %s", op)
		}
	}
	for _, f := range []string{FeatSession, FeatTranscript, FeatResume} {
		if !slices.Contains(InboxFeatures, f) {
			t.Errorf("the Inbox does not implement %s", f)
		}
	}
}

func TestValidSession(t *testing.T) {
	for _, s := range []string{"s-k3m7q2xw7d4ha5ze", "s-aaaaaaaaaaaaaaaa", "s-2345672345672345"} {
		if !ValidSession(s) {
			t.Errorf("%s should be valid", s)
		}
	}
	for _, s := range []string{"", "s-", "s-k3m9q2xw7d4ha5z", "s-k3m7q2xw7d4ha5zee", "t-k3m9q2xw7d4ha5ze", "s-K3M9Q2XW7D4HA5ZE", "s-k3m9q2xw7d4ha50e"} {
		if ValidSession(s) {
			t.Errorf("%q should not be valid", s)
		}
	}
}

// TestShapeSessionFields checks what each receiver keeps of the session
// fields: all of them for 1.2 with session, none for others, and never a
// prompt for a card.
func TestShapeSessionFields(t *testing.T) {
	task := &Task{Title: "Run the tests", App: AppClaudeCode, Session: "s-k3m7q2xw7d4ha5ze", Turn: 3, Prompt: "Run the tests", Origin: OriginOwner}
	m := Message{ID: "r-1", Kind: KindResult, At: 1, ReplyTo: "t-1", Text: "Done.", Result: &Result{State: "done"}, Task: task}
	full := []string{FeatAsk, FeatResult, FeatTask, FeatSession}
	for _, c := range []struct {
		name    string
		r       Receiver
		session bool
		prompt  bool
	}{
		{"phone 1.2 with session", Receiver{Kind: DevicePhone, Contract: "1.2", Features: full, Limits: DefaultLimits(DevicePhone)}, true, true},
		{"phone 1.2 without session", Receiver{Kind: DevicePhone, Contract: "1.2", Features: []string{FeatAsk, FeatResult, FeatTask}, Limits: DefaultLimits(DevicePhone)}, false, false},
		{"phone 1.1 that names session", Receiver{Kind: DevicePhone, Contract: "1.1", Features: full, Limits: DefaultLimits(DevicePhone)}, false, false},
		{"card that names session", Receiver{Kind: DeviceCard, Contract: "1.2", Features: full, Limits: DefaultLimits(DeviceCard)}, true, false},
	} {
		out, ok := Shape(m, c.r, TextsFor("en"))
		if !ok || out.Task == nil {
			t.Fatalf("%s: no task object", c.name)
		}
		if (out.Task.Session != "") != c.session || (out.Task.Turn != 0) != c.session || (out.Task.Origin != "") != c.session {
			t.Errorf("%s: session fields %+v", c.name, out.Task)
		}
		if (out.Task.Prompt != "") != c.prompt {
			t.Errorf("%s: prompt %q", c.name, out.Task.Prompt)
		}
	}
	if task.Prompt == "" || task.Session == "" {
		t.Fatal("Shape changed the caller's task object")
	}
}

func TestHelloVectors(t *testing.T) {
	var v struct {
		Cases []struct {
			Name     string   `json:"name"`
			Device   string   `json:"device"`
			Inbox    string   `json:"inbox"`
			Features []string `json:"features"`
			Agreed   string   `json:"agreed"`
			Honoured []string `json:"honoured"`
		} `json:"cases"`
	}
	load(t, "hello.json", &v)
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range v.Cases {
		agreed := Agreed(c.Device, c.Inbox)
		honoured := []string{}
		for _, f := range c.Features {
			if Honoured(agreed, f) {
				honoured = append(honoured, f)
			}
		}
		if agreed != c.Agreed || !slices.Equal(honoured, c.Honoured) {
			t.Errorf("%s: %s %v, want %s %v", c.Name, agreed, honoured, c.Agreed, c.Honoured)
		}
	}
}
