package buildinfo

import (
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func TestResolve(t *testing.T) {
	vcs := &debug.BuildInfo{
		Main: debug.Module{Version: "(devel)"},
		Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "4f2a9c1e8b7d6a5f3e2c1b0a9d8e7f6a5b4c3d2e"},
			{Key: "vcs.time", Value: "2026-12-18T10:30:00+01:00"},
		},
	}
	built := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	cases := []struct {
		name           string
		ver, rev, date string
		bi             *debug.BuildInfo
		want           Info
	}{
		{
			"release ldflags", "0.3.0", "4f2a9c1", "2026-12-18T09:30:00Z", nil,
			Info{Version: "0.3.0", Commit: "4f2a9c1", BuiltAt: built, GoVersion: "go1.x"},
		},
		{
			"leading v and rc", "v0.3.0-rc.4", "ABCDEF1", "", nil,
			Info{Version: "0.3.0-rc.4", Commit: "abcdef1", GoVersion: "go1.x"},
		},
		{
			"defaults, no build info", "dev", "none", "unknown", nil,
			Info{Version: "dev", GoVersion: "go1.x"},
		},
		{
			"defaults, VCS stamps", "dev", "none", "unknown", vcs,
			Info{Version: "dev", Commit: "4f2a9c1e8b7d6a5f3e2c1b0a9d8e7f6a5b4c3d2e", BuiltAt: built, GoVersion: "go1.x"},
		},
		{
			"go install of a tag", "dev", "none", "unknown", &debug.BuildInfo{Main: debug.Module{Version: "v0.2.1"}},
			Info{Version: "0.2.1", GoVersion: "go1.x"},
		},
		{
			"pseudo-version stays dev", "dev", "none", "unknown",
			&debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261218093000-4f2a9c1e8b7d"}},
			Info{Version: "dev", GoVersion: "go1.x"},
		},
		{
			"dirty build stays dev", "", "", "", &debug.BuildInfo{Main: debug.Module{Version: "v0.2.1+dirty"}},
			Info{Version: "dev", GoVersion: "go1.x"},
		},
		{
			"ldflags win over VCS", "0.3.0", "1234567", "2026-12-18T09:30:00Z", vcs,
			Info{Version: "0.3.0", Commit: "1234567", BuiltAt: built, GoVersion: "go1.x"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolve(tc.ver, tc.rev, tc.date, tc.bi, "go1.x")
			if got != tc.want {
				t.Fatalf("resolve = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReadGoVersion(t *testing.T) {
	if got := Read(); got.GoVersion != runtime.Version() || got.Version == "" {
		t.Fatalf("Read() = %+v", got)
	}
}
