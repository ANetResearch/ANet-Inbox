package risk

import (
	"encoding/json"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		tool  string
		input map[string]any
		risk  int
		cat   string
	}{
		{"Bash", map[string]any{"command": "git status"}, 0, "read"},
		{"Bash", map[string]any{"command": "ls -la firmware"}, 0, "read"},
		{"Bash", map[string]any{"command": "make flash PORT=/dev/ttyUSB0"}, 1, "exec"},
		{"Bash", map[string]any{"command": "go test ./..."}, 1, "exec"},
		{"Bash", map[string]any{"command": "ls > out.txt"}, 1, "exec"},
		{"Bash", map[string]any{"command": "rm -rf build"}, 2, "delete"},
		{"Bash", map[string]any{"command": "git push origin main"}, 2, "send"},
		{"Bash", map[string]any{"command": "sudo apt install x"}, 2, "exec"},
		{"Bash", map[string]any{"command": "curl -X POST https://example.com -d @f"}, 2, "send"},
		{"Bash", map[string]any{"command": "cat ~/.ssh/id_ed25519"}, 2, "read"},
		{"Bash", map[string]any{"command": "npm publish"}, 2, "send"},
		{"Edit", map[string]any{"file_path": "/home/dev/project/main.go"}, 1, "write"},
		{"Write", map[string]any{"file_path": "/home/u/.ssh/config"}, 2, "write"},
		{"Write", map[string]any{"file_path": "/srv/app/.env"}, 2, "write"},
		{"Read", map[string]any{"file_path": "/srv/app/README.md"}, 0, "read"},
		{"Read", map[string]any{"file_path": "/srv/app/server.key"}, 2, "read"},
		{"mcp__slack__send_message", map[string]any{}, 2, "send"},
		{"mcp__github__list_issues", map[string]any{}, 1, "other"},
	}
	for _, c := range cases {
		in, _ := json.Marshal(c.input)
		r := Classify(c.tool, in)
		if r.Risk != c.risk || r.Category != c.cat {
			t.Errorf("%s %v: risk %d %s, want %d %s", c.tool, c.input, r.Risk, r.Category, c.risk, c.cat)
		}
	}
	if Raise(Rating{Risk: 1}, 2).Risk != 2 || Raise(Rating{Risk: 2}, 0).Risk != 2 {
		t.Error("Raise")
	}
}
