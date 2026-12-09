package contract

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func load(t *testing.T, name string, into any) {
	t.Helper()
	b, err := os.ReadFile("vectors/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestValidateVectors(t *testing.T) {
	var v struct {
		Cases []struct {
			Name    string  `json:"name"`
			Valid   bool    `json:"valid"`
			Code    string  `json:"code"`
			Message Message `json:"message"`
		} `json:"cases"`
	}
	load(t, "validate.json", &v)
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range v.Cases {
		err := Validate(&c.Message)
		if c.Valid && err != nil {
			t.Errorf("%s: refused: %v", c.Name, err)
		}
		if !c.Valid {
			var e *Error
			if !errors.As(err, &e) {
				t.Errorf("%s: accepted, want %s", c.Name, c.Code)
			} else if e.Code != c.Code {
				t.Errorf("%s: code %s, want %s", c.Name, e.Code, c.Code)
			}
		}
	}
}

func TestFitVectors(t *testing.T) {
	var v struct {
		Cases []struct {
			Name    string  `json:"name"`
			Device  string  `json:"device"`
			Message Message `json:"message"`
			Expect  Message `json:"expect"`
		} `json:"cases"`
	}
	load(t, "fit.json", &v)
	for _, c := range v.Cases {
		got := Fit(c.Message, DefaultLimits(c.Device))
		if !reflect.DeepEqual(got, c.Expect) {
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(c.Expect)
			t.Errorf("%s:\n got  %s\n want %s", c.Name, g, w)
		}
	}
}

func TestClip(t *testing.T) {
	for _, s := range []string{"", "abc", strings.Repeat("中", 100), strings.Repeat("a", 300), "ab中文" + strings.Repeat("é", 200)} {
		for max := 0; max < 260; max += 7 {
			c := Clip(s, max)
			if len(c) > max || !utf8.ValidString(c) {
				t.Fatalf("Clip(%q…, %d) = %d bytes, valid=%v", s[:min(len(s), 8)], max, len(c), utf8.ValidString(c))
			}
			if len(s) <= max && c != s {
				t.Fatalf("Clip changed a string that fits")
			}
		}
	}
}

func TestPair(t *testing.T) {
	code := NewPairCode()
	if len(code) != 10 {
		t.Fatalf("code %q", code)
	}
	p := PairText{AID: "bafyreiexampleexampleexampleexampleexampleexampleexample", Code: code, Name: "dev;box=1", Exp: 1796800000}
	q, err := ParsePairText(p.String())
	if err != nil || q.AID != p.AID || q.Code != code || q.Exp != p.Exp || strings.ContainsAny(q.Name, ";=") {
		t.Fatalf("round trip: %+v %v", q, err)
	}
	proof := PairProof(strings.ToLower(code[:5])+"-"+code[5:], "bdevice", p.AID)
	if !CheckPairProof(proof, code, "bdevice", p.AID) {
		t.Fatal("proof with a typed code does not verify")
	}
	if CheckPairProof(proof, code, "bother", p.AID) {
		t.Fatal("proof verifies for another device")
	}
	if id := NewID("a-"); len(id) != 18 || !ValidToken(id, MaxIDLen) {
		t.Fatalf("id %q", id)
	}
}
