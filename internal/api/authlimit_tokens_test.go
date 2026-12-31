package api_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/api"
	"github.com/angelia-dev/angelia/internal/apitoken"
	"github.com/angelia-dev/angelia/internal/authlimit"
)

// On real API tokens: the 429 is the same for every reason of refusal (ADR
// 0030 T10), and the event stream still opens with a valid token while its
// address is throttled.
func TestAuthThrottleRealTokens(t *testing.T) {
	e := newTokEnv(t, func(o *api.Options) {
		o.AuthLimit = authlimit.New(authlimit.Options{Now: o.Now})
	})
	ts := httptest.NewServer(e.srv)
	t.Cleanup(ts.Close)
	get := func(tok string) (int, http.Header, []byte) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/v1/watches", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		resp.Header.Del("Date")
		return resp.StatusCode, resp.Header, b.Bytes()
	}
	_, unknown := apitoken.Generate(e.clock.now())
	revokedID, revoked := e.store("old", "admin", nil)
	if _, err := e.st.RevokeAPIToken(context.Background(), revokedID, e.clock.now(), "local"); err != nil {
		t.Fatal(err)
	}
	past := e.clock.now().Add(-time.Second)
	_, expired := e.store("expired", "admin", &past)

	for range authlimit.MaxFailures {
		if s, _, b := get(unknown); s != http.StatusUnauthorized {
			t.Fatalf("%d %s", s, b)
		}
	}
	_, wantHeader, wantBody := get(unknown)
	for name, tok := range map[string]string{"unknown": unknown, "revoked": revoked, "expired": expired, "malformed": "nope"} {
		s, h, b := get(tok)
		if s != http.StatusTooManyRequests || !bytes.Equal(b, wantBody) || len(h) != len(wantHeader) || h.Get("Retry-After") != "60" {
			t.Errorf("%s: %d %v %s", name, s, h, b)
		}
	}
	if l, closed := openSSE(t, ts.URL+"/v1/events/stream", e.tokens[api.ScopeRead]).next(); closed || l != "retry: 5000" {
		t.Errorf("stream with a valid token: %q %v", l, closed)
	}
}
