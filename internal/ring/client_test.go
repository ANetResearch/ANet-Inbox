package ring

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

func testCall(t *testing.T) contract.RingCall {
	t.Helper()
	var s [32]byte
	s[0] = 7
	seal, col, token := contract.DeriveRing(s)
	collapse := contract.RingCollapse(col, "r-k3m5n7p2q4r6s8t2")
	sealed, err := contract.SealRing(seal, collapse, []byte(`{"v":1}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	return contract.NewRingCall(token, sealed, collapse)
}

// relay is a TLS server and a client that trusts it and may reach it on
// the loopback address.
func relay(t *testing.T, h http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	noProxy := func(*http.Request) (*url.URL, error) { return nil, nil }
	return srv, New("0.4.1", Options{RootCAs: pool, AllowPrivate: true, Proxy: noProxy})
}

func TestPostOutcomes(t *testing.T) {
	call := testCall(t)
	cases := []struct {
		name   string
		status int
		ctype  string
		body   string
		header map[string]string
		kind   string
		reason string
		after  time.Duration
	}{
		{"accepted", 202, "application/json", `{"ok":true}`, nil, Accepted, "", 0},
		{"bad body", 400, "application/json", `{"reason":"bad_body"}`, nil, Refused, "bad_body", 0},
		{"bad token", 400, "application/json", `{"reason":"bad_token"}`, nil, Refused, "bad_token", 0},
		{"unknown", 404, "application/json; charset=utf-8", `{"reason":"unknown_ring"}`, nil, Unknown, "unknown_ring", 0},
		{"404 without a reason", 404, "text/plain", `404 page not found`, nil, Unsupported, "", 0},
		{"404 html", 404, "text/html", `{"reason":"unknown_ring"}`, nil, Unsupported, "", 0},
		{"405", 405, "", ``, nil, Unsupported, "", 0},
		{"200 is not a relay's answer", 200, "text/html", `<html>`, nil, Unsupported, "", 0},
		{"rate limited", 429, "application/json", `{"reason":"rate_limited"}`, map[string]string{"Retry-After": "12"}, RateLimited, "rate_limited", 12 * time.Second},
		{"rate limited without a time", 429, "application/json", `{"reason":"rate_limited"}`, nil, RateLimited, "rate_limited", 0},
		{"server error", 503, "text/plain", `busy`, nil, Retry, "", 0},
		// anet-push 0.3.0 answers with a description beside the reason.
		{"APNs refused", 400, "application/json", `{"error":"APNs refused the push; trying again cannot help","reason":"apns_refused"}`, nil, Refused, "apns_refused", 0},
		{"APNs failed", 502, "application/json", `{"error":"APNs did not take the push; try again","reason":"apns_failed"}`, nil, Retry, "apns_failed", 0},
		{"forbidden", 403, "text/plain", `no`, nil, Refused, "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got contract.RingCall
			var ua, ct string
			srv, cl := relay(t, func(w http.ResponseWriter, r *http.Request) {
				ua, ct = r.Header.Get("User-Agent"), r.Header.Get("Content-Type")
				if r.Method != http.MethodPost || r.URL.Path != contract.RingPath {
					w.WriteHeader(500)
					return
				}
				b, _ := io.ReadAll(r.Body)
				dec := json.NewDecoder(strings.NewReader(string(b)))
				dec.DisallowUnknownFields()
				if err := dec.Decode(&got); err != nil || len(b) > contract.MaxRingCallBytes {
					w.WriteHeader(500)
					return
				}
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				if tc.ctype != "" {
					w.Header().Set("Content-Type", tc.ctype)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			res := cl.Post(t.Context(), srv.URL+contract.RingPath, call)
			if res.Kind != tc.kind || res.Reason != tc.reason || res.RetryAfter != tc.after || res.Status != tc.status {
				t.Fatalf("%+v", res)
			}
			if got != call || ua != "anet-inbox/0.4.1" || ct != "application/json" {
				t.Fatalf("call %+v ua %q ct %q", got, ua, ct)
			}
		})
	}
}

func TestNoRedirects(t *testing.T) {
	var followed atomic.Bool
	srv, cl := relay(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Store(true)
			w.WriteHeader(202)
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	})
	res := cl.Post(t.Context(), srv.URL+contract.RingPath, testCall(t))
	if res.Kind != Refused || res.Status != 307 || followed.Load() {
		t.Fatalf("%+v followed %v", res, followed.Load())
	}
}

func TestTimeout(t *testing.T) {
	block := make(chan struct{})
	srv, cl := relay(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	defer close(block)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := cl.Post(ctx, srv.URL+contract.RingPath, testCall(t))
	if res.Kind != Retry || res.Err == nil || res.Err.Error() != "timeout" || time.Since(start) > 5*time.Second {
		t.Fatalf("%+v", res)
	}
}

func TestPrivateAddressRefused(t *testing.T) {
	var hit atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true); w.WriteHeader(202) }))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	noProxy := func(*http.Request) (*url.URL, error) { return nil, nil }
	cl := New("0.4.1", Options{RootCAs: pool, Proxy: noProxy})
	for _, target := range []string{srv.URL + contract.RingPath, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) + contract.RingPath} {
		res := cl.Post(t.Context(), target, testCall(t))
		if res.Kind != Retry || !errors.Is(res.Err, ErrPrivate) || hit.Load() {
			t.Fatalf("%s: %+v", target, res)
		}
		if strings.Contains(res.Err.Error(), "127.0.0.1") || strings.Contains(res.Err.Error(), contract.RingPath) {
			t.Fatalf("the failure names the address: %v", res.Err)
		}
	}
	for _, a := range []string{"127.0.0.1:443", "10.1.2.3:443", "172.16.0.1:443", "192.168.1.1:443", "169.254.1.1:443", "0.0.0.0:443", "0.1.2.3:443",
		"224.0.0.1:443", "[::1]:443", "[fe80::1]:443", "[fc00::1]:443", "[::]:443", "[ff02::1]:443", "[::ffff:127.0.0.1]:443"} {
		if CheckAddress(a) == nil {
			t.Errorf("%s allowed", a)
		}
	}
	for _, a := range []string{"203.0.113.7:443", "[2001:db8::1]:443", "8.8.8.8:443"} {
		if err := CheckAddress(a); err != nil {
			t.Errorf("%s refused", a)
		}
	}
}

func TestThroughAProxy(t *testing.T) {
	// A proxy on the loopback address is allowed: the check applies to
	// direct connections only. The proxy here refuses the CONNECT, which
	// shows that the call went to it.
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			connects.Add(1)
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	pu, _ := url.Parse(proxy.URL)
	cl := New("0.4.1", Options{Proxy: func(*http.Request) (*url.URL, error) { return pu, nil }})
	res := cl.Post(t.Context(), "https://relay.example.net/push/v1/ring", testCall(t))
	if connects.Load() != 1 || res.Kind != Retry {
		t.Fatalf("%+v connects %d", res, connects.Load())
	}
}

func TestRetryAfter(t *testing.T) {
	if retryAfter("7") != 7*time.Second || retryAfter("") != 0 || retryAfter("soon") != 0 {
		t.Fatal("seconds")
	}
	if d := retryAfter(time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)); d < 80*time.Second || d > 91*time.Second {
		t.Fatalf("date %v", d)
	}
}

func TestOldTLSRefused(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) }))
	srv.TLS = &tls.Config{MaxVersion: tls.VersionTLS11}
	srv.StartTLS()
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	cl := New("0.4.1", Options{RootCAs: pool, AllowPrivate: true, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }})
	if res := cl.Post(t.Context(), srv.URL+contract.RingPath, testCall(t)); res.Kind != Retry {
		t.Fatalf("TLS 1.1 accepted: %+v", res)
	}
}
