package api

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/authlimit"
)

type throttleCounter struct {
	mu sync.Mutex
	n  map[string]int
}

func (c *throttleCounter) AuthThrottled(surface string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	c.n[surface]++
}

// limitEnv is a server with a throttle that trusts 10.0.0.0/8.
type limitEnv struct {
	*env
	m   *throttleCounter
	mu  sync.Mutex
	now time.Time
}

func newLimitEnv(t *testing.T) *limitEnv {
	t.Helper()
	e := &limitEnv{m: &throttleCounter{}, now: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)}
	e.env = newEnv(t, func(o *Options) {
		o.MCP = (&stubMCP{}).factory
		o.Sessions, o.SessionCookie, o.PublicOrigin = newFakeSessions(), testSessionCookie, testOrigin
		o.AuthLimit = authlimit.New(authlimit.Options{
			Proxies: authlimit.Proxies{netip.MustParsePrefix("10.0.0.0/8")}, Metrics: e.m,
			Logger: slog.New(slog.NewJSONHandler(t.Output(), nil)),
			Now: func() time.Time {
				e.mu.Lock()
				defer e.mu.Unlock()
				return e.now
			},
		})
	})
	return e
}

func (e *limitEnv) from(peer, method, path string, hdr ...string) result {
	e.t.Helper()
	var body *strings.Reader
	if method == http.MethodPost {
		body = strings.NewReader(rpcBody)
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, path, body)
	r.RemoteAddr = peer
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Add(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, r)
	return result{Status: rec.Code, Header: rec.Header(), Body: rec.Body.Bytes()}
}

const (
	badBearer = "Bearer not-a-known-token-000000000000" //nolint:gosec // not a credential: a token no test accepts
	peerA     = "203.0.113.5:4000"
)

func (e *limitEnv) exhaust(peer string, hdr ...string) {
	e.t.Helper()
	for i := range authlimit.MaxFailures {
		if r := e.from(peer, "GET", "/v1/watches", hdr...); r.Status != http.StatusUnauthorized {
			e.t.Fatalf("failure %d: %d %s", i+1, r.Status, r.Body)
		}
	}
}

// ADR 0047: after 20 failures in a minute, further failures of the client get
// 429 with Retry-After, on /v1 and /mcp and for every kind of refused
// credential; valid credentials and requests without credentials do not.
func TestAuthThrottle(t *testing.T) {
	e := newLimitEnv(t)
	e.exhaust(peerA, "Authorization", badBearer)
	for name, tc := range map[string]struct {
		method, path string
		hdr          []string
	}{
		"unknown token":     {"GET", "/v1/watches", []string{"Authorization", badBearer}},
		"malformed header":  {"GET", "/v1/watches", []string{"Authorization", "Basic dXNlcjpwYXNz"}},
		"unknown session":   {"GET", "/v1/me", []string{"Cookie", testSessionCookie + "=angs_nope"}},
		"unknown operation": {"GET", "/v1/nothing", []string{"Authorization", badBearer}},
		"mcp":               {"POST", MCPPath, []string{"Authorization", badBearer}},
	} {
		r := e.from(peerA, tc.method, tc.path, tc.hdr...)
		if r.Status != http.StatusTooManyRequests || r.problemType(t) != SlugTooManyFailedAuth || r.Header.Get("Retry-After") != "60" {
			t.Errorf("%s: %d %v %s", name, r.Status, r.Header, r.Body)
		}
	}
	if e.m.n[authlimit.SurfaceAPI] != 4 || e.m.n[authlimit.SurfaceMCP] != 1 {
		t.Error(e.m.n)
	}

	// Valid credentials from the same address are never refused.
	for range 2 * authlimit.MaxFailures {
		if r := e.from(peerA, "GET", "/v1/watches", "Authorization", "Bearer "+tokRead); r.Status != http.StatusOK {
			t.Fatalf("valid token: %d %s", r.Status, r.Body)
		}
	}
	if r := e.from(peerA, "GET", "/v1/me", "Cookie", testSessionCookie+"="+sessRead); r.Status != http.StatusOK {
		t.Errorf("valid session: %d %s", r.Status, r.Body)
	}
	if r := e.from(peerA, "POST", MCPPath, "Authorization", "Bearer "+tokRead); r.Status != http.StatusOK {
		t.Errorf("valid token on /mcp: %d %s", r.Status, r.Body)
	}
	// A valid token does not reset the count.
	if r := e.from(peerA, "GET", "/v1/watches", "Authorization", badBearer); r.Status != http.StatusTooManyRequests {
		t.Errorf("after a valid token: %d", r.Status)
	}
	// No credentials: the ordinary 401.
	if r := e.from(peerA, "GET", "/v1/me"); r.Status != http.StatusUnauthorized || r.Header.Get("WWW-Authenticate") != `Bearer realm="angelia"` {
		t.Errorf("no credentials: %d %v", r.Status, r.Header)
	}

	// The window ends.
	e.mu.Lock()
	e.now = e.now.Add(authlimit.Window)
	e.mu.Unlock()
	e.exhaust(peerA, "Authorization", badBearer)
}

// Requests without credentials are not counted.
func TestAuthThrottleIgnoresAnonymous(t *testing.T) {
	e := newLimitEnv(t)
	for range 2 {
		e.exhaust(peerA)
	}
	if r := e.from(peerA, "GET", "/v1/watches", "Authorization", badBearer); r.Status != http.StatusUnauthorized {
		t.Fatalf("throttled by anonymous requests: %d", r.Status)
	}
}

// Clients behind a trusted proxy are told apart; a client that is not behind
// one cannot escape its count by sending the header.
func TestAuthThrottleClientAddress(t *testing.T) {
	e := newLimitEnv(t)
	bad := func(peer, xff string) int {
		return e.from(peer, "GET", "/v1/watches", "Authorization", badBearer, "X-Forwarded-For", xff).Status
	}
	e.exhaust("10.0.0.1:1", "Authorization", badBearer, "X-Forwarded-For", "198.51.100.1")
	if s := bad("10.0.0.2:1", "192.0.2.99, 198.51.100.1"); s != http.StatusTooManyRequests {
		t.Errorf("same client, through another proxy: %d", s)
	}
	if s := bad("10.0.0.1:1", "198.51.100.2"); s != http.StatusUnauthorized {
		t.Errorf("another client of the proxy: %d", s)
	}
	e.exhaust(peerA, "Authorization", badBearer)
	if s := bad(peerA, "198.51.100.3"); s != http.StatusTooManyRequests {
		t.Errorf("spoofed header from an untrusted peer: %d", s)
	}
}

// A CSRF refusal and a failure of the token store are no failed
// authentications.
func TestAuthThrottleNotCounted(t *testing.T) {
	e := newLimitEnv(t)
	for range authlimit.MaxFailures + 1 {
		if r := e.from(peerA, "DELETE", "/v1/watches/x", "Cookie", testSessionCookie+"="+sessMe); r.Status != http.StatusForbidden || r.problemType(t) != SlugCSRF {
			t.Fatalf("CSRF: %d %s", r.Status, r.Body)
		}
	}
	auth := e.srv.opts.Auth
	e.srv.opts.Auth = failingAuth{}
	for range authlimit.MaxFailures + 1 {
		if r := e.from(peerA, "GET", "/v1/watches", "Authorization", badBearer); r.Status != http.StatusInternalServerError {
			t.Fatalf("store error: %d %s", r.Status, r.Body)
		}
	}
	e.srv.opts.Auth = auth
	e.exhaust(peerA, "Authorization", badBearer) // all 20 are still 401
}
