package webauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
