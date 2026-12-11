package main

import "testing"

func TestRoutingPatch(t *testing.T) {
	got, err := routingPatch([]string{"quiet.card.on=false", "card_budget.alerting=10", "quiet.card.from=23:00", "redact=null", `agents=[{"thread":"claude:*","approvals":"away"}]`})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"agents":[{"approvals":"away","thread":"claude:*"}],"card_budget":{"alerting":10},"quiet":{"card":{"from":"23:00","on":false}},"redact":null}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if _, err := routingPatch([]string{"novalue"}); err == nil {
		t.Fatal("a pair without = was accepted")
	}
}
