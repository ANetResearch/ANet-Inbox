// Package ring posts ring calls (feature ring, ANet Inbox 0.4.1) to a
// phone's push relay: POST ring.url with the sealed ring body, its collapse
// value and the ring token, over HTTPS.
//
// The call is the only exchange of the Inbox that does not travel through
// the anet daemon. It carries no text: the body is sealed for the phone,
// the collapse value is opaque, and the relay keeps only the hash of the
// token. The client follows no redirect, uses the proxy of the environment
// (HTTPS_PROXY, NO_PROXY), and without a proxy refuses to connect to an
// address that resolves to a loopback, private, link-local, unspecified or
// multicast address. Each attempt has its own timeout of AttemptTimeout.
package ring

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ANetResearch/ANet-Inbox/contract"
)

// AttemptTimeout bounds one ring call, connection included.
const AttemptTimeout = 10 * time.Second

// Kinds of outcome of a ring call (Result.Kind).
const (
	Accepted    = "accepted"     // 202: the relay took the ring
	Refused     = "refused"      // 400 (Reason says why), another 4xx, or a redirect: dropped
	Unknown     = "unknown_ring" // 404 with the reason unknown_ring: the relay does not know the token
	Unsupported = "unsupported"  // 404 or 405 without a JSON reason, or another 2xx: a relay without rings
	RateLimited = "rate_limited" // 429: try again after RetryAfter
	Retry       = "retry"        // 5xx, a network failure or a timeout: try again later
)

// Result is the outcome of one ring call.
type Result struct {
	Kind       string
	Status     int           // the HTTP status; 0 when none came
	Reason     string        // the relay's reason, when it gave one
	RetryAfter time.Duration // RateLimited: the relay's Retry-After (0 when absent)
	Err        error         // Retry: the failure, without the URL
}

// Client posts ring calls.
type Client struct {
	UserAgent string
	direct    *http.Client // no proxy: refuses private addresses
	proxied   *http.Client // through the environment's proxy
	proxy     func(*http.Request) (*url.URL, error)
}

// Options adjust a client; the zero value is the production client.
type Options struct {
	// RootCAs replaces the system's roots (test rigs).
	RootCAs *x509.CertPool
	// AllowPrivate lets a direct connection reach private and loopback
	// addresses (test rigs only).
	AllowPrivate bool
	// Proxy replaces the proxy of the environment.
	Proxy func(*http.Request) (*url.URL, error)
}

// New returns a client for an Inbox of version v.
func New(v string, o Options) *Client {
	proxy := o.Proxy
	if proxy == nil {
		proxy = http.ProxyFromEnvironment
	}
	tlsc := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.RootCAs}
	mk := func(dial func(context.Context, string, string) (net.Conn, error), viaProxy bool) *http.Client {
		tr := &http.Transport{
			DialContext:           dial,
			TLSClientConfig:       tlsc.Clone(),
			TLSHandshakeTimeout:   AttemptTimeout,
			ResponseHeaderTimeout: AttemptTimeout,
			MaxIdleConns:          4,
			IdleConnTimeout:       90 * time.Second,
			ForceAttemptHTTP2:     true,
		}
		if viaProxy {
			tr.Proxy = proxy
		}
		return &http.Client{Transport: tr, Timeout: AttemptTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	d := &net.Dialer{Timeout: AttemptTimeout, KeepAlive: 30 * time.Second}
	plain := d.DialContext
	guarded := (&net.Dialer{Timeout: AttemptTimeout, KeepAlive: 30 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		return CheckAddress(address)
	}}).DialContext
	if o.AllowPrivate {
		guarded = plain
	}
	return &Client{UserAgent: "anet-inbox/" + v, direct: mk(guarded, false), proxied: mk(plain, true), proxy: proxy}
}

// ErrPrivate is the failure of a direct connection to an address that is
// not public.
var ErrPrivate = errors.New("the relay resolves to an address that is not public")

// CheckAddress refuses an address (IP:port, as resolved) that is loopback,
// private, link-local, unspecified or multicast.
func CheckAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return ErrPrivate
	}
	ip = ip.Unmap()
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || thisNetwork.Contains(ip) {
		return ErrPrivate
	}
	return nil
}

var thisNetwork = netip.MustParsePrefix("0.0.0.0/8")

// Post makes one ring call to target (ring.url) and reports its outcome.
func (c *Client) Post(ctx context.Context, target string, call contract.RingCall) Result {
	body, err := json.Marshal(call)
	if err != nil || len(body) > contract.MaxRingCallBytes {
		return Result{Kind: Refused, Reason: contract.RingReasonBadBody}
	}
	ctx, cancel := context.WithTimeout(ctx, AttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return Result{Kind: Refused, Reason: contract.RingReasonBadBody}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.UserAgent)
	hc := c.direct
	if p, err := c.proxy(req); err == nil && p != nil {
		hc = c.proxied
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Result{Kind: Retry, Err: scrub(err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var reply contract.RingCallReply
	jsonReason := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") &&
		json.Unmarshal(raw, &reply) == nil && reply.Reason != ""
	r := Result{Status: resp.StatusCode}
	if jsonReason {
		r.Reason = reply.Reason
	}
	switch s := resp.StatusCode; {
	case s == http.StatusAccepted:
		r.Kind = Accepted
	case s >= 200 && s < 300:
		r.Kind = Unsupported // not a relay's answer to a ring call
	case s == http.StatusTooManyRequests:
		r.Kind, r.RetryAfter = RateLimited, retryAfter(resp.Header.Get("Retry-After"))
	case s == http.StatusNotFound && r.Reason == contract.RingReasonUnknown:
		r.Kind = Unknown
	case s == http.StatusNotFound || s == http.StatusMethodNotAllowed:
		r.Kind = Unsupported
	case s >= 500 || s == http.StatusRequestTimeout:
		r.Kind, r.Err = Retry, fmt.Errorf("the relay answered %d", s)
	default:
		r.Kind = Refused
	}
	return r
}

// scrub names a failure without the URL, which a log must not show.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("timeout")
	case errors.Is(err, ErrPrivate):
		return ErrPrivate
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return errors.New("the relay's name does not resolve")
	}
	var op *net.OpError
	if errors.As(err, &op) {
		if errors.Is(op.Err, ErrPrivate) {
			return ErrPrivate
		}
		return fmt.Errorf("%s: %v", op.Op, op.Err)
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return errors.New("the relay's certificate does not verify")
	}
	return errors.New("the call failed")
}

// retryAfter reads Retry-After: seconds, or an HTTP date.
func retryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}
