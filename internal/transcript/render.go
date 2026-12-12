package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/redact"
	"github.com/ANetResearch/ANet-Inbox/internal/risk"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// Options say how entries are mapped.
type Options struct {
	Redact bool   // mask secrets (the routing policy's switch redact)
	Cwd    string // the session's working directory, for the labels of file tools
}

func (o Options) mask(s string) string {
	if !o.Redact {
		return s
	}
	out, _ := redact.Text(s)
	return out
}

// reader reads the records of a transcript, each once.
type reader struct {
	f     io.ReaderAt
	cache map[int64]*record
}

func (rd *reader) at(p store.IndexPart) (record, bool) {
	if r, ok := rd.cache[p.Off]; ok {
		return *r, r != nil
	}
	if p.Len <= 0 || p.Len > MaxRecord+1 {
		return record{}, false
	}
	buf := make([]byte, p.Len)
	n, err := rd.f.ReadAt(buf, p.Off)
	if n < len(buf) && err != nil {
		rd.cache[p.Off] = nil
		return record{}, false
	}
	r, ok := parse(bytes.TrimRight(buf, "\n"))
	if !ok {
		rd.cache[p.Off] = nil
		return record{}, false
	}
	rd.cache[p.Off] = &r
	return r, true
}

// blockOf returns block blk of a record's content.
func blockOf(r record, blk int) (block, bool) {
	_, bs, _ := r.content()
	if blk < 0 || blk >= len(bs) {
		return block{}, false
	}
	return bs[blk], true
}

// Render maps index entries to the compact entries of contract 1.2, reading
// their records from f. An entry whose records cannot be read is left out.
func Render(f io.ReaderAt, es []store.IndexEntry, o Options) []contract.Entry {
	rd := &reader{f: f, cache: map[int64]*record{}}
	out := make([]contract.Entry, 0, len(es))
	for _, e := range es {
		if ce, ok := render(rd, e, o, contract.MaxEntryRunes); ok {
			out = append(out, ce)
		}
	}
	return out
}

// render maps one entry; texts keep at most limit characters.
func render(rd *reader, e store.IndexEntry, o Options, limit int) (contract.Entry, bool) {
	ce := contract.Entry{Seq: e.Seq, Turn: e.Turn, Role: e.Role, Sub: e.Sub}
	var main []store.IndexPart
	for _, p := range e.Parts {
		if p.Part == 0 {
			main = append(main, p)
		}
	}
	if len(main) == 0 {
		return ce, false
	}
	r, ok := rd.at(main[0])
	if !ok {
		return ce, false
	}
	ce.At = r.at()
	cwd := r.Cwd
	if cwd == "" {
		cwd = o.Cwd
	}
	var text string
	switch e.Role {
	case contract.RoleUser:
		s, bs, isText := r.content()
		if !isText {
			s = blocksText(bs)
		}
		text = o.mask(s)
	case contract.RoleEvent:
		text = o.mask(eventLabel(r))
	case contract.RoleAgent:
		var parts []string
		seen := map[string]bool{}
		for _, p := range main {
			pr, ok := rd.at(p)
			if !ok {
				continue
			}
			t := ""
			if p.Blk < 0 {
				t, _, _ = pr.content()
			} else if b, ok := blockOf(pr, p.Blk); ok {
				t = b.Text
			}
			if t = strings.TrimSpace(t); t != "" && !seen[t] {
				seen[t] = true
				parts = append(parts, t)
			}
		}
		text = o.mask(strings.Join(parts, "\n\n"))
	case contract.RoleTool:
		b, ok := blockOf(r, main[0].Blk)
		if !ok {
			return ce, false
		}
		state := e.State
		if state == "" {
			state = contract.ToolRunning
		}
		ce.Tool = &contract.ToolRef{ID: b.ID, Name: b.Name, Label: clip(o.mask(ToolLabel(b.Name, b.Input, cwd)), contract.MaxActivityBytes), State: state}
		return ce, true
	default:
		return ce, false
	}
	ce.Text, ce.Cut = clipRunes(text, limit)
	return ce, true
}

// Detail returns one entry in full: the text of a prompt or a reply up to
// contract.MaxDetailBytes, and for a tool call its input (masked; what a
// tool writes to a file that holds credentials is withheld), a unified
// diff built from the arguments of Edit, MultiEdit and Write, and, when
// output is true, the call's output (withheld for such a file).
func Detail(f io.ReaderAt, e store.IndexEntry, o Options, output bool) (contract.EntryDetail, bool) {
	rd := &reader{f: f, cache: map[int64]*record{}}
	ce, ok := render(rd, e, o, contract.MaxDetailBytes)
	if !ok {
		return contract.EntryDetail{}, false
	}
	d := contract.EntryDetail{Entry: ce}
	if ce.Text != "" {
		t, cut := clipBytes(ce.Text, contract.MaxDetailBytes)
		d.Text, d.Cut = t, ce.Cut || cut
	}
	if e.Role != contract.RoleTool {
		return d, true
	}
	var main, result *store.IndexPart
	for i := range e.Parts {
		switch p := &e.Parts[i]; {
		case p.Part == 0 && main == nil:
			main = p
		case p.Part == 1:
			result = p
		}
	}
	r, _ := rd.at(*main)
	b, _ := blockOf(r, main.Blk)
	in := compact(b.Input)
	path := filePath(b.Input)
	secret := path != "" && risk.SecretPath(path)
	if o.Redact {
		in, _, _ = redact.Detail(in)
	}
	d.Input, d.InputCut = clipBytes(in, contract.MaxDetailBytes)
	if !(o.Redact && secret) {
		if diff := Diff(b.Name, b.Input, relative(path, r.Cwd)); diff != "" {
			d.Diff, d.DiffCut = clipBytes(o.mask(diff), contract.MaxDetailBytes)
		}
	}
	if output && result != nil {
		if rr, ok := rd.at(*result); ok {
			if rb, ok := blockOf(rr, result.Blk); ok {
				out := resultText(rb.Content)
				if o.Redact && secret && out != "" {
					out = redact.Mask
				}
				d.Output, d.OutputCut = clipBytes(o.mask(out), contract.MaxDetailBytes)
			}
		}
	}
	d.Cut = d.Cut || d.InputCut || d.DiffCut || d.OutputCut
	return d, true
}

// compact is a tool's input as compact JSON.
func compact(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return b.String()
}

// filePath is the file a tool's input names.
func filePath(raw json.RawMessage) string {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	json.Unmarshal(raw, &in)
	if in.FilePath != "" {
		return in.FilePath
	}
	return in.NotebookPath
}

// clipBytes shortens s to n bytes and reports whether it cut.
func clipBytes(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return contract.Clip(s, n), true
}
