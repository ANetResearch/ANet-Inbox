package contract

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// The vectors of vectors/ring.json. Inputs are written by hand; the fields
// marked "output" are computed, and -update rewrites them. The
// expectations of texts and decls are written by hand and never rewritten.
type ringVectors struct {
	Contract string        `json:"contract"`
	About    string        `json:"about"`
	Secrets  []ringSecretV `json:"secrets"`
	Builds   []ringBuildV  `json:"builds"`
	Seals    []ringSealV   `json:"seals"`
	Call     ringCallV     `json:"call"`
	Fails    []ringFailV   `json:"fails"`
	Texts    []ringTextV   `json:"texts"`
	Decls    []ringDeclV   `json:"decls"`
}

type ringSecretV struct {
	Name        string `json:"name"`
	Key         string `json:"key"`          // S as ring.key
	URL         string `json:"url"`          // ring.url
	SealKey     string `json:"seal_key"`     // output, hex
	CollapseKey string `json:"collapse_key"` // output, hex
	Token       string `json:"token"`        // output, as in the ring call
	TokenHash   string `json:"token_hash"`   // output
	Tag         string `json:"tag"`          // output
}

type ringCloseIn struct {
	ID     string `json:"id"`
	Ref    string `json:"ref"`
	Agent  string `json:"agent"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     int64  `json:"at"`
}

type ringBuildV struct {
	Name    string       `json:"name"`
	Kind    string       `json:"kind"`
	Command bool         `json:"command,omitempty"`
	Message *Message     `json:"message,omitempty"` // RingFor
	Close   *ringCloseIn `json:"close,omitempty"`   // RingCloseFor
	Clipped *bool        `json:"clipped,omitempty"` // ask: the expected ask.clipped
	Body    string       `json:"body"`              // output: the canonical text, sent 0
}

type ringSealV struct {
	Name     string `json:"name"`
	Secret   string `json:"secret"`
	Build    string `json:"build,omitempty"` // the build sealed, with sent
	Sent     int64  `json:"sent,omitempty"`
	Text     string `json:"text,omitempty"`  // or a body as a receiver may meet it
	Valid    *bool  `json:"valid,omitempty"` // text: whether ParseRing accepts it (default true)
	Nonce    string `json:"nonce"`           // hex
	Group    string `json:"group"`           // output
	Collapse string `json:"collapse"`        // output
	Body     string `json:"body"`            // output: the plaintext before the padding
	Sealed   string `json:"sealed"`          // output
}

type ringCallV struct {
	Seal string `json:"seal"`
	Text string `json:"text"` // output: the body of the ring call
}

type ringFailV struct {
	Name       string `json:"name"`
	Secret     string `json:"secret"`                // the key tried
	Seal       string `json:"seal"`                  // the sealing it starts from
	CollapseOf string `json:"collapse_of,omitempty"` // the sealing whose collapse value is tried, if not this one's
	Flip       *int   `json:"flip,omitempty"`        // a byte of the sealed bytes whose lowest bit is flipped
	Size       int    `json:"size,omitempty"`        // the sealed bytes cut, or padded with zeros, to this size
	Collapse   string `json:"collapse"`              // output: the collapse value tried
	Sealed     string `json:"sealed"`                // output: the sealed text tried
}

type ringTextV struct {
	Name     string `json:"name"`
	In       string `json:"in,omitempty"`
	InHex    string `json:"in_hex,omitempty"` // bytes that are not valid UTF-8
	Out      string `json:"out"`
	Replaced bool   `json:"replaced"`
}

type ringDeclV struct {
	Name  string `json:"name"`
	Key   string `json:"key"`
	URL   string `json:"url"`
	State string `json:"state"` // "" for a valid declaration, else bad_key or bad_url
	Host  string `json:"host,omitempty"`
}

func ringSecret(t *testing.T, v *ringVectors, name string) (ringSecretV, [32]byte) {
	t.Helper()
	for _, s := range v.Secrets {
		if s.Name == name {
			k, err := ParseRingKey(s.Key)
			if err != nil {
				t.Fatalf("secret %s: %v", name, err)
			}
			return s, k
		}
	}
	t.Fatalf("no secret %s", name)
	return ringSecretV{}, [32]byte{}
}

func hexOf(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("hex %q: %v", s, err)
	}
	return b
}

// fixedReader yields the given bytes, then fails.
type fixedReader struct{ b []byte }

func (r *fixedReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, fmt.Errorf("no more bytes")
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

// TestRingVectors checks the feature ring against vectors/ring.json byte
// for byte. With -update it recomputes the outputs and rewrites the file.
func TestRingVectors(t *testing.T) {
	var v ringVectors
	load(t, "ring.json", &v)
	if len(v.Secrets) == 0 || len(v.Builds) == 0 || len(v.Seals) == 0 || len(v.Fails) == 0 || len(v.Texts) == 0 || len(v.Decls) == 0 {
		t.Fatal("no cases")
	}
	check := func(what, got string, want *string) {
		t.Helper()
		if *update {
			*want = got
		} else if got != *want {
			t.Errorf("%s:\n got  %s\n want %s", what, got, *want)
		}
	}

	for i := range v.Secrets {
		s := &v.Secrets[i]
		k, err := ParseRingKey(s.Key)
		if err != nil {
			t.Fatalf("secret %s: %v", s.Name, err)
		}
		if RingKey(k) != s.Key {
			t.Errorf("secret %s: the key does not encode back", s.Name)
		}
		seal, col, token := DeriveRing(k)
		check(s.Name+" seal_key", hex.EncodeToString(seal[:]), &s.SealKey)
		check(s.Name+" collapse_key", hex.EncodeToString(col[:]), &s.CollapseKey)
		check(s.Name+" token", base64.RawURLEncoding.EncodeToString(token[:]), &s.Token)
		check(s.Name+" token_hash", RingTokenHash(token), &s.TokenHash)
		check(s.Name+" tag", RingTag(k, s.URL), &s.Tag)
		if len(s.Tag) != RingTagLen || len(s.TokenHash) != RingTokenHashLen || len(s.Token) != RingKeyLen {
			t.Errorf("secret %s: lengths of tag, token hash, token", s.Name)
		}
	}

	builds := map[string]RingBody{}
	kinds := map[string]bool{}
	for i := range v.Builds {
		c := &v.Builds[i]
		var b RingBody
		var err error
		switch {
		case c.Message != nil:
			b, err = RingFor(c.Kind, c.Message, c.Command)
		case c.Close != nil:
			b, err = RingCloseFor(c.Close.ID, c.Close.Ref, c.Close.Agent, c.Close.Reason, c.Close.By, c.Close.At)
		default:
			t.Fatalf("build %s: neither message nor close", c.Name)
		}
		if err != nil {
			t.Fatalf("build %s: %v", c.Name, err)
		}
		if b.Kind != c.Kind {
			t.Errorf("build %s: kind %s", c.Name, b.Kind)
		}
		if c.Clipped != nil && (b.Ask == nil || b.Ask.Clipped != *c.Clipped) {
			t.Errorf("build %s: ask %+v, want clipped %v", c.Name, b.Ask, *c.Clipped)
		}
		if b.Kind == RingKindAsk && c.Clipped == nil {
			t.Errorf("build %s: no expectation for clipped", c.Name)
		}
		text, err := b.Encode()
		if err != nil {
			t.Fatalf("build %s: %v", c.Name, err)
		}
		check("build "+c.Name, string(text), &c.Body)
		var back RingBody
		if err := json.Unmarshal(text, &back); err != nil || !ringEqual(back, b) {
			t.Errorf("build %s: does not read back (%v)", c.Name, err)
		}
		builds[c.Name] = b
		kinds[b.Kind] = true
	}
	for _, k := range RingKinds {
		if !kinds[k] {
			t.Errorf("no build of kind %s", k)
		}
	}

	seals := map[string]*ringSealV{}
	for i := range v.Seals {
		c := &v.Seals[i]
		_, k := ringSecret(t, &v, c.Secret)
		seal, col, _ := DeriveRing(k)
		var text []byte
		var b RingBody
		switch {
		case c.Build != "":
			var ok bool
			if b, ok = builds[c.Build]; !ok {
				t.Fatalf("seal %s: no build %s", c.Name, c.Build)
			}
			b.Sent = c.Sent
			var err error
			if text, err = b.Encode(); err != nil {
				t.Fatalf("seal %s: %v", c.Name, err)
			}
		case c.Text != "":
			text = []byte(c.Text)
			json.Unmarshal(text, &b)
		default:
			t.Fatalf("seal %s: neither build nor text", c.Name)
		}
		check("seal "+c.Name+" group", b.Group(), &c.Group)
		check("seal "+c.Name+" collapse", RingCollapse(col, b.Group()), &c.Collapse)
		check("seal "+c.Name+" body", string(text), &c.Body)
		nonce := hexOf(t, c.Nonce)
		if len(nonce) != RingNonceBytes {
			t.Fatalf("seal %s: the nonce is %d bytes", c.Name, len(nonce))
		}
		sealed, err := SealRing(seal, c.Collapse, text, &fixedReader{nonce})
		if err != nil {
			t.Fatalf("seal %s: %v", c.Name, err)
		}
		if len(sealed) != RingSealedBytes || !bytes.Equal(sealed[:RingNonceBytes], nonce) {
			t.Errorf("seal %s: %d bytes", c.Name, len(sealed))
		}
		check("seal "+c.Name+" sealed", base64.RawURLEncoding.EncodeToString(sealed), &c.Sealed)
		if len(c.Sealed) != RingSealedLen {
			t.Errorf("seal %s: the sealed text is %d characters", c.Name, len(c.Sealed))
		}
		raw, err := DecodeRingSealed(c.Sealed)
		if err != nil {
			t.Fatalf("seal %s: %v", c.Name, err)
		}
		opened, err := OpenRing(seal, c.Collapse, raw)
		if err != nil || string(opened) != c.Body {
			t.Errorf("seal %s: opens to %q (%v)", c.Name, opened, err)
		}
		parsed, err := ParseRing(opened)
		valid := c.Valid == nil || *c.Valid
		if (err == nil) != valid {
			t.Errorf("seal %s: ParseRing %v, want valid %v", c.Name, err, valid)
		}
		if err == nil && RingCollapse(col, parsed.Group()) != c.Collapse {
			t.Errorf("seal %s: the body is not bound to its collapse value", c.Name)
		}
		if c.Build != "" && (err != nil || !ringEqual(parsed, b)) {
			t.Errorf("seal %s: parses to %+v", c.Name, parsed)
		}
		seals[c.Name] = c
	}

	{
		c, ok := seals[v.Call.Seal]
		if !ok {
			t.Fatalf("call: no seal %s", v.Call.Seal)
		}
		_, k := ringSecret(t, &v, c.Secret)
		_, _, token := DeriveRing(k)
		raw, _ := DecodeRingSealed(c.Sealed)
		text, err := json.Marshal(NewRingCall(token, raw, c.Collapse))
		if err != nil {
			t.Fatal(err)
		}
		check("call", string(text), &v.Call.Text)
		if len(v.Call.Text) > MaxRingCallBytes {
			t.Errorf("the ring call is %d bytes", len(v.Call.Text))
		}
	}

	for i := range v.Fails {
		c := &v.Fails[i]
		from, ok := seals[c.Seal]
		if !ok {
			t.Fatalf("fail %s: no seal %s", c.Name, c.Seal)
		}
		_, k := ringSecret(t, &v, c.Secret)
		seal, _, _ := DeriveRing(k)
		raw, _ := base64.RawURLEncoding.DecodeString(from.Sealed)
		if c.Flip != nil {
			raw[*c.Flip] ^= 1
		}
		if c.Size > 0 {
			raw = append(raw[:min(c.Size, len(raw))], make([]byte, max(c.Size-len(raw), 0))...)
		}
		check("fail "+c.Name+" sealed", base64.RawURLEncoding.EncodeToString(raw), &c.Sealed)
		collapse := from.Collapse
		if c.CollapseOf != "" {
			other, ok := seals[c.CollapseOf]
			if !ok {
				t.Fatalf("fail %s: no seal %s", c.Name, c.CollapseOf)
			}
			collapse = other.Collapse
		}
		check("fail "+c.Name+" collapse", collapse, &c.Collapse)
		got, _ := base64.RawURLEncoding.DecodeString(c.Sealed)
		if b, err := OpenRing(seal, c.Collapse, got); err == nil {
			t.Errorf("fail %s: opened to %s", c.Name, b)
		}
		if _, err := DecodeRingSealed(c.Sealed); (err == nil) != (len(got) == RingSealedBytes) {
			t.Errorf("fail %s: DecodeRingSealed %v", c.Name, err)
		}
	}

	for _, c := range v.Texts {
		in := c.In
		if c.InHex != "" {
			in = string(hexOf(t, c.InHex))
		}
		got, replaced := RingText(in)
		if got != c.Out || replaced != c.Replaced {
			t.Errorf("text %s: %+q %v, want %+q %v", c.Name, got, replaced, c.Out, c.Replaced)
		}
		if again, r := RingText(got); again != got || r {
			t.Errorf("text %s: not stable", c.Name)
		}
	}

	for _, c := range v.Decls {
		d := RingDecl{Key: c.Key, URL: c.URL, Seq: 1}
		_, host, state := d.Check()
		if state != c.State || host != c.Host {
			t.Errorf("decl %s: %q %q, want %q %q", c.Name, state, host, c.State, c.Host)
		}
	}

	if *update {
		if err := os.WriteFile("vectors/ring.json", formatRing(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// ringEqual compares two ring bodies by their canonical text.
func ringEqual(a, b RingBody) bool {
	x, err1 := a.encode()
	y, err2 := b.encode()
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// formatRing writes the vectors one case per line, with every character
// that is invisible or ambiguous in an editor (controls, format
// characters, separators, private use) escaped.
func formatRing(v ringVectors) []byte {
	enc := func(x any) string {
		var buf bytes.Buffer
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		if err := e.Encode(x); err != nil {
			panic(err)
		}
		return string(bytes.TrimSpace(buf.Bytes()))
	}
	var b strings.Builder
	list := func(name string, n int, item func(i int) any, last bool) {
		fmt.Fprintf(&b, "  %q: [\n", name)
		for i := 0; i < n; i++ {
			sep := ","
			if i == n-1 {
				sep = ""
			}
			fmt.Fprintf(&b, "    %s%s\n", enc(item(i)), sep)
		}
		b.WriteString("  ]")
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "{\n  \"contract\": %s,\n  \"about\": %s,\n", enc(v.Contract), enc(v.About))
	list("secrets", len(v.Secrets), func(i int) any { return v.Secrets[i] }, false)
	list("builds", len(v.Builds), func(i int) any { return v.Builds[i] }, false)
	list("seals", len(v.Seals), func(i int) any { return v.Seals[i] }, false)
	fmt.Fprintf(&b, "  \"call\": %s,\n", enc(v.Call))
	list("fails", len(v.Fails), func(i int) any { return v.Fails[i] }, false)
	list("texts", len(v.Texts), func(i int) any { return v.Texts[i] }, false)
	list("decls", len(v.Decls), func(i int) any { return v.Decls[i] }, true)
	b.WriteString("}\n")
	return []byte(escapeInvisible(b.String()))
}

// escapeInvisible writes as \u escapes the characters of s, all inside
// JSON strings, that are neither printable ASCII nor letters, marks,
// numbers, punctuation or symbols. The line feeds between cases stay.
func escapeInvisible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r >= 0x20 && r < 0x7f || r >= utf8.RuneSelf && unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S) {
			b.WriteRune(r)
			continue
		}
		if r > 0xFFFF {
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
			continue
		}
		fmt.Fprintf(&b, `\u%04x`, r)
	}
	return b.String()
}

func TestRingSealRoundTrip(t *testing.T) {
	var k [32]byte
	rand.Read(k[:])
	seal, col, _ := DeriveRing(k)
	b := RingBody{V: 1, ID: "r-k3m5n7p2q4r6s8t2", Kind: RingKindDone, Ref: "t-a2b3c4d5e6f7g2h3", At: 1766570000, Sent: 1766570001,
		Title: "Fix the flaky login test", Body: "All tests pass.", Agent: "Claude Code", Urgency: 1}
	text, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	collapse := RingCollapse(col, b.Group())
	if len(collapse) != RingCollapseLen {
		t.Fatalf("collapse %q", collapse)
	}
	one, err := SealRing(seal, collapse, text, nil)
	if err != nil {
		t.Fatal(err)
	}
	two, _ := SealRing(seal, collapse, text, nil)
	if len(one) != RingSealedBytes || bytes.Equal(one, two) {
		t.Fatal("every sealing has its own nonce and the same size")
	}
	got, err := OpenRing(seal, collapse, one)
	if err != nil || !bytes.Equal(got, text) {
		t.Fatalf("opened %q, %v", got, err)
	}
	if _, err := OpenRing(seal, RingCollapse(col, "r-other"), one); err == nil {
		t.Error("opened with another collapse value")
	}
	if _, err := OpenRing(col, collapse, one); err == nil {
		t.Error("opened with another key")
	}
	if _, err := OpenRing(seal, collapse, one[:len(one)-1]); err == nil {
		t.Error("opened a short sealing")
	}
	if _, err := SealRing(seal, collapse, bytes.Repeat([]byte("x"), RingPlainBytes+1), nil); err == nil {
		t.Error("sealed a body over the padding")
	}
	if _, err := SealRing(seal, "short", text, nil); err == nil {
		t.Error("sealed with a malformed collapse value")
	}
	if _, err := SealRing(seal, collapse, text, &fixedReader{[]byte{1, 2, 3}}); err == nil {
		t.Error("sealed with a short nonce")
	}
	// Every body pads to the same size: the sealed text hides the length.
	short, _ := SealRing(seal, collapse, []byte(`{}`), nil)
	if len(short) != len(one) || len(base64.RawURLEncoding.EncodeToString(short)) != RingSealedLen {
		t.Error("sealed sizes differ")
	}
	call, _ := json.Marshal(NewRingCall(col, one, collapse))
	if len(call) > MaxRingCallBytes {
		t.Errorf("a ring call is %d bytes", len(call))
	}
}

// TestRingEncodeShortens checks the shortening of 3.4: body rune by rune,
// then title, and clipped for a request whose body was shortened.
func TestRingEncodeShortens(t *testing.T) {
	b := RingBody{V: 1, ID: "a-m2n3p4q5r6s7t2u3", Kind: RingKindAsk, Ref: "a-m2n3p4q5r6s7t2u3", At: 1, Sent: 2, Agent: "Claude Code", Urgency: 2,
		Title: "标题", Body: strings.Repeat("\"命令\" ", 400), Ask: &RingAsk{Type: AskApproval, Expires: 3}}
	text, err := b.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if len(text) > RingPlainBytes || len(text) < RingPlainBytes-8 || !b.Ask.Clipped || !strings.HasSuffix(b.Body, "…") || b.Title != "标题" {
		t.Fatalf("%d bytes, clipped %v, title %q", len(text), b.Ask.Clipped, b.Title)
	}
	if !utf8.Valid(text) || !json.Valid(text) {
		t.Fatal("not valid JSON")
	}
	// Title after the body.
	c := RingBody{V: 1, ID: "r-1", Kind: RingKindDone, Ref: "t-1", At: 1, Agent: "x", Urgency: 1, Title: strings.Repeat("t", 3000), Body: "b"}
	text, err = c.Encode()
	if err != nil || len(text) != RingPlainBytes || c.Body != "" || !strings.HasSuffix(c.Title, "…") {
		t.Fatalf("%d bytes, body %q, %v", len(text), c.Body, err)
	}
	// A body that fits is left alone, without escaping HTML.
	d := RingBody{V: 1, ID: "r-1", Kind: RingKindDone, Ref: "t-1", At: 1, Agent: "x", Urgency: 1, Body: "<a> & </a>"}
	text, _ = d.Encode()
	if !strings.Contains(string(text), `"body":"<a> & </a>"`) {
		t.Fatalf("%s", text)
	}
}

func TestRingFor(t *testing.T) {
	res := Message{ID: "r-1", Kind: KindResult, At: 1, ReplyTo: "t-1", Text: "Done.", Agent: "Claude Code", Result: &Result{State: "done"}}
	if _, err := RingFor(RingKindFailed, &res, false); err == nil {
		t.Error("a done result rang as failed")
	}
	if _, err := RingFor(RingKindAsk, &res, false); err == nil {
		t.Error("a result rang as a request")
	}
	cancelled := res
	cancelled.Result = &Result{State: "cancelled"}
	if _, err := RingFor(RingKindDone, &cancelled, false); err == nil {
		t.Error("a cancelled task rang")
	}
	text := Message{ID: "x-1", Kind: KindText, At: 1, Text: "hi"}
	if _, err := RingFor(RingKindAttention, &text, false); err == nil {
		t.Error("a text rang as attention")
	}
	// The title is the task's, then the agent's; every string is bounded.
	long := res
	long.Agent = strings.Repeat("a", 40)
	long.Text = strings.Repeat("z", 400)
	long.Task = &Task{Title: strings.Repeat("T", 130)}
	b, err := RingFor(RingKindDone, &long, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Agent) > MaxNameBytes || len(b.Body) != MaxPreviewBytes || len(b.Title) != MaxTitleBytes || b.Title[0] != 'T' {
		t.Fatalf("%+v", b)
	}
	// The Inbox's own id and times.
	if b.ID != "r-1" || b.Ref != "t-1" || b.At != 1 || b.Sent != 0 || b.Task != "" {
		t.Fatalf("%+v", b)
	}
	if _, err := RingCloseFor("c-1", "", "x", CloseAnswered, "", 1); err == nil {
		t.Error("a close without its request")
	}
}

func TestRingBodyCheck(t *testing.T) {
	good := func() RingBody {
		return RingBody{V: 1, ID: "a-1", Kind: RingKindAsk, Ref: "a-1", At: 1, Sent: 1, Agent: "x", Urgency: 2,
			Ask: &RingAsk{Type: AskApproval, Deny: 1, Expires: 2}}
	}
	if b := good(); b.Check() != nil {
		t.Fatal(b.Check())
	}
	for name, change := range map[string]func(*RingBody){
		"v 2":                func(b *RingBody) { b.V = 2 },
		"no id":              func(b *RingBody) { b.ID = "" },
		"long id":            func(b *RingBody) { b.ID = strings.Repeat("a", 24) },
		"kind with a space":  func(b *RingBody) { b.Kind = "a b" },
		"no ref":             func(b *RingBody) { b.Ref = "" },
		"no at":              func(b *RingBody) { b.At = 0 },
		"negative sent":      func(b *RingBody) { b.Sent = -1 },
		"long title":         func(b *RingBody) { b.Title = strings.Repeat("t", MaxTitleBytes+1) },
		"long body":          func(b *RingBody) { b.Body = strings.Repeat("b", MaxPreviewBytes+1) },
		"long agent":         func(b *RingBody) { b.Agent = strings.Repeat("a", MaxNameBytes+1) },
		"invalid UTF-8":      func(b *RingBody) { b.Body = "\xff" },
		"urgency of a kind":  func(b *RingBody) { b.Urgency = 1 },
		"no ask":             func(b *RingBody) { b.Ask = nil },
		"close on an ask":    func(b *RingBody) { b.Close = &RingClose{Reason: CloseAnswered} },
		"unknown type":       func(b *RingBody) { b.Ask.Type = "poll" },
		"unknown form":       func(b *RingBody) { b.Ask.Form = "survey" },
		"risk 3":             func(b *RingBody) { b.Ask.Risk = 3 },
		"deny out of range":  func(b *RingBody) { b.Ask.Deny = MaxOptions },
		"free out of range":  func(b *RingBody) { b.Ask.Free = MaxFree + 1 },
		"close without kind": func(b *RingBody) { b.Kind, b.Urgency, b.Ask = RingKindClose, 0, nil },
		"superseded": func(b *RingBody) {
			b.Kind, b.Urgency, b.Ask, b.Close = RingKindClose, 0, nil, &RingClose{Reason: CloseSuperseded}
		},
	} {
		b := good()
		change(&b)
		if b.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A kind of a later version passes with valid common members.
	later := RingBody{V: 1, ID: "x-1", Kind: "later", At: 1, Sent: 1, Urgency: 2}
	if err := later.Check(); err != nil {
		t.Error(err)
	}
	if _, err := ParseRing([]byte(`{"v":1,"id":"r-1","kind":"done","ref":"t-1","at":1,"sent":0,"title":"","body":"","agent":"","urgency":1}`)); err == nil {
		t.Error("parsed a body without a sealing time")
	}
	if _, err := ParseRing(bytes.Repeat([]byte(" "), RingPlainBytes+1)); err == nil {
		t.Error("parsed an oversized body")
	}
}

// TestRingQuery checks hello's member ring on the wire.
func TestRingQuery(t *testing.T) {
	raw := `{"op":"hello","contract":"1.3","features":["ask","pull","ring"],"name":"iPhone",` +
		`"ring":{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"https://hub.agentnetwork.org.cn/push/v1/ring","seq":1766570000123}}`
	var q Query
	if err := json.Unmarshal([]byte(raw), &q); err != nil {
		t.Fatal(err)
	}
	if q.Ring == nil || q.Ring.Seq != 1766570000123 || q.Ring.URL != "https://hub.agentnetwork.org.cn/push/v1/ring" {
		t.Fatalf("%+v", q.Ring)
	}
	if _, host, state := q.Ring.Check(); state != "" || host != "hub.agentnetwork.org.cn" {
		t.Fatalf("%q %q", state, host)
	}
	out, _ := json.Marshal(q)
	var back Query
	json.Unmarshal(out, &back)
	if back.Ring == nil || *back.Ring != *q.Ring {
		t.Fatalf("%s", out)
	}
	if out, _ := json.Marshal(Query{Op: "hello"}); strings.Contains(string(out), "ring") {
		t.Fatalf("%s", out)
	}
	for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
		if out := fmt.Sprintf(f, *q.Ring); strings.Contains(out, q.Ring.Key) {
			t.Errorf("%s shows the secret: %s", f, out)
		}
	}
	var nilDecl *RingDecl
	if _, _, state := nilDecl.Check(); state != RingBadKey {
		t.Errorf("a missing declaration: %q", state)
	}
	r, _ := json.Marshal(RingReport{State: RingNone})
	if string(r) != `{"state":"none","tag":""}` {
		t.Errorf("%s", r)
	}
}

func TestRingFeature(t *testing.T) {
	if !slices.Contains(DeviceFeatures, FeatRing) || !slices.Contains(InboxFeatures, FeatRing) {
		t.Fatal("ring is a device feature and an Inbox feature")
	}
	for _, v := range []string{"1.1", "1.2", "1.3"} {
		if !Honoured(v, FeatRing) {
			t.Errorf("ring does not count at %s", v)
		}
	}
	if FeatRing == KindNotice {
		t.Fatal("the feature is not named after a message kind")
	}
	sizes := []struct {
		name      string
		got, want int
	}{
		{"sealed bytes", RingSealedBytes, 1564},
		{"sealed text", RingSealedLen, base64.RawURLEncoding.EncodedLen(RingSealedBytes)},
		{"key", RingKeyLen, base64.RawURLEncoding.EncodedLen(RingSecretBytes)},
		{"collapse", RingCollapseLen, base64.RawURLEncoding.EncodedLen(16)},
	}
	for _, s := range sizes {
		if s.got != s.want {
			t.Errorf("%s: %d, want %d", s.name, s.got, s.want)
		}
	}
}

// TestRingSchema checks the schemas against this package and the vectors
// against the schemas.
func TestRingSchema(t *testing.T) {
	for _, c := range []struct {
		path  []string
		field string
		want  []string
	}{
		{[]string{"$defs", "report", "properties", "state"}, "enum", RingStates},
		{[]string{"$defs", "body", "properties", "kind"}, "examples", RingKinds},
		{[]string{"$defs", "ask", "properties", "type"}, "enum", []string{AskApproval, AskChoice, AskContext}},
		{[]string{"$defs", "ask", "properties", "form"}, "enum", append([]string{""}, Forms...)},
		{[]string{"$defs", "close", "properties", "reason"}, "enum", []string{CloseAnswered, CloseExpired, CloseCancelled}},
		{[]string{"$defs", "callReply", "properties", "reason"}, "enum", RingReasons},
	} {
		got := strs(schemaAt(t, "ring.schema.json", c.path...)[c.field])
		if !slices.Equal(got, c.want) {
			t.Errorf("ring.schema.json %v: %v, want %v", c.path, got, c.want)
		}
	}
	if ref := schemaAt(t, "query.schema.json", "properties", "ring")["$ref"]; ref != "#/$defs/ring" {
		t.Errorf("query.schema.json: ring is %v", ref)
	}

	ring := readSchema(t, "ring.schema.json")
	query := readSchema(t, "query.schema.json")
	var v ringVectors
	load(t, "ring.json", &v)
	valid := func(root map[string]any, def string, doc string, want bool) {
		t.Helper()
		var x any
		if err := json.Unmarshal([]byte(doc), &x); err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		errs := schemaCheck(root, root["$defs"].(map[string]any)[def].(map[string]any), x, def)
		if (len(errs) == 0) != want {
			t.Errorf("%s %s: errors %v, want valid %v", def, clipDoc(doc), errs, want)
		}
	}
	for _, c := range v.Seals {
		valid(ring, "body", c.Body, c.Valid == nil || *c.Valid)
	}
	for _, c := range v.Builds {
		var b RingBody
		json.Unmarshal([]byte(c.Body), &b)
		b.Sent = b.At
		text, _ := b.Encode()
		valid(ring, "body", string(text), true)
	}
	valid(ring, "call", v.Call.Text, true)
	for _, c := range v.Decls {
		if c.State == "" {
			d, _ := json.Marshal(RingDecl{Key: c.Key, URL: c.URL, Seq: 1})
			valid(query, "ring", string(d), true)
		}
	}
	for _, d := range []string{
		`{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh9","url":"https://hub.agentnetwork.org.cn/push/v1/ring","seq":1}`,
		`{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"http://hub.agentnetwork.org.cn/push/v1/ring","seq":1}`,
		`{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"https://hub.agentnetwork.org.cn/push/v1/ring?x","seq":1}`,
		`{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"https://hub.agentnetwork.org.cn/push/v1/ring","seq":0}`,
		`{"key":"AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8","url":"https://hub.agentnetwork.org.cn/push/v1/ring"}`,
	} {
		valid(query, "ring", d, false)
	}
	for _, r := range []string{`{"state":"armed","tag":"0a1b2c3d"}`, `{"state":"none","tag":""}`} {
		valid(ring, "report", r, true)
	}
	for _, r := range []string{`{"state":"armed"}`, `{"state":"ringing","tag":""}`, `{"state":"armed","tag":"0A1B2C3D"}`} {
		valid(ring, "report", r, false)
	}
	valid(ring, "helloReply", `{"inbox":{"aid":"x","name":"Mac","version":"0.4.1","contract":"1.3","features":["ring"]},"device":{},"time":1,"ring":{"state":"armed","tag":"0a1b2c3d"}}`, true)
	valid(ring, "syncReply", `{"messages":[],"cursor":3,"more":false,"ring":{"state":"unknown_ring","tag":"0a1b2c3d"}}`, true)
	valid(ring, "syncReply", `{"messages":[],"cursor":3,"more":false,"ring":{"state":"stale"}}`, false)
	valid(ring, "callReply", `{"ok":true}`, true)
	valid(ring, "callReply", `{"reason":"unknown_ring"}`, true)
	valid(ring, "callReply", `{"reason":"gone"}`, false)
	body := `{"v":1,"id":"a-1","kind":"ask","ref":"a-1","task":"","at":1,"sent":1,"title":"","body":"","agent":"","urgency":2,"ask":{"type":"approval","form":"","risk":1,"deny":1,"free":0,"expires":2,"clipped":true}}`
	valid(ring, "body", body, true)
	for _, bad := range []string{
		strings.Replace(body, `"task":"",`, ``, 1),
		strings.Replace(body, `,"ask":{"type":"approval","form":"","risk":1,"deny":1,"free":0,"expires":2,"clipped":true}`, ``, 1),
		strings.Replace(body, `"urgency":2`, `"urgency":1`, 1),
		strings.Replace(body, `"risk":1`, `"risk":3`, 1),
		strings.Replace(body, `"v":1`, `"v":2`, 1),
		strings.Replace(body, `"title":""`, `"title":"`+strings.Repeat("t", 121)+`"`, 1),
	} {
		valid(ring, "body", bad, false)
	}
	valid(ring, "call", strings.Replace(v.Call.Text, `"v":1`, `"v":1,"aid":"x"`, 1), false)
	valid(ring, "call", strings.Replace(v.Call.Text, `"collapse":"`, `"collapse":"=`, 1), false)
}

func clipDoc(s string) string { return Clip(s, 160) }

func readSchema(t *testing.T, file string) map[string]any {
	t.Helper()
	b, err := os.ReadFile("schema/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return m
}

// schemaCheck validates x against the JSON Schema s for the keywords the
// contract's schemas use: $ref (within the file), type, const, enum,
// required, properties, additionalProperties false, items, minimum,
// maximum, minLength, maxLength, pattern, allOf, oneOf, if and then.
func schemaCheck(root, s map[string]any, x any, at string) []string {
	var errs []string
	fail := func(format string, args ...any) { errs = append(errs, at+": "+fmt.Sprintf(format, args...)) }
	if ref, ok := s["$ref"].(string); ok {
		name, found := strings.CutPrefix(ref, "#/$defs/")
		def, _ := root["$defs"].(map[string]any)[name].(map[string]any)
		if !found || def == nil {
			return []string{at + ": unresolved " + ref}
		}
		errs = append(errs, schemaCheck(root, def, x, at)...)
	}
	if typ, ok := s["type"].(string); ok {
		okType := false
		switch typ {
		case "object":
			_, okType = x.(map[string]any)
		case "array":
			_, okType = x.([]any)
		case "string":
			_, okType = x.(string)
		case "boolean":
			_, okType = x.(bool)
		case "integer":
			f, isNum := x.(float64)
			okType = isNum && f == float64(int64(f))
		case "number":
			_, okType = x.(float64)
		}
		if !okType {
			fail("not of type %s", typ)
			return errs
		}
	}
	if c, ok := s["const"]; ok && fmt.Sprint(c) != fmt.Sprint(x) {
		fail("%v is not %v", x, c)
	}
	if e, ok := s["enum"].([]any); ok && !slices.ContainsFunc(e, func(v any) bool { return fmt.Sprint(v) == fmt.Sprint(x) }) {
		fail("%v is not one of %v", x, e)
	}
	if str, ok := x.(string); ok {
		n := float64(utf8.RuneCountInString(str))
		if m, ok := s["maxLength"].(float64); ok && n > m {
			fail("longer than %v", m)
		}
		if m, ok := s["minLength"].(float64); ok && n < m {
			fail("shorter than %v", m)
		}
		if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			fail("%q does not match %s", Clip(str, 40), p)
		}
	}
	if f, ok := x.(float64); ok {
		if m, ok := s["minimum"].(float64); ok && f < m {
			fail("below %v", m)
		}
		if m, ok := s["maximum"].(float64); ok && f > m {
			fail("above %v", m)
		}
	}
	if obj, ok := x.(map[string]any); ok {
		props, _ := s["properties"].(map[string]any)
		req, _ := s["required"].([]any)
		for _, r := range req {
			if _, ok := obj[r.(string)]; !ok {
				fail("no member %s", r)
			}
		}
		for k, v := range obj {
			if p, ok := props[k].(map[string]any); ok {
				errs = append(errs, schemaCheck(root, p, v, at+"."+k)...)
			} else if s["additionalProperties"] == false {
				fail("member %s not allowed", k)
			}
		}
	}
	if arr, ok := x.([]any); ok {
		if it, ok := s["items"].(map[string]any); ok {
			for i, v := range arr {
				errs = append(errs, schemaCheck(root, it, v, fmt.Sprintf("%s[%d]", at, i))...)
			}
		}
	}
	for _, sub := range anyList(s["allOf"]) {
		errs = append(errs, schemaCheck(root, sub, x, at)...)
	}
	if one := anyList(s["oneOf"]); len(one) > 0 {
		n := 0
		for _, sub := range one {
			if len(schemaCheck(root, sub, x, at)) == 0 {
				n++
			}
		}
		if n != 1 {
			fail("matches %d of oneOf", n)
		}
	}
	if cond, ok := s["if"].(map[string]any); ok && len(schemaCheck(root, cond, x, at)) == 0 {
		if then, ok := s["then"].(map[string]any); ok {
			errs = append(errs, schemaCheck(root, then, x, at)...)
		}
	}
	return errs
}

func anyList(v any) []map[string]any {
	var out []map[string]any
	l, _ := v.([]any)
	for _, x := range l {
		out = append(out, x.(map[string]any))
	}
	return out
}
