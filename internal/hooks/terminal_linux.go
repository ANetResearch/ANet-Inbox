package hooks

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// sessionTerminal walks up from pid to the first process with a
// controlling terminal and returns the terminal device it reads from.
func sessionTerminal(pid int) string {
	for i := 0; i < maxAncestors && pid > 1; i++ {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			return ""
		}
		// pid (comm) state ppid pgrp session tty_nr ...; comm may hold
		// spaces and parentheses.
		s := string(b)
		j := strings.LastIndexByte(s, ')')
		if j < 0 {
			return ""
		}
		f := strings.Fields(s[j+1:])
		if len(f) < 5 {
			return ""
		}
		ppid, _ := strconv.Atoi(f[1])
		tty, _ := strconv.Atoi(f[4])
		if tty != 0 {
			for _, fd := range []string{"0", "1", "2"} {
				if p, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd)); err == nil && (strings.HasPrefix(p, "/dev/pts/") || strings.HasPrefix(p, "/dev/tty")) {
					return p
				}
			}
			return ""
		}
		pid = ppid
	}
	return ""
}

func accessTime(dev string) (time.Time, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(dev, &st); err != nil {
		return time.Time{}, false
	}
	return time.Unix(st.Atim.Sec, st.Atim.Nsec), true
}
