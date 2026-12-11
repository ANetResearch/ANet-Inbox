package core

import "github.com/ANetResearch/ANet-Inbox/internal/redact"

// While the routing policy's switch redact is on (the default), the Inbox
// masks secrets in what agents send to the owner's devices before it is
// stored or sent: requests, notices, the agents' texts, progress steps,
// task titles and results (package redact). The owner's own texts are
// left as written.

// mask masks the secrets in s.
func (c *Core) mask(s string) string {
	if !c.Policy().Redact {
		return s
	}
	out, _ := redact.Text(s)
	return out
}

// redactAsk masks the secrets in a request and returns how many it masked.
// The details of a tool that writes to a file holding credentials lose
// what they write, and the preview of the change.
func (c *Core) redactAsk(r *AskRequest) int {
	if !c.Policy().Redact {
		return 0
	}
	n := 0
	m := func(s *string) {
		var k int
		*s, k = redact.Text(*s)
		n += k
	}
	m(&r.Text)
	m(&r.Reason)
	detail, k, secretFile := redact.Detail(r.Detail)
	r.Detail, n = detail, n+k
	if secretFile && r.Preview != "" {
		r.Preview, n = redact.Mask, n+1
	} else {
		m(&r.Preview)
	}
	for i := range r.Options {
		m(&r.Options[i])
	}
	for i := range r.Questions {
		q := &r.Questions[i]
		m(&q.Text)
		for j := range q.Options {
			m(&q.Options[j].Desc)
		}
	}
	return n
}
