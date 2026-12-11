package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A user's settings with hooks of their own and an entry of the Inbox's
// first version.
const userSettings = `{
  "model": "opus",
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "notify-send done"}]}],
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "python3 -I /home/u/.claude/hooks/guard.py"}]}],
    "PermissionRequest": [{"matcher": "*", "hooks": [{"type": "command", "command": "/usr/local/bin/anet-inbox hook permission", "timeout": 360}]}]
  }
}
`

func fakeBinary(t *testing.T, dir string) string {
	t.Helper()
	p := filepath.Join(dir, "Program Files", "anet-inbox")
	os.MkdirAll(filepath.Dir(p), 0o700)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func readJSON(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestInstallKeepsOtherHooksAndReplacesOurs(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, "settings.json")
	os.WriteFile(settings, []byte(userSettings), 0o644)
	bin := fakeBinary(t, dir)
	ch, err := PlanInstall(settings, bin, "", AllProfiles, 300)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Remove) != 1 || ch.Remove[0].Sub != "permission" || ch.Backup == "" || len(ch.Add) != 11 {
		t.Fatalf("plan %+v", ch)
	}
	if !strings.HasPrefix(ch.Commands[0], "'"+bin+"' hook permission") {
		t.Fatalf("command %q", ch.Commands[0])
	}
	if err := Apply(ch); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(ch.Backup); string(b) != userSettings {
		t.Fatal("the backup is not the previous file")
	}
	if st, _ := os.Stat(settings); st.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", st.Mode())
	}
	m := readJSON(t, settings)
	if m["model"] != "opus" {
		t.Fatal("another setting was lost")
	}
	hooks := m["hooks"].(map[string]any)
	raw, _ := json.Marshal(hooks)
	for _, keep := range []string{"notify-send done", "guard.py"} {
		if !strings.Contains(string(raw), keep) {
			t.Fatalf("lost %s: %s", keep, raw)
		}
	}
	if strings.Contains(string(raw), "/usr/local/bin/anet-inbox") {
		t.Fatal("the earlier entry was kept")
	}
	if n := len(hooks["PostToolUse"].([]any)); n != 2 {
		t.Fatalf("PostToolUse groups %d", n)
	}
	stop := hooks["Stop"].([]any)
	last := stop[len(stop)-1].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	if !strings.HasSuffix(last["command"].(string), "hook stop --messages") || last["timeout"].(float64) != 15 {
		t.Fatalf("stop %v", last)
	}
	todo := hooks["PostToolUse"].([]any)[0].(map[string]any)
	if todo["matcher"] != "TodoWrite|TaskCreate|TaskUpdate" || todo["hooks"].([]any)[0].(map[string]any)["async"] != true {
		t.Fatalf("todo %v", todo)
	}

	st := GetStatus(StatusOptions{Settings: settings, Self: bin, TTL: 300, ClaudeJSON: filepath.Join(dir, "claude.json"), Claude: "/nonexistent/claude"})
	if st.Profiles[Decisions] != "installed" || st.Profiles[Progress] != "installed" || st.Profiles[Messages] != "installed" || !st.Current || !st.BinaryFound {
		t.Fatalf("status %+v", st)
	}
	if st.MCP.Registered || st.Claude != nil {
		t.Fatalf("status mcp %+v claude %+v", st.MCP, st.Claude)
	}
	// A reinstallation with fewer profiles replaces the entries.
	ch, _ = PlanInstall(settings, bin, "", []string{Decisions}, 300)
	if len(ch.Remove) != 11 || len(ch.Add) != 4 {
		t.Fatalf("second plan %d %d", len(ch.Remove), len(ch.Add))
	}
	Apply(ch)
	st = GetStatus(StatusOptions{Settings: settings, Self: bin, TTL: 300})
	if st.Profiles[Decisions] != "installed" || st.Profiles[Progress] != "absent" || !st.Current {
		t.Fatalf("decisions only %+v", st.Profiles)
	}
	// Another program answering to the same name is not current.
	st = GetStatus(StatusOptions{Settings: settings, Self: fakeBinary(t, t.TempDir()), TTL: 300})
	if st.Current {
		t.Fatal("current with another program")
	}
	// Uninstalling removes only the Inbox's entries.
	un, _ := PlanUninstall(settings)
	if len(un.Remove) != 4 || un.Backup == "" {
		t.Fatalf("uninstall plan %+v", un)
	}
	Apply(un)
	m = readJSON(t, settings)
	raw, _ = json.Marshal(m)
	if strings.Contains(string(raw), "anet-inbox") || !strings.Contains(string(raw), "guard.py") || m["model"] != "opus" {
		t.Fatalf("after uninstall %s", raw)
	}
}

func TestInstallIntoANewFileWithAnInboxDirectory(t *testing.T) {
	dir := t.TempDir()
	settings := filepath.Join(dir, ".claude", "settings.json")
	ch, err := PlanInstall(settings, "/opt/anet/anet-inbox", "/srv/inbox dir", []string{Progress}, 300)
	if err != nil || ch.Backup != "" || len(ch.Add) != 6 {
		t.Fatalf("plan %+v %v", ch, err)
	}
	if ch.Commands[0] != "ANET_INBOX_DIR='/srv/inbox dir' /opt/anet/anet-inbox hook prompt" {
		t.Fatalf("command %q", ch.Commands[0])
	}
	if err := Apply(ch); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(settings); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	st := GetStatus(StatusOptions{Settings: settings, Self: "/opt/anet/anet-inbox", InboxDir: "/srv/inbox dir", TTL: 300})
	if st.Profiles[Progress] != "installed" || st.Binary != "/opt/anet/anet-inbox" || st.BinaryFound {
		t.Fatalf("status %+v", st)
	}
	// A file that is not JSON is not touched.
	os.WriteFile(settings, []byte("{not json"), 0o600)
	if _, err := PlanInstall(settings, "/x/anet-inbox", "", AllProfiles, 300); err == nil {
		t.Fatal("planned over a broken file")
	}
	if st := GetStatus(StatusOptions{Settings: settings}); st.Error == "" {
		t.Fatal("status of a broken file")
	}
}

func TestHookSub(t *testing.T) {
	cases := map[string]string{
		"/usr/local/bin/anet-inbox hook permission":                                 "permission",
		"'/Applications/ANet One.app/Contents/bin/anet-inbox' hook stop --messages": "stop --messages",
		"ANET_INBOX_DIR='/srv/x y' anet-inbox hook post":                            "post",
		`"/opt/my tools/anet-inbox" hook todo`:                                      "todo",
	}
	for cmd, want := range cases {
		if got, ok := HookSub(cmd); !ok || got != want {
			t.Errorf("HookSub(%q) = %q %v, want %q", cmd, got, ok, want)
		}
	}
	for _, cmd := range []string{"anet-inbox status", "/usr/bin/anet-inbox-helper hook x", "echo anet-inbox hook permission", ""} {
		if _, ok := HookSub(cmd); ok {
			t.Errorf("HookSub(%q) matched", cmd)
		}
	}
	if q := ShellQuote("/a b/it's"); q != `'/a b/it'\''s'` {
		t.Fatalf("quote %s", q)
	}
}

func TestMCPProjectFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, ".mcp.json")
	os.WriteFile(file, []byte(`{"mcpServers":{"other":{"command":"x"}}}`), 0o644)
	bin := fakeBinary(t, dir)
	o := MCPOptions{Scope: "project", File: file, Self: bin}
	ch, err := PlanMCP(o, false)
	if err != nil || ch.Nothing || ch.Backup == "" || ch.Config != file {
		t.Fatalf("plan %+v %v", ch, err)
	}
	if err := ApplyMCP(ch); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, file)
	servers := m["mcpServers"].(map[string]any)
	e := servers[MCPName].(map[string]any)
	if servers["other"] == nil || e["command"] != bin || e["args"].([]any)[0] != "mcp" {
		t.Fatalf("file %v", m)
	}
	if b, _ := os.ReadFile(ch.Backup); !strings.Contains(string(b), `"other"`) || strings.Contains(string(b), MCPName) {
		t.Fatalf("backup %s", b)
	}
	if st := MCPState("", file, bin, ""); !st.Registered || !st.Current || st.Scope != "project" {
		t.Fatalf("state %+v", st)
	}
	if ch, _ := PlanMCP(o, false); !ch.Nothing {
		t.Fatal("registered twice")
	}
	ch, _ = PlanMCP(o, true)
	ApplyMCP(ch)
	if st := MCPState("", file, bin, ""); st.Registered {
		t.Fatal("not removed")
	}
}

func TestMCPUserScopeRunsClaude(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".claude.json")
	os.WriteFile(cfg, []byte(`{"mcpServers":{"anet-inbox":{"type":"stdio","command":"/old/anet-inbox","args":["mcp"]}},"numStartups":3}`), 0o600)
	log := filepath.Join(dir, "calls")
	claude := filepath.Join(dir, "claude")
	os.WriteFile(claude, []byte("#!/bin/sh\necho \"$*\" >> '"+log+"'\n"), 0o700)
	bin := fakeBinary(t, dir)
	o := MCPOptions{Scope: "user", ClaudeJSON: cfg, Claude: claude, Self: bin, InboxDir: "/srv/inbox"}
	ch, err := PlanMCP(o, false)
	if err != nil || len(ch.Run) != 2 || ch.Backup == "" {
		t.Fatalf("plan %+v %v", ch, err)
	}
	if err := ApplyMCP(ch); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(log)
	want := "mcp remove --scope user anet-inbox\nmcp add --scope user -e ANET_INBOX_DIR=/srv/inbox anet-inbox -- " + bin + " mcp\n"
	if string(calls) != want {
		t.Fatalf("calls %q, want %q", calls, want)
	}
	if b, _ := os.ReadFile(ch.Backup); !strings.Contains(string(b), "/old/anet-inbox") {
		t.Fatalf("backup %s", b)
	}
	if _, err := PlanMCP(MCPOptions{Scope: "user", ClaudeJSON: cfg, Self: bin}, false); err == nil {
		t.Fatal("planned without claude")
	}
}
