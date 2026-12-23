package contract

import (
	"slices"
	"strings"
)

// Receiver is a device, or another Inbox, as an Inbox sees it when it
// shapes a message: its kind, the contract version and features it
// declared, and its limits.
type Receiver struct {
	Kind     string   `json:"kind"`
	Contract string   `json:"contract,omitempty"` // "" is 1.0
	Features []string `json:"features,omitempty"`
	Limits   Limits   `json:"limits"`
}

// Has reports whether the receiver declared a feature.
func (r Receiver) Has(feature string) bool { return slices.Contains(r.Features, feature) }

// Texts are the words an Inbox writes when a receiver cannot take a message
// as it is: a request it cannot answer becomes a notice, a result becomes a
// notice that starts with the outcome.
type Texts struct {
	NeedsDecision string `json:"needs_decision"`
	NeedsAnswer   string `json:"needs_answer"`
	Done          string `json:"done"`
	Failed        string `json:"failed"`
	Cancelled     string `json:"cancelled"`
}

// TextsFor returns the texts in an Inbox language ("en" or "zh").
func TextsFor(lang string) Texts {
	if lang == "zh" {
		return Texts{NeedsDecision: "需要在其他设备上确认：", NeedsAnswer: "需要在其他设备上回答：",
			Done: "已完成：", Failed: "未完成：", Cancelled: "已取消："}
	}
	return Texts{NeedsDecision: "Needs a decision on another device: ", NeedsAnswer: "Needs an answer on another device: ",
		Done: "Done: ", Failed: "Failed: ", Cancelled: "Cancelled: "}
}

// ResultLabel is the start of the notice that stands for a result.
func (t Texts) ResultLabel(state string) string {
	switch state {
	case "failed":
		return t.Failed
	case "cancelled":
		return t.Cancelled
	}
	return t.Done
}

// Shape returns the copy of m that receiver r gets, and false when r gets
// none. It applies the downgrades of contract 1.1 and then Fit:
//
//   - an ask that r cannot answer as it is (no feature ask, a context
//     request to a device without context, a form r did not declare and
//     that has no 1.0 equivalent, more options than r holds) becomes an
//     urgent notice that names the request;
//   - the forms confirm and plan reach 1.0 receivers as plain approvals; a
//     multi-select with min 1, and a question with at least two options,
//     reach receivers without multi or question as single choices with the
//     same options, so that an answer's index means the same option;
//   - close only to receivers with ask, status only to receivers with
//     status (its event, percentage and request only to 1.1 receivers), a
//     result as a notice to receivers without result;
//   - the task object only to receivers with task, and its session fields
//     of 1.2 (session, turn, prompt, origin) only to receivers of 1.2 with
//     session; a card never receives a prompt;
//   - the subtask fields of 1.3 (parent, ref, parent_title) only to
//     receivers of 1.3 with subtasks;
//   - the answer scope session only to receivers of 1.2 with session;
//   - plain text for cards.
func Shape(m Message, r Receiver, tx Texts) (Message, bool) {
	if r.Kind == DeviceRegistrar {
		return Message{}, false
	}
	out := m
	switch m.Kind {
	case KindAsk:
		if m.Ask == nil {
			return Message{}, false
		}
		shaped, ok := shapeAsk(m, r)
		if ok {
			out = shaped
		} else {
			out = askNotice(m, tx)
		}
	case KindClose:
		if !r.Has(FeatAsk) {
			return Message{}, false
		}
	case KindResult:
		if m.Result == nil {
			return Message{}, false
		}
		if !r.Has(FeatResult) {
			text := m.Text
			if text == "" && m.Task != nil {
				text = m.Task.Title
			}
			out = Message{ID: m.ID, Kind: KindNotice, At: m.At, ReplyTo: m.ReplyTo, Thread: m.Thread, Agent: m.Agent, Pri: m.Pri,
				Text: tx.ResultLabel(m.Result.State) + text, Task: m.Task}
			if !AtLeast(r.Contract, "1.1") {
				out.ReplyTo = "" // as a 1.0 Inbox sent it
			}
		}
	case KindStatus:
		if !r.Has(FeatStatus) || m.Status == nil {
			return Message{}, false
		}
		if !AtLeast(r.Contract, "1.1") {
			st := *m.Status
			st.Ev, st.Pct, st.Ask = "", nil, ""
			out.Status = &st
		}
	}
	if out.Task != nil && out.Kind != KindTask && !r.Has(FeatTask) {
		out.Task = nil
	}
	if out.Task != nil && out.Kind != KindTask {
		t := *out.Task
		if !sessions(r) {
			t.Session, t.Turn, t.Prompt, t.Origin = "", 0, "", ""
		}
		if r.Kind == DeviceCard {
			t.Prompt = ""
		}
		if !subtasks(r) {
			t.Parent, t.Ref, t.ParentTitle = "", "", ""
		}
		t.Project, t.Role, t.Brief, t.Notify = "", "", "", nil // parameters of a task sent to an Inbox, not a description
		out.Task = &t
	}
	if r.Kind == DeviceCard && (out.Kind == KindResult || out.Kind == KindNotice || out.Kind == KindText) {
		out.Text = Plain(out.Text)
	}
	fitted := Fit(out, r.Limits)
	if fitted.Kind == KindResult && fitted.Text != out.Text {
		res := *fitted.Result
		res.More = true
		fitted.Result = &res
	}
	return fitted, true
}

// Answerable reports whether receiver r gets the ask m as a request it can
// answer, rather than as a notice.
func Answerable(m Message, r Receiver) bool {
	if r.Kind == DeviceRegistrar || m.Kind != KindAsk || m.Ask == nil {
		return false
	}
	_, ok := shapeAsk(m, r)
	return ok
}

// questionForm reports whether a form asks for an answer rather than a
// decision.
func questionForm(form string) bool {
	return form == FormQuestion || form == FormQuestions || form == FormElicitation
}

func askNotice(m Message, tx Texts) Message {
	pri := PriUrgent
	if m.Ask.Quiet {
		pri = PriSilent
	}
	prefix := tx.NeedsDecision
	if questionForm(m.Ask.Form) {
		prefix = tx.NeedsAnswer
	}
	return Message{ID: m.ID, Kind: KindNotice, At: m.At, Thread: m.Thread, Agent: m.Agent, Pri: &pri, Text: prefix + m.Text, Task: m.Task}
}

// shapeAsk returns the ask as r receives it, or false when r gets a notice
// instead.
func shapeAsk(m Message, r Receiver) (Message, bool) {
	if !r.Has(FeatAsk) {
		return Message{}, false
	}
	a := *m.Ask
	if a.Type == AskContext && !r.Has(FeatContext) {
		return Message{}, false
	}
	keep := false   // r receives the 1.1 fields of the form
	spoken := false // r answers this question's free text by voice: form and free only
	switch a.Form {
	case FormMulti:
		keep = r.Has(FeatMulti)
		if !keep && a.Multi != nil && a.Multi.Min > 1 {
			return Message{}, false
		}
	case FormQuestion, FormElicitation:
		keep = r.Has(FeatQuestion)
		spoken = !keep && a.Form == FormQuestion && a.Free > 0 && r.Has(FeatQuestionVoice)
		if !keep && !spoken && len(a.Options) < 2 {
			return Message{}, false
		}
	case FormQuestions:
		if !r.Has(FeatQuestion) {
			return Message{}, false
		}
		keep = true
	case "", FormConfirm, FormPlan:
		keep = AtLeast(r.Contract, "1.1")
	}
	if !sessions(r) && slices.Contains(a.Scopes, ScopeSession) {
		a.Scopes = slices.DeleteFunc(slices.Clone(a.Scopes), func(s string) bool { return s == ScopeSession })
		if len(a.Scopes) == 0 {
			a.Scopes = nil
		}
	}
	switch {
	case spoken:
		a.Multi, a.Questions, a.Default, a.Src = nil, nil, nil, ""
		if r.Limits.Text > 0 {
			a.Free = min(a.Free, r.Limits.Text) // a card keeps at most its text
		}
	case !keep:
		a.Form, a.Free, a.Multi, a.Questions, a.Default, a.Src = "", 0, nil, nil, nil, ""
	}
	if !Fits(&a, r.Limits) {
		return Message{}, false
	}
	out := m
	out.Ask = &a
	return out, true
}

// sessions reports whether a receiver reads the session fields of 1.2.
func sessions(r Receiver) bool { return r.Has(FeatSession) && Honoured(r.Contract, FeatSession) }

// cleanHeader keeps a question's header on one line.
func cleanHeader(s string) string { return strings.Join(strings.Fields(s), " ") }
