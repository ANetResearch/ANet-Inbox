package contract

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

var lowerB32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// NewID returns prefix followed by 16 base32 characters (80 random bits):
// m- message, n- notice, t- task, a- ask, r- result, c- close.
func NewID(prefix string) string {
	var b [10]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + lowerB32.EncodeToString(b[:])
}

// NewPairCode returns a one-time pairing code: 10 base32 characters, 50
// random bits, written in upper case.
func NewPairCode() string {
	var b [7]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return strings.ToUpper(lowerB32.EncodeToString(b[:]))[:10]
}

// NormalizeCode removes spaces and dashes and folds to upper case, so a code
// can be typed in groups.
func NormalizeCode(code string) string {
	code = strings.ToUpper(code)
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, code)
}

// PairProof is the proof a device sends to inbox.pair/1: HMAC-SHA256 keyed
// with the pairing code over "anet-inbox-pair/1" 0x00 device AID 0x00
// Inbox AID, in base64url without padding. The code never travels.
func PairProof(code, deviceAID, inboxAID string) string {
	mac := hmac.New(sha256.New, []byte(NormalizeCode(code)))
	mac.Write([]byte("anet-inbox-pair/1"))
	mac.Write([]byte{0})
	mac.Write([]byte(deviceAID))
	mac.Write([]byte{0})
	mac.Write([]byte(inboxAID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// CheckPairProof compares a received proof in constant time.
func CheckPairProof(proof, code, deviceAID, inboxAID string) bool {
	return hmac.Equal([]byte(proof), []byte(PairProof(code, deviceAID, inboxAID)))
}

// PairText is what an Inbox shows for pairing, as text and as a QR code:
//
//	anet-inbox:1;aid=<Inbox AID>;code=<code>;name=<name>;exp=<Unix seconds>
type PairText struct {
	AID  string
	Code string
	Name string
	Exp  int64
}

func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == ';' || r == '=' || r < 0x20 {
			return ' '
		}
		return r
	}, s)
	return Clip(strings.TrimSpace(s), MaxNameBytes)
}

func (p PairText) String() string {
	return fmt.Sprintf("anet-inbox:1;aid=%s;code=%s;name=%s;exp=%d", p.AID, p.Code, cleanName(p.Name), p.Exp)
}

// ParsePairText reads a pairing text.
func ParsePairText(s string) (PairText, error) {
	s = strings.TrimSpace(s)
	rest, ok := strings.CutPrefix(s, "anet-inbox:1;")
	if !ok {
		return PairText{}, fmt.Errorf("not an ANet Inbox pairing text")
	}
	var p PairText
	for _, field := range strings.Split(rest, ";") {
		k, v, _ := strings.Cut(field, "=")
		switch k {
		case "aid":
			p.AID = v
		case "code":
			p.Code = NormalizeCode(v)
		case "name":
			p.Name = v
		case "exp":
			p.Exp, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if !strings.HasPrefix(p.AID, "b") || len(p.AID) < 40 || len(p.Code) != 10 {
		return PairText{}, fmt.Errorf("pairing text without a valid aid or code")
	}
	return p, nil
}
