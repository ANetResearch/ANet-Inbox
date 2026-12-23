package localapi

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	phoneAID = "bafyrei" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	upAID    = "bafyrei" + "dddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

// TestOneRoutes walks the endpoints ANet One uses: registration, projects,
// work started from a phone, the session of the work and its entries,
// presence, and leaving.
func TestOneRoutes(t *testing.T) {
	srv, c := server(t)
	feats := []string{"ask", "result", "status", "task", "session", "transcript", "live", "presence", "subtasks", "start"}
	lim := contract.DefaultLimits(contract.DevicePhone)
	c.Store().PutDevice(store.Device{AID: phoneAID, Kind: contract.DevicePhone, Name: "Phone", Features: feats, Limits: lim, MaxRisk: lim.MaxRisk, Added: 1})
	c.Store().Declare(phoneAID, "1.3", feats, lim, 2, "")

	if code, out := do(t, srv, "GET", "/v1/one/status", ""); code != 200 || out["registered"] != false {
		t.Fatalf("status %d %v", code, out)
	}
	code, out := do(t, srv, "POST", "/v1/one/hello", `{"version":"4.11.0"}`)
	inbox, _ := out["inbox"].(map[string]any)
	if code != 200 || out["registered"] != true || inbox["contract"] != "1.3" || out["transcripts"] != false {
		t.Fatalf("hello %d %v", code, out)
	}
	opened := time.Now().Unix() - 60
	if code, out := do(t, srv, "POST", "/v1/one/projects", fmt.Sprintf(`{"projects":[{"id":"p-web","name":"Website","opened":%d},{"id":"p-tasks","name":"ANet Tasks","tasks":true}],"roles":[{"id":"writer","name":"Writer"}]}`, opened)); code != 200 {
		t.Fatalf("projects %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/projects", `{"projects":[{"id":"/home/u","name":"Home"}]}`); code != 422 || out["error"] != "bad_project" {
		t.Fatalf("bad project %d %v", code, out)
	}
	// The phone starts work in the project; ANet One takes it.
	ack, err := c.Receive(phoneAID, contract.Message{ID: "n-1", Kind: contract.KindTask, At: 1, Text: "Fix the broken link", Task: &contract.Task{Op: contract.OpNew, Project: "p-web", Role: "writer"}}, nil)
	if err != nil || ack.Task != "accepted" {
		t.Fatalf("start %+v %v", ack, err)
	}
	code, out = do(t, srv, "GET", "/v1/one/work?wait=1", "")
	work, _ := out["work"].(map[string]any)
	if code != 200 || work["id"] != "n-1" || work["kind"] != "new" || work["project"] != "p-web" || work["role"] != "writer" {
		t.Fatalf("work %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/one/work", ""); code != 200 || out["work"] != nil {
		t.Fatalf("no more work %d %v", code, out)
	}
	code, out = do(t, srv, "POST", "/v1/one/work/n-1/session", `{"workspace":"ws-1","session":"sess-1"}`)
	key, _ := out["session"].(string)
	if code != 200 || !contract.ValidSession(key) {
		t.Fatalf("link %d %v", code, out)
	}
	// Transcripts off: the Inbox keeps no copy.
	code, out = do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", `{"epoch":"e1","full":true,"entries":[{"seq":1,"role":"agent","turn":1,"text":"Hello"}]}`)
	if code != 200 || out["transcripts"] != false {
		t.Fatalf("entries while off %d %v", code, out)
	}
	if _, err := c.PatchPolicy([]byte(`{"transcripts":"compact"}`)); err != nil {
		t.Fatal(err)
	}
	code, out = do(t, srv, "POST", "/v1/one/sessions", `{"workspace":"ws-1","session":"sess-1","title":"Fix the broken link","label":"Website","state":"working","task":"n-1"}`)
	if code != 200 || out["session"] != key || out["full"] != true || out["transcripts"] != true {
		t.Fatalf("session %d %v", code, out)
	}
	code, out = do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", `{"epoch":"e1","full":true,"entries":[{"seq":1,"role":"agent","turn":1,"text":"Hello"},{"seq":2,"role":"tool","turn":1,"tool":{"id":"c1","name":"Bash","label":"make","state":"running"},"input":"make"}]}`)
	if code != 200 || out["stored"] != float64(2) || out["rev"] == float64(0) {
		t.Fatalf("entries %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", `{"epoch":"e1","entries":[{"seq":0,"role":"agent"}]}`); code != 422 {
		t.Fatalf("bad entry %d %v", code, out)
	}
	// Body sizes: a batch of 200 entries with large details (about 2 MB)
	// is taken, clipped to 16 KiB per detail; a body over the limit of its
	// endpoint is refused with too_large.
	var batch strings.Builder
	batch.WriteString(`{"epoch":"e1","entries":[`)
	for i := 1; i <= 200; i++ {
		if i > 1 {
			batch.WriteString(",")
		}
		fmt.Fprintf(&batch, `{"seq":%d,"role":"tool","turn":1,"tool":{"id":"c%d","name":"Bash","label":"make","state":"done"},"input":"%s"}`, i+10, i, strings.Repeat("i", 10<<10))
	}
	batch.WriteString(`]}`)
	if batch.Len() <= MaxBody {
		t.Fatalf("the batch is only %d bytes", batch.Len())
	}
	if code, out := do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", batch.String()); code != 200 || out["stored"] != float64(200) {
		t.Fatalf("a large batch %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", `{"epoch":"e1","entries":[{"seq":999,"role":"agent","turn":1,"text":"`+strings.Repeat("x", MaxEntriesBody)+`"}]}`); code != 413 || out["error"] != "too_large" {
		t.Fatalf("over the entries limit %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/projects", `{"projects":[],"pad":"`+strings.Repeat("x", MaxBody)+`"}`); code != 413 || out["error"] != "too_large" {
		t.Fatalf("over the limit %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/sessions/"+key+"/entries", `{"epoch":"e1","full":true,"entries":[{"seq":1,"role":"agent","turn":1,"text":"Hello"},{"seq":2,"role":"tool","turn":1,"tool":{"id":"c1","name":"Bash","label":"make","state":"running"},"input":"make"}]}`); code != 200 {
		t.Fatalf("restore %d %v", code, out)
	}
	// The phone reads the copy through the contract.
	tr, err := c.Query(phoneAID, contract.Query{Op: "transcript", Session: key})
	if err != nil || len(tr.(contract.TranscriptReply).Entries) != 2 {
		t.Fatalf("phone transcript %+v %v", tr, err)
	}
	// Presence of the desktop.
	if code, out := do(t, srv, "POST", "/v1/one/presence", `{"visible":true,"focus":"n-1"}`); code != 200 || out["ok"] != true {
		t.Fatalf("presence %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/one/presence", `{"visible":true,"focus":"not an id"}`); code != 422 {
		t.Fatalf("bad presence %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/query", `{"op":"presence","visible":true}`); code != 200 || out["ok"] != true {
		t.Fatalf("query presence %d %v", code, out)
	}
	// Deleting the session.
	if code, out := do(t, srv, "DELETE", "/v1/one/sessions/"+key, ""); code != 200 {
		t.Fatalf("delete %d %v", code, out)
	}
	if code, _ := do(t, srv, "POST", "/v1/one/sessions/"+key+"/delete", ""); code != 422 {
		t.Fatalf("deleted twice %d", code)
	}
	if code, out := do(t, srv, "POST", "/v1/one/bye", ""); code != 200 || out["ok"] != true {
		t.Fatalf("bye %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/one/status", ""); out["registered"] != false {
		t.Fatalf("status after bye %d %v", code, out)
	}
}

func TestComputerRoutes(t *testing.T) {
	srv, c := server(t)
	c.AddUpstream(upAID, "Server", false)
	code, out := do(t, srv, "GET", "/v1/computers", "")
	cs, _ := out["computers"].([]any)
	if code != 200 || len(cs) != 1 || cs[0].(map[string]any)["accept"] != false || cs[0].(map[string]any)["name"] != "Server" {
		t.Fatalf("computers %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/computers/accept", `{"computer":"Server","accept":true}`); code != 200 || out["accept"] != true {
		t.Fatalf("accept %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/computers/accept", `{"computer":"Nowhere","accept":true}`); code != 422 || out["error"] != "unknown_computer" {
		t.Fatalf("unknown %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/delegations", `{"id":"d-0","computer":"Server","brief":"Compare the figures."}`); code != 422 || out["error"] != "bad_session" {
		t.Fatalf("no parent %d %v", code, out)
	}
	parent, _, _ := c.StartTask(core.TaskRequest{Title: "Quarterly report", App: contract.AppANetOne})
	code, out = do(t, srv, "POST", "/v1/delegations", `{"id":"d-1","computer":"Server","title":"Check the figures","brief":"Compare the figures.","parent":"`+parent.ID+`"}`)
	if code != 200 || out["id"] != "d-1" || out["state"] != "sent" || out["target"] != upAID {
		t.Fatalf("delegate %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/delegations", `{"computer":"Server","brief":"`+strings.Repeat("b", contract.MaxBriefBytes+1)+`"}`); code != 422 || out["error"] != "too_large" {
		t.Fatalf("large brief %d %v", code, out)
	}
	if code, out := do(t, srv, "GET", "/v1/delegations/d-1", ""); code != 200 || out["brief_hash"] == "" {
		t.Fatalf("delegation %d %v", code, out)
	}
	code, out = do(t, srv, "GET", "/v1/delegations?since=0", "")
	ds, _ := out["delegations"].([]any)
	if code != 200 || len(ds) != 1 || out["rev"] == float64(0) {
		t.Fatalf("delegations %d %v", code, out)
	}
	start := time.Now()
	code, out = do(t, srv, "GET", fmt.Sprintf("/v1/delegations?since=%d&wait=1", int64(out["rev"].(float64))), "")
	if ds, _ := out["delegations"].([]any); code != 200 || len(ds) != 0 || time.Since(start) < 900*time.Millisecond {
		t.Fatalf("waiting read %d %v", code, out)
	}
	if code, out := do(t, srv, "POST", "/v1/delegations/d-1/cancel", ""); code != 200 || out["state"] != "cancelled" {
		t.Fatalf("cancel %d %v", code, out)
	}
	if code, _ := do(t, srv, "GET", "/v1/delegations/d-9", ""); code == http.StatusOK {
		t.Fatal("an unknown delegation was found")
	}
}
