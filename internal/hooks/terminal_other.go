//go:build !linux && !darwin

package hooks

import "time"

func sessionTerminal(pid int) string { return "" }

func accessTime(dev string) (time.Time, bool) { return time.Time{}, false }
