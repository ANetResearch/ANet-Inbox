package contract

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQuerySince(t *testing.T) {
	var q Query
	if err := json.Unmarshal([]byte(`{"op":"sync","since":42}`), &q); err != nil || q.Since != 42 || q.Cursor != nil {
		t.Fatalf("number %+v %v", q, err)
	}
	q = Query{}
	if err := json.Unmarshal([]byte(`{"op":"transcript","session":"s-k3m7q2xw7d4ha5ze","since":{"epoch":"eabc","rev":17},"wait_s":15}`), &q); err != nil ||
		q.Cursor == nil || q.Cursor.Epoch != "eabc" || q.Cursor.Rev != 17 || q.Since != 0 || q.WaitS != 15 || q.Session != "s-k3m7q2xw7d4ha5ze" {
		t.Fatalf("cursor %+v %v", q, err)
	}
	b, _ := json.Marshal(q)
	if !strings.Contains(string(b), `"since":{"epoch":"eabc","rev":17}`) {
		t.Fatalf("marshalled %s", b)
	}
	var back Query
	if err := json.Unmarshal(b, &back); err != nil || back.Cursor == nil || back.Cursor.Rev != 17 {
		t.Fatalf("round trip %+v %v", back, err)
	}
	b, _ = json.Marshal(Query{Op: "sync", Since: 5})
	if !strings.Contains(string(b), `"since":5`) {
		t.Fatalf("number marshalled %s", b)
	}
	if err := json.Unmarshal([]byte(`{"op":"transcript","since":"x"}`), &q); err == nil {
		t.Fatal("a string since was accepted")
	}
	if err := json.Unmarshal([]byte(`{"op":"presence","visible":false,"focus":"t-1","at":1796800000}`), &q); err != nil || q.Visible == nil || *q.Visible || q.Focus != "t-1" {
		t.Fatalf("presence %+v %v", q, err)
	}
}

func TestValidRef(t *testing.T) {
	aid := "bafyrei" + strings.Repeat("a", 52)
	for s, want := range map[string]bool{
		aid + "/s-k3m7q2xw7d4ha5ze":   true,
		"s-k3m7q2xw7d4ha5ze":          false,
		aid + "/":                     false,
		"nope/s-k3m7q2xw7d4ha5ze":     false,
		aid + "/s-k3m7q2xw7d4ha5ze/x": false,
	} {
		if ValidRef(s) != want {
			t.Errorf("%q: %v", s, !want)
		}
	}
}

func TestShapeTaskParameters(t *testing.T) {
	yes := true
	m := Message{ID: "m-1", Kind: KindStatus, At: 1, ReplyTo: "t-1", Status: &Status{State: "running"},
		Task: &Task{Title: "x", Project: "p", Role: "r", Brief: "b", Notify: &yes, Parent: "t-0", ParentTitle: "Parent"}}
	r := Receiver{Kind: DevicePhone, Contract: "1.3", Features: []string{FeatStatus, FeatTask, FeatSubtasks}, Limits: DefaultLimits(DevicePhone)}
	out, ok := Shape(m, r, TextsFor("en"))
	if !ok || out.Task.Project != "" || out.Task.Brief != "" || out.Task.Notify != nil || out.Task.Parent != "t-0" || out.Task.ParentTitle != "Parent" {
		t.Fatalf("1.3 %+v", out.Task)
	}
	r.Contract = "1.2"
	if out, _ := Shape(m, r, TextsFor("en")); out.Task.Parent != "" || out.Task.ParentTitle != "" {
		t.Fatalf("1.2 %+v", out.Task)
	}
	// A task message keeps its parameters: it is sent to an Inbox.
	d := Message{ID: "d-1", Kind: KindTask, At: 1, Text: "x", Task: &Task{Op: OpDelegate, Brief: "b", Project: "p"}}
	if out, _ := Shape(d, r, TextsFor("en")); out.Task.Brief != "b" || out.Task.Project != "p" {
		t.Fatalf("task %+v", out.Task)
	}
}
