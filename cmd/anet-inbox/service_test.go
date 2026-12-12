package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// An Inbox installed outside ~/.anet-inbox (a test, a second Inbox) gets a
// login service of its own and never replaces the default one's.
func TestServiceNamePerDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := serviceName(paths.Layout{Root: filepath.Join(home, ".anet-inbox")}); got != launchLabel {
		t.Fatalf("default directory: %s", got)
	}
	other := serviceName(paths.Layout{Root: filepath.Join(home, "test-inbox")})
	if !strings.HasPrefix(other, launchLabel+".") || len(other) != len(launchLabel)+9 {
		t.Fatalf("other directory: %s", other)
	}
	if again := serviceName(paths.Layout{Root: filepath.Join(home, "test-inbox") + "/"}); again != other {
		t.Fatalf("not stable: %s vs %s", again, other)
	}
	if third := serviceName(paths.Layout{Root: filepath.Join(home, "third")}); third == other {
		t.Fatal("two directories share a service")
	}
}
