package hooks

import (
	"os"
	"time"
)

// TerminalIdle returns the seconds since the last input at the terminal of
// the agent session that runs this hook, or nil when it cannot tell.
//
// Claude Code runs a hook through a shell in a session of its own, without
// a terminal; the terminal belongs to an ancestor, Claude Code itself. The
// terminal device's access time is the time of its last input (the idle
// time that w(1) shows); reading it needs no permission beyond the user's
// own and nothing leaves the computer.
func TerminalIdle() *int {
	dev := sessionTerminal(os.Getppid())
	if dev == "" {
		return nil
	}
	at, ok := accessTime(dev)
	if !ok {
		return nil
	}
	s := int(time.Since(at).Seconds())
	if s < 0 {
		s = 0
	}
	return &s
}

// maxAncestors bounds the walk up the process tree.
const maxAncestors = 8
