// Package redact masks secrets in text before the Inbox sends it to the
// owner's devices: access tokens and keys of common shapes, private keys,
// bearer credentials, values of settings named like secrets, passwords in
// URLs, and the content written to files that hold credentials. The mask
// keeps what a reader needs to decide (the name of the setting, the kind
// of token, the file) and drops the secret itself.
//
// Masking is a safeguard, not a guarantee: a secret of an unknown shape
// passes. It runs on this computer; nothing is sent elsewhere to decide.
package redact

import (
	"regexp"
	"strings"

	"github.com/ANetResearch/ANet-Inbox/internal/risk"
)

// Mask is what replaces a secret.
const Mask = "[redacted]"

type rule struct {
	re   *regexp.Regexp
	repl string
}

var rules = []rule{
	// Private keys, from the line after the header (a newline, or \n in
	// JSON) to their end or to the end of the text (clipped).
	{regexp.MustCompile(`-----BEGIN ([A-Z0-9 ]*)PRIVATE KEY-----(?:\r?\n|\\n)(?s:.*?)(-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`), "-----BEGIN ${1}PRIVATE KEY----- " + Mask},
	// Tokens with a recognisable prefix: the prefix stays.
	{regexp.MustCompile(`\b(sk-(?:ant-|proj-|live-|test-)?)[A-Za-z0-9_-]{16,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(gh[pousr]_)[A-Za-z0-9]{20,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(github_pat_)[A-Za-z0-9_]{20,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(glpat-)[A-Za-z0-9_-]{16,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(xox[abposr]-)[A-Za-z0-9-]{10,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{4})[0-9A-Z]{12}\b`), "${1}" + Mask},
	{regexp.MustCompile(`\b(AIza)[0-9A-Za-z_-]{35}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(npm_)[A-Za-z0-9]{30,}`), "${1}" + Mask},
	{regexp.MustCompile(`\b(hf_)[A-Za-z0-9]{30,}`), "${1}" + Mask},
	// JSON web tokens.
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), Mask},
	// Credentials in a header.
	{regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{12,}`), "${1}${2}" + Mask},
	// Passwords in URLs.
	{regexp.MustCompile(`\b([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@"']+):[^@\s/"']+@`), "${1}:" + Mask + "@"},
	// Settings named like secrets: KEY=value, KEY: value, "key": "value".
	{regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(?:passw(?:or)?d|passphrase|secret|token|api[_-]?key|apikey|access[_-]?key|private[_-]?key|client[_-]?secret|credentials?|auth[_-]?key)[A-Za-z0-9_.-]*)((?:\\?")?\s*[:=]\s*(?:\\?["'])?)([^\s"'\\&;,}]{4,})`), "${1}${2}" + Mask},
}

// Text masks the secrets in s. It returns the masked text and the number
// of secrets masked.
func Text(s string) (string, int) {
	if s == "" {
		return s, 0
	}
	n := 0
	for _, r := range rules {
		s = r.re.ReplaceAllStringFunc(s, func(m string) string {
			out := r.re.ReplaceAllString(m, r.repl)
			if out != m && !strings.HasSuffix(m, Mask) {
				n++
			}
			return out
		})
	}
	return s, n
}

var (
	filePath = regexp.MustCompile(`"(?:file_path|notebook_path|path)"\s*:\s*"((?:[^"\\]|\\.)*)"`)
	written  = regexp.MustCompile(`("(?:content|new_string|old_string|new_source|edits)"\s*:\s*)("(?:[^"\\]|\\.)*("|\z)|\[(?s:.*?)(\]|\z))`)
)

// Detail masks the details of a request: the secrets in it and, when it is
// a tool's input that writes to a file holding credentials (a path that
// risk.SecretPath names), everything it writes. secretFile reports the
// second case, so that the caller can also drop a preview of the change.
func Detail(s string) (out string, n int, secretFile bool) {
	if m := filePath.FindStringSubmatch(s); m != nil && risk.SecretPath(strings.ReplaceAll(m[1], `\/`, `/`)) {
		s = written.ReplaceAllStringFunc(s, func(x string) string {
			n++
			sub := written.FindStringSubmatch(x)
			return sub[1] + `"` + Mask + `"`
		})
		secretFile = true
	}
	s, k := Text(s)
	return s, n + k, secretFile
}
