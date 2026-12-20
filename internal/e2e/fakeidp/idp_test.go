package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/secrets"
	"github.com/angelia-dev/angelia/internal/webauth"
)

const (
	testClient   = "angelia-e2e"
	testSecret   = "e2e-secret-0123456789"
	testRedirect = "http://127.0.0.1:18080/ui/auth/callback/e2e"
)

var testUser = User{Subject: "e2e-admin", Email: "e2e@example.com", Name: "E2E", Username: "e2e"}

func startProvider(t *testing.T) (*Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	prov, err := New(srv.URL, testClient, testSecret, testRedirect, testUser)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = prov.Handler()
	return prov, srv
}

func noRedirect(c *http.Client) *http.Client {
	cp := *c
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

func challenge(v string) string {
	s := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(s[:])
}

// authorizeCode follows the authorization URL and returns the code of the redirect.
func authorizeCode(t *testing.T, c *http.Client, authURL, state string) string {
	t.Helper()
	resp, err := noRedirect(c).Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize: status %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), testRedirect+"?") || loc.Query().Get("state") != state {
		t.Fatalf("authorize: Location %q", resp.Header.Get("Location"))
	}
	return loc.Query().Get("code")
}

// TestAngeliaSignsIn runs angelia's own OIDC client against the provider.
func TestAngeliaSignsIn(t *testing.T) {
	_, srv := startProvider(t)
	p, err := webauth.NewOIDC(webauth.OIDCConfig{
		Name: "e2e", Issuer: srv.URL, ClientID: testClient, ClientSecret: secrets.NewValueString(testSecret),
		RedirectURL: testRedirect, Scopes: config.DefaultOIDCScopes, Algs: []string{"RS256"}, HTTP: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	verifier, state, nonce := randomString()+randomString(), randomString(), randomString()
	authURL, err := p.AuthCodeURL(t.Context(), state, challenge(verifier), nonce)
	if err != nil {
		t.Fatal(err)
	}
	code := authorizeCode(t, srv.Client(), authURL, state)
	id, err := p.Exchange(t.Context(), code, verifier, nonce)
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != testUser.Subject || id.Login != testUser.Username || id.Email != testUser.Email || !id.EmailVerified {
		t.Fatalf("identity %+v", id)
	}
	// A code is used once.
	if _, err := p.Exchange(t.Context(), code, verifier, nonce); err == nil {
		t.Fatal("a code was accepted twice")
	}
}

func TestAuthorizeRefused(t *testing.T) {
	_, srv := startProvider(t)
	ok := url.Values{
		"client_id": {testClient}, "redirect_uri": {testRedirect}, "response_type": {"code"},
		"code_challenge_method": {"S256"}, "code_challenge": {"c"}, "state": {"s"}, "nonce": {"n"},
	}
	for name, change := range map[string]func(url.Values){
		"client":   func(q url.Values) { q.Set("client_id", "other") },
		"redirect": func(q url.Values) { q.Set("redirect_uri", "https://attacker.example/cb") },
		"plain":    func(q url.Values) { q.Set("code_challenge_method", "plain") },
		"nonce":    func(q url.Values) { q.Del("nonce") },
	} {
		t.Run(name, func(t *testing.T) {
			q := url.Values{}
			for k, v := range ok {
				q[k] = v
			}
			change(q)
			resp, err := noRedirect(srv.Client()).Get(srv.URL + "/authorize?" + q.Encode())
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status %d", resp.StatusCode)
			}
		})
	}
}

func TestTokenRefused(t *testing.T) {
	_, srv := startProvider(t)
	verifier := randomString()
	newCode := func() string {
		q := url.Values{
			"client_id": {testClient}, "redirect_uri": {testRedirect}, "response_type": {"code"},
			"code_challenge_method": {"S256"}, "code_challenge": {challenge(verifier)}, "state": {"s"}, "nonce": {"n"},
		}
		return authorizeCode(t, srv.Client(), srv.URL+"/authorize?"+q.Encode(), "s")
	}
	post := func(user, pass string, form url.Values) int {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(user, pass)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	form := func(code, v string) url.Values {
		return url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {v}, "redirect_uri": {testRedirect}}
	}
	if s := post(testClient, "wrong", form(newCode(), verifier)); s != http.StatusUnauthorized {
		t.Errorf("wrong secret: status %d", s)
	}
	if s := post(testClient, testSecret, form(newCode(), "wrong-verifier")); s != http.StatusBadRequest {
		t.Errorf("wrong verifier: status %d", s)
	}
	if s := post(testClient, testSecret, form("unknown", verifier)); s != http.StatusBadRequest {
		t.Errorf("unknown code: status %d", s)
	}
	if s := post(testClient, testSecret, form(newCode(), verifier)); s != http.StatusOK {
		t.Errorf("valid exchange: status %d", s)
	}
}

func TestRunRefusesNonLoopback(t *testing.T) {
	t.Setenv("E2E_OIDC_CLIENT_SECRET", "x")
	for _, addr := range []string{"0.0.0.0:18081", ":18081", "example.com:80"} {
		if err := run([]string{"-listen", addr}); err == nil {
			t.Errorf("-listen %s was accepted", addr)
		}
	}
	if err := run([]string{"-listen", "127.0.0.1:0", "-redirect-uri", "/relative"}); err == nil {
		t.Error("a relative redirect URI was accepted")
	}
	t.Setenv("E2E_OIDC_CLIENT_SECRET", "")
	if err := run([]string{"-listen", "127.0.0.1:0"}); err == nil {
		t.Error("an empty client secret was accepted")
	}
}
