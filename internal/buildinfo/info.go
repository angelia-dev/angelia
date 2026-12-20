package buildinfo

import (
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

// Info is the build of the binary as GET /v1/version reports it (spec
// docs/api.md decision 62). Commit is "" and BuiltAt the zero time when the
// build did not record them.
type Info struct {
	Version   string    // SemVer without a leading "v", or "dev"
	Commit    string    // lower-case hex git revision, or ""
	BuiltAt   time.Time // UTC, or the zero time
	GoVersion string    // runtime.Version()
}

// Read returns the build of the running binary: the -ldflags values, with
// the module version and VCS stamps of runtime/debug.ReadBuildInfo filling
// what the link flags left at their defaults (a plain go build or go
// install).
func Read() Info {
	bi, _ := debug.ReadBuildInfo()
	return resolve(version, commit, date, bi, runtime.Version())
}

var (
	commitRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	// A module version tag, not a pseudo-version (which ends in a
	// 14-digit time and a 12-digit revision) nor a +dirty build.
	tagRE    = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	pseudoRE = regexp.MustCompile(`[0-9]{14}-[0-9a-f]{12}$`)
)

func resolve(ver, rev, built string, bi *debug.BuildInfo, goVersion string) Info {
	settings := map[string]string{}
	if bi != nil {
		for _, s := range bi.Settings {
			settings[s.Key] = s.Value
		}
	}
	out := Info{Version: strings.TrimPrefix(ver, "v"), GoVersion: goVersion}
	if out.Version == "" || out.Version == "dev" {
		out.Version = "dev"
		if bi != nil && tagRE.MatchString(bi.Main.Version) && !pseudoRE.MatchString(bi.Main.Version) {
			out.Version = strings.TrimPrefix(bi.Main.Version, "v")
		}
	}
	for _, c := range []string{rev, settings["vcs.revision"]} {
		if c = strings.ToLower(c); commitRE.MatchString(c) {
			out.Commit = c
			break
		}
	}
	for _, d := range []string{built, settings["vcs.time"]} {
		if t, err := time.Parse(time.RFC3339, d); err == nil {
			out.BuiltAt = t.UTC()
			break
		}
	}
	return out
}
