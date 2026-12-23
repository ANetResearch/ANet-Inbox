package contract

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Error is a validation failure. Code is a stable identifier that a
// provider returns to the caller ({"error": code}).
type Error struct {
	Code   string
	Detail string
}

func (e *Error) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

func bad(code, format string, args ...any) error {
	return &Error{Code: code, Detail: fmt.Sprintf(format, args...)}
}

// Hard limits of the contract, independent of the receiving device.
const (
	MaxIDLen      = 23   // a card stores the id in 24 bytes with its terminator
	MaxThreadLen  = 32   // thread names
	MaxNameBytes  = 32   // device and agent names (a card stores 32 bytes)
	MaxTextRunes  = 4000 // text of any message
	MaxOptions    = 8
	MaxDetailByte = 4096
	MaxTTL        = 24 * 60 * 60 // longest life of an ask, seconds

	// Contract 1.1.
	MaxTitleBytes      = 120  // task.title
	MaxStepBytes       = 80   // status.step of a lifecycle event
	MaxFree            = 2000 // ask.free and a question's free
	MaxQuestions       = 4    // ask.questions
	MaxQuestionOptions = 4    // options of one question
	MaxHeaderRunes     = 12   // a question's header
	MaxLabelBytes      = 64   // a question's option label: answers name it in full
)

// ValidToken reports whether s is a non-empty identifier of at most max
// characters from [A-Za-z0-9._:-].
func ValidToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

// Validate checks a received message against contract 1.0. It does not apply
// the limits of a particular device (see Fit).
func Validate(m *Message) error {
	if !ValidToken(m.ID, MaxIDLen) {
		return bad("bad_id", "id must be 1–%d characters of [A-Za-z0-9._:-]", MaxIDLen)
	}
	if m.Kind == "" {
		return bad("bad_kind", "kind is required")
	}
	if m.At <= 0 {
		return bad("bad_at", "at must be Unix seconds")
	}
	if !utf8.ValidString(m.Text) || utf8.RuneCountInString(m.Text) > MaxTextRunes {
		return bad("bad_text", "text must be UTF-8 of at most %d characters", MaxTextRunes)
	}
	if m.Thread != "" && !ValidToken(m.Thread, MaxThreadLen) {
		return bad("bad_thread", "thread must be 1–%d characters of [A-Za-z0-9._:-]", MaxThreadLen)
	}
	if m.ReplyTo != "" && !ValidToken(m.ReplyTo, MaxIDLen) {
		return bad("bad_reply_to", "reply_to is not a message id")
	}
	if len(m.Agent) > MaxNameBytes*2 {
		return bad("bad_agent", "agent name too long")
	}
	if m.Pri != nil && (*m.Pri < PriSilent || *m.Pri > PriUrgent) {
		return bad("bad_pri", "pri must be 0, 1 or 2")
	}
	if m.Task != nil {
		if err := validTask13(m.Task); err != nil {
			return err
		}
	}
	switch m.Kind {
	case KindVoice:
		if m.Voice != nil && (m.Voice.MS < 0 || m.Voice.Rate < 0) {
			return bad("bad_voice", "voice length and rate must not be negative")
		}
	case KindTask:
		if m.Task != nil {
			if m.Task.Trust != nil && (*m.Task.Trust < 0 || *m.Task.Trust > 3) {
				return bad("bad_task", "trust must be 0–3")
			}
			switch m.Task.Op {
			case "", OpCancel, OpNew, OpDelegate:
			default:
				return bad("bad_task", "unknown task operation %q", m.Task.Op)
			}
			if m.Task.Op == OpCancel && m.ReplyTo == "" {
				return bad("bad_task", "cancel needs reply_to")
			}
			if m.Task.Op == OpDelegate && strings.TrimSpace(m.Task.Brief) == "" {
				return bad("bad_task", "a delegation needs a brief")
			}
		}
		if (m.Task == nil || m.Task.Op == "" || m.Task.Op == OpNew) && m.Text == "" {
			return bad("bad_text", "a task needs text")
		}
	case KindAnswer:
		if m.ReplyTo == "" {
			return bad("bad_answer", "an answer needs reply_to")
		}
		if err := validateAnswer(m.Answer); err != nil {
			return err
		}
		if s := m.Answer.Scope; s != "" && !knownScope(s) {
			return bad("bad_answer", "unknown scope %q", s)
		}
		if m.Answer.Scope == ScopeTimed && m.Answer.Until <= m.At {
			return bad("bad_answer", "a timed scope needs until")
		}
	case KindAsk:
		if err := ValidateAsk(m.Ask); err != nil {
			return err
		}
		if m.Text == "" {
			return bad("bad_text", "an ask needs text")
		}
	case KindStatus:
		if m.Status == nil || m.ReplyTo == "" || !slices.Contains([]string{"queued", "running", "waiting", "done", "failed", "cancelled"}, m.Status.State) {
			return bad("bad_status", "status needs reply_to and a known state")
		}
	case KindResult:
		if m.Result == nil || m.ReplyTo == "" || !slices.Contains([]string{"done", "failed", "cancelled"}, m.Result.State) {
			return bad("bad_result", "result needs reply_to and a known state")
		}
	case KindClose:
		if m.Close == nil || m.ReplyTo == "" || !slices.Contains([]string{CloseAnswered, CloseExpired, CloseCancelled, CloseSuperseded}, m.Close.Reason) {
			return bad("bad_close", "close needs reply_to and a known reason")
		}
	case KindRead:
		if m.Read == nil || !ValidToken(m.Read.Upto, MaxIDLen) {
			return bad("bad_read", "read needs upto")
		}
	}
	return nil
}

// validateAnswer checks the shape of an answer. Whether its choice, choices,
// values and text suit the request is decided by the Inbox (Judge). In 1.1
// an answer may leave out choice when it carries choices, values or text.
func validateAnswer(a *Answer) error {
	if a == nil {
		return bad("bad_answer", "an answer needs a choice")
	}
	if a.Choice == nil && len(a.Choices) == 0 && len(a.Values) == 0 && a.Text == "" {
		return bad("bad_answer", "an answer needs a choice")
	}
	if a.Choice != nil && (*a.Choice < 0 || *a.Choice >= MaxOptions) {
		return bad("bad_answer", "an answer needs a choice")
	}
	if len(a.Choices) > MaxOptions {
		return bad("bad_answer", "at most %d choices", MaxOptions)
	}
	for _, c := range a.Choices {
		if c < 0 || c >= MaxOptions {
			return bad("bad_answer", "choices must name options")
		}
	}
	if len(a.Values) > MaxQuestions {
		return bad("bad_answer", "at most %d values", MaxQuestions)
	}
	for _, v := range a.Values {
		if len(v) > MaxOptions {
			return bad("bad_answer", "at most %d values per question", MaxOptions)
		}
		for _, s := range v {
			if !utf8.ValidString(s) || len(s) > MaxFree {
				return bad("bad_answer", "a value is UTF-8 of at most %d bytes", MaxFree)
			}
		}
	}
	return nil
}

// ValidateAsk checks the ask object of an ask message against the rules a
// receiver applies. It does not refuse 1.1 fields with values it does not
// know: a receiver treats them as absent. CheckAsk applies the stricter
// rules for an Inbox that creates a request.
func ValidateAsk(a *Ask) error {
	if a == nil {
		return bad("bad_ask", "ask object missing")
	}
	if a.Type != AskApproval && a.Type != AskChoice && a.Type != AskContext {
		return bad("bad_ask", "unknown ask type %q", a.Type)
	}
	if a.Risk < 0 || a.Risk > 2 {
		return bad("bad_ask", "risk must be 0–2")
	}
	if a.Kind != "" && a.Kind != "p0raw" {
		return bad("bad_ask", "unknown ask kind %q", a.Kind)
	}
	if a.Category != "" && !slices.Contains(Categories, a.Category) {
		return bad("bad_ask", "unknown category %q", a.Category)
	}
	if a.Expires <= 0 {
		return bad("bad_ask", "expires is required")
	}
	// A request that takes free text may offer a single option, the one
	// that declines (1.1).
	least := 2
	if a.Free > 0 {
		least = 1
	}
	if len(a.Options) < least || len(a.Options) > MaxOptions {
		return bad("bad_ask", "2–%d options", MaxOptions)
	}
	for _, o := range a.Options {
		if o == "" || !utf8.ValidString(o) {
			return bad("bad_ask", "empty option")
		}
	}
	if a.Deny < 0 || a.Deny >= len(a.Options) {
		return bad("bad_ask", "deny must name an option")
	}
	if a.Type == AskApproval && a.Deny == 0 {
		return bad("bad_ask", "option 0 of an approval allows; deny must be another option")
	}
	for _, s := range a.Scopes {
		if !knownScope(s) {
			return bad("bad_ask", "unknown scope %q", s)
		}
	}
	if HighRisk(a) && len(a.Scopes) > 0 && !slices.Equal(a.Scopes, []string{ScopeOnce}) {
		return bad("bad_ask", "a high-risk ask allows only the scope once")
	}
	if len(a.Detail) > MaxDetailByte || len(a.Preview) > MaxDetailByte || len(a.Reason) > MaxDetailByte {
		return bad("bad_ask", "detail, preview and reason are at most %d bytes", MaxDetailByte)
	}
	return nil
}

// CheckAsk applies the rules of contract 1.1 for a request that an Inbox
// creates, in addition to ValidateAsk: a known form that suits the type,
// free text within MaxFree, a multi-select range within the options, and
// at most MaxQuestions questions with at most MaxQuestionOptions options.
func CheckAsk(a *Ask) error {
	if err := ValidateAsk(a); err != nil {
		return err
	}
	switch a.Form {
	case "":
	case FormConfirm, FormPlan:
		if a.Type != AskApproval {
			return bad("bad_ask", "the form %s is an approval", a.Form)
		}
	case FormQuestion, FormMulti, FormQuestions, FormElicitation:
		if a.Type != AskChoice {
			return bad("bad_ask", "the form %s is a choice", a.Form)
		}
	default:
		return bad("bad_ask", "unknown form %q", a.Form)
	}
	if a.Free < 0 || a.Free > MaxFree {
		return bad("bad_ask", "free must be 0–%d", MaxFree)
	}
	if a.Free > 0 && a.Form != FormQuestion && a.Form != FormMulti && a.Form != FormElicitation {
		return bad("bad_ask", "free text needs the form question, multi or elicitation")
	}
	if a.Form == FormMulti {
		choosable := len(a.Options) - 1 // every option but the one that declines
		if a.Multi == nil || a.Multi.Min < 1 || a.Multi.Max < a.Multi.Min || a.Multi.Max > choosable {
			return bad("bad_ask", "multi needs 1 <= min <= max <= %d", choosable)
		}
	} else if a.Multi != nil {
		return bad("bad_ask", "multi needs the form multi")
	}
	if a.Form == FormQuestions {
		if len(a.Questions) < 1 || len(a.Questions) > MaxQuestions {
			return bad("bad_ask", "1–%d questions", MaxQuestions)
		}
		for _, q := range a.Questions {
			if err := checkQuestion(q); err != nil {
				return err
			}
		}
	} else if len(a.Questions) > 0 {
		return bad("bad_ask", "questions need the form questions")
	}
	if a.Default != nil && (*a.Default < 0 || *a.Default >= len(a.Options)) {
		return bad("bad_ask", "default must name an option")
	}
	for _, o := range a.Options {
		if utf8.RuneCountInString(o) > MaxTextRunes {
			return bad("bad_ask", "an option is too long")
		}
	}
	return nil
}

func checkQuestion(q Question) error {
	if strings.TrimSpace(q.Text) == "" || !utf8.ValidString(q.Text) || utf8.RuneCountInString(q.Text) > MaxTextRunes {
		return bad("bad_ask", "a question needs text")
	}
	if utf8.RuneCountInString(q.Header) > MaxHeaderRunes {
		return bad("bad_ask", "a header is at most %d characters", MaxHeaderRunes)
	}
	if q.Free < 0 || q.Free > MaxFree {
		return bad("bad_ask", "free must be 0–%d", MaxFree)
	}
	if len(q.Options) > MaxQuestionOptions || (len(q.Options) < 2 && q.Free == 0) {
		return bad("bad_ask", "a question offers 2–%d options, or free text", MaxQuestionOptions)
	}
	seen := map[string]bool{}
	for _, o := range q.Options {
		if strings.TrimSpace(o.Label) == "" || len(o.Label) > MaxLabelBytes || seen[o.Label] {
			return bad("bad_ask", "option labels are distinct, non-empty and at most %d bytes", MaxLabelBytes)
		}
		seen[o.Label] = true
		if len(o.Desc) > MaxDetailByte {
			return bad("bad_ask", "an option description is at most %d bytes", MaxDetailByte)
		}
	}
	return nil
}

// knownScope reports whether s is a scope of the contract (session: 1.2).
func knownScope(s string) bool {
	return s == ScopeOnce || s == ScopeTask || s == ScopeTimed || s == ScopeSession
}

// HighRisk reports whether an ask needs the strongest confirmation: risk 2
// or raw private content leaving the owner (ANetHi's p0raw).
func HighRisk(a *Ask) bool { return a.Risk >= 2 || a.Kind == "p0raw" }

// ScopesOf returns the scopes an ask allows, defaulting to once.
func ScopesOf(a *Ask) []string {
	if len(a.Scopes) == 0 || HighRisk(a) {
		return []string{ScopeOnce}
	}
	return a.Scopes
}

// ValidAID reports whether s looks like an ANet AID: a CIDv1 in base32
// ("bafy…", 59 characters of [a-z2-7]).
func ValidAID(s string) bool {
	if len(s) != 59 || !strings.HasPrefix(s, "bafy") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}
