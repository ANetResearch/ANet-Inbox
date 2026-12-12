package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The requester's view of a completed capability call, as anet 0.3.9 returns
// it from GetTask: the provider's answer is the data part itself.
const requesterView = `{
  "id": "ix_c396a2e8ec66b775b2e8acaf907b33a8",
  "artifacts": [{"artifactId": "anet.result", "name": "message.send/1",
    "parts": [{"data": {"id": "n-xa7trslj3rfakzlx", "state": "delivered"}, "mediaType": "application/json"}]}],
  "metadata": {"anet.delivery": "confirmed", "anet.receipt_verified": "verified", "anet.skill": "message.send/1"},
  "status": {"state": "TASK_STATE_COMPLETED", "timestamp": "2026-12-09T06:51:04.027Z"}
}`

// A deliverable seen with evidence carries the answer as text.
const evidenceView = `{
  "id": "ix_1",
  "artifacts": [{"parts": [{"data": {"status": "OK", "evidence": {"observed_state": "{\"id\":\"a-1\",\"state\":\"delivered\",\"accepted\":true}"}}}]}],
  "status": {"state": "TASK_STATE_COMPLETED"}
}`

func TestParseResult(t *testing.T) {
	for name, tc := range map[string]struct {
		raw, id, state string
	}{
		"requester": {requesterView, "n-xa7trslj3rfakzlx", "delivered"},
		"evidence":  {evidenceView, "a-1", "delivered"},
	} {
		task, err := parseResult(json.RawMessage(tc.raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if task.State != "completed" || !task.Terminal() {
			t.Errorf("%s: state %q", name, task.State)
		}
		var ack struct{ ID, State string }
		if err := json.Unmarshal(task.Observed, &ack); err != nil || ack.ID != tc.id || ack.State != tc.state {
			t.Errorf("%s: observed %s", name, task.Observed)
		}
	}
}

// ANet Local writes only the node in ~/.anet: an Inbox on a node elsewhere
// declares its capabilities itself.
func TestForeignWriterOnlyForTheDefaultNode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if got := ForeignWriter(filepath.Join(home, ".anet")); got != "" {
		t.Fatalf("without ANet Local: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(home, "Library", "Application Support", "ANetLocal"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ForeignWriter(filepath.Join(home, ".anet")); got != "ANet Local" {
		t.Fatalf("default node: %q", got)
	}
	if got := ForeignWriter(filepath.Join(home, "test-node")); got != "" {
		t.Fatalf("another node: %q", got)
	}
}
