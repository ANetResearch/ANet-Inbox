package core

import (
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// This file prepares the request forms of contract 1.1 and applies the
// owner's scope grants.

// shapeForm fills in what a request of form r.Form leaves out: its 1.0
// type, the options a device shows, the option that declines, and the
// range of a multi-select. A form questions with a single question becomes
// the form question (or multi), which every device that answers choices
// can show.
func (c *Core) shapeForm(r *AskRequest) {
	if r.Form == contract.FormQuestions && len(r.Questions) == 1 {
		q := r.Questions[0]
		r.Form = contract.FormQuestion
		if q.Multi {
			r.Form = contract.FormMulti
		}
		r.Options = r.Options[:0]
		var descs []string
		for _, o := range q.Options {
			r.Options = append(r.Options, o.Label)
			if o.Desc != "" {
				descs = append(descs, o.Label+": "+o.Desc)
			}
		}
		r.Free = q.Free
		if strings.TrimSpace(r.Text) == "" {
			r.Text = q.Text
		} else if r.Detail == "" {
			descs = append([]string{q.Text}, descs...)
		}
		if r.Detail == "" && len(descs) > 0 {
			r.Detail = strings.Join(descs, "\n")
		}
		r.Questions = nil
		r.Deny = nil
	}
	decline := func(label string) {
		if r.Deny == nil {
			r.Options = append(r.Options, label)
			d := len(r.Options) - 1
			r.Deny = &d
		}
	}
	switch r.Form {
	case contract.FormConfirm:
		r.Type = contract.AskApproval
		if len(r.Options) == 0 {
			r.Options = []string{c.t("Confirm", "确认"), c.t("Cancel", "取消")}
		}
	case contract.FormPlan:
		r.Type = contract.AskApproval
		if len(r.Options) == 0 {
			r.Options = []string{c.t("Approve plan", "批准计划"), c.t("Keep planning", "继续规划")}
		}
		r.Risk = max(r.Risk, 1)
	case contract.FormQuestion:
		r.Type = contract.AskChoice
		decline(c.t("Skip", "跳过"))
	case contract.FormElicitation:
		r.Type = contract.AskChoice
		decline(c.t("Decline", "拒绝"))
	case contract.FormMulti:
		r.Type = contract.AskChoice
		decline(c.t("Skip", "跳过"))
		if r.Multi == nil {
			r.Multi = &contract.Range{Min: 1, Max: max(1, len(r.Options)-1)}
		}
	case contract.FormQuestions:
		r.Type = contract.AskChoice
		if len(r.Options) == 0 {
			r.Options = []string{c.t("Answer", "回答"), c.t("Skip", "跳过")}
			d := 1
			r.Deny = &d
		}
	}
}

// grantFor returns the owner's grant that allows a request without asking:
// a plain approval (no form, or confirm) that is not high risk, of a
// category, matched by a grant for its task or a timed grant for its
// thread; or (1.2) the same tool of the same agent session (Bash: the same
// command), matched by a grant for the rest of the session.
func (c *Core) grantFor(a *contract.Ask, taskID, thread, session, tool string) (store.Grant, bool) {
	if a.Type != contract.AskApproval || (a.Form != "" && a.Form != contract.FormConfirm) || contract.HighRisk(a) {
		return store.Grant{}, false
	}
	if a.Category == "" && (session == "" || tool == "") {
		return store.Grant{}, false
	}
	g, ok, err := c.st.MatchGrant(taskID, thread, a.Category, a.Risk, now(), session, tool)
	if err != nil || !ok {
		return store.Grant{}, false
	}
	return g, true
}

// putGrant records the grant an answer with scope task, timed or session
// gives.
func (c *Core) putGrant(a store.Ask, d store.Device) string {
	ask := a.Msg.Ask
	if a.State != "allowed" || (a.Scope != contract.ScopeTask && a.Scope != contract.ScopeTimed && a.Scope != contract.ScopeSession) {
		return ""
	}
	if a.Scope == contract.ScopeTask && a.TaskID == "" || a.Scope == contract.ScopeSession && (a.Session == "" || a.ToolKey == "") {
		return ""
	}
	g := store.Grant{ID: contract.NewID("g-"), Kind: "scope", Scope: a.Scope, Thread: a.Msg.Thread, Category: ask.Category, MaxRisk: ask.Risk,
		AskID: a.Msg.ID, ByAID: d.AID, ByName: d.Name, Created: now()}
	switch a.Scope {
	case contract.ScopeTask:
		g.TaskID = a.TaskID
	case contract.ScopeSession:
		g.Session, g.ToolKey = a.Session, a.ToolKey
	default:
		g.Until = a.Until
	}
	if err := c.st.PutGrant(g); err != nil {
		c.logf("grant for %s: %v", a.Msg.ID, err)
		return ""
	}
	c.st.Audit(g.ID, "grant_created", map[string]any{"scope": g.Scope, "category": g.Category, "max_risk": g.MaxRisk, "until": g.Until, "by": d.AID, "ask": a.Msg.ID})
	return g.ID
}

// Grants returns the owner's grants (in force only, unless all).
func (c *Core) Grants(all bool) ([]store.Grant, error) { return c.st.Grants(!all, now()) }

// RevokeGrant ends a grant.
func (c *Core) RevokeGrant(id string) error {
	ok, err := c.st.RevokeGrant(id)
	if err != nil {
		return err
	}
	if !ok {
		return fail(contract.ReasonUnknown, "no grant %s in force", id)
	}
	c.st.Audit(id, "grant_revoked", nil)
	if g, ok, _ := c.st.Grant(id); ok && g.Kind == "peer" {
		c.releasePeers()
	}
	return nil
}

// AnswerValues is the answer to a question-like request (forms question,
// multi, questions and elicitation) as one list per question: the labels
// chosen, or the free text. It is nil for other requests and for a
// request that was not answered with a choice.
func AnswerValues(a store.Ask) [][]string {
	ask := a.Msg.Ask
	if ask == nil || a.State != "chosen" {
		return nil
	}
	if len(a.Values) > 0 {
		return a.Values
	}
	switch ask.Form {
	case contract.FormQuestion, contract.FormElicitation, contract.FormMulti:
	default:
		return nil
	}
	var vs []string
	chosen := a.Choices
	if len(chosen) == 0 && a.Choice != nil {
		chosen = []int{*a.Choice}
	}
	for _, i := range chosen {
		if i >= 0 && i < len(ask.Options) && i != ask.Deny {
			vs = append(vs, ask.Options[i])
		}
	}
	if a.AnswerText != "" {
		vs = append(vs, a.AnswerText)
	}
	if len(vs) == 0 {
		return nil
	}
	return [][]string{vs}
}
