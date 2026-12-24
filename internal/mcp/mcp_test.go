package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/core"
	"github.com/ANetResearch/ANet-Inbox/internal/localapi"
	"github.com/ANetResearch/ANet-Inbox/internal/node"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

const (
	selfAID  = "bafyrei" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	phoneAID = "bafyrei" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// hooksTerminalIdle is the production source of terminalIdle.
var hooksTerminalIdle = terminalIdle

type session struct {
	t   *testing.T
	in  *io.PipeWriter
	out *bufio.Reader
	id  int
}

func (s *session) call(method string, params any) map[string]any {
	s.t.Helper()
	s.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": s.id, "method": method, "params": params})
	s.in.Write(append(b, '\n'))
	line, err := s.out.ReadString('\n')
	if err != nil {
		s.t.Fatal(err)
	}
	var resp map[string]any
	json.Unmarshal([]byte(line), &resp)
	if resp["error"] != nil {
		s.t.Fatalf("%s: %v", method, resp["error"])
	}
	return resp["result"].(map[string]any)
}

func (s *session) tool(name string, args map[string]any) string {
	s.t.Helper()
	r := s.call("tools/call", map[string]any{"name": name, "arguments": args})
	text := r["content"].([]any)[0].(map[string]any)["text"].(string)
	if r["isError"] == true {
		s.t.Fatalf("%s: %s", name, text)
	}
	return text
}

func TestToolsAttachToTheSessionTurn(t *testing.T) {
	dir, _ := os.MkdirTemp("", "aim")
	t.Cleanup(func() { os.RemoveAll(dir) })
	lay := paths.Layout{Root: dir}
	lay.Ensure()
	st, err := store.Open(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(st, node.New(filepath.Join(dir, "node")), lay, paths.Config{Name: "Studio", Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}, selfAID, t.Logf)
	c.SetLocation(time.FixedZone("test", ((12-time.Now().UTC().Hour()+36)%24-12)*3600))
	st.PutDevice(store.Device{AID: phoneAID, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask", "status", "task", "question"},
		Limits: contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2, Contract: "1.1"})
	ln, err := net.Listen("unix", lay.LocalSocket())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: localapi.Handler(c)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	t.Setenv("ANET_INBOX_THREAD", "claude:anet-card")
	t.Setenv("ANET_INBOX_TASK", "")
	t.Setenv("ANET_INBOX_HEADLESS", "1")

	// The hooks opened a turn of the session in this directory.
	turn, err := c.Turn(core.Turn{Event: "start", Source: "hook:claude", SourceRef: "sess", App: "claude-code", Thread: "claude:anet-card", Title: "Release"})
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go Serve(localapi.NewClient(lay.LocalSocket()), inR, outW, "test")
	t.Cleanup(func() { inW.Close() })
	s := &session{t: t, in: inW, out: bufio.NewReader(outR)}
	s.call("initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]any{"name": "claude-code", "version": "2.1.339"}})
	var names []string
	for _, tl := range s.call("tools/list", nil)["tools"].([]any) {
		names = append(names, tl.(map[string]any)["name"].(string))
	}
	if got := strings.Join(names, ","); got != "notify,say,ask,start_task,report_progress,finish_task,next_task,messages,inbox" {
		t.Fatalf("tools %s", got)
	}
	if r := s.tool("start_task", map[string]any{"title": "Release 0.6"}); !strings.Contains(r, turn.Task.ID) {
		t.Fatalf("start_task %s", r)
	}
	if got, _, _ := st.Task(turn.Task.ID); got.Provisional {
		t.Fatal("the turn was not shown")
	}
	s.tool("report_progress", map[string]any{"step": "Run the tests", "n": 2, "of": 3})
	if got, _, _ := st.Task(turn.Task.ID); got.Progress == nil || got.Progress.Step != "Run the tests" || got.Progress.Of != 3 {
		t.Fatalf("progress %+v", got.Progress)
	}
	if r := s.tool("say", map[string]any{"text": "Shall I tag it?"}); !strings.Contains(r, turn.Task.ID) {
		t.Fatalf("say %s", r)
	}
	c.SendToTask(turn.Task.ID, "Yes, tag it")
	if r := s.tool("messages", map[string]any{"wait_s": 1}); r != "Message from the owner (Studio): Yes, tag it" {
		t.Fatalf("messages %q", r)
	}
	// A question answered on the phone.
	done := make(chan string, 1)
	go func() {
		done <- s.tool("ask", map[string]any{"question": "Which channel?", "form": "question", "options": []any{"Stable", "Beta"}})
	}()
	var a store.Ask
	for i := 0; i < 500; i++ {
		if ps, _ := st.PendingAsks(); len(ps) == 1 {
			a = ps[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.TaskID != turn.Task.ID || a.Msg.Ask.Form != contract.FormQuestion {
		t.Fatalf("request %+v", a)
	}
	c.Receive(phoneAID, contract.Message{ID: "ans-1", Kind: contract.KindAnswer, At: 1, ReplyTo: a.Msg.ID, Answer: &contract.Answer{Text: "Beta first", Via: "app"}}, nil)
	if r := <-done; r != "answered by iPhone: Beta first" {
		t.Fatalf("ask %q", r)
	}
	s.tool("finish_task", map[string]any{"text": "Tagged v0.6.0."})
	if got, _, _ := st.Task(turn.Task.ID); got.State != "done" {
		t.Fatalf("finish %+v", got)
	}
}

// finish_task reports the terminal's idle time, as ask does: a result of
// a task finished while the owner types reaches the phone without an
// alert (start_task attaches to the turn, so the Stop hook finds no turn
// open afterwards).
func TestFinishTaskReportsPresence(t *testing.T) {
	dir, _ := os.MkdirTemp("", "aim")
	t.Cleanup(func() { os.RemoveAll(dir) })
	lay := paths.Layout{Root: dir}
	lay.Ensure()
	st, err := store.Open(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := core.New(st, node.New(filepath.Join(dir, "node")), lay, paths.Config{Name: "Studio", Lang: "en", Thread: "agent", AskTTL: 300, HeadlessTTL: 1800}, selfAID, t.Logf)
	c.SetLocation(time.FixedZone("test", ((12-time.Now().UTC().Hour()+36)%24-12)*3600))
	st.PutDevice(store.Device{AID: phoneAID, Kind: contract.DevicePhone, Name: "iPhone", Features: []string{"ask", "result", "status", "task", "question"},
		Limits: contract.DefaultLimits(contract.DevicePhone), MaxRisk: 2, Contract: "1.1"})
	ln, err := net.Listen("unix", lay.LocalSocket())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: localapi.Handler(c)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	t.Setenv("ANET_INBOX_THREAD", "claude:anet-card")
	t.Setenv("ANET_INBOX_TASK", "")
	t.Setenv("ANET_INBOX_HEADLESS", "")
	idle := 5
	terminalIdle = func() *int { return &idle }
	t.Cleanup(func() { terminalIdle = hooksTerminalIdle })

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go Serve(localapi.NewClient(lay.LocalSocket()), inR, outW, "test")
	t.Cleanup(func() { inW.Close() })
	s := &session{t: t, in: inW, out: bufio.NewReader(outR)}
	s.call("initialize", map[string]any{"protocolVersion": "2025-11-25", "clientInfo": map[string]any{"name": "claude-code", "version": "2.1.339"}})
	last := func() contract.Message {
		ds, _ := st.DeliveriesTo(phoneAID)
		var m contract.Message
		json.Unmarshal(ds[len(ds)-1].Body, &m)
		return m
	}
	for _, tc := range []struct {
		idle  int
		state string
		pri   int
	}{{5, "done", contract.PriSilent}, {5, "failed", contract.PriSilent}, {600, "done", contract.PriNormal}, {600, "failed", contract.PriUrgent}} {
		idle = tc.idle
		s.tool("start_task", map[string]any{"title": "Release " + tc.state})
		s.tool("finish_task", map[string]any{"text": "Finished.", "state": tc.state})
		if m := last(); m.Kind != contract.KindResult || m.Result.State != tc.state || m.Priority() != tc.pri {
			t.Fatalf("idle %d %s: %+v", tc.idle, tc.state, m)
		}
	}
}
