package webauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/angelia-dev/angelia/internal/authlimit"
)

// ADR 0047: a client that failed too often gets the usual failure page with
// status 429; a sign-in that succeeds is never refused.
func TestCallbackThrottle(t *testing.T) {
	e := newHandlerEnv(t, testUI())
	e.h.limit = authlimit.New(authlimit.Options{Now: e.c.Now})
	run := func(query string) result {
		t.Helper()
		oc, state := e.login(t)
		return e.callback(query+"&state="+state, oc)
	}
	// Neither state nor code: refused as usual, not counted. Nor are a
	// cancelled sign-in, a provider's error and a user without access.
	for range authlimit.MaxFailures + 1 {
		if resp := e.callback("", nil); resp.StatusCode != http.StatusBadRequest {
			t.Fatal(resp.Status)
		}
		if resp := run("error=access_denied"); resp.StatusCode != http.StatusBadRequest {
			t.Fatal(resp.Status)
		}
		if resp := run("error=server_error"); resp.StatusCode != http.StatusBadGateway {
			t.Fatal(resp.Status)
		}
	}
	e.p.id = Identity{Provider: GitHubName, Subject: "77", Login: "eve"}
	for range authlimit.MaxFailures + 1 {
		if resp := run("code=good"); resp.StatusCode != http.StatusForbidden {
			t.Fatal(resp.Status)
		}
	}
	e.p.id = alice
	// Nor is an outage of the provider, or a cancelled request.
	for _, outage := range []error{&ProviderError{msg: "HTTP 503"}, context.DeadlineExceeded, context.Canceled} {
		e.p.err = outage
		for range authlimit.MaxFailures + 1 {
			if resp := run("code=good"); resp.StatusCode != http.StatusBadGateway || resp.Header.Get("Retry-After") != "" {
				t.Fatal(outage, resp.Status)
			}
		}
	}
	e.p.err = nil

	for i := range authlimit.MaxFailures {
		if resp := e.callback("code=good&state=guess", nil); resp.StatusCode != http.StatusBadRequest {
			t.Fatal(i, resp.Status)
		}
	}
	for name, tc := range map[string]struct {
		resp result
		text string
	}{
		"bad state": {e.callback("code=good&state=guess", nil), "The sign-in expired"},
		"no code":   {run("code="), "The sign-in expired"},
		"bad code":  {run("code=bad"), "could not confirm who you are"},
	} {
		if tc.resp.StatusCode != http.StatusTooManyRequests || tc.resp.Header.Get("Retry-After") != "60" ||
			!strings.Contains(tc.resp.Body, tc.text) || !strings.HasPrefix(tc.resp.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%s: %s %v %s", name, tc.resp.Status, tc.resp.Header, tc.resp.Body)
		}
	}
	if resp := run("code=good"); resp.StatusCode != http.StatusSeeOther || cookieOf(resp, SessionCookie) == nil {
		t.Fatalf("a valid sign-in is refused: %s", resp.Status)
	}
	// Another client.
	r := httptest.NewRequest(http.MethodGet, "/ui/auth/callback/github?code=x&state=y", nil)
	r.RemoteAddr = "203.0.113.9:1"
	if resp := e.do(r); resp.StatusCode != http.StatusBadRequest {
		t.Fatal(resp.Status)
	}
	e.c.Add(time.Minute)
	if resp := e.callback("code=good&state=guess", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatal(resp.Status)
	}
}

// Only a refused code or ID token is a failed authentication: an outage of
// the provider at any step, or a misconfigured client, is not.
func TestGitHubOutageIsNotRefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		set     func(f *fakeGitHub)
		code    string
		refused bool
	}{
		"bad code":         {func(*fakeGitHub) {}, "wrong", true},
		"token 503":        {func(f *fakeGitHub) { f.tokenStatus = http.StatusServiceUnavailable }, "wrong", false},
		"token not JSON":   {func(f *fakeGitHub) { f.tokenBody = "<html>" }, fakeCode, false},
		"misconfigured":    {func(f *fakeGitHub) { f.tokenBody = `{"error":"incorrect_client_credentials"}` }, fakeCode, false},
		"user lookup 503":  {func(f *fakeGitHub) { f.userStatus = http.StatusServiceUnavailable }, fakeCode, false},
		"connection fails": {func(f *fakeGitHub) { f.srv.Close() }, fakeCode, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeGitHub(t)
			p := f.provider(t)
			tc.set(f)
			_, err := p.Exchange(t.Context(), tc.code, strings.Repeat("v", 43), "")
			if err == nil || refusedCredential(err) != tc.refused {
				t.Fatalf("refused = %v: %v", refusedCredential(err), err)
			}
		})
	}
}

func TestOIDCOutageIsNotRefusal(t *testing.T) {
	jwks := func(status int) func(*testIssuer) {
		return func(is *testIssuer) { is.jwksStatus = status }
	}
	for name, tc := range map[string]struct {
		set     func(is *testIssuer)
		refused bool
	}{
		"code refused":   {func(is *testIssuer) { is.tokenStatus = http.StatusBadRequest }, true},
		"token 503":      {func(is *testIssuer) { is.tokenStatus = http.StatusServiceUnavailable }, false},
		"no ID token":    {func(is *testIssuer) { is.noIDToken = true }, false},
		"wrong nonce":    {func(is *testIssuer) { is.claims = func(c map[string]any) { c["nonce"] = "x" } }, true},
		"wrong audience": {func(is *testIssuer) { is.claims = func(c map[string]any) { c["aud"] = "x" } }, true},
		"not a JWT":      {func(is *testIssuer) { is.sign = func([]byte) string { return "garbage" } }, true},
		"keys 503":       {jwks(http.StatusServiceUnavailable), false},
		"keys not JSON":  {jwks(http.StatusOK), false},
	} {
		t.Run(name, func(t *testing.T) {
			is := newTestIssuer(t, jose.RS256)
			tc.set(is)
			_, err := is.signIn(t, is.provider(t, "kc"))
			if err == nil || refusedCredential(err) != tc.refused {
				t.Fatalf("refused = %v: %v", refusedCredential(err), err)
			}
		})
	}
	// The discovery fails at the callback (the instance restarted since).
	is := newTestIssuer(t, jose.RS256)
	p := is.provider(t, "kc")
	is.srv.Close()
	if _, err := p.Exchange(t.Context(), "c", "v", "n"); err == nil || refusedCredential(err) {
		t.Fatalf("discovery: %v", err)
	}
}
