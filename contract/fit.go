package contract

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Limits states what a device can store and show. An Inbox fits every
// message to the limits of the device it sends it to (Fit); it never sends
// a field the device cannot keep.
type Limits struct {
	Text        int `json:"text"`         // bytes of text
	Summary     int `json:"summary"`      // bytes of the text of an ask
	Options     int `json:"options"`      // options of an ask
	OptionBytes int `json:"option_bytes"` // bytes of one option
	Detail      int `json:"detail"`       // bytes of ask.reason, detail and preview; 0 drops them
	Voice       int `json:"voice"`        // bytes of a voice attachment; 0 drops it
	MaxRisk     int `json:"max_risk"`     // highest risk the device may approve
}

// DefaultLimits returns the limits of a device kind.
//
// A card keeps a message in a fixed record: 191 bytes of text, a 24-byte id,
// and a few spare bytes in which it packs an ask (summary, up to three short
// options, the expiry relative to "at", the risk, the deny option). It has
// no way to know who holds it, so it may approve at most medium risk.
func DefaultLimits(kind string) Limits {
	switch kind {
	case DeviceCard:
		return Limits{Text: 191, Summary: 120, Options: 3, OptionBytes: 18, Detail: 0, Voice: 256 << 10, MaxRisk: 1}
	case DevicePhone:
		return Limits{Text: 16000, Summary: 16000, Options: 8, OptionBytes: 64, Detail: 4096, Voice: 2 << 20, MaxRisk: 2}
	case DeviceRegistrar:
		return Limits{Text: 16000, Summary: 16000, Options: 8, OptionBytes: 64, Detail: 4096, Voice: 2 << 20, MaxRisk: 0}
	default:
		return Limits{Text: 16000, Summary: 16000, Options: 8, OptionBytes: 64, Detail: 4096, Voice: 2 << 20, MaxRisk: 2}
	}
}

// Clip shortens s to at most max bytes at a character boundary. A shortened
// string ends with an ellipsis, which counts toward max.
func Clip(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	const ell = "…"
	if max < len(ell) {
		return ""
	}
	cut := max - len(ell)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRightFunc(s[:cut], func(r rune) bool { return r == ' ' || r == '\n' || r == '\t' }) + ell
}

// Fits reports whether an ask can be shown on a device with limits l: a
// device that holds fewer options than the ask offers cannot answer it.
func Fits(a *Ask, l Limits) bool { return len(a.Options) <= l.Options }

// Fit returns a copy of m shaped for a device with limits l. The title is
// folded into the text where the device keeps no details; an ask loses
// reason, detail and preview, and its scopes shrink to once, on a device that
// cannot show them. Fit does not drop options: check Fits first.
func Fit(m Message, l Limits) Message {
	out := m
	text := m.Text
	if m.Title != "" && l.Detail == 0 {
		if text == "" {
			text = m.Title
		} else {
			text = m.Title + ": " + text
		}
		out.Title = ""
	}
	limit := l.Text
	if m.Kind == KindAsk && l.Summary > 0 && l.Summary < limit {
		limit = l.Summary
	}
	out.Text = Clip(text, limit)
	if m.Ask != nil {
		a := *m.Ask
		a.Options = make([]string, len(m.Ask.Options))
		for i, o := range m.Ask.Options {
			a.Options[i] = Clip(o, l.OptionBytes)
		}
		if l.Detail == 0 {
			a.Reason, a.Detail, a.Preview = "", "", ""
			a.Scopes = []string{ScopeOnce}
		} else {
			a.Reason, a.Detail, a.Preview = Clip(a.Reason, l.Detail), Clip(a.Detail, l.Detail), Clip(a.Preview, l.Detail)
			a.Scopes = slices.Clone(ScopesOf(m.Ask))
		}
		out.Ask = &a
	}
	if m.Close != nil && l.Detail == 0 {
		c := *m.Close
		c.By = Clip(c.By, MaxNameBytes)
		out.Close = &c
	}
	return out
}

// Plain turns an agent's Markdown into plain text for small screens: code
// fences, emphasis marks, heading marks and backticks go; line breaks
// become spaces where a line was wrapped, and lists keep a separator.
func Plain(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			continue
		}
		t = strings.TrimLeft(t, "#")
		t = strings.TrimSpace(t)
		if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			t = "· " + strings.TrimSpace(t[2:])
		}
		t = strings.NewReplacer("**", "", "__", "", "`", "").Replace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " ")
}
