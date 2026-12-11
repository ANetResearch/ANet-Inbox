package hooks

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// sessionTerminal walks up from pid to the first process with a
// controlling terminal, as ps(1) reports them, and returns its device.
func sessionTerminal(pid int) string {
	for i := 0; i < maxAncestors && pid > 1; i++ {
		out, err := exec.Command("/bin/ps", "-o", "ppid=,tty=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return ""
		}
		f := strings.Fields(string(out))
		if len(f) < 2 {
			return ""
		}
		if f[1] != "??" && f[1] != "-" {
			return "/dev/" + f[1]
		}
		pid, _ = strconv.Atoi(f[0])
	}
	return ""
}

func accessTime(dev string) (time.Time, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(dev, &st); err != nil {
		return time.Time{}, false
	}
	return time.Unix(st.Atimespec.Sec, st.Atimespec.Nsec), true
}
