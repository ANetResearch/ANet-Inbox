// Package risk rates an agent's tool call: 0 low (reading), 1 medium
// (writing files, running commands), 2 high (deleting, sending outside,
// paying, reading credentials, changing security settings). The rating an
// agent reports itself can raise this result but never lower it.
package risk

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Rating is the outcome for one tool call.
type Rating struct {
	Risk     int    `json:"risk"`
	Category string `json:"category"`
	Summary  string `json:"summary"` // one line for a small screen
	Reason   string `json:"reason,omitempty"`
}

var (
	readTools  = map[string]bool{"Read": true, "Glob": true, "Grep": true, "LS": true, "NotebookRead": true, "WebSearch": true, "WebFetch": true, "TodoWrite": true, "ToolSearch": true}
	writeTools = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}

	// Paths whose change or disclosure is high risk.
	secretPath = regexp.MustCompile(`(?i)(^|/)(\.ssh|\.gnupg|\.aws|\.kube|\.docker|\.config/gh|\.netrc|\.npmrc|\.pypirc|\.git-credentials|\.env(\.[a-z0-9_-]+)?|id_[a-z0-9]+|[^/]*\.(pem|key|p12|pfx|keystore)|[^/]*(secret|token|credential|password)[^/]*)($|/)|^/etc/|/\.anet/|/\.anet-inbox/|\.claude/settings`)

	// Commands that delete, send outside, change security, publish or
	// escalate.
	highCmd = []*regexp.Regexp{
		regexp.MustCompile(`(^|[\s;&|(])(sudo|doas|su)\s`),
		regexp.MustCompile(`(^|[\s;&|(])rm\s+(-[a-zA-Z]*[rRf]|--recursive|--force)`),
		regexp.MustCompile(`(^|[\s;&|(])(rm|shred|unlink|rmdir|truncate|dd|mkfs[.a-z0-9]*|wipefs|fdisk|parted)\s`),
		regexp.MustCompile(`git\s+(push|reset\s+--hard|clean\s+-[a-z]*f|branch\s+-D|filter-branch|filter-repo|rebase)`),
		regexp.MustCompile(`(^|[\s;&|(])(ssh|scp|sftp|rsync)\s`),
		regexp.MustCompile(`(curl|wget)[^|;&]*(-d\s|--data|-F\s|--form|-T\s|--upload-file|-X\s*(POST|PUT|DELETE|PATCH))`),
		regexp.MustCompile(`(curl|wget)[^|;&]*\|\s*(sh|bash|zsh|python[0-9.]*)`),
		regexp.MustCompile(`(npm|pnpm|yarn|cargo|twine|gem)\s+publish|docker\s+(push|rm|rmi|system\s+prune)|kubectl\s+(delete|apply)|terraform\s+(apply|destroy)`),
		regexp.MustCompile(`(^|[\s;&|(])(kill|pkill|killall|shutdown|reboot|systemctl\s+(stop|disable|mask)|launchctl\s+(unload|remove|bootout))\b`),
		regexp.MustCompile(`(^|[\s;&|(])(chmod|chown|chattr)\s+(-R\s+)?(777|[0-7]*7[0-7]{0,2}\s|\+s|u\+s)`),
		regexp.MustCompile(`(^|[\s;&|(])(iptables|ufw|nft|setenforce|csrutil|spctl|security\s+delete)`),
		regexp.MustCompile(`(?i)\b(drop\s+(table|database)|truncate\s+table|delete\s+from)\b`),
		regexp.MustCompile(`gh\s+(release|repo\s+delete|pr\s+merge|api\s+-X)`),
		regexp.MustCompile(`(^|\s)>\s*/dev/(sd|nvme|disk)`),
	}
	readSecretCmd = regexp.MustCompile(`(?i)(cat|less|more|head|tail|cp|base64|xxd|strings|grep)\s[^|;&]*(\.ssh/|\.pem|\.key\b|id_rsa|id_ed25519|\.env\b|token|secret|credential|\.netrc|\.git-credentials)`)
	readOnlyCmd   = regexp.MustCompile(`^\s*(ls|pwd|cat|head|tail|wc|grep|rg|find|stat|file|du|df|which|whoami|date|echo|git\s+(status|log|diff|show|branch|remote\s+-v)|go\s+(vet|version|env)|node\s+--version|python3?\s+--version)\b[^;&|><]*$`)
)

// Classify rates a Claude Code tool call.
func Classify(tool string, input json.RawMessage) Rating {
	var in map[string]any
	json.Unmarshal(input, &in)
	str := func(k string) string { s, _ := in[k].(string); return s }
	switch {
	case tool == "Bash" || tool == "PowerShell":
		cmd := strings.TrimSpace(str("command"))
		r := Rating{Risk: 1, Category: "exec", Summary: tool + ": " + oneLine(cmd)}
		for _, re := range highCmd {
			if re.MatchString(cmd) {
				r.Risk, r.Reason = 2, "destructive, outbound or privileged command"
				r.Category = categoryOf(cmd)
				return r
			}
		}
		if readSecretCmd.MatchString(cmd) {
			return Rating{Risk: 2, Category: "read", Summary: r.Summary, Reason: "reads credentials"}
		}
		if readOnlyCmd.MatchString(cmd) {
			r.Risk, r.Category = 0, "read"
		}
		return r
	case writeTools[tool]:
		p := str("file_path")
		if p == "" {
			p = str("notebook_path")
		}
		r := Rating{Risk: 1, Category: "write", Summary: tool + " " + p}
		if secretPath.MatchString(p) {
			r.Risk, r.Reason = 2, "changes a credential or security file"
		}
		return r
	case readTools[tool]:
		p := str("file_path") + str("path") + str("url") + str("pattern")
		r := Rating{Risk: 0, Category: "read", Summary: tool + " " + oneLine(p)}
		if tool == "Read" && secretPath.MatchString(str("file_path")) {
			r.Risk, r.Reason = 2, "reads credentials"
		}
		return r
	case strings.HasPrefix(tool, "mcp__"):
		low := strings.ToLower(tool)
		r := Rating{Risk: 1, Category: "other", Summary: tool}
		for _, w := range []string{"send", "post", "publish", "delete", "remove", "pay", "transfer", "merge", "deploy", "email", "message", "upload", "write"} {
			if strings.Contains(low, w) {
				r.Risk, r.Category, r.Reason = 2, categoryOf(low), "acts outside this machine"
				break
			}
		}
		return r
	default:
		return Rating{Risk: 1, Category: "other", Summary: tool}
	}
}

// SecretPath reports whether a file path names credentials or keys, whose
// change or disclosure is high risk.
func SecretPath(p string) bool { return secretPath.MatchString(p) }

func categoryOf(s string) string {
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "pay") || strings.Contains(low, "transfer"):
		return "pay"
	case regexp.MustCompile(`\brm\b|delete|drop|truncate|shred|unlink|rmdir|destroy|prune|-D\b|reset\s+--hard|clean`).MatchString(low):
		return "delete"
	case regexp.MustCompile(`push|publish|ssh|scp|rsync|curl|wget|send|post|upload|email|message|deploy|release|merge`).MatchString(low):
		return "send"
	}
	return "exec"
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return s
}

// Raise combines the rating with what the agent itself reported: the higher
// risk wins.
func Raise(r Rating, reported int) Rating {
	if reported > r.Risk && reported <= 2 {
		r.Risk = reported
		if r.Reason == "" {
			r.Reason = fmt.Sprintf("rated %d by the agent", reported)
		}
	}
	return r
}
