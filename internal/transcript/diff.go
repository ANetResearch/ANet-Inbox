package transcript

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Diff builds a unified diff from the arguments of a file tool: Edit
// (old_string, new_string), MultiEdit (edits) and Write (content, all
// added). The arguments hold excerpts, not whole files, so the line numbers
// of a hunk count from the start of the excerpt. It returns "" for other
// tools.
func Diff(tool string, input json.RawMessage, path string) string {
	var in struct {
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Content   string `json:"content"`
		Edits     []struct {
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		} `json:"edits"`
	}
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	var pairs [][2]string
	switch tool {
	case "Edit":
		pairs = append(pairs, [2]string{in.OldString, in.NewString})
	case "MultiEdit":
		for _, e := range in.Edits {
			pairs = append(pairs, [2]string{e.OldString, e.NewString})
		}
	case "Write":
		pairs = append(pairs, [2]string{"", in.Content})
	default:
		return ""
	}
	if path == "" {
		path = "file"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", path, path)
	hunks := 0
	for _, p := range pairs {
		h := hunksOf(lines(p[0]), lines(p[1]))
		b.WriteString(h)
		if h != "" {
			hunks++
		}
	}
	if hunks == 0 {
		return ""
	}
	return b.String()
}

// lines splits a text into lines, without a last empty one.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	l := strings.Split(s, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

// op is one line of a diff: ' ' kept, '-' removed, '+' added.
type op struct {
	kind byte
	text string
}

// maxCells bounds the table of the longest common subsequence; larger
// excerpts are shown as removed and added whole.
const maxCells = 4 << 20

// diffLines compares two lists of lines (longest common subsequence).
func diffLines(a, b []string) []op {
	n, m := len(a), len(b)
	if n*m > maxCells {
		var out []op
		for _, s := range a {
			out = append(out, op{'-', s})
		}
		for _, s := range b {
			out = append(out, op{'+', s})
		}
		return out
	}
	// lcs[i][j]: the length of the common subsequence of a[i:] and b[j:].
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out []op
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, op{' ', a[i]})
			i, j = i+1, j+1
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, op{'-', a[i]})
			i++
		default:
			out = append(out, op{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, op{'-', a[i]})
	}
	for ; j < m; j++ {
		out = append(out, op{'+', b[j]})
	}
	return out
}

// context is the number of unchanged lines around a change.
const context = 3

// hunksOf writes the hunks of a diff of two excerpts.
func hunksOf(a, b []string) string {
	ops := diffLines(a, b)
	var sb strings.Builder
	// Positions in a and b before each op.
	ai, bi := make([]int, len(ops)+1), make([]int, len(ops)+1)
	for k, o := range ops {
		ai[k+1], bi[k+1] = ai[k], bi[k]
		if o.kind != '+' {
			ai[k+1]++
		}
		if o.kind != '-' {
			bi[k+1]++
		}
	}
	for k := 0; k < len(ops); {
		if ops[k].kind == ' ' {
			k++
			continue
		}
		start := max(k-context, 0)
		end := k
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			// A run of kept lines longer than twice the context ends the hunk.
			run := end
			for run < len(ops) && ops[run].kind == ' ' {
				run++
			}
			if run == len(ops) || run-end > 2*context {
				end = min(end+context, len(ops))
				break
			}
			end = run
		}
		aStart, bStart := ai[start], bi[start]
		aLen, bLen := ai[end]-aStart, bi[end]-bStart
		fmt.Fprintf(&sb, "@@ -%s +%s @@\n", span(aStart, aLen), span(bStart, bLen))
		for _, o := range ops[start:end] {
			sb.WriteByte(o.kind)
			sb.WriteString(o.text)
			sb.WriteByte('\n')
		}
		k = end
	}
	return sb.String()
}

// span is a hunk's range: the first line (from 1) and the count.
func span(start, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", start)
	}
	if n == 1 {
		return fmt.Sprintf("%d", start+1)
	}
	return fmt.Sprintf("%d,%d", start+1, n)
}
