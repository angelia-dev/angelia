// Command fakeidp is a test-only OpenID Connect provider for the admin UI's
// end-to-end tests (web/e2e, #308). It is built and started by web/e2e/run.sh
// only: no package of the release binary (./cmd/angelia) imports it.
//
// It serves discovery, the JWKS, an authorization endpoint that approves one
// fixed user at once (no login page) and a token endpoint that checks the
// client, the code and the PKCE verifier and returns an RS256 ID token with
// the sign-in's nonce. The key is made at start and lives in memory only.
//
//	go run ./internal/e2e/fakeidp -listen 127.0.0.1:18081
//
// Never point a real instance at it: anyone who reaches it signs in.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// User is the identity the provider signs in.
type User struct {
	Subject, Email, Name, Username string
}

// grant is what an issued code is bound to.
type grant struct {
	challenge, nonce string
	expires          time.Time
}

// Provider is the provider. Issuer is its base URL, as the discovery states
// it; RedirectURI the one redirect URI of its one client.
type Provider struct {
	Issuer, ClientID, ClientSecret, RedirectURI string
	User                                        User

	key *rsa.PrivateKey
	now func() time.Time

	mu    sync.Mutex
	codes map[string]grant
}

// New returns a provider with a fresh RSA key.
func New(issuer, clientID, clientSecret, redirectURI string, u User) (*Provider, error) {
	if r, err := url.Parse(redirectURI); err != nil || !r.IsAbs() {
		return nil, fmt.Errorf("fakeidp: redirect URI %q is not an absolute URL", redirectURI)
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("fakeidp: key: %w", err)
	}
	return &Provider{
		Issuer: issuer, ClientID: clientID, ClientSecret: clientSecret, RedirectURI: redirectURI, User: u,
		key: k, now: time.Now, codes: map[string]grant{},
	}, nil
}

// Handler serves the provider's endpoints.
func (p *Provider) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /jwks", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                p.Issuer,
		"authorization_endpoint":                p.Issuer + "/authorize",
		"token_endpoint":                        p.Issuer + "/token",
		"jwks_uri":                              p.Issuer + "/jwks",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"scopes_supported":                      []string{"openid", "email", "profile"},
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
		{Key: p.key.Public(), KeyID: "e2e", Algorithm: "RS256", Use: "sig"},
	}})
}

func randomString() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b)
}

// authorize approves the fixed user and redirects back with a code. Like a
// real provider, it redirects only to the client's registered URI.
func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Get("client_id") != p.ClientID:
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	case q.Get("redirect_uri") != p.RedirectURI:
		http.Error(w, "redirect_uri is not the registered one", http.StatusBadRequest)
		return
	case q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		q.Get("state") == "" || q.Get("nonce") == "":
		http.Error(w, "response_type=code, PKCE S256, state and nonce are required", http.StatusBadRequest)
		return
	}
	code := randomString()
	p.mu.Lock()
	p.codes[code] = grant{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), expires: p.now().Add(time.Minute)}
	p.mu.Unlock()
	back := url.Values{"code": {code}, "state": {q.Get("state")}}
	w.Header().Set("Location", p.RedirectURI+"?"+back.Encode())
	w.WriteHeader(http.StatusFound)
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// token exchanges a code for an ID token.
func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if !same(id, p.ClientID) || !same(secret, p.ClientSecret) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid_client"})
		return
	}
	code := r.PostForm.Get("code")
	p.mu.Lock()
	g, known := p.codes[code]
	delete(p.codes, code) // a code is used once
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !known || p.now().After(g.expires) || r.PostForm.Get("grant_type") != "authorization_code" ||
		r.PostForm.Get("redirect_uri") != p.RedirectURI || !same(base64.RawURLEncoding.EncodeToString(sum[:]), g.challenge) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	idToken, err := p.sign(g.nonce)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "server_error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": randomString(), "token_type": "Bearer", "expires_in": 300, "id_token": idToken,
	})
}

// sign returns the ID token of the fixed user for a sign-in's nonce.
func (p *Provider) sign(nonce string) (string, error) {
	now := p.now()
	payload, err := json.Marshal(map[string]any{
		"iss": p.Issuer, "sub": p.User.Subject, "aud": p.ClientID, "azp": p.ClientID,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "nonce": nonce,
		"email": p.User.Email, "email_verified": true, "name": p.User.Name, "preferred_username": p.User.Username,
	})
	if err != nil {
		return "", fmt.Errorf("fakeidp: claims: %w", err)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithHeader("kid", "e2e").WithType("JWT"))
	if err != nil {
		return "", fmt.Errorf("fakeidp: signer: %w", err)
	}
	jws, err := s.Sign(payload)
	if err != nil {
		return "", fmt.Errorf("fakeidp: sign: %w", err)
	}
	out, err := jws.CompactSerialize()
	if err != nil {
		return "", fmt.Errorf("fakeidp: serialize: %w", err)
	}
	return out, nil
}
