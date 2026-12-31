package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/angelia-dev/angelia/internal/authlimit"
	"github.com/angelia-dev/angelia/internal/metrics"
	"github.com/angelia-dev/angelia/internal/store/sqlite"
)

// The api role shares one throttle between the API and the UI sign-in, reads
// http.trusted_proxies and counts in /metrics (ADR 0047).
func TestAPIAuthThrottleWired(t *testing.T) {
	cfg := loadUIConfig(t, "client_secret_env: AGL_TEST_UI_SECRET", "AGL_TEST_UI_SECRET=test-client-secret-0001",
		"ANGELIA_HTTP_TRUSTED_PROXIES=10.0.0.0/8")
	sources, err := watchSources(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "a.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := metrics.New(nil)
	log := slog.New(slog.DiscardHandler)
	o, err := apiOptions(cfg, st, sources, nil, m, 0, log)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := newAPIServer(cfg, st, sources, nil, m, 0, log)
	if err != nil {
		t.Fatal(err)
	}
	get := func(h http.Handler, path, client string) int {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.RemoteAddr = "10.0.0.1:1"
		r.Header.Set("X-Forwarded-For", client)
		r.Header.Set("Authorization", "Bearer nope")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	for range authlimit.MaxFailures {
		if c := get(srv, "/v1/watches", "203.0.113.5"); c != http.StatusUnauthorized {
			t.Fatal(c)
		}
		// Counted by the options' guard, which its sign-in handler shares.
		r := httptest.NewRequest(http.MethodGet, "/v1/watches", nil)
		r.RemoteAddr = "203.0.113.5:1"
		o.AuthLimit.Failed(r, authlimit.SurfaceAPI)
	}
	if c := get(srv, "/v1/watches", "203.0.113.5"); c != http.StatusTooManyRequests {
		t.Fatalf("API: %d", c)
	}
	if c := get(srv, "/v1/watches", "203.0.113.6"); c != http.StatusUnauthorized {
		t.Fatalf("another client of the proxy: %d", c)
	}
	const callback = "/ui/auth/callback/github?code=c&state=s"
	if c := get(o.UIAuth, callback, "203.0.113.5"); c != http.StatusTooManyRequests {
		t.Fatalf("callback: %d", c)
	}
	if c := get(o.UIAuth, callback, "203.0.113.6"); c != http.StatusBadRequest {
		t.Fatalf("callback of another client: %d", c)
	}
	w := httptest.NewRecorder()
	m.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, want := range []string{`angelia_auth_throttled_total{surface="api"} 1`, `angelia_auth_throttled_total{surface="ui_sign_in"} 1`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("/metrics misses %s", want)
		}
	}
}
