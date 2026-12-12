package transcript

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"

	"github.com/ANetResearch/ANet-Inbox/contract"
	"github.com/ANetResearch/ANet-Inbox/internal/store"
)

// Sink is where Index records the index of one transcript (store.Index).
type Sink interface {
	Key(key string) (int64, bool)
	PutKey(key string, seq int64) error
	AddEntry(e store.IndexEntry) error
	AddPart(seq int64, p store.IndexPart) error
	SetState(seq int64, state string) error
	Reset() error
	// TurnOfPrompt and TurnNear find the Inbox's turn that a prompt
	// started: by the agent's prompt id, or by the time of the prompt.
	TurnOfPrompt(promptID string) (int, bool)
	TurnNear(at int64, after int, slack int64) (int, bool)
	SetSummary(summary string) error
}

// ErrGone is the error of a transcript file that no longer exists.
var ErrGone = errors.New("the transcript no longer exists")

const (
	// MaxRecord is the longest record read; a longer one (a tool's huge
	// output) is skipped.
	MaxRecord = 32 << 20
	// turnSlack is how far apart in time a prompt record and the turn the
	// Inbox recorded for it may be, for records without a prompt id.
	turnSlack = 10
)

// Index reads a transcript from where st says the last read ended, at
// most budget bytes (0: no limit), and records its entries in ix. It
// returns the new state and whether more of the file remains. A file that
// was replaced or shortened is read again from its start: its records keep
// their numbers (by their record ids), and new ones get new numbers.
// A line that is not yet complete is left for the next read.
func Index(path string, st store.IndexState, ix Sink, budget int64) (store.IndexState, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, false, ErrGone
	}
	if err != nil {
		return st, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return st, false, err
	}
	id := fileID(fi)
	rebuild := false
	if st.File != "" && (st.File != id+":"+mark(f, st.Off) || fi.Size() < st.Off) {
		if err := ix.Reset(); err != nil {
			return st, false, err
		}
		st.Off, st.Turn, rebuild = 0, 0, true
	}
	ixr := indexer{ix: ix, st: st, rebuild: rebuild, seen: map[string]bool{}}
	r := bufio.NewReaderSize(io.NewSectionReader(f, st.Off, fi.Size()-st.Off), 64<<10)
	off := st.Off
	more := false
	for {
		if budget > 0 && off-st.Off >= budget {
			more = true
			break
		}
		line, n, complete, err := nextLine(r, MaxRecord)
		if !complete || err != nil {
			break
		}
		if line != nil {
			if err := ixr.record(line, off, n); err != nil {
				return st, false, err
			}
		}
		off += n
	}
	next := ixr.st
	next.Off = off
	next.File = id + ":" + mark(f, off)
	return next, more, nil
}

// fileID identifies a file: device and inode.
func fileID(fi os.FileInfo) string {
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", s.Dev, s.Ino)
	}
	return "file"
}

// mark is a fingerprint of the bytes just before off, so that a file
// rewritten in place (or a new file that took the inode of a removed one)
// is read again from its start. It is a hash, not the content.
func mark(f io.ReaderAt, off int64) string {
	from := max(off-64, 0)
	buf := make([]byte, off-from)
	if n, err := f.ReadAt(buf, from); n < len(buf) && err != nil {
		return "-"
	}
	h := sha256.Sum256(buf)
	return hex.EncodeToString(h[:8])
}

// nextLine reads one line with its newline. A line longer than max is
// read and counted but returned as nil. complete is false at the end of the
// file without a newline.
func nextLine(r *bufio.Reader, max int) (line []byte, n int64, complete bool, err error) {
	var buf []byte
	over := false
	for {
		frag, err := r.ReadSlice('\n')
		n += int64(len(frag))
		if !over {
			if len(buf)+len(frag) > max+1 {
				over, buf = true, nil
			} else {
				buf = append(buf, frag...)
			}
		}
		switch {
		case err == nil:
			if over {
				return nil, n, true, nil
			}
			return buf[:len(buf)-1], n, true, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return nil, n, false, nil
		default:
			return nil, n, false, err
		}
	}
}

type indexer struct {
	ix      Sink
	st      store.IndexState
	rebuild bool
	seen    map[string]bool
}

// record indexes one line at off, n bytes long.
func (x *indexer) record(line []byte, off, n int64) error {
	r, ok := parse(line)
	if !ok {
		return nil
	}
	switch r.Type {
	case "summary":
		return x.summary(r.Summary)
	case "ai-title":
		return x.summary(r.AITitle)
	case "user", "assistant":
	default:
		return nil
	}
	if r.UUID != "" {
		if x.seen[r.UUID] {
			return nil
		}
		x.seen[r.UUID] = true
		if _, known := x.ix.Key("u:" + r.UUID); known && !x.rebuild {
			return nil // a record read before: counted once
		}
	}
	its := items(r)
	if len(its) > 0 && its[0].prompt {
		x.turn(r)
	}
	first := int64(0)
	for _, it := range its {
		part := store.IndexPart{Off: off, Len: n, Blk: it.blk}
		var seq int64
		var err error
		switch it.role {
		case roleResult:
			s, ok := x.ix.Key("t:" + it.toolID)
			if !ok {
				continue // the call was not read: nothing to update
			}
			if err := x.ix.SetState(s, it.state); err != nil {
				return err
			}
			part.Part = 1
			seq = s
		case contract.RoleAgent:
			key := "m:" + it.msgID
			if it.msgID == "" {
				key = blockKey(r, off, it.blk)
			}
			seq, err = x.entry(key, it.role, r.IsSidechain, "")
		case contract.RoleTool:
			seq, err = x.entry("t:"+it.toolID, it.role, r.IsSidechain, contract.ToolRunning)
		default:
			seq, err = x.entry(blockKey(r, off, it.blk), it.role, r.IsSidechain, "")
		}
		if err != nil {
			return err
		}
		if err := x.ix.AddPart(seq, part); err != nil {
			return err
		}
		if first == 0 {
			first = seq
		}
	}
	if r.UUID != "" {
		return x.ix.PutKey("u:"+r.UUID, first)
	}
	return nil
}

// blockKey names a block of a record: by the record's id, which survives a
// rewrite of the file, else by its place.
func blockKey(r record, off int64, blk int) string {
	if r.UUID == "" {
		return fmt.Sprintf("o:%d:%d", off, blk)
	}
	return fmt.Sprintf("b:%s:%d", r.UUID, blk)
}

// entry returns the entry of a key, made when it is new.
func (x *indexer) entry(key, role string, sub bool, state string) (int64, error) {
	if seq, ok := x.ix.Key(key); ok {
		return seq, nil
	}
	x.st.Seq++
	seq := x.st.Seq
	if err := x.ix.AddEntry(store.IndexEntry{Seq: seq, Role: role, Turn: x.st.Turn, Sub: sub, State: state}); err != nil {
		return 0, err
	}
	return seq, x.ix.PutKey(key, seq)
}

// turn finds the Inbox's turn that a prompt record starts: by its prompt
// id when it has one, else by its time.
func (x *indexer) turn(r record) {
	if r.IsSidechain {
		return
	}
	if r.PromptID != "" {
		if n, ok := x.ix.TurnOfPrompt(r.PromptID); ok {
			x.st.Turn = n
		}
		return
	}
	if at := r.at(); at > 0 {
		if n, ok := x.ix.TurnNear(at, x.st.Turn, turnSlack); ok {
			x.st.Turn = n
		}
	}
}

func (x *indexer) summary(s string) error {
	if s = oneLine(s); s == "" {
		return nil
	}
	return x.ix.SetSummary(clip(s, contract.MaxTitleBytes))
}
