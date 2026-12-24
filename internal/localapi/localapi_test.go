package localapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const cardAID = "bafyrei" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func server(t *testing.T) (*httptest.Server, *core.Core) {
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
	c := core.New(st, node.New(filepath.Join(dir, "node")), lay, paths.Config{Name: "Test", Lang: "en", Thread: "agent", AskTTL: 300}, "bafyrei"+strings.Repeat("a", 52), t.Logf)
	c.SetLocation(time.FixedZone("test", ((12-time.Now().UTC().Hour()+36)%24-12)*3600))
	lim := contract.DefaultLimits(contract.DeviceCard)
	st.PutDevice(store.Device{AID: cardAID, Kind: contract.DeviceCard, Name: "Card", Features: []string{"ask"}, Limits: lim, MaxRisk: lim.MaxRisk, Added: 1})
	srv := httptest.NewServer(Handler(c))
	t.Cleanup(srv.Close)
	return srv, c
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, bytes.NewReader([]byte(body)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func TestAgentAndOwnerRoutes(t *testing.T) {
	srv, _ := server(t)
	code, out := do(t, srv, "POST", "/v1/agent/tasks", `{"thread":"claude:x","agent":"Claude Code","app":"claude-code","title":"Build","source_ref":"s1"}`)
	if code != 200 || out["fresh"] != true {
		t.Fatalf("start %d %v", code, out)
	}
	id := out["id"].(string)
	if code, out := do(t, srv, "POST", "/v1/agent/tasks/"+id+"/status", `{"ev":"milestone","step":"Compile","n":1,"of":2}`); code != 200 {
		t.Fatalf("status %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/agent/tasks/"+id+"/status", `{"ev":"paused"}`); code == 200 || out["error"] != "bad_status" {
		t.Fatalf("unknown event %d %v", code, out)
	}
	if code, _ := do(t, srv, "POST", "/v1/agent/tasks/"+id+"/say", `{"text":"Halfway"}`); code != 200 {
		t.Fatal("say")
	}
	if code, out := do(t, srv, "POST", "/v1/tasks/"+id+"/message", `{"text":"Skip the docs"}`); code != 200 || out["task"] != "input" {
		t.Fatalf("message %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/agent/tasks/"+id+"/inbound?wait=1", ""); code != 200 || len(out["inputs"].([]any)) != 1 {
		t.Fatalf("inbound %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/tasks", ""); code != 200 || len(out["tasks"].([]any)) != 1 {
		t.Fatalf("tasks %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/tasks/"+id, ""); code != 200 || out["task"].(map[string]any)["title"] != "Build" {
		t.Fatalf("task %d %v", code, out)
	}
	if code, _ := do(t, srv, "POST", "/v1/tasks/"+id+"/cancel", ``); code != 200 {
		t.Fatal("cancel")
	}
	if code, out := do(t, srv, "GET", "/v1/agent/tasks/"+id+"/inbound", ""); code != 200 || out["ended"] != true {
		t.Fatalf("inbound after cancel %v", out)
	}
	// Turns.
	if code, out := do(t, srv, "POST", "/v1/turns", `{"event":"start","app":"claude-code","source":"hook:claude","source_ref":"sess","title":"Explain"}`); code != 200 || out["provisional"] != true {
		t.Fatalf("turn %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/agent/tasks/open?thread=agent", ""); code != 200 || out["task"].(map[string]any)["provisional"] != true {
		t.Fatalf("open task %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/turns", `{"event":"deliver","source":"hook:claude","source_ref":"sess"}`); code != 200 || len(out["inbound"].([]any)) != 0 {
		t.Fatalf("deliver %d %v", code, out)
	}
	// A milestone of the agent's plan shows the turn.
	if code, out := do(t, srv, "POST", "/v1/turns", `{"event":"plan","source":"hook:claude","source_ref":"sess","plan":{"items":[{"id":"1","subject":"Read","status":"in_progress"}]}}`); code != 200 || out["provisional"] != false {
		t.Fatalf("plan %d %v", code, out)
	}
	code, out = do(t, srv, "POST", "/v1/turns", `{"event":"stop","source":"hook:claude","source_ref":"sess"}`)
	if code != 200 || out["state"] != "done" {
		t.Fatalf("turn stop %d %v", code, out)
	}
	turnID := out["task"].(string)
	// A text to the ended turn waits for the session; the owner starts it
	// as a task instead.
	if code, out := do(t, srv, "POST", "/v1/tasks/"+turnID+"/message", `{"text":"Explain the caller too"}`); code != 200 || out["task"] != "input" {
		t.Fatalf("held %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/tasks?state=ended", ""); code != 200 || !strings.Contains(fmt.Sprint(out), "held:1") {
		t.Fatalf("held count %v", out)
	}
	if code, out := do(t, srv, "POST", "/v1/tasks/"+turnID+"/followup", ""); code != 200 || out["id"] == "" {
		t.Fatalf("followup %d %v", code, out)
	}
	// Presence and a request routed only while the owner is away.
	do(t, srv, "POST", "/v1/routing", `{"agents":[{"thread":"claude:*","approvals":"away"},{"thread":"*"}]}`)
	if code, out := do(t, srv, "POST", "/v1/presence", `{"present":true,"ttl_s":60}`); code != 200 || out["present"] != true {
		t.Fatalf("presence %v", out)
	}
	if code, out := do(t, srv, "POST", "/v1/ask", `{"text":"Bash: ls","risk":0,"thread":"claude:x"}`); code == 200 || out["error"] != "owner_present" {
		t.Fatalf("ask while present %d %v", code, out)
	}
}

func TestRoutingRoutes(t *testing.T) {
	srv, c := server(t)
	code, out := do(t, srv, "GET", "/v1/routing", "")
	if code != 200 || out["redact"] != true || out["phone_wake"] != true {
		t.Fatalf("policy %v", out)
	}
	if code, out := do(t, srv, "POST", "/v1/routing", `{"quiet":{"card":{"on":false}},"card_budget":{"alerting":3}}`); code != 200 || out["card_budget"].(map[string]any)["alerting"] != float64(3) {
		t.Fatalf("patch %d %v", code, out)
	}
	if c.Policy().Quiet["card"].On || c.Policy().Quiet["card"].From != "22:00" {
		t.Fatal("patch not applied")
	}
	if code, out := do(t, srv, "POST", "/v1/routing", `{"quiet":{"card":{"from":"noon"}}}`); code == 200 || out["error"] != "bad_policy" {
		t.Fatalf("bad patch %d %v", code, out)
	}
	if code, _ := do(t, srv, "POST", "/v1/routing/reset", ""); code != 200 || !c.Policy().Quiet["card"].On {
		t.Fatal("reset")
	}
	if code, out := do(t, srv, "GET", "/v1/grants", ""); code != 200 || len(out["grants"].([]any)) != 0 {
		t.Fatalf("grants %v", out)
	}
	if code, out := do(t, srv, "GET", "/v1/status", ""); code != 200 || out["contract"] != contract.Version {
		t.Fatalf("status %v", out)
	}
}

// The panel's answer as ANet One 4.5 sends it keeps working.
func TestPanelAnswerOfContract10(t *testing.T) {
	srv, _ := server(t)
	code, out := do(t, srv, "POST", "/v1/ask", `{"text":"Bash: make","risk":1}`)
	if code != 200 || out["state"] != "waiting" || out["expires"] == nil {
		t.Fatalf("ask %d %v", code, out)
	}
	id := out["id"].(string)
	if code, out := do(t, srv, "POST", "/v1/panel/answer", `{"id":"`+id+`","inbox":"","choice":0,"hold":false}`); code != 200 || out["accepted"] != true {
		t.Fatalf("panel answer %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/ask?id="+id, ""); code != 200 || out["state"] != "allowed" || out["option"] != "Allow once" || out["via"] != "panel" {
		t.Fatalf("result %v", out)
	}
	// A question answered with text gives values.
	code, out = do(t, srv, "POST", "/v1/ask", `{"form":"question","text":"Which tag?","options":["v1","v2"],"free":20}`)
	if code != 200 {
		t.Fatalf("question %d %v", code, out)
	}
	qid := out["id"].(string)
	do(t, srv, "POST", "/v1/panel/answer", `{"id":"`+qid+`","text":"v3"}`)
	if _, out := do(t, srv, "GET", "/v1/ask?id="+qid, ""); out["state"] != "chosen" || out["values"].([]any)[0].([]any)[0] != "v3" {
		t.Fatalf("question result %v", out)
	}
}

func TestUpstreamRoutes(t *testing.T) {
	srv, c := server(t)
	up := "bafyrei" + strings.Repeat("u", 52)
	if code, out := do(t, srv, "POST", "/v1/upstreams", `{"aid":"`+up+`","name":"Server"}`); code != 200 {
		t.Fatalf("add %d %v", code, out)
	}
	obj := &contract.Task{Title: "Build", App: "claude-code", Host: "Server"}
	c.Receive(up, contract.Message{ID: "m-s1", Kind: contract.KindStatus, At: time.Now().Unix(), ReplyTo: "t-1", Thread: "claude:x",
		Status: &contract.Status{State: "running", Ev: contract.EvStarted}, Task: obj}, nil)
	code, out := do(t, srv, "GET", "/v1/upstreams/tasks", "")
	tasks, _ := out["tasks"].([]any)
	if code != 200 || len(tasks) != 1 || tasks[0].(map[string]any)["inbox_name"] != "Server" {
		t.Fatalf("all %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/upstreams/"+up+"/tasks?state=all", ""); code != 200 || len(out["tasks"].([]any)) != 1 {
		t.Fatalf("one %d %v", code, out)
	}
	code, out = do(t, srv, "GET", "/v1/upstreams/"+up+"/tasks/t-1", "")
	if task, _ := out["task"].(map[string]any); code != 200 || task["title"] != "Build" || len(out["messages"].([]any)) != 1 {
		t.Fatalf("detail %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/"+up+"/tasks/t-1/message", `{"text":"Also test it."}`); code != 200 || out["state"] != "sent" {
		t.Fatalf("message %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/"+up+"/tasks/t-1/cancel", ``); code != 200 || out["state"] != "sent" {
		t.Fatalf("cancel %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/"+up+"/tasks", `{"thread":"sched:x","text":"Run it"}`); code != 200 || out["state"] != "sent" {
		t.Fatalf("submit %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/"+up+"/query", `{"op":"hello"}`); code != 422 || out["error"] != "bad_op" {
		t.Fatalf("proxy hello %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/join", `{"text":"anet-inbox:1;aid=x"}`); code != 422 || out["error"] != "bad_pair" {
		t.Fatalf("join %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/upstreams/"+cardAID+"/tasks", ""); code != 422 || out["error"] != contract.ReasonUnknown {
		t.Fatalf("not an upstream %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/upstreams/remove", `{"aid":"`+up+`"}`); code != 200 {
		t.Fatalf("remove %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/upstreams/tasks", ""); code != 200 || len(out["tasks"].([]any)) != 0 {
		t.Fatalf("after remove %d %v", code, out)
	}
}

func TestGrantRoutes(t *testing.T) {
	srv, _ := server(t)
	peer := "bafyrei" + strings.Repeat("p", 52)
	for body, want := range map[string]string{
		`{"aid":"` + peer + `","label":"Alice","threads":["claude:x"],"may":["answer"],"max_risk":1}`: "bad_grant",
		`{"aid":"` + peer + `","label":"Alice","threads":["claude:x"],"may":["view"],"days":45}`:      "bad_grant",
		`{"aid":"` + cardAID + `","label":"Card","threads":["claude:x"],"may":["view"]}`:              "bad_grant",
		// A valid grant needs the node, to put the collaborator on its allow list.
		`{"aid":"` + peer + `","label":"Alice","threads":["claude:x"],"may":["view"]}`: "node_unavailable",
	} {
		if code, out := do(t, srv, "POST", "/v1/grants", body); code != 422 || out["error"] != want {
			t.Errorf("%s: %d %v, want %s", body, code, out, want)
		}
	}
}

// The finish endpoints take the terminal's idle time: a result while the
// owner types reaches phones without an alert.
func TestFinishTakesIdleTime(t *testing.T) {
	srv, c := server(t)
	phone := "bafyrei" + strings.Repeat("e", 52)
	c.Store().PutDevice(store.Device{AID: phone, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask", "result", "status", "task"},
		Limits: contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2, Contract: "1.1", Added: 2})
	last := func() contract.Message {
		ds, _ := c.Store().DeliveriesTo(phone)
		var m contract.Message
		json.Unmarshal(ds[len(ds)-1].Body, &m)
		return m
	}
	for i, tc := range []struct {
		path, body string
		pri        int
	}{
		{"/v1/agent/tasks/%s/finish", `{"state":"done","text":"ok","idle_s":5}`, contract.PriSilent},
		{"/v1/agent/tasks/%s/finish", `{"state":"done","text":"ok","idle_s":600}`, contract.PriNormal},
		{"/v1/agent/tasks/%s/finish", `{"state":"failed","text":"no"}`, contract.PriUrgent},
		{"/v1/tasks/finish", `{"id":"%s","state":"failed","text":"no","idle_s":5}`, contract.PriSilent},
		{"/v1/tasks/finish", `{"id":"%s","state":"done","text":"ok"}`, contract.PriNormal},
	} {
		_, out := do(t, srv, "POST", "/v1/agent/tasks", fmt.Sprintf(`{"thread":"claude:x","agent":"Claude Code","app":"claude-code","title":"Build %d"}`, i))
		id := out["id"].(string)
		path, body := tc.path, tc.body
		if strings.Contains(path, "%s") {
			path = fmt.Sprintf(path, id)
		} else {
			body = fmt.Sprintf(body, id)
		}
		if code, out := do(t, srv, "POST", path, body); code != 200 {
			t.Fatalf("%s %d %v", path, code, out)
		}
		if m := last(); m.Kind != contract.KindResult || m.ReplyTo != id || m.Priority() != tc.pri {
			t.Fatalf("%s %s: %+v", path, body, m)
		}
	}
	// The devices list the ring state of each phone.
	if code, out := do(t, srv, "GET", "/v1/devices", ""); code != 200 || !strings.Contains(fmt.Sprint(out), "ring:none") {
		t.Fatalf("devices %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/status", ""); code != 200 || out["rings"] == nil {
		t.Fatalf("status %d %v", code, out)
	}
}
