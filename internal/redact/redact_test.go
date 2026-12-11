package redact

import (
	"strings"
	"testing"
)

// The secrets below are made up and assembled at run time, so that the
// source holds nothing a secret scanner would report.
func fake(prefix string, n int) string { return prefix + strings.Repeat("x7Q", n)[:n] }

func pemHead(kind string) string { return "-----BEGIN " + kind + " PRIVATE " + "KEY-----" }

func pemBlock(kind string, end bool) string {
	s := pemHead(kind) + "\n" + fake("", 64)
	if end {
		s += "\n-----END " + kind + " PRIVATE " + "KEY-----"
	}
	return s
}

func TestText(t *testing.T) {
	for _, c := range []struct {
		in, want string
	}{
		{"export OPENAI_API_KEY=" + fake("sk-proj-", 40), "export OPENAI_API_KEY=" + Mask},
		{"key " + fake("sk-ant-", 40) + " used", "key sk-ant-" + Mask + " used"},
		{"gh auth login --with-token " + fake("ghp_", 36), "gh auth login --with-token ghp_" + Mask},
		{"token " + fake("github_pat_", 40), "token github_pat_" + Mask},
		{"SLACK=" + fake("xoxb-", 30), "SLACK=xoxb-" + Mask},
		{"aws id " + "AKIA" + "ABCD" + "EFGHIJKLMNOP" + " here", "aws id AKIAABCD" + Mask + " here"},
		{"curl -H 'Authorization: Bearer " + fake("", 40) + "' https://x", "curl -H 'Authorization: Bearer " + Mask + "' https://x"},
		{"git clone https://ink:" + fake("", 20) + "@example.com/r.git", "git clone https://ink:" + Mask + "@example.com/r.git"},
		{`{"password": "` + fake("", 12) + `"}`, `{"password": "` + Mask + `"}`},
		{`{"command":"DB_PASSWORD=` + fake("", 12) + ` ./run"}`, `{"command":"DB_PASSWORD=` + Mask + ` ./run"}`},
		{"jwt " + "eyJ" + fake("", 20) + ".eyJ" + fake("", 20) + "." + fake("", 20), "jwt " + Mask},
		{pemBlock("OPENSSH", true) + "\nrest", pemHead("OPENSSH") + " " + Mask + "\nrest"},
		{pemBlock("RSA", false), pemHead("RSA") + " " + Mask},
		{`{"content":"` + strings.ReplaceAll(pemBlock("EC", true), "\n", `\n`) + `\n"}`, `{"content":"` + pemHead("EC") + " " + Mask + `\n"}`},
	} {
		got, n := Text(c.in)
		if got != c.want || n == 0 {
			t.Errorf("Text(%q)\n got  %q (%d)\n want %q", c.in, got, n, c.want)
		}
		if again, k := Text(got); again != got || k != 0 {
			t.Errorf("masking twice changed %q to %q (%d)", got, again, k)
		}
	}
	// Ordinary text passes unchanged.
	for _, s := range []string{
		"Run the host tests of the firmware",
		"Bash: go test ./... && git push origin main",
		"The token expired; ask for a new one.",
		"Update the password field validation in login.tsx",
		"Edit internal/redact/redact.go",
		"https://github.com/ANetResearch/ANet-Inbox",
	} {
		if got, n := Text(s); got != s || n != 0 {
			t.Errorf("changed ordinary text %q to %q", s, got)
		}
	}
}

func TestDetail(t *testing.T) {
	in := `cwd=/home/u/app
{"file_path":"/home/u/app/.env","content":"API_TOKEN=` + fake("", 16) + `\nDEBUG=1\n"}`
	got, n, secret := Detail(in)
	if !secret || n == 0 || strings.Contains(got, "DEBUG=1") || !strings.Contains(got, `"content":"`+Mask+`"`) || !strings.Contains(got, ".env") {
		t.Fatalf("secret file: %q %d %v", got, n, secret)
	}
	edit := `{"file_path":"/home/u/.ssh/config","old_string":"Host a","new_string":"Host b\n  IdentityFile x"}`
	if got, _, secret := Detail(edit); !secret || strings.Contains(got, "Host b") || strings.Contains(got, "Host a") {
		t.Fatalf("secret edit: %q", got)
	}
	// Clipped details are masked to their end.
	clipped := `{"file_path":"/srv/secrets.yaml","content":"db: ` + fake("", 30)
	if got, _, _ := Detail(clipped); strings.Contains(got, "x7Q") {
		t.Fatalf("clipped: %q", got)
	}
	plain := `{"file_path":"/home/u/app/main.go","content":"package main\n"}`
	if got, n, secret := Detail(plain); got != plain || n != 0 || secret {
		t.Fatalf("ordinary file: %q", got)
	}
}
