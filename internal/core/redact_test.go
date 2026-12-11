package core

import (
	"strings"
	"testing"

	"github.com/ANetResearch/ANet-Inbox/internal/redact"
)

func TestRequestsAreMasked(t *testing.T) {
	c := newCore(t)
	group(t, c)
	token := "ghp_" + strings.Repeat("Zq9", 12) // made up, assembled at run time
	a, err := c.CreateAsk(AskRequest{Text: "Bash: gh auth login --with-token " + token, Risk: 1, Category: "exec",
		Detail: `{"command":"echo ` + token + ` | gh auth login --with-token"}`})
	if err != nil {
		t.Fatal(err)
	}
	for _, aid := range []string{cardAID, phoneAID, macAID} {
		for _, q := range outbox(t, c, aid) {
			if strings.Contains(string(q.Body), token[4:]) {
				t.Fatalf("the token reached %s: %s", aid, q.Body)
			}
		}
	}
	if rec, _, _ := c.st.Ask(a.Msg.ID); strings.Contains(rec.Msg.Text, token[4:]) || !strings.Contains(rec.Msg.Text, "ghp_"+redact.Mask) {
		t.Fatalf("stored %q", rec.Msg.Text)
	}
	// Writing a file that holds credentials: the content and the preview
	// are withheld, the file name is kept.
	w, _ := c.CreateAsk(AskRequest{Text: "Write .env", Risk: 2, Category: "write",
		Detail: `{"file_path":"/home/u/app/.env","content":"DEBUG=1\nSMTP_PASS=hunter22\n"}`, Preview: "+DEBUG=1\n+SMTP_PASS=hunter22"})
	if strings.Contains(w.Msg.Ask.Detail, "DEBUG") || w.Msg.Ask.Preview != redact.Mask || !strings.Contains(w.Msg.Ask.Detail, ".env") {
		t.Fatalf("secret file %+v", w.Msg.Ask)
	}
	// The agent's texts and results too.
	task, _, _ := c.StartTask(TaskRequest{Thread: "claude:x", App: "claude-code", Title: "Rotate the key", SourceRef: "s"})
	id, _ := c.Say(task.ID, "Set API_KEY="+strings.Repeat("k", 24), nil)
	if m, _ := lastFor(t, c, phoneAID, id); strings.Contains(m.Text, "kkkk") {
		t.Fatalf("text %q", m.Text)
	}
	// The owner may switch it off.
	c.PatchPolicy([]byte(`{"redact": false}`))
	b, _ := c.CreateAsk(AskRequest{Text: "Bash: export TOKEN_X=abcdef123456", Risk: 1})
	if !strings.Contains(b.Msg.Text, "abcdef123456") {
		t.Fatalf("masked with the switch off: %q", b.Msg.Text)
	}
}
