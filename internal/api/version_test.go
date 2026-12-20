package api

import (
	"net/http"
	"runtime"
	"testing"

	"github.com/angelia-dev/angelia/internal/buildinfo"
)

// A build without release metadata reports commit and built_at as null, and
// a read token is enough (story #311).
func TestGetVersionDevBuild(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Build = buildinfo.Info{Version: "dev", GoVersion: "go1.24.4"}
	})
	got := e.must(http.StatusOK, e.do("GET", "/v1/version", tokRead, nil)).json(t)
	want := map[string]any{"version": "dev", "commit": nil, "built_at": nil, "go_version": "go1.24.4"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %v, want %v", k, got[k], v)
		}
	}
}

// Without Options.Build the server reports the running binary.
func TestGetVersionDefaultsToBinary(t *testing.T) {
	e := newEnv(t)
	got := e.must(http.StatusOK, e.do("GET", "/v1/version", tokRead, nil)).json(t)
	if got["go_version"] != runtime.Version() || got["version"] == "" {
		t.Fatalf("%v", got)
	}
}
