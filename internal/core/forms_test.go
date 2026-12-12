package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

func answerMsg(id, ask string, a contract.Answer) contract.Message {
	return contract.Message{ID: id, Kind: contract.KindAnswer, At: now(), ReplyTo: ask, Answer: &a}
}

func lastFor(t *testing.T, c *Core, aid, msgID string) (contract.Message, bool) {
	t.Helper()
	for _, q := range outbox(t, c, aid) {
		if q.Msg.ID == msgID {
			return q.Msg, true
		}
	}
	return contract.Message{}, false
}

func TestQuestionReachesEachDeviceAsItCan(t *testing.T) {
	c := newCore(t)
	group(t, c)
	a, err := c.CreateAsk(AskRequest{Form: contract.FormQuestion, Text: "Which branch?", Options: []string{"main", "dev"}, Free: 200})
	if err != nil {
		t.Fatal(err)
	}
	ask := a.Msg.Ask
	if ask.Type != contract.AskChoice || !reflect.DeepEqual(ask.Options, []string{"main", "dev", "Skip"}) || ask.Deny != 2 {
		t.Fatalf("ask %+v", ask)
	}
	if m, _ := lastFor(t, c, cardAID, a.Msg.ID); m.Ask == nil || m.Ask.Form != "" || m.Ask.Free != 0 || len(m.Ask.Options) != 3 {
		t.Fatalf("card copy %+v", m.Ask)
	}
	if m, _ := lastFor(t, c, macAID, a.Msg.ID); m.Ask == nil || m.Ask.Form != "" {
		t.Fatalf("1.0 member copy %+v", m.Ask)
	}
	if m, _ := lastFor(t, c, phoneAID, a.Msg.ID); m.Ask == nil || m.Ask.Form != contract.FormQuestion || m.Ask.Free != 200 {
		t.Fatalf("phone copy %+v", m.Ask)
	}
	ack, _ := c.Receive(phoneAID, answerMsg("ans-1", a.Msg.ID, contract.Answer{Text: "release/0.6", Via: contract.ViaApp}), nil)
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("ack %+v", ack)
	}
	rec, _, _ := c.st.Ask(a.Msg.ID)
	if rec.State != "chosen" || rec.Choice != nil || !reflect.DeepEqual(AnswerValues(rec), [][]string{{"release/0.6"}}) || rec.Via != "app" {
		t.Fatalf("decided %+v", rec)
	}
	// The card answers late: the request is closed.
	ack, _ = c.Receive(cardAID, answerMsg("ans-2", a.Msg.ID, contract.Answer{Choice: ptr(0)}), nil)
	if ack.Reason != contract.ReasonClosed {
		t.Fatalf("late ack %+v", ack)
	}
	// Free text that is too long, and text where none is taken.
	b, _ := c.CreateAsk(AskRequest{Form: contract.FormQuestion, Text: "Name?", Options: []string{"a", "b"}, Free: 4})
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-3", b.Msg.ID, contract.Answer{Text: "too long"}), nil); ack.Reason != contract.ReasonTextTooLong {
		t.Fatalf("long text %+v", ack)
	}
	// A card answer by index gives the option's label.
	c.Receive(cardAID, answerMsg("ans-4", b.Msg.ID, contract.Answer{Choice: ptr(1)}), nil)
	rec, _, _ = c.st.Ask(b.Msg.ID)
	if !reflect.DeepEqual(AnswerValues(rec), [][]string{{"b"}}) || rec.Via != contract.ViaCard {
		t.Fatalf("card answer %+v", rec)
	}
}

// A card of firmware 0.6.0 (question.voice) receives a question with free
// text as such and answers it with the transcript of what the owner said.
func TestCardAnswersAQuestionByVoice(t *testing.T) {
	c := newCore(t)
	addDevice(t, c, cardAID, contract.DeviceCard, "Card", contract.FeatAsk, contract.FeatQuestionVoice)
	a, err := c.CreateAsk(AskRequest{Form: contract.FormQuestion, Text: "Which branch?", Free: 200})
	if err != nil {
		t.Fatal(err)
	}
	m, ok := lastFor(t, c, cardAID, a.Msg.ID)
	if !ok || m.Kind != contract.KindAsk || m.Ask.Form != contract.FormQuestion || m.Ask.Free != 191 || len(m.Ask.Options) != 1 {
		t.Fatalf("card copy %+v %+v", m, m.Ask)
	}
	ack, _ := c.Receive(cardAID, answerMsg("ans-v", a.Msg.ID, contract.Answer{Text: "release slash zero point six", Scope: contract.ScopeOnce}), nil)
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("ack %+v", ack)
	}
	rec, _, _ := c.st.Ask(a.Msg.ID)
	if rec.State != "chosen" || rec.Choice != nil || rec.AnswerText != "release slash zero point six" || rec.Via != contract.ViaCard {
		t.Fatalf("decided %+v", rec)
	}
}

func TestSingleQuestionBecomesAChoice(t *testing.T) {
	c := newCore(t)
	group(t, c)
	a, err := c.CreateAsk(AskRequest{Form: contract.FormQuestions, Questions: []contract.Question{{Text: "Which tests?", Header: "Tests", Multi: true,
		Options: []contract.QOption{{Label: "unit"}, {Label: "host", Desc: "on this computer"}, {Label: "board"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	ask := a.Msg.Ask
	if ask.Form != contract.FormMulti || a.Msg.Text != "Which tests?" || len(ask.Options) != 4 || ask.Multi == nil || ask.Multi.Max != 3 || !strings.Contains(ask.Detail, "host: on this computer") {
		t.Fatalf("ask %s %+v", a.Msg.Text, ask)
	}
	// The card has no multi-select: it answers one option.
	ack, _ := c.Receive(cardAID, answerMsg("ans-1", a.Msg.ID, contract.Answer{Choice: ptr(1)}), nil)
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("ack %+v", ack)
	}
	rec, _, _ := c.st.Ask(a.Msg.ID)
	if !reflect.DeepEqual(rec.Choices, []int{1}) || !reflect.DeepEqual(AnswerValues(rec), [][]string{{"host"}}) {
		t.Fatalf("decided %+v", rec)
	}
	// The phone chooses several.
	b, _ := c.CreateAsk(AskRequest{Form: contract.FormMulti, Text: "Targets?", Options: []string{"mac", "linux", "card"}, Multi: &contract.Range{Min: 1, Max: 2}})
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-2", b.Msg.ID, contract.Answer{Choices: []int{0, 1, 2}}), nil); ack.Reason != contract.ReasonBadValues {
		t.Fatalf("too many %+v", ack)
	}
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-3", b.Msg.ID, contract.Answer{Choices: []int{0, 2}}), nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("two %+v", ack)
	}
	rec, _, _ = c.st.Ask(b.Msg.ID)
	if !reflect.DeepEqual(AnswerValues(rec), [][]string{{"mac", "card"}}) {
		t.Fatalf("values %+v", AnswerValues(rec))
	}
}

func TestQuestionsNeedADeviceThatShowsThem(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	qs := []contract.Question{
		{Text: "Which licence?", Header: "Licence", Options: []contract.QOption{{Label: "MIT"}, {Label: "Apache-2.0"}}},
		{Text: "Project name?", Header: "Name", Free: 40},
	}
	if _, err := c.CreateAsk(AskRequest{Form: contract.FormQuestions, Text: "Set up the project", Questions: qs}); err == nil || !strings.Contains(err.Error(), "no_surface") {
		t.Fatalf("only a card: %v", err)
	}
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", contract.FeatAsk, contract.FeatQuestion, contract.FeatMulti)
	c.st.Declare(phoneAID, "1.1", []string{contract.FeatAsk, contract.FeatQuestion, contract.FeatMulti}, contract.DefaultLimits(contract.DevicePhone), 2, "")
	a, err := c.CreateAsk(AskRequest{Form: contract.FormQuestions, Text: "Set up the project", Questions: qs})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := lastFor(t, c, cardAID, a.Msg.ID); m.Kind != contract.KindNotice || !strings.HasPrefix(m.Text, "Needs an answer on another device: ") {
		t.Fatalf("card %+v", m)
	}
	for _, bad := range [][][]string{{{"MIT"}}, {{"GPL"}, {"x"}}, {{"MIT", "Apache-2.0"}, {"x"}}, {{"MIT"}, {}}} {
		if ack, _ := c.Receive(phoneAID, answerMsg(contract.NewID("ans-"), a.Msg.ID, contract.Answer{Values: bad}), nil); ack.Accepted == nil || *ack.Accepted {
			t.Fatalf("accepted %v: %+v", bad, ack)
		}
	}
	ack, _ := c.Receive(phoneAID, answerMsg("ans-ok", a.Msg.ID, contract.Answer{Values: [][]string{{"MIT"}, {"anet-tools"}}}), nil)
	if ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("ack %+v", ack)
	}
	rec, _, _ := c.st.Ask(a.Msg.ID)
	if !reflect.DeepEqual(AnswerValues(rec), [][]string{{"MIT"}, {"anet-tools"}}) {
		t.Fatalf("values %+v", rec)
	}
}

func TestPlanApprovalFollowsTheQuestionsRule(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	if _, err := c.CreateAsk(AskRequest{Form: contract.FormPlan, Text: "Plan: three steps", Present: true}); err == nil || !strings.Contains(err.Error(), "owner_present") {
		t.Fatalf("present: %v", err)
	}
	a, err := c.CreateAsk(AskRequest{Form: contract.FormPlan, Text: "Plan: three steps"})
	if err != nil {
		t.Fatal(err)
	}
	if a.Msg.Ask.Risk != 1 || a.Msg.Ask.Options[0] != "Approve plan" || a.Msg.Ask.Type != contract.AskApproval {
		t.Fatalf("plan %+v", a.Msg.Ask)
	}
	if m, _ := lastFor(t, c, cardAID, a.Msg.ID); m.Ask == nil || m.Ask.Form != "" {
		t.Fatalf("card plan %+v", m)
	}
	// Approvals are always routed, present or not.
	if _, err := c.CreateAsk(AskRequest{Form: contract.FormConfirm, Text: "Push to origin?", Present: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateAsk(AskRequest{Form: "poll", Text: "x"}); err == nil {
		t.Fatal("unknown form accepted")
	}
}

func TestScopeGrants(t *testing.T) {
	c := newCore(t)
	group(t, c)
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:x", App: "claude-code", Title: "Fix the build", SourceRef: "s"})
	req := AskRequest{Text: "Bash: go test ./...", Risk: 1, Category: "exec", Scopes: []string{"once", "task", "timed"}, TaskID: task.ID, Thread: "claude:x"}
	a1, err := c.CreateAsk(req)
	if err != nil {
		t.Fatal(err)
	}
	// A card shows no details: it allows only once.
	if ack, _ := c.Receive(cardAID, answerMsg("ans-c", a1.Msg.ID, contract.Answer{Choice: ptr(0), Scope: "task"}), nil); ack.Reason != contract.ReasonScopeNotAllowed {
		t.Fatalf("card scope %+v", ack)
	}
	// Nor does a notification on the phone.
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-n", a1.Msg.ID, contract.Answer{Choice: ptr(0), Scope: "task", Via: contract.ViaNotification}), nil); ack.Reason != contract.ReasonScopeNotAllowed {
		t.Fatalf("notification scope %+v", ack)
	}
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-p", a1.Msg.ID, contract.Answer{Choice: ptr(0), Scope: "task", Via: contract.ViaApp}), nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("phone %+v", ack)
	}
	gs, _ := c.Grants(false)
	if len(gs) != 1 || gs[0].Scope != "task" || gs[0].TaskID != task.ID || gs[0].Category != "exec" || gs[0].MaxRisk != 1 || gs[0].ByName != "iPhone" {
		t.Fatalf("grants %+v", gs)
	}
	before := len(outbox(t, c, phoneAID))
	a2, err := c.CreateAsk(req)
	if err != nil || a2.State != "allowed" || a2.Grant != gs[0].ID {
		t.Fatalf("granted %+v %v", a2, err)
	}
	if len(outbox(t, c, phoneAID)) != before {
		t.Fatal("a granted request reached a device")
	}
	// Another category, and high risk, are asked.
	w := req
	w.Category = "write"
	if a, _ := c.CreateAsk(w); a.State != "waiting" {
		t.Fatalf("other category %+v", a.State)
	}
	h := req
	h.Risk = 2
	if a, _ := c.CreateAsk(h); a.State != "waiting" {
		t.Fatalf("high risk %+v", a.State)
	}
	// The grant ends with the task.
	c.Finish(task.ID, "done", "Fixed.", "")
	if gs, _ := c.Grants(false); len(gs) != 0 {
		t.Fatalf("grants after the task %+v", gs)
	}
	// A timed grant needs device authentication and ends when revoked.
	tm := req
	tm.TaskID = ""
	a3, _ := c.CreateAsk(tm)
	until := now() + 3600
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-t1", a3.Msg.ID, contract.Answer{Choice: ptr(0), Scope: "timed", Until: until}), nil); ack.Reason != contract.ReasonScopeNotAllowed {
		t.Fatalf("timed without auth %+v", ack)
	}
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-t2", a3.Msg.ID, contract.Answer{Choice: ptr(0), Scope: "timed", Until: until, Auth: "device"}), nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("timed %+v", ack)
	}
	if a, _ := c.CreateAsk(tm); a.State != "allowed" {
		t.Fatalf("timed grant not applied: %s", a.State)
	}
	gs, _ = c.Grants(false)
	if err := c.RevokeGrant(gs[0].ID); err != nil {
		t.Fatal(err)
	}
	if a, _ := c.CreateAsk(tm); a.State != "waiting" {
		t.Fatalf("revoked grant applied: %s", a.State)
	}
	if err := c.RevokeGrant(gs[0].ID); err == nil {
		t.Fatal("revoked twice")
	}
}

func TestRemoteSurfaces(t *testing.T) {
	c := newCore(t)
	group(t, c)
	high, _ := c.CreateAsk(AskRequest{Text: "rm -rf build", Risk: 2, Category: "delete"})
	for _, via := range []string{contract.ViaNotification, contract.ViaWatch, contract.ViaLiveActivity, contract.ViaRemoteControl, "car"} {
		if ack, _ := c.Receive(phoneAID, answerMsg(contract.NewID("ans-"), high.Msg.ID, contract.Answer{Choice: ptr(0), Hold: true, Via: via}), nil); ack.Reason != contract.ReasonRemoteSurface {
			t.Fatalf("via %s: %+v", via, ack)
		}
	}
	// Declining is always possible.
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-d", high.Msg.ID, contract.Answer{Choice: ptr(1), Via: contract.ViaWatch}), nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("decline %+v", ack)
	}
	mid, _ := c.CreateAsk(AskRequest{Text: "git push", Risk: 1, Category: "send"})
	if ack, _ := c.Receive(phoneAID, answerMsg("ans-m", mid.Msg.ID, contract.Answer{Choice: ptr(0), Via: contract.ViaNotification}), nil); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("medium from a notification %+v", ack)
	}
	// The card never allows high risk.
	h2, _ := c.CreateAsk(AskRequest{Text: "rm -rf dist", Risk: 2, Category: "delete"})
	if ack, _ := c.Receive(cardAID, answerMsg("ans-c", h2.Msg.ID, contract.Answer{Choice: ptr(0), Hold: true}), nil); ack.Reason != contract.ReasonNeedsHold {
		t.Fatalf("card high %+v", ack)
	}
	// The panel at this computer may, with a hold; ANet One's remote control may not.
	if ack, _ := c.AnswerFromPanel(PanelAnswer{ID: h2.Msg.ID, Choice: ptr(0), Hold: true, Via: contract.ViaRemoteControl}); ack.Reason != contract.ReasonRemoteSurface {
		t.Fatalf("remote control %+v", ack)
	}
	if ack, _ := c.AnswerFromPanel(PanelAnswer{ID: h2.Msg.ID, Choice: ptr(0), Hold: true}); ack.Accepted == nil || !*ack.Accepted {
		t.Fatalf("panel %+v", ack)
	}
	if _, err := c.AnswerFromPanel(PanelAnswer{ID: mid.Msg.ID}); err == nil {
		t.Fatal("a panel answer without a choice was taken")
	}
}

func TestHello(t *testing.T) {
	c := newCore(t)
	addCard(t, c)
	addDevice(t, c, phoneAID, contract.DevicePhone, "iPhone", contract.FeatAsk)
	lim := contract.DefaultLimits(contract.DevicePhone)
	out, err := c.Query(phoneAID, contract.Query{Op: "hello", Contract: "1.1", Features: []string{"ask", "status", "task", "pull", "bogus", "ask"}, Limits: &lim, Name: "Phone"})
	if err != nil {
		t.Fatal(err)
	}
	h := out.(Hello)
	if h.Inbox.Contract != contract.Version || h.Device.Contract != "1.1" || !reflect.DeepEqual(h.Device.Features, []string{"ask", "status", "task", "pull"}) || h.Device.Name != "Phone" {
		t.Fatalf("hello %+v", h)
	}
	// The highest risk is only lowered.
	low := lim
	low.MaxRisk = 0
	c.Query(phoneAID, contract.Query{Op: "hello", Limits: &low})
	high := lim
	high.MaxRisk = 2
	c.Query(phoneAID, contract.Query{Op: "hello", Limits: &high})
	if d, _, _ := c.st.Device(phoneAID); d.MaxRisk != 0 || d.Contract != "1.1" {
		t.Fatalf("after lowering %+v", d)
	}
	if _, err := c.Query(phoneAID, contract.Query{Op: "hello", Contract: "2.0"}); err == nil {
		t.Fatal("contract 2.0 accepted")
	}
	// A registrar declares for the devices it registered, and only those.
	addDevice(t, c, regAID, contract.DeviceRegistrar, "Mac")
	c.st.PutDevice(store.Device{AID: card2AID, Kind: contract.DeviceCard, Name: "Card 2", Features: []string{"ask"}, Limits: contract.DefaultLimits("card"), MaxRisk: 1, Via: regAID})
	if _, err := c.Query(regAID, contract.Query{Op: "hello", AID: card2AID, Contract: "1.1", Features: []string{"ask", "question"}}); err != nil {
		t.Fatal(err)
	}
	if d, _, _ := c.st.Device(card2AID); d.Contract != "1.1" || !d.Has(contract.FeatQuestion) {
		t.Fatalf("registered card %+v", d)
	}
	if _, err := c.Query(regAID, contract.Query{Op: "hello", AID: phoneAID, Features: []string{}}); err == nil {
		t.Fatal("a registrar declared for a device it did not register")
	}
	if _, err := c.Query(cardAID, contract.Query{Op: "hello", AID: phoneAID}); err == nil {
		t.Fatal("a device declared for another")
	}
	if _, err := c.Query(upAID, contract.Query{Op: "hello"}); err == nil {
		t.Fatal("a stranger said hello")
	}
}

func TestQueryTasksTaskAndSync(t *testing.T) {
	c := newCore(t)
	group(t, c)
	addDevice(t, c, card2AID, contract.DevicePhone, "Pad", contract.FeatAsk, contract.FeatStatus, contract.FeatTask, contract.FeatPull)
	shown, _, _ := c.StartTask(TaskRequest{Thread: "claude:a", App: "claude-code", Title: "Shown", SourceRef: "1"})
	c.StartTask(TaskRequest{Thread: "claude:b", App: "claude-code", Title: "Hidden", SourceRef: "2", Provisional: true})
	c.Say(shown.ID, "Working on it", nil)
	a, _ := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, TaskID: shown.ID, Thread: "claude:a"})
	out, err := c.Query(phoneAID, contract.Query{Op: "tasks"})
	if err != nil {
		t.Fatal(err)
	}
	ts := out.(map[string]any)["tasks"].([]TaskInfo)
	if len(ts) != 1 || ts[0].Title != "Shown" || len(ts[0].Waiting) != 1 || ts[0].Waiting[0] != a.Msg.ID || ts[0].Progress == nil || ts[0].Progress.Ev != contract.EvWaiting {
		t.Fatalf("tasks %+v", ts)
	}
	out, err = c.Query(phoneAID, contract.Query{Op: "task", ID: shown.ID})
	if err != nil {
		t.Fatal(err)
	}
	td := out.(TaskDetail)
	if len(td.Messages) == 0 || len(td.Asks) != 1 {
		t.Fatalf("task %+v", td)
	}
	if b, _ := json.Marshal(td); len(b) > maxQueryReply {
		t.Fatal("task answer too large")
	}
	// The pull device fetches what is queued for it; the cursor
	// acknowledges.
	out, err = c.Query(card2AID, contract.Query{Op: "sync"})
	if err != nil {
		t.Fatal(err)
	}
	s1 := out.(SyncReply)
	if len(s1.Messages) == 0 || s1.Cursor == 0 {
		t.Fatalf("sync %+v", s1)
	}
	out, _ = c.Query(card2AID, contract.Query{Op: "sync", Since: s1.Cursor})
	if s2 := out.(SyncReply); len(s2.Messages) != 0 {
		t.Fatalf("sync again %+v", s2)
	}
	if due, _ := c.st.DueDeliveries(now()+60, 100); len(due) > 0 {
		for _, d := range due {
			if d.Device == card2AID {
				t.Fatal("the Inbox would call a device that fetches")
			}
		}
	}
	if _, err := c.Query(phoneAID, contract.Query{Op: "tasks", State: "later"}); err == nil {
		t.Fatal("bad state accepted")
	}
}

func TestInboundCancelAndTurns(t *testing.T) {
	c := newCore(t)
	group(t, c)
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:a", App: "claude-code", Title: "Long job", SourceRef: "1"})
	done := make(chan Inbound, 1)
	go func() {
		in, _ := c.WaitInbound(t.Context(), task.ID, 5*time.Second)
		done <- in
	}()
	time.Sleep(50 * time.Millisecond)
	if _, state, err := c.SendToTask(task.ID, "Also update the changelog"); err != nil || state != "input" {
		t.Fatalf("send %s %v", state, err)
	}
	in := <-done
	if len(in.Inputs) != 1 || in.Inputs[0].Text != "Also update the changelog" || in.Ended {
		t.Fatalf("inbound %+v", in)
	}
	if again, _ := c.WaitInbound(t.Context(), task.ID, 0); len(again.Inputs) != 0 {
		t.Fatal("an input was given twice")
	}
	ask, _ := c.CreateAsk(AskRequest{Text: "Bash: make", Risk: 1, TaskID: task.ID, Thread: "claude:a"})
	if err := c.CancelTask(task.ID, "iPhone"); err != nil {
		t.Fatal(err)
	}
	if in, _ := c.WaitInbound(t.Context(), task.ID, time.Second); !in.Ended || in.State != "cancelled" {
		t.Fatalf("after cancel %+v", in)
	}
	if a, _, _ := c.st.Ask(ask.Msg.ID); a.State != "cancelled" {
		t.Fatalf("the task's request %s", a.State)
	}
	// A text to the ended task starts a follow-up.
	id, state, err := c.SendToTask(task.ID, "Do it again tomorrow")
	if f, _, _ := c.st.Task(id); err != nil || state != "accepted" || f.After != task.ID {
		t.Fatalf("follow-up %s %+v %v", state, f, err)
	}
	// A short turn stays at the computer.
	before := len(outbox(t, c, phoneAID))
	tr, err := c.TurnEvent(Turn{Event: "start", App: "claude-code", Source: "hook:claude", SourceRef: "session-9", Thread: "claude:a", Title: "Explain this function"})
	if err != nil || !tr.Provisional {
		t.Fatalf("turn %+v %v", tr, err)
	}
	if again, _ := c.TurnEvent(Turn{Event: "start", App: "claude-code", Source: "hook:claude", SourceRef: "session-9"}); again.ID != tr.ID {
		t.Fatal("a second start opened another turn")
	}
	if end, _ := c.TurnEvent(Turn{Event: "stop", Source: "hook:claude", SourceRef: "session-9", Text: "It parses the header."}); end.State != "done" {
		t.Fatalf("stop %+v", end)
	}
	if len(outbox(t, c, phoneAID)) != before {
		t.Fatal("a short turn reached the phone")
	}
	if _, err := c.TurnEvent(Turn{Event: "pause", SourceRef: "x"}); err == nil {
		t.Fatal("unknown turn event accepted")
	}
}
