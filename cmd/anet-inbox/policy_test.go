package main

import "testing"

func TestPolicyPatch(t *testing.T) {
	const aid = "bafyrei" + "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	for _, c := range []struct {
		key, value, class, aid, want string
	}{
		{"transcripts", "compact", "", "", `{"transcripts":"compact"}`},
		{"transcripts", "true", "", "", `{"transcripts":"compact"}`},
		{"transcripts", "OFF", "phone", "", `{"classes":{"phone":{"transcripts":"off"}}}`},
		{"transcripts.tool_output", "true", "", aid, `{"devices":{"` + aid + `":{"transcripts_tool_output":true}}}`},
		{"resume", "true", "", aid, `{"devices":{"` + aid + `":{"resume":true}}}`},
		{"prompts", "false", "desktop", "", `{"classes":{"desktop":{"prompts":false}}}`},
		{"sessions", "null", "phone", "", `{"classes":{"phone":{"sessions":null}}}`},
	} {
		got, err := policyPatch(c.key, c.value, c.class, c.aid)
		if err != nil || string(got) != c.want {
			t.Errorf("%s %s %s %s: %s %v, want %s", c.key, c.value, c.class, c.aid, got, err, c.want)
		}
	}
	for _, c := range [][4]string{
		{"transcript", "compact", "", ""},
		{"transcripts", "full", "", ""},
		{"resume", "yes", "", ""},
		{"resume", "true", "watch", ""},
		{"resume", "true", "phone", aid},
	} {
		if _, err := policyPatch(c[0], c[1], c[2], c[3]); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}
