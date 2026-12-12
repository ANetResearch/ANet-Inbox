package contract

import "slices"

// Surface is what an Inbox knows of the device that answers a request: the
// highest risk it may allow, and whether it shows details (only a device
// that shows details may allow for more than once).
type Surface struct {
	MaxRisk int  `json:"max_risk"`
	Details bool `json:"details"`
}

// Verdict is the outcome of an answer that Judge accepts.
type Verdict struct {
	State   string     `json:"state"`             // allowed or denied for an approval; chosen for the other types
	Choice  *int       `json:"choice,omitempty"`  // the option chosen; absent for an answer in free text only
	Choices []int      `json:"choices,omitempty"` // form multi
	Values  [][]string `json:"values,omitempty"`  // form questions
	Text    string     `json:"text,omitempty"`    // free text (1.0: any text the answer carried)
	Scope   string     `json:"scope,omitempty"`   // an allowing answer: once, task or timed
	Until   int64      `json:"until,omitempty"`   // scope timed
}

// Declined reports whether the verdict declines the request.
func (v Verdict) Declined(a *Ask) bool { return v.Choice != nil && *v.Choice == a.Deny }

// Judge checks an answer against the request it decides, from a device
// with surface s, at time now. It returns the verdict, or the reason the
// answer is refused (ReasonBadChoice, ReasonNeedsHold,
// ReasonScopeNotAllowed, ReasonRemoteSurface, ReasonTextRequired,
// ReasonBadValues, ReasonTextTooLong). Whether the request is still open is
// the caller's to check.
//
// Choosing the option that declines is always accepted. Any other answer
// allows: it needs the device's highest risk, and a press and hold for
// high risk. An answer given away from the application (RemoteSurface) may
// allow at most medium risk, for this once.
func Judge(a *Ask, ans *Answer, s Surface, now int64) (Verdict, string) {
	var v Verdict
	if a == nil || ans == nil {
		return v, ReasonBadChoice
	}
	choice := -1
	if ans.Choice != nil {
		if *ans.Choice < 0 || *ans.Choice >= len(a.Options) {
			return v, ReasonBadChoice
		}
		choice = *ans.Choice
	}
	if choice == a.Deny {
		v.State = verdictState(a, true)
		v.Choice = &choice
		if a.Type == AskApproval && len(ans.Text) <= MaxNoteBytes {
			v.Text = ans.Text // the owner's note on a denial (1.2: passed to the agent)
		}
		return v, ""
	}
	switch a.Form {
	case FormMulti:
		chosen := ans.Choices
		if choice >= 0 {
			if len(chosen) > 0 {
				return v, ReasonBadValues
			}
			chosen = []int{choice} // a receiver without multi answered a single choice
		}
		if len(chosen) == 0 {
			if a.Free == 0 {
				return v, ReasonBadValues
			}
			if ans.Text == "" {
				return v, ReasonTextRequired
			}
		} else {
			if r := judgeChoices(a, chosen); r != "" {
				return v, r
			}
			if len(chosen) == 1 && len(ans.Choices) == 0 {
				v.Choice = &chosen[0]
			}
			v.Choices = slices.Clone(chosen)
		}
	case FormQuestions:
		if len(ans.Values) == 0 || len(ans.Choices) > 0 {
			return v, ReasonBadValues
		}
		if r := judgeValues(a, ans.Values); r != "" {
			return v, r
		}
		v.Values = cloneValues(ans.Values)
		if choice >= 0 {
			v.Choice = &choice
		}
	default:
		if len(ans.Choices) > 0 || len(ans.Values) > 0 {
			return v, ReasonBadValues
		}
		if choice < 0 {
			if a.Free == 0 {
				return v, ReasonBadChoice
			}
			if ans.Text == "" {
				return v, ReasonTextRequired
			}
		} else {
			v.Choice = &choice
		}
	}
	switch {
	case a.Free > 0:
		if len(ans.Text) > a.Free {
			return v, ReasonTextTooLong
		}
		v.Text = ans.Text
	case a.Form == "":
		v.Text = ans.Text // 1.0 kept any text an answer carried
	}
	// Allowing.
	remote := RemoteSurface(ans.Via)
	maxRisk, details := s.MaxRisk, s.Details
	if remote {
		maxRisk, details = min(maxRisk, 1), false
	}
	risk := a.Risk
	if HighRisk(a) {
		risk = 2
	}
	if remote && risk >= 2 {
		return Verdict{}, ReasonRemoteSurface
	}
	if risk > maxRisk || (HighRisk(a) && !ans.Hold) {
		return Verdict{}, ReasonNeedsHold
	}
	scope := ans.Scope
	if scope == "" {
		scope = ScopeOnce
	}
	allowed := ScopesOf(a)
	if !details {
		allowed = []string{ScopeOnce}
	}
	if !slices.Contains(allowed, scope) || (scope == ScopeTimed && (ans.Auth != "device" || ans.Until <= now || ans.Until > now+MaxTTL)) {
		return Verdict{}, ReasonScopeNotAllowed
	}
	v.Scope = scope
	if scope == ScopeTimed {
		v.Until = ans.Until
	}
	v.State = verdictState(a, false)
	return v, ""
}

func verdictState(a *Ask, declined bool) string {
	if a.Type != AskApproval {
		return "chosen"
	}
	if declined {
		return "denied"
	}
	return "allowed"
}

// judgeChoices checks the options of a multi-select answer: distinct,
// offered, not the option that declines, and as many as multi allows.
func judgeChoices(a *Ask, chosen []int) string {
	seen := map[int]bool{}
	for _, c := range chosen {
		if c < 0 || c >= len(a.Options) || c == a.Deny || seen[c] {
			return ReasonBadValues
		}
		seen[c] = true
	}
	if a.Multi != nil && (len(chosen) < a.Multi.Min || len(chosen) > a.Multi.Max) {
		return ReasonBadValues
	}
	return ""
}

// judgeValues checks the answers to the form questions: one entry per
// question; each entry names labels of that question (one unless the
// question is multi-select), or holds free text where the question takes
// it.
func judgeValues(a *Ask, values [][]string) string {
	if len(values) != len(a.Questions) {
		return ReasonBadValues
	}
	for i, q := range a.Questions {
		vs := values[i]
		if len(vs) == 0 {
			if len(q.Options) == 0 {
				return ReasonTextRequired
			}
			return ReasonBadValues
		}
		if !q.Multi && len(vs) > 1 {
			return ReasonBadValues
		}
		seen := map[string]bool{}
		for _, s := range vs {
			if seen[s] {
				return ReasonBadValues
			}
			seen[s] = true
			if slices.ContainsFunc(q.Options, func(o QOption) bool { return o.Label == s }) {
				continue
			}
			switch {
			case q.Free == 0:
				return ReasonBadValues
			case s == "":
				return ReasonTextRequired
			case len(s) > q.Free:
				return ReasonTextTooLong
			}
		}
	}
	return ""
}

func cloneValues(v [][]string) [][]string {
	out := make([][]string, len(v))
	for i, x := range v {
		out[i] = slices.Clone(x)
	}
	return out
}
