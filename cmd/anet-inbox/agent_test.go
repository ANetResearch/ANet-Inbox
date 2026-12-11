package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/internal/hooks"
	"github.com/ANetResearch/ANet-Inbox/internal/paths"
)

// The installation commands run against a temporary home, settings file
// and Inbox directory; nothing outside them is read or written.
func tempHome(t *testing.T) (string, paths.Layout) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("ANET_INBOX_DIR", "")
	lay := paths.Layout{Root: filepath.Join(home, "inbox")}
	// The hooks call the program by its name, anet-inbox.
	bin := filepath.Join(home, "bin", "anet-inbox")
	os.MkdirAll(filepath.Dir(bin), 0o700)
	os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o700)
	old := self
	self = func() (string, error) { return bin, nil }
	t.Cleanup(func() { self = old })
	return home, lay
}

func TestHooksInstallStatusUninstall(t *testing.T) {
	home, lay := tempHome(t)
	settings := filepath.Join(home, "project", ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	before := `{"permissions": {"allow": ["Bash(make:*)"]}}`
	os.WriteFile(settings, []byte(before), 0o600)

	// Declined: nothing changes.
	var out bytes.Buffer
	err := hooksCmd(lay, []string{"install", "claude", "--settings", settings}, strings.NewReader("n\n"), &out)
	if err == nil || !strings.Contains(out.String(), "Change the file?") {
		t.Fatalf("declined: %v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(settings); string(b) != before {
		t.Fatal("changed without confirmation")
	}
	text := out.String()
	for _, want := range []string{"Claude Code settings file: " + settings, "Add (11):", "PermissionRequest", "hook question", "hook stop --messages",
		"ANET_INBOX_DIR=" + lay.Root, "A copy of the current file is kept as " + settings + ".anet-inbox-"} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan does not say %q:\n%s", want, text)
		}
	}

	// A dry run in JSON, as ANet One shows it before asking.
	out.Reset()
	if err := hooksCmd(lay, []string{"install", "claude", "--settings", settings, "--profile", "decisions", "--dry-run", "--json"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var ch hooks.Change
	if err := json.Unmarshal(out.Bytes(), &ch); err != nil || len(ch.Add) != 4 || ch.Backup == "" {
		t.Fatalf("dry run %v %s", err, out.String())
	}

	// Confirmed.
	out.Reset()
	if err := hooksCmd(lay, []string{"install", "claude", "--settings", settings}, strings.NewReader("y\n"), &out); err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(settings + ".anet-inbox-*.bak")
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != before {
		t.Fatal("the backup is not the previous file")
	}

	out.Reset()
	if err := hooksCmd(lay, []string{"status", "claude", "--settings", settings, "--json", "--claude", filepath.Join(home, "no-claude")}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("status %v %s", err, out.String())
	}
	prof := st["profiles"].(map[string]any)
	if prof["decisions"] != "installed" || prof["progress"] != "installed" || prof["messages"] != "installed" || st["current"] != true ||
		st["inbox_running"] != false || st["claude"] != nil || st["mcp"].(map[string]any)["registered"] != false {
		t.Fatalf("status %s", out.String())
	}

	out.Reset()
	if err := hooksCmd(lay, []string{"uninstall", "claude", "--settings", settings, "--yes"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	var after map[string]any
	b, _ := os.ReadFile(settings)
	json.Unmarshal(b, &after)
	if _, ok := after["hooks"]; ok || after["permissions"] == nil {
		t.Fatalf("after uninstall %s", b)
	}
}

func TestMCPInstallProjectFile(t *testing.T) {
	home, lay := tempHome(t)
	file := filepath.Join(home, "project", ".mcp.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	var out bytes.Buffer
	if err := mcpCmd(lay, []string{"install", "claude", "--file", file, "--yes"}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Register the MCP server anet-inbox (project scope) in "+file) {
		t.Fatalf("plan %s", out.String())
	}
	b, _ := os.ReadFile(file)
	var m struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	json.Unmarshal(b, &m)
	e := m.MCPServers["anet-inbox"]
	if len(e.Args) != 1 || e.Args[0] != "mcp" || e.Env["ANET_INBOX_DIR"] != lay.Root {
		t.Fatalf("file %s", b)
	}
	out.Reset()
	if err := mcpCmd(lay, []string{"install", "claude", "--file", file}, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "nothing to change") {
		t.Fatalf("again: %v %s", err, out.String())
	}
}
