package contract

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file is the feature ring (ANet Inbox 0.4.1, contract 1.3). A phone
// that fetches its messages (pull) declares ring with hello, together with
// a ring secret S of its own for this Inbox and the address of its push
// relay (RingDecl). For a result, a request, the close of a request or an
// attention notice that the owner should hear while away from the
// computer, the Inbox builds a short ring body (RingBody), seals it under a
// key derived from S (SealRing) and posts it to the relay (RingCall), which
// passes it to the phone as one alert push. Only the phone and the Inbox
// hold S: the hub, the relay and Apple see a ciphertext of fixed size, an
// opaque collapse value and the hash of the ring token.
//
// HKDF-SHA256 (RFC 5869) with S as the input key material, an empty salt
// and 32 bytes of output derives three keys: the seal key (info
// RingInfoSeal), the collapse key (RingInfoCollapse) and the ring token
// (RingInfoToken). The relay stores only the SHA-256 of the token. The
// sealed text is a 12-byte nonce followed by AES-256-GCM of the body padded
// with spaces to RingPlainBytes; the additional data are RingLabel, a zero
// byte and the collapse value, which binds the ciphertext to its collapse
// value. contract/vectors/ring.json holds the test vectors that every
// implementation checks byte for byte.

// Sizes, limits and times of the feature ring.
const (
	RingVersion      = 1                                    // the member v of a ring body and of a ring call
	RingSecretBytes  = 32                                   // the ring secret and each key derived from it
	RingNonceBytes   = 12                                   // the AES-GCM nonce, new for every sealing
	RingPlainBytes   = 1536                                 // the ring body padded with spaces
	RingSealedBytes  = RingNonceBytes + RingPlainBytes + 16 // nonce, ciphertext and tag: 1564 bytes
	RingKeyLen       = 43                                   // ring.key and the ring token on the wire (base64url without padding)
	RingSealedLen    = (RingSealedBytes*8 + 5) / 6          // the sealed text on the wire: 2086 characters
	RingCollapseLen  = 22                                   // the collapse value: 16 bytes in base64url without padding
	RingTagLen       = 8                                    // the ring tag: 4 bytes in hex
	RingTokenHashLen = 64                                   // the hash of a ring token: 32 bytes in hex
	MaxRingURLBytes  = 200                                  // ring.url
	MaxRingCallBytes = 4096                                 // the body of a ring call
	RingPath         = "/push/v1/ring"                      // the path of ring.url
	RingTTLS         = 4 * 60 * 60                          // the relay's expiry of a ring push; a request rings at most this long after it was made
	RingSkewS        = 300                                  // a phone treats a ring sealed more than RingTTLS + RingSkewS ago as stale
	maxRingKindBytes = 16                                   // a ring body's kind, including kinds of later versions
	ringTagBytes     = RingTagLen / 2                       // the bytes of SHA-256 the ring tag keeps
	ringCollapseRaw  = 16                                   // the bytes of HMAC-SHA256 the collapse value keeps
)

// Labels of the derivations. RingLabel starts the additional data of a
// sealing; RingInfoMAC is the label of the MAC a phone computes over the
// references of a delivered ring for its own use (the Inbox does not use it).
const (
	RingInfoSeal     = "anet-ring/1 seal"
	RingInfoCollapse = "anet-ring/1 collapse"
	RingInfoToken    = "anet-ring/1 token"
	RingInfoMAC      = "anet-ring/1 mac"
	RingLabel        = "anet-ring/1"
)

// Kinds of a ring body. A receiver shows a kind it does not know with
// generic words.
const (
	RingKindDone      = "done"      // a task finished
	RingKindFailed    = "failed"    // a task failed
	RingKindAsk       = "ask"       // a request (approval, question, plan) waits
	RingKindAttention = "attention" // the agent needs the owner at the computer
	RingKindClose     = "close"     // a request that rang was answered elsewhere, expired or was withdrawn
)

// RingKinds are the kinds of ring bodies an Inbox sends.
var RingKinds = []string{RingKindDone, RingKindFailed, RingKindAsk, RingKindAttention, RingKindClose}

// States of a ring report (RingReport.State). The answer to hello reports
// armed, bad_key, bad_url, not_pull, stale or off; the answer to sync
// reports armed, none, off, unknown_ring, unsupported or error.
const (
	RingArmed       = "armed"        // the Inbox rings the phone
	RingBadKey      = "bad_key"      // ring.key is not 32 bytes in base64url without padding
	RingBadURL      = "bad_url"      // ring.url breaks a rule of the declaration or names a host outside the policy's ring hosts
	RingNotPull     = "not_pull"     // the device is not a phone of contract 1.1 or later that fetches its messages
	RingStale       = "stale"        // ring.seq is not greater than that of the declaration the Inbox holds, which stays
	RingOff         = "off"          // the routing policy rings no phone
	RingNone        = "none"         // no valid declaration is stored (also one older than the device's latest hello)
	RingUnknown     = "unknown_ring" // the relay does not know the ring token: the phone registers it again and declares again
	RingUnsupported = "unsupported"  // the relay does not offer rings
	RingError       = "error"        // the relay refused a ring call
)

// RingStates are the states of a ring report.
var RingStates = []string{RingArmed, RingBadKey, RingBadURL, RingNotPull, RingStale, RingOff, RingNone, RingUnknown, RingUnsupported, RingError}

// Reasons of a relay that refuses a ring call (RingCallReply.Reason).
const (
	RingReasonBadBody     = "bad_body"      // 400: the call is not a ring call
	RingReasonBadToken    = "bad_token"     // 400: token is not 43 characters of base64url
	RingReasonBadRingBody = "bad_ring_body" // 400: body is not RingSealedLen characters of base64url
	RingReasonBadCollapse = "bad_collapse"  // 400: collapse is not RingCollapseLen characters of base64url
	RingReasonUnknown     = "unknown_ring"  // 404: no phone registered the token's hash
	RingReasonRateLimited = "rate_limited"  // 429, with Retry-After
	RingReasonAPNsRefused = "apns_refused"  // 400: APNs refused the push for good (anet-push 0.3.0); trying again cannot help
	RingReasonAPNsFailed  = "apns_failed"   // 502: APNs could not take the push for now; tried again like any 5xx
)

// RingReasons are the reasons of a relay that refuses a ring call.
var RingReasons = []string{RingReasonBadBody, RingReasonBadToken, RingReasonBadRingBody, RingReasonBadCollapse, RingReasonUnknown, RingReasonRateLimited,
	RingReasonAPNsRefused, RingReasonAPNsFailed}

// RingDecl is the member ring of the query hello: a phone's declaration
// that it accepts rings from this Inbox. Only the device itself declares
// it; the secret never appears in a record, a reply, an audit entry or a
// log.
type RingDecl struct {
	Key string `json:"key"` // the ring secret S: 32 random bytes, base64url without padding (RingKeyLen characters)
	URL string `json:"url"` // the phone's push relay: https://<host>/push/v1/ring
	Seq int64  `json:"seq"` // positive, greater than the seq of the declaration the Inbox holds (milliseconds of the declaration)
}

// String names the declaration without its secret, so that a log or an
// error never shows the key.
func (d RingDecl) String() string {
	return fmt.Sprintf("ring{url:%q seq:%d}", d.URL, d.Seq)
}

// GoString is String, for %#v.
func (d RingDecl) GoString() string { return d.String() }

// RingReport is the member ring of the answers to hello and sync, present
// only for a device that declared ring: the device's ring state and the
// tag of the declaration the Inbox holds ("" for none).
type RingReport struct {
	State string `json:"state"`
	Tag   string `json:"tag"`
}

// RingBody is what a ring announces, sealed for the phone. Its strings are
// taken from the copy queued for that phone, masked, with white space
// folded, characters replaced (RingText) and clipped to their bounds: title
// at most MaxTitleBytes, body at most MaxPreviewBytes, agent at most
// MaxNameBytes (see RingFor). It never carries the prompt, detail, preview,
// options or files. Encode gives its canonical text.
type RingBody struct {
	V       int        `json:"v"`               // RingVersion
	ID      string     `json:"id"`              // the Inbox message id: r-… result, a-… request, c-… close, n-… attention
	Kind    string     `json:"kind"`            // RingKindDone, RingKindFailed, RingKindAsk, RingKindAttention, RingKindClose
	Ref     string     `json:"ref"`             // done, failed: the task; ask, close: the request; attention: the task or ""
	Task    string     `json:"task"`            // ask, attention: the task the request or the notice belongs to, or ""; not sent for other kinds
	At      int64      `json:"at"`              // Unix seconds of the event
	Sent    int64      `json:"sent"`            // Unix seconds of the sealing, set for every attempt
	Title   string     `json:"title"`           // the task's title; without a task, the agent; close: ""
	Body    string     `json:"body"`            // the result, failure, request or notice text; close: ""
	Agent   string     `json:"agent"`           // the agent
	Urgency int        `json:"urgency"`         // RingUrgency of the kind
	Ask     *RingAsk   `json:"ask,omitempty"`   // ask only
	Close   *RingClose `json:"close,omitempty"` // close only
}

// RingAsk describes the request of a ring of kind ask: what a phone needs
// to word the banner and to answer from it without fetching the request.
type RingAsk struct {
	Type    string `json:"type"`    // approval, choice, context
	Form    string `json:"form"`    // "" or a form of contract 1.1 (Forms)
	Risk    int    `json:"risk"`    // 0–2; 2 also for raw private content (kind p0raw)
	Deny    int    `json:"deny"`    // the option that denies
	Free    int    `json:"free"`    // the longest free-text answer, bytes (0: none)
	Expires int64  `json:"expires"` // Unix seconds
	// Clipped is false only when the banner shows everything the answer
	// decides: an approval whose body is its whole text, unshortened and
	// with nothing replaced or folded, without a preview, not a plan, and
	// either without detail or a command approval whose text is the whole
	// command.
	Clipped bool `json:"clipped"`
}

// RingClose describes the end of a request that rang.
type RingClose struct {
	Reason string `json:"reason"` // answered, expired, cancelled
	By     string `json:"by"`     // the name of the deciding surface, at most MaxNameBytes
}

// RingCall is the body of the ring call, POST ring.url with Content-Type
// application/json, at most MaxRingCallBytes.
type RingCall struct {
	V        int    `json:"v"`        // RingVersion
	Token    string `json:"token"`    // the ring token, base64url without padding (RingKeyLen characters)
	Body     string `json:"body"`     // the sealed ring body, base64url without padding (RingSealedLen characters)
	Collapse string `json:"collapse"` // the collapse value (RingCollapseLen characters)
}

// RingCallReply is the relay's answer to a ring call: 202 with ok, or a
// refusal with its reason.
type RingCallReply struct {
	OK     bool   `json:"ok,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ringB64 is base64url without padding; a decoded value must be canonical
// (its unused bits zero).
var ringB64 = base64.RawURLEncoding.Strict()

// ringB64Text reports whether s is n characters of the base64url alphabet.
func ringB64Text(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// ParseRingKey decodes ring.key: RingKeyLen characters of base64url without
// padding, encoding 32 bytes canonically.
func ParseRingKey(key string) (secret [RingSecretBytes]byte, err error) {
	if !ringB64Text(key, RingKeyLen) {
		return secret, bad(RingBadKey, "ring.key is %d characters of base64url", RingKeyLen)
	}
	b, err := ringB64.DecodeString(key)
	if err != nil || len(b) != RingSecretBytes {
		return secret, bad(RingBadKey, "ring.key does not encode %d bytes", RingSecretBytes)
	}
	copy(secret[:], b)
	return secret, nil
}

// RingKey encodes a ring secret as ring.key.
func RingKey(secret [RingSecretBytes]byte) string { return ringB64.EncodeToString(secret[:]) }

// RingHost checks ring.url and returns its host in lower case: an absolute
// https URL of at most MaxRingURLBytes, with a host name (not an IP
// address), an optional port, the path RingPath exactly, and no user
// information, query or fragment. Whether the host is one the Inbox rings
// is the routing policy's decision.
func RingHost(raw string) (string, error) {
	fail := bad(RingBadURL, "ring.url is https://<host>%s, at most %d bytes", RingPath, MaxRingURLBytes)
	if len(raw) > MaxRingURLBytes || !strings.HasPrefix(raw, "https://") || !utf8.ValidString(raw) {
		return "", fail
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.Host == "" || "https://"+u.Host+RingPath != raw {
		return "", fail
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fail
		}
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil || !ringHostName(host) {
		return "", fail
	}
	return host, nil
}

// ringHostName reports whether h is a DNS host name whose last label is not
// all digits (which would make it an IP address in another notation).
func ringHostName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	last := labels[len(labels)-1]
	return strings.Trim(last, "0123456789") != ""
}

// Check validates the declaration as far as the contract decides it (the
// routing policy's ring hosts and the stored seq are the Inbox's): it
// returns the secret and the URL's host, or the state that refuses the
// declaration, RingBadKey or RingBadURL. A missing declaration is RingBadKey.
func (d *RingDecl) Check() (secret [RingSecretBytes]byte, host, state string) {
	if d == nil {
		return secret, "", RingBadKey
	}
	s, err := ParseRingKey(d.Key)
	if err != nil {
		return secret, "", RingBadKey
	}
	h, err := RingHost(d.URL)
	if err != nil {
		return secret, "", RingBadURL
	}
	return s, h, ""
}

// DeriveRing derives from a ring secret the seal key, the collapse key and
// the ring token.
func DeriveRing(secret [RingSecretBytes]byte) (seal, col, token [32]byte) {
	return ringDerive(secret, RingInfoSeal), ringDerive(secret, RingInfoCollapse), ringDerive(secret, RingInfoToken)
}

func ringDerive(secret [RingSecretBytes]byte, info string) (k [32]byte) {
	b, err := hkdf.Key(sha256.New, secret[:], nil, info, len(k))
	if err != nil {
		panic(err) // only for an output longer than HKDF-SHA256 allows
	}
	copy(k[:], b)
	return k
}

// RingTokenHash is what a phone registers with its relay for a ring token,
// and what the relay looks up: the SHA-256 of the token's 32 bytes, in
// lower-case hex.
func RingTokenHash(token [32]byte) string {
	h := sha256.Sum256(token[:])
	return hex.EncodeToString(h[:])
}

// RingTag names a declaration without revealing it: the first 4 bytes of
// SHA-256(S || url), in lower-case hex.
func RingTag(secret [RingSecretBytes]byte, url string) string {
	h := sha256.New()
	h.Write(secret[:])
	h.Write([]byte(url))
	return hex.EncodeToString(h.Sum(nil)[:ringTagBytes])
}

// RingCollapse is the collapse value of a group: the first 16 bytes of
// HMAC-SHA256(collapse key, group), base64url without padding. Rings with
// the same value replace each other on the phone: a retry, and a request
// and its close (see RingBody.Group).
func RingCollapse(col [32]byte, group string) string {
	m := hmac.New(sha256.New, col[:])
	m.Write([]byte(group))
	return ringB64.EncodeToString(m.Sum(nil)[:ringCollapseRaw])
}

// Group is the group whose collapse value a ring carries: the request for
// ask and close, the message itself otherwise.
func (b *RingBody) Group() string {
	if b.Kind == RingKindAsk || b.Kind == RingKindClose {
		return b.Ref
	}
	return b.ID
}

// RingUrgency is the urgency of a kind: 0 for close, 1 for done, 2 for
// failed, ask and attention (and for a kind this version does not know).
func RingUrgency(kind string) int {
	switch kind {
	case RingKindClose:
		return 0
	case RingKindDone:
		return 1
	}
	return 2
}

// RingText replaces with U+FFFD every character a banner must not render:
// those of the Unicode categories Cc (controls) and Cf (format characters:
// bidirectional controls, zero-width characters), U+2028, U+2029, and every
// byte that is not valid UTF-8. Replacement, not removal: a banner never
// shows a text other than the one decided on. replaced reports whether
// anything was replaced.
func RingText(s string) (out string, replaced bool) {
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 || r == '\u2028' || r == '\u2029' || unicode.In(r, unicode.Cc, unicode.Cf) {
			if !replaced {
				b.Grow(len(s) + 2)
				b.WriteString(s[:i])
				replaced = true
			}
			b.WriteRune(utf8.RuneError)
		} else if replaced {
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	if !replaced {
		return s, false
	}
	return b.String(), true
}

// ringLine prepares a text for a banner: white space folded into single
// spaces and trimmed, characters replaced (RingText), clipped to max bytes.
// changed reports that the result differs from s other than by white space
// at its ends.
func ringLine(s string, max int) (string, bool) {
	t := strings.TrimSpace(s)
	f := strings.Join(strings.Fields(t), " ")
	g, replaced := RingText(f)
	c := Clip(g, max)
	return c, f != t || replaced || c != g
}

// RingFor builds the ring body that announces m, the copy queued for a
// phone: kind RingKindDone or RingKindFailed for a result of that state,
// RingKindAsk for a request, RingKindAttention for a notice. The strings of
// m must already be masked. RingFor folds white space, replaces characters
// (RingText), clips each string to its bound and works out clipped; command
// reports that the request is a command approval whose text is the whole
// command (Bash, PowerShell). Sent is 0: each attempt sets it before
// sealing.
func RingFor(kind string, m *Message, command bool) (RingBody, error) {
	switch {
	case (kind == RingKindDone || kind == RingKindFailed) && m.Kind == KindResult && m.Result != nil && m.Result.State == kind:
	case kind == RingKindAsk && m.Kind == KindAsk && m.Ask != nil:
	case kind == RingKindAttention && m.Kind == KindNotice:
	default:
		return RingBody{}, bad("bad_ring", "a ring of kind %q does not announce a message of kind %q", kind, m.Kind)
	}
	title := m.Agent
	if m.Task != nil && strings.TrimSpace(m.Task.Title) != "" {
		title = m.Task.Title
	}
	b := RingBody{V: RingVersion, ID: m.ID, Kind: kind, Ref: m.ReplyTo, At: m.At, Urgency: RingUrgency(kind)}
	b.Title, _ = ringLine(title, MaxTitleBytes)
	b.Agent, _ = ringLine(m.Agent, MaxNameBytes)
	var changed bool
	b.Body, changed = ringLine(m.Text, MaxPreviewBytes)
	switch kind {
	case RingKindAttention:
		b.Task = m.ReplyTo
	case RingKindAsk:
		a := m.Ask
		b.Ref, b.Task = m.ID, m.ReplyTo
		risk := min(max(a.Risk, 0), 2)
		if HighRisk(a) {
			risk = 2
		}
		b.Ask = &RingAsk{Type: a.Type, Form: a.Form, Risk: risk, Deny: a.Deny, Free: a.Free, Expires: a.Expires,
			Clipped: changed || a.Type != AskApproval || a.Preview != "" || a.Form == FormPlan || a.Detail != "" && !command}
	}
	if err := b.Check(); err != nil {
		return RingBody{}, err
	}
	return b, nil
}

// RingCloseFor builds the close ring of a request that rang: id is the
// close's own message id, ref the request, agent the request's agent, by
// the name of the deciding surface. A reason other than answered or expired
// (cancelled, superseded) is cancelled: the request was withdrawn.
func RingCloseFor(id, ref, agent, reason, by string, at int64) (RingBody, error) {
	if reason != CloseAnswered && reason != CloseExpired {
		reason = CloseCancelled
	}
	b := RingBody{V: RingVersion, ID: id, Kind: RingKindClose, Ref: ref, At: at, Urgency: RingUrgency(RingKindClose),
		Close: &RingClose{Reason: reason}}
	b.Agent, _ = ringLine(agent, MaxNameBytes)
	b.Close.By, _ = ringLine(by, MaxNameBytes)
	if err := b.Check(); err != nil {
		return RingBody{}, err
	}
	return b, nil
}

// ringWire is a ring body on the wire: task is present for ask and
// attention, and for another kind only when it is not empty.
type ringWire struct {
	V       int        `json:"v"`
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`
	Ref     string     `json:"ref"`
	Task    *string    `json:"task,omitempty"`
	At      int64      `json:"at"`
	Sent    int64      `json:"sent"`
	Title   string     `json:"title"`
	Body    string     `json:"body"`
	Agent   string     `json:"agent"`
	Urgency int        `json:"urgency"`
	Ask     *RingAsk   `json:"ask,omitempty"`
	Close   *RingClose `json:"close,omitempty"`
}

func (b *RingBody) wire() ringWire {
	w := ringWire{V: b.V, ID: b.ID, Kind: b.Kind, Ref: b.Ref, At: b.At, Sent: b.Sent, Title: b.Title, Body: b.Body,
		Agent: b.Agent, Urgency: b.Urgency, Ask: b.Ask, Close: b.Close}
	if b.Kind == RingKindAsk || b.Kind == RingKindAttention || b.Task != "" {
		t := b.Task
		w.Task = &t
	}
	return w
}

func (b *RingBody) encode() ([]byte, error) {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(b.wire()); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Encode returns the canonical text of the body: JSON in UTF-8, members in
// the order of RingBody, without HTML escaping and without white space.
// When it exceeds RingPlainBytes, Encode shortens Body rune by rune, then
// Title, in b itself (as Clip does, ending with an ellipsis); shortening the
// body of a request sets Ask.Clipped.
func (b *RingBody) Encode() ([]byte, error) {
	out, err := b.encode()
	if err != nil || len(out) <= RingPlainBytes {
		return out, err
	}
	for _, f := range []*string{&b.Body, &b.Title} {
		orig := *f
		for n := min(len(orig)-1, RingPlainBytes); n >= 0 && len(out) > RingPlainBytes; n-- {
			*f = Clip(orig, n)
			if f == &b.Body && b.Ask != nil {
				b.Ask.Clipped = true
			}
			if out, err = b.encode(); err != nil {
				return nil, err
			}
		}
		if len(out) <= RingPlainBytes {
			return out, nil
		}
	}
	return nil, bad("bad_ring", "a ring body is at most %d bytes", RingPlainBytes)
}

// MarshalJSON writes the body as Encode does, without shortening it.
// (encoding/json escapes HTML in it again; Encode does not.)
func (b RingBody) MarshalJSON() ([]byte, error) { return b.encode() }

// UnmarshalJSON reads a ring body; unknown members are ignored.
func (b *RingBody) UnmarshalJSON(data []byte) error {
	var w ringWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*b = RingBody{V: w.V, ID: w.ID, Kind: w.Kind, Ref: w.Ref, At: w.At, Sent: w.Sent, Title: w.Title, Body: w.Body,
		Agent: w.Agent, Urgency: w.Urgency, Ask: w.Ask, Close: w.Close}
	if w.Task != nil {
		b.Task = *w.Task
	}
	return nil
}

// Check checks the bounds of a ring body. A kind this version does not
// know passes when its common members are valid; Sent may be 0 (a body not
// yet sealed).
func (b *RingBody) Check() error {
	str := func(s string, max int) bool { return len(s) <= max && utf8.ValidString(s) }
	id := func(s string, empty bool) bool { return s == "" && empty || ValidToken(s, MaxIDLen) }
	switch {
	case b.V != RingVersion:
		return bad("bad_ring", "v must be %d", RingVersion)
	case !ValidToken(b.ID, MaxIDLen):
		return bad("bad_ring", "id is a message id")
	case !ValidToken(b.Kind, maxRingKindBytes):
		return bad("bad_ring", "kind is a token of at most %d characters", maxRingKindBytes)
	case !id(b.Ref, true) || !id(b.Task, true):
		return bad("bad_ring", "ref and task are ids or empty")
	case b.At <= 0 || b.Sent < 0:
		return bad("bad_ring", "at and sent are Unix seconds")
	case !str(b.Title, MaxTitleBytes) || !str(b.Body, MaxPreviewBytes) || !str(b.Agent, MaxNameBytes):
		return bad("bad_ring", "title, body and agent are UTF-8 of at most %d, %d and %d bytes", MaxTitleBytes, MaxPreviewBytes, MaxNameBytes)
	case b.Urgency < 0 || b.Urgency > 2:
		return bad("bad_ring", "urgency is 0 to 2")
	}
	switch b.Kind {
	case RingKindDone, RingKindFailed, RingKindAsk, RingKindAttention, RingKindClose:
		if b.Urgency != RingUrgency(b.Kind) {
			return bad("bad_ring", "urgency of %s is %d", b.Kind, RingUrgency(b.Kind))
		}
		if (b.Ask != nil) != (b.Kind == RingKindAsk) || (b.Close != nil) != (b.Kind == RingKindClose) {
			return bad("bad_ring", "ask belongs to kind ask, close to kind close")
		}
		if b.Ref == "" && b.Kind != RingKindAttention {
			return bad("bad_ring", "ref is required for %s", b.Kind)
		}
	}
	if a := b.Ask; a != nil {
		switch {
		case a.Type != AskApproval && a.Type != AskChoice && a.Type != AskContext:
			return bad("bad_ring", "ask.type is approval, choice or context")
		case a.Form != "" && !validForm(a.Form):
			return bad("bad_ring", "ask.form is empty or a form of contract 1.1")
		case a.Risk < 0 || a.Risk > 2 || a.Deny < 0 || a.Deny >= MaxOptions || a.Free < 0 || a.Free > MaxFree || a.Expires < 0:
			return bad("bad_ring", "ask out of range")
		}
	}
	if c := b.Close; c != nil {
		if c.Reason != CloseAnswered && c.Reason != CloseExpired && c.Reason != CloseCancelled {
			return bad("bad_ring", "close.reason is answered, expired or cancelled")
		}
		if !str(c.By, MaxNameBytes) {
			return bad("bad_ring", "close.by is UTF-8 of at most %d bytes", MaxNameBytes)
		}
	}
	return nil
}

func validForm(f string) bool {
	for _, x := range Forms {
		if f == x {
			return true
		}
	}
	return false
}

// ParseRing reads an opened ring body (OpenRing) strictly: at most
// RingPlainBytes, valid JSON, a sealing time, and the bounds of Check.
func ParseRing(text []byte) (RingBody, error) {
	var b RingBody
	if len(text) > RingPlainBytes {
		return RingBody{}, bad("bad_ring", "a ring body is at most %d bytes", RingPlainBytes)
	}
	if err := json.Unmarshal(text, &b); err != nil {
		return RingBody{}, bad("bad_ring", "%v", err)
	}
	if b.Sent <= 0 {
		return RingBody{}, bad("bad_ring", "sent is the time of the sealing")
	}
	if err := b.Check(); err != nil {
		return RingBody{}, err
	}
	return b, nil
}

// ringAAD is the additional data of a sealing: RingLabel, a zero byte and
// the collapse value.
func ringAAD(collapse string) []byte {
	return append(append([]byte(RingLabel), 0), collapse...)
}

func ringGCM(seal [32]byte) cipher.AEAD {
	block, err := aes.NewCipher(seal[:])
	if err != nil {
		panic(err) // only for a key of another length
	}
	g, err := cipher.NewGCMWithNonceSize(block, RingNonceBytes)
	if err != nil {
		panic(err)
	}
	return g
}

// SealRing seals the canonical text of a ring body (Encode) under the seal
// key, bound to its collapse value: the body is padded with spaces to
// RingPlainBytes, and the result is the nonce (RingNonceBytes read from
// rnd, crypto/rand when nil) followed by the AES-256-GCM ciphertext and
// tag, RingSealedBytes in all. Use a new nonce for every sealing.
func SealRing(seal [32]byte, collapse string, body []byte, rnd io.Reader) ([]byte, error) {
	if len(body) > RingPlainBytes {
		return nil, bad("bad_ring", "a ring body is at most %d bytes", RingPlainBytes)
	}
	if !ringB64Text(collapse, RingCollapseLen) {
		return nil, bad("bad_ring", "collapse is %d characters of base64url", RingCollapseLen)
	}
	if rnd == nil {
		rnd = rand.Reader
	}
	plain := bytes.Repeat([]byte{' '}, RingPlainBytes)
	copy(plain, body)
	nonce := make([]byte, RingNonceBytes, RingSealedBytes)
	if _, err := io.ReadFull(rnd, nonce); err != nil {
		return nil, err
	}
	return ringGCM(seal).Seal(nonce, nonce, plain, ringAAD(collapse)), nil
}

// OpenRing opens a sealed ring body with the seal key and the collapse value
// it was sealed with, and returns the body without its padding. It fails for
// another key, another collapse value, a changed byte or another size.
func OpenRing(seal [32]byte, collapse string, sealed []byte) ([]byte, error) {
	if len(sealed) != RingSealedBytes {
		return nil, bad("bad_ring", "a sealed ring body is %d bytes", RingSealedBytes)
	}
	plain, err := ringGCM(seal).Open(nil, sealed[:RingNonceBytes], sealed[RingNonceBytes:], ringAAD(collapse))
	if err != nil {
		return nil, bad("bad_ring", "the ring body does not open")
	}
	return bytes.TrimRight(plain, " "), nil
}

// NewRingCall is the ring call for a sealed body.
func NewRingCall(token [32]byte, sealed []byte, collapse string) RingCall {
	return RingCall{V: RingVersion, Token: ringB64.EncodeToString(token[:]), Body: ringB64.EncodeToString(sealed), Collapse: collapse}
}

// DecodeRingSealed decodes the sealed text of a ring call or push
// (RingSealedLen characters of base64url) to its RingSealedBytes bytes.
func DecodeRingSealed(s string) ([]byte, error) {
	if !ringB64Text(s, RingSealedLen) {
		return nil, bad("bad_ring", "a sealed ring body is %d characters of base64url", RingSealedLen)
	}
	b, err := ringB64.DecodeString(s)
	if err != nil || len(b) != RingSealedBytes {
		return nil, bad("bad_ring", "a sealed ring body is %d bytes", RingSealedBytes)
	}
	return b, nil
}
